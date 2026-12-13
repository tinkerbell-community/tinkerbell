package osie

import (
	"context"
	"io"
	"net/http"
	"os"
	"path"

	"github.com/go-logr/logr"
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

// TFTPRoute returns the binary.Route that serves OSIE files over TFTP from
// the image directory. A missing or unreadable image directory is logged as an
// error here: each request then only logs a quiet "not found".
func (c *Handler) TFTPRoute(log logr.Logger) binary.Route {
	if root, err := os.OpenRoot(c.ImagePath); err != nil {
		log.Error(err, "the OSIE image directory cannot be opened; OSIE files will not be served over TFTP", "path", c.ImagePath)
	} else {
		_ = root.Close()
	}
	return tftpRoute{log: log, files: binary.DiskAssetRoute{Log: log, Dir: c.ImagePath}}
}

// tftpRoute serves OSIE files over TFTP: the request, minus the serial number
// or MAC address firmware prepends, goes to binary.DiskAssetRoute, which opens
// the file inside the image directory. os.Root refuses a name that leaves it,
// through ".." or a symlink; a prefix check on the joined path would let
// "../images-evil/x" through for "/var/lib/images". A file that is not there
// is not handled, so the Router goes on to the next route.
type tftpRoute struct {
	log   logr.Logger
	files binary.DiskAssetRoute
}

func (tftpRoute) Name() string { return "osie-asset" }

func (r tftpRoute) TryServe(ctx context.Context, req binary.Request, rf io.ReaderFrom) (bool, error) {
	// Strip serial/MAC prefix from the filename.
	// e.g. "dc-a6-32-01-02-03/vmlinuz-aarch64" or "abcdef01/initramfs-aarch64".
	if _, rest, ok := binary.SplitIdentityPath(req.Filename); ok {
		r.log.Info("stripped serial/MAC prefix from filename", "event", "osie_file", "original", req.Filename, "cleaned", rest)
		req.Filename, req.Base = rest, path.Base(rest)
	}
	return r.files.TryServe(ctx, req, rf)
}
