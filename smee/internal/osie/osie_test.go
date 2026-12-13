package osie

import (
	"bytes"
	"context"
	"io"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-logr/logr/funcr"
	"github.com/go-logr/logr/testr"
	"github.com/tinkerbell/tinkerbell/smee/internal/ipxe/binary"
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

// serve runs route on filename the way the binary.Router does.
func serve(route binary.Route, filename string, w io.ReaderFrom) (bool, error) {
	return route.TryServe(context.Background(), binary.Request{Filename: filename, Base: path.Base(filename)}, w)
}

// The TFTP route serves only files inside ImagePath. A path that leaves it, also into a sibling
// directory whose name starts with ImagePath's, or through a symlink, is not served.
func TestTFTPRouteStaysInImagePath(t *testing.T) {
	parent := t.TempDir()
	images := filepath.Join(parent, "images")
	for _, dir := range []string{images, filepath.Join(parent, "images-evil")} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for file, content := range map[string]string{
		filepath.Join(images, "vmlinuz-x86_64"):        "kernel",
		filepath.Join(parent, "images-evil", "secret"): "secret",
		filepath.Join(parent, "outside"):               "outside",
	} {
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(parent, "outside"), filepath.Join(images, "link")); err != nil {
		t.Fatal(err)
	}
	route := NewConfig(WithImagePath(images)).TFTPRoute(testr.New(t))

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
			handled, err := serve(route, filename, &got)
			if filepath.Base(filename) == "vmlinuz-x86_64" {
				if !handled || err != nil || got.String() != "kernel" {
					t.Errorf("TryServe(%q) = %v, %v, served %q; want the kernel", filename, handled, err, got.String())
				}
				return
			}
			if handled && err == nil || got.Len() != 0 {
				t.Errorf("TryServe(%q) = %v, %v, served %q; want nothing served", filename, handled, err, got.String())
			}
		})
	}
}

// A file that is not in ImagePath is not handled, so the Router goes on to the next route, and a
// Raspberry Pi serial number prefix is stripped like a MAC address.
func TestTFTPRouteNotFoundAndSerialPrefix(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "initramfs-aarch64"), []byte("initrd"), 0o600); err != nil {
		t.Fatal(err)
	}
	route := NewConfig(WithImagePath(dir)).TFTPRoute(testr.New(t))

	var got bytes.Buffer
	if handled, err := serve(route, "abcdef01/initramfs-aarch64", &got); !handled || err != nil || got.String() != "initrd" {
		t.Errorf("TryServe with a serial prefix = %v, %v, served %q; want the initrd", handled, err, got.String())
	}
	if handled, err := serve(route, "missing", &got); handled || err != nil {
		t.Errorf("TryServe(missing) = %v, %v; want not handled and no error", handled, err)
	}
}

// A missing or unreadable image directory is an operator error: it is logged as one when the TFTP
// route is built, since each request then only logs a quiet "not found".
func TestTFTPRouteReportsAnUnreadableImageDirectory(t *testing.T) {
	var errs []string
	log := funcr.New(func(_, args string) { errs = append(errs, args) }, funcr.Options{})
	NewConfig(WithImagePath(filepath.Join(t.TempDir(), "missing"))).TFTPRoute(log)
	if len(errs) != 1 || !strings.Contains(errs[0], "OSIE image directory") {
		t.Errorf("logged %q, want one error about the OSIE image directory", errs)
	}

	errs = nil
	NewConfig(WithImagePath(t.TempDir())).TFTPRoute(log)
	if len(errs) != 0 {
		t.Errorf("logged %q for a readable image directory, want nothing", errs)
	}
}
