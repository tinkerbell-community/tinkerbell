package binary

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/go-logr/logr/testr"
	"github.com/pin/tftp/v3"
)

// fileRoute serves content for one filename and declines everything else.
type fileRoute struct {
	filename, content string
}

func (fileRoute) Name() string { return "file" }

func (r fileRoute) TryServe(_ context.Context, req Request, w io.ReaderFrom) (bool, error) {
	if req.Filename != r.filename {
		return false, nil
	}
	_, err := w.ReadFrom(strings.NewReader(r.content))
	return true, err
}

// freeUDPPort returns a loopback UDP address that was free a moment ago.
func freeUDPPort(t *testing.T) netip.AddrPort {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	addr := c.LocalAddr().(*net.UDPAddr).AddrPort()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	return netip.AddrPortFrom(addr.Addr().Unmap(), addr.Port())
}

// ListenAndServe serves read requests through the Router, in both port modes,
// refuses writes, and returns nil once ctx is cancelled, releasing the port.
func TestTFTPListenAndServe(t *testing.T) {
	for name, singlePort := range map[string]bool{"a port per transfer": false, "single port": true} {
		t.Run(name, func(t *testing.T) {
			addr := freeUDPPort(t)
			srv := &TFTP{
				Log:                  testr.New(t),
				Addr:                 addr,
				EnableTFTPSinglePort: singlePort,
				Anticipate:           1,
				Router:               Router{Log: logr.Discard(), Routes: []Route{fileRoute{filename: "snp.efi", content: "ipxe"}}},
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- srv.ListenAndServe(ctx) }()

			client, err := tftp.NewClient(addr.String())
			if err != nil {
				t.Fatal(err)
			}
			client.SetTimeout(time.Second)
			var got bytes.Buffer
			deadline := time.Now().Add(5 * time.Second)
			for {
				wt, err := client.Receive("snp.efi", "octet")
				if err == nil {
					if _, err := wt.WriteTo(&got); err != nil {
						t.Fatalf("WriteTo: %v", err)
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("Receive(snp.efi): %v", err)
				}
				time.Sleep(20 * time.Millisecond) // the server may not listen yet
			}
			if got.String() != "ipxe" {
				t.Errorf("Receive(snp.efi) = %q, want %q", got.String(), "ipxe")
			}
			if _, err := client.Receive("missing", "octet"); err == nil {
				t.Error("Receive(missing) succeeded, want an error")
			}
			if rf, err := client.Send("evil.bin", "octet"); err == nil {
				if _, err := rf.ReadFrom(strings.NewReader("evil")); err == nil {
					t.Error("Send(evil.bin) succeeded, want the write refused")
				}
			}

			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("ListenAndServe returned %v after cancellation, want nil", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("ListenAndServe did not return after cancellation")
			}
			c, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(addr))
			if err != nil {
				t.Fatalf("the port is still bound after ListenAndServe returned: %v", err)
			}
			_ = c.Close()
		})
	}
}

func TestTFTPListenAndServeListenError(t *testing.T) {
	srv := &TFTP{Log: logr.Discard()}
	if err := srv.ListenAndServe(context.Background()); err == nil {
		t.Error("ListenAndServe with no address returned nil, want an error")
	}
}

func TestTFTPHandleWriteRefuses(t *testing.T) {
	if err := (TFTP{Log: logr.Discard()}).HandleWrite("evil.bin", nil); !errors.Is(err, os.ErrPermission) {
		t.Errorf("HandleWrite() = %v, want an error wrapping %v", err, os.ErrPermission)
	}
}
