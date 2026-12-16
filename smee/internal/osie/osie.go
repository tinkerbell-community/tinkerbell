package osie

import (
	"net/http"
	"os"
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
