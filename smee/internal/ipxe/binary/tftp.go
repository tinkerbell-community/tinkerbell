package binary

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path"
	"time"

	"github.com/go-logr/logr"
	"github.com/pin/tftp/v3"
	"github.com/tinkerbell/tinkerbell/pkg/listener"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	// DefaultTFTPTimeout is the transfer timeout used when TFTP.Timeout is not set.
	DefaultTFTPTimeout = 5 * time.Second
	// DefaultTFTPBlockSize is the block size used when TFTP.BlockSize is not set.
	DefaultTFTPBlockSize = 512
)

// TFTP config settings.
type TFTP struct {
	Log                  logr.Logger
	EnableTFTPSinglePort bool
	Addr                 netip.AddrPort
	// Timeout is the transfer timeout; DefaultTFTPTimeout when not set.
	Timeout time.Duration
	// BlockSize is the block size; DefaultTFTPBlockSize when not set.
	BlockSize int
	// Anticipate is the number of blocks sent ahead of the client's ACKs.
	// (Experimental)
	Anticipate uint
	// Router dispatches each TFTP read request through its configured
	// Routes in order. The caller is responsible for constructing the
	// Router with the routes it wants to enable.
	Router Router
}

// ListenAndServe serves TFTP read requests on Addr through the Router until ctx
// is cancelled. It returns nil once the server has shut down after ctx ended,
// and an error if it cannot listen or stops on its own.
func (h *TFTP) ListenAndServe(ctx context.Context) error {
	timeout, blockSize := h.Timeout, h.BlockSize
	if timeout <= 0 {
		timeout = DefaultTFTPTimeout
	}
	if blockSize <= 0 {
		blockSize = DefaultTFTPBlockSize
	}

	conn, err := listener.UDP(h.Addr)
	if err != nil {
		return err
	}
	// pin/tftp closes the socket on Shutdown, except when Shutdown runs before
	// Serve has taken the socket.
	defer func() { _ = conn.Close() }()

	h.Log.Info("starting TFTP server",
		"addr", h.Addr.String(), "singlePort", h.EnableTFTPSinglePort,
		"blockSize", blockSize, "timeout", timeout.String(), "anticipate", h.Anticipate)

	ts := tftp.NewServer(h.HandleRead, h.HandleWrite)
	ts.SetTimeout(timeout)
	ts.SetBlockSize(blockSize)
	ts.SetAnticipate(h.Anticipate)
	ts.SetHook(transferLog{log: h.Log})
	if h.EnableTFTPSinglePort {
		ts.EnableSinglePort()
	}

	served := make(chan error, 1)
	go func() { served <- ts.Serve(conn) }()

	select {
	case <-ctx.Done():
		ts.Shutdown()
		// Serve returns once Shutdown completes; wait for it so the socket is
		// released before returning. Shutting down was the point, so an error
		// from it is only worth a debug log.
		if err := <-served; err != nil {
			h.Log.V(1).Info("TFTP server returned an error while shutting down", "error", err)
		}
		return nil
	case err := <-served:
		if err != nil {
			return fmt.Errorf("TFTP server error: %w", err)
		}
		return nil
	}
}

// HandleWrite handles TFTP PUT requests. It will always return an error. This library does not support PUT.
func (h TFTP) HandleWrite(filename string, wt io.WriterTo) error {
	err := fmt.Errorf("access_violation: %w", os.ErrPermission)
	client := net.UDPAddr{}
	if rpi, ok := wt.(tftp.OutgoingTransfer); ok {
		client = rpi.RemoteAddr()
	}
	h.Log.Error(err, "TFTP write request rejected", "client", client, "event", "put", "filename", filename)

	return err
}

// transferLog is a tftp.Hook that logs the statistics of each transfer.
type transferLog struct {
	log logr.Logger
}

func transferFields(s *tftp.TransferStats) []any {
	return []any{
		"filename", s.Filename,
		"remoteAddr", s.RemoteAddr.String(),
		"duration", s.Duration.String(),
		"datagramsSent", s.DatagramsSent,
		"datagramsAcked", s.DatagramsAcked,
		"mode", s.Mode,
		"tid", s.Tid,
	}
}

func (t transferLog) OnSuccess(s tftp.TransferStats) {
	t.log.Info("TFTP transfer successful", transferFields(&s)...)
}

func (t transferLog) OnFailure(s tftp.TransferStats, err error) {
	t.log.Error(err, "TFTP transfer failed", transferFields(&s)...)
}

// HandleRead handles TFTP GET requests. The function signature satisfies the tftp.Server.readHandler parameter type.
func (h TFTP) HandleRead(filename string, rf io.ReaderFrom) error {
	client := net.UDPAddr{}
	if rpi, ok := rf.(tftp.OutgoingTransfer); ok {
		client = rpi.RemoteAddr()
	}

	full := filename

	// Clients can send traceparent over TFTP by appending the traceparent string
	// to the end of the filename they really want. Strip it from the full path
	// (not just the basename) so routes that match on the request path still
	// match when a traceparent is appended.
	ctx, shortfull, err := extractTraceparentFromFilename(context.Background(), full)
	if err != nil {
		// Include request context (the raw requested path and client) so a
		// malformed traceparent can actually be traced back in production.
		h.Log.Error(err, "failed to extract traceparent from filename", "filename", full, "client", client)
	}

	filename = path.Base(shortfull)
	log := h.Log.WithValues("event", "get", "filename", filename, "uri", full, "client", client)
	if shortfull != full {
		// Log the traceparent-stripped full path (not the basename, which is
		// already logged as "filename") so path-matching routes are debuggable.
		log = log.WithValues("shortfile", shortfull)
		log.Info("traceparent found in filename", "filenameWithTraceparent", full)
	}
	// If a mac address is provided (0a:00:27:00:00:02/snp.efi), parse and log it.
	// Mac address is optional.
	optionalMac, _ := net.ParseMAC(path.Dir(shortfull))
	log = log.WithValues("macFromURI", optionalMac.String())

	tracer := otel.Tracer("TFTP")
	_, span := tracer.Start(ctx, "TFTP get",
		trace.WithSpanKind(trace.SpanKindServer),
		trace.WithAttributes(attribute.String("filename", filename)),
		trace.WithAttributes(attribute.String("requested-filename", full)),
		trace.WithAttributes(attribute.String("ip", client.IP.String())),
		trace.WithAttributes(attribute.String("mac", optionalMac.String())),
	)
	defer span.End()

	req := Request{Filename: shortfull, Base: filename, Client: client}

	err = h.Router.Handle(ctx, req, rf)
	switch {
	case err == nil:
		span.SetStatus(codes.Ok, filename)
	case errors.Is(err, ErrNetbootNotAllowed):
		// TFTP has no status code to distinguish this with: the pin/tftp server
		// packs every handler error into an ERROR packet with code 1 ("file not
		// found"), so the message text is the only channel. err.Error() names
		// netboot.allowPXE and the client's MAC/IP and is what the client
		// prints, which in the L3 scenarios (external DHCP, static IPs, relay)
		// is the operator's only clue. Logged at Info for the same reason.
		log.Info("netboot not allowed for this client", "err", err)
		span.SetStatus(codes.Error, err.Error())
	case errors.Is(err, os.ErrNotExist):
		// Expected fall-through: no route claimed the request. The Router wraps
		// os.ErrNotExist for this case; log it quietly rather than as an error.
		log.V(1).Info("no route handled request", "err", err)
		span.SetStatus(codes.Error, "not found")
	default:
		// A route claimed the request but failed to serve it (eg patch/serve error).
		log.Error(err, "request handling failed")
		span.SetStatus(codes.Error, err.Error())
	}
	return err
}
