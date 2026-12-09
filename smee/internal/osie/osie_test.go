package osie

import (
	"bytes"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-logr/logr/funcr"
	"github.com/go-logr/logr/testr"
	"github.com/tinkerbell/tinkerbell/pkg/tftp/handler"
)

func TestNewConfigDefaults(t *testing.T) {
	c := NewConfig()
	if c.ImagePath != defaultImagePath {
		t.Errorf("expected ImagePath=%s, got %s", defaultImagePath, c.ImagePath)
	}
	if c.URLPrefix != DefaultURLPrefix {
		t.Errorf("expected URLPrefix=%s, got %s", DefaultURLPrefix, c.URLPrefix)
	}
}

func TestNewConfigOptions(t *testing.T) {
	c := NewConfig(
		WithImagePath("/custom/path"),
		WithURLPrefix("/assets/"),
	)
	if c.ImagePath != "/custom/path" {
		t.Errorf("expected ImagePath=/custom/path, got %s", c.ImagePath)
	}
	if c.URLPrefix != "/assets/" {
		t.Errorf("expected URLPrefix=/assets/, got %s", c.URLPrefix)
	}
}

func TestHandleServesFiles(t *testing.T) {
	dir := t.TempDir()
	content := "test kernel content"
	if err := os.WriteFile(filepath.Join(dir, "vmlinuz-x86_64"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	c := NewConfig(WithImagePath(dir), WithURLPrefix("/images/"))
	h, err := c.Handle()
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "/images/vmlinuz-x86_64", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != 200 {
		t.Errorf("expected 200, got %d", rr.Code)
	}
	if rr.Body.String() != content {
		t.Errorf("unexpected body: %q", rr.Body.String())
	}
}

func TestTFTPHandlerNotNil(t *testing.T) {
	log := testr.New(t)
	c := NewConfig()
	h := c.TFTPHandler(log)
	if h == nil {
		t.Error("expected non-nil TFTP handler")
	}
}

// The TFTP handler serves only files inside ImagePath. A path that leaves it, also into a sibling
// directory whose name starts with ImagePath's, or through a symlink, is refused.
func TestTFTPHandlerStaysInImagePath(t *testing.T) {
	parent := t.TempDir()
	images := filepath.Join(parent, "images")
	for _, dir := range []string{images, filepath.Join(parent, "images-evil")} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for path, content := range map[string]string{
		filepath.Join(images, "vmlinuz-x86_64"):        "kernel",
		filepath.Join(parent, "images-evil", "secret"): "secret",
		filepath.Join(parent, "outside"):               "outside",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(parent, "outside"), filepath.Join(images, "link")); err != nil {
		t.Fatal(err)
	}
	h := NewConfig(WithImagePath(images)).TFTPHandler(testr.New(t))

	tests := map[string]string{
		"a file in ImagePath":                     "vmlinuz-x86_64",
		"a file after a MAC prefix":               "dc-a6-32-01-02-03/vmlinuz-x86_64",
		"a sibling directory with the same start": "../images-evil/secret",
		"a sibling directory after a MAC prefix":  "dc-a6-32-01-02-03/../images-evil/secret",
		"the parent directory":                    "../outside",
		"a symlink out of ImagePath":              "link",
	}
	for name, filename := range tests {
		t.Run(name, func(t *testing.T) {
			var got bytes.Buffer
			err := h.ServeTFTP(filename, &got)
			if filepath.Base(filename) == "vmlinuz-x86_64" {
				if err != nil || got.String() != "kernel" {
					t.Errorf("ServeTFTP(%q) = %q, %v; want the kernel", filename, got.String(), err)
				}
				return
			}
			if err == nil || got.Len() != 0 {
				t.Errorf("ServeTFTP(%q) = %q, %v; want an error and nothing served", filename, got.String(), err)
			}
		})
	}
}

// A file that is not in ImagePath is reported as handler.ErrNotFound, so the Router goes on to the next route,
// and a Raspberry Pi serial number prefix is stripped like a MAC address.
func TestTFTPHandlerNotFoundAndSerialPrefix(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "initramfs-aarch64"), []byte("initrd"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := NewConfig(WithImagePath(dir)).TFTPHandler(testr.New(t))

	var got bytes.Buffer
	if err := h.ServeTFTP("abcdef01/initramfs-aarch64", &got); err != nil || got.String() != "initrd" {
		t.Errorf("ServeTFTP with a serial prefix = %q, %v; want the initrd", got.String(), err)
	}
	if err := h.ServeTFTP("missing", &got); !errors.Is(err, handler.ErrNotFound) {
		t.Errorf("ServeTFTP(missing) = %v, want handler.ErrNotFound", err)
	}
}

// A missing or unreadable image directory is an operator error: it is logged as one when the TFTP
// handler is built, since each request then only logs a quiet "not found".
func TestTFTPHandlerReportsAnUnreadableImageDirectory(t *testing.T) {
	var errs []string
	log := funcr.New(func(_, args string) { errs = append(errs, args) }, funcr.Options{})
	NewConfig(WithImagePath(filepath.Join(t.TempDir(), "missing"))).TFTPHandler(log)
	if len(errs) != 1 || !strings.Contains(errs[0], "OSIE image directory") {
		t.Errorf("logged %q, want one error about the OSIE image directory", errs)
	}

	errs = nil
	NewConfig(WithImagePath(t.TempDir())).TFTPHandler(log)
	if len(errs) != 0 {
		t.Errorf("logged %q for a readable image directory, want nothing", errs)
	}
}
