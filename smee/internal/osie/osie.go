package osie

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"

	"github.com/go-logr/logr"
	"github.com/tinkerbell/tinkerbell/pkg/tftp/handler"
	"github.com/tinkerbell/tinkerbell/smee/internal/ipxe/binary"
)

const (
	// DefaultURLPrefix is the default URI path prefix for all OSIE file requests.
	DefaultURLPrefix = "/images/"
	defaultImagePath = "/var/lib/images"
)

// Handler holds the configuration for the OSIE service.
type Handler struct {
	DebugMode bool
	URLPrefix string
	// ImagePath is the directory where OSIE images are stored.
	ImagePath string
}

// Option functions for configuring the OSIE service.
type Option func(*Handler)

func WithURLPrefix(prefix string) Option {
	return func(c *Handler) {
		c.URLPrefix = prefix
	}
}

func WithImagePath(dir string) Option {
	return func(c *Handler) {
		c.ImagePath = dir
	}
}

// NewConfig creates a new OSIE service configuration with defaults.
func NewConfig(opts ...Option) *Handler {
	defaults := &Handler{
		DebugMode: false,
		URLPrefix: DefaultURLPrefix,
		ImagePath: defaultImagePath,
	}
	for _, opt := range opts {
		opt(defaults)
	}
	return defaults
}

// Handle returns an http.Handle that serves OSIE files from the filesystem.
// It strips the URLPrefix from incoming request paths so the FileServer resolves
// files relative to ImagePath (e.g. /images/vmlinuz-x86_64 -> <ImagePath>/vmlinuz-x86_64).
func (c *Handler) Handle() (http.Handler, error) {
	return http.StripPrefix(c.URLPrefix, http.FileServerFS(os.DirFS(c.ImagePath))), nil
}

// TFTPHandler returns a TFTP handler that serves OSIE files from the filesystem.
// A missing or unreadable image directory is logged as an error here: each
// request then only logs a quiet "not found".
func (c *Handler) TFTPHandler(log logr.Logger) handler.Handler {
	if root, err := os.OpenRoot(c.ImagePath); err != nil {
		log.Error(err, "the OSIE image directory cannot be opened; OSIE files will not be served over TFTP", "path", c.ImagePath)
	} else {
		_ = root.Close()
	}
	return &tftpHandler{
		log:   log,
		route: binary.DiskAssetRoute{Log: log, Dir: c.ImagePath},
	}
}

// tftpHandler serves OSIE files over TFTP: the request, minus the serial
// number or MAC address firmware prepends, goes to binary.DiskAssetRoute, which
// opens the file inside the image directory. os.Root refuses a name that leaves
// it, through ".." or a symlink; a prefix check on the joined path would let
// "../images-evil/x" through for "/var/lib/images".
type tftpHandler struct {
	log   logr.Logger
	route binary.DiskAssetRoute
}

func (h *tftpHandler) ServeTFTP(filename string, rf io.ReaderFrom) error {
	log := h.log.WithValues("event", "osie_file", "filename", filename)

	// Strip serial/MAC prefix from the filename.
	// e.g. "dc-a6-32-01-02-03/vmlinuz-aarch64" or "abcdef01/initramfs-aarch64".
	cleanName := filename
	if _, rest, ok := binary.SplitIdentityPath(filename); ok {
		cleanName = rest
		log.Info("stripped serial/MAC prefix from filename", "original", filename, "cleaned", cleanName)
	}

	handled, err := h.route.TryServe(context.Background(), binary.Request{Filename: cleanName, Base: path.Base(cleanName)}, rf)
	if handled {
		return err
	}
	// Wrap ErrNotFound so this handler composes as a fall-through route when
	// adapted into the binary.Router chain.
	return fmt.Errorf("OSIE file not found %q: %w", filename, handler.ErrNotFound)
}
