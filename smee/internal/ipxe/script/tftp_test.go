package script

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path"
	"strings"
	"testing"

	"github.com/go-logr/logr"
	"github.com/tinkerbell/tinkerbell/api/v1alpha1/tinkerbell"
	"github.com/tinkerbell/tinkerbell/smee/internal/ipxe/binary"
)

// errNotHandled is what serveTFTP returns for a plain decline.
var errNotHandled = errors.New("not handled")

// serveTFTP runs the template route the way the Router does and folds its
// answer into one error: nil when served, the decline's error (or
// errNotHandled for a plain decline) when not.
func serveTFTP(h Handler, filename string, w io.ReaderFrom) error {
	handled, err := h.TFTPRoute().TryServe(context.Background(), binary.Request{Filename: filename, Base: path.Base(filename)}, w)
	if !handled && err == nil {
		return errNotHandled
	}
	return err
}

func TestTemplateRoute_Declines(t *testing.T) {
	h := Handler{
		Logger: logr.Discard(),
	}

	// Requests this handler doesn't own are not handled, so the router
	// falls through to the next route (eg. on-disk asset serving).
	tests := []struct {
		name     string
		filename string
	}{
		{
			name:     "missing hardware type",
			filename: "pxelinux.cfg/00:11:22:33:44:55",
		},
		{
			name:     "wrong prefix",
			filename: "ipxe.cfg/01-00:11:22:33:44:55",
		},
		{
			name:     "non-MAC token with valid format",
			filename: "pxelinux.cfg/01-invalid-mac",
		},
		{
			name:     "serial number instead of a MAC",
			filename: "abcdef01/config.txt",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := serveTFTP(h, tt.filename, nil)
			if !errors.Is(err, errNotHandled) {
				t.Errorf("expected the route not to handle filename %s, got: %v", tt.filename, err)
			}
		})
	}
}

// TestTemplateRouteGeneratedConfigs covers the generated pxelinux.cfg and
// Raspberry Pi config.txt: both name the kernel and initrd, the Hardware's when
// it sets them and vmlinuz-<arch> and initramfs-<arch> when it does not.
func TestTemplateRouteGeneratedConfigs(t *testing.T) {
	const mac = "b8:27:eb:00:00:01"
	withOSIE := func(o *tinkerbell.OSIE) *tinkerbell.Hardware {
		return &tinkerbell.Hardware{Spec: tinkerbell.HardwareSpec{Interfaces: []tinkerbell.Interface{{
			DHCP:    &tinkerbell.DHCP{MAC: mac, Arch: "aarch64"},
			Netboot: &tinkerbell.Netboot{AllowPXE: ptrTo(true), OSIE: o},
		}}}}
	}
	tests := map[string]struct {
		hw       *tinkerbell.Hardware
		filename string
		want     []string
	}{
		"pxelinux.cfg defaults": {
			hw:       withOSIE(nil),
			filename: "pxelinux.cfg/01-" + mac,
			want:     []string{"kernel vmlinuz-aarch64\n", "initrd initramfs-aarch64\n"},
		},
		"pxelinux.cfg Hardware kernel and initrd": {
			hw:       withOSIE(&tinkerbell.OSIE{Kernel: "custom-${arch}", Initrd: "custom-initrd"}),
			filename: "pxelinux.cfg/01-" + mac,
			want:     []string{"kernel custom-aarch64\n", "initrd custom-initrd\n"},
		},
		"config.txt defaults": {
			hw:       withOSIE(nil),
			filename: "b8-27-eb-00-00-01/config.txt",
			want:     []string{"kernel=vmlinuz-aarch64\n", "initramfs initramfs-aarch64 followkernel\n"},
		},
		"config.txt Hardware kernel and initrd": {
			hw:       withOSIE(&tinkerbell.OSIE{Kernel: "custom-${arch}", Initrd: "custom-initrd"}),
			filename: "b8-27-eb-00-00-01/config.txt",
			want:     []string{"kernel=custom-aarch64\n", "initramfs custom-initrd followkernel\n"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			h := Handler{Logger: logr.Discard(), Backend: &mockBackend{hw: tt.hw}}
			var buf bytes.Buffer
			if err := serveTFTP(h, tt.filename, &buf); err != nil {
				t.Fatal(err)
			}
			for _, w := range tt.want {
				if !strings.Contains(buf.String(), w) {
					t.Errorf("want %q in:\n%s", w, buf.String())
				}
			}
		})
	}
}

func ptrTo[T any](v T) *T { return &v }

// A Hardware that has netboot disabled is declined with binary.ErrNetbootNotAllowed, not
// a bare error, so the Router answers with the cause when no later route serves the file.
// The template route owns the generated per-Hardware files. A Hardware with netboot disabled gets
// none of them, and no later route may serve a same-named file in their place: that refusal is what
// lets a provisioned Raspberry Pi fall through its BOOT_ORDER to its disk.
func TestTemplateRouteNetbootNotAllowed(t *testing.T) {
	const mac = "b8:27:eb:00:00:01"
	hw := &tinkerbell.Hardware{Spec: tinkerbell.HardwareSpec{Interfaces: []tinkerbell.Interface{{
		DHCP:    &tinkerbell.DHCP{MAC: mac, Arch: "aarch64"},
		Netboot: &tinkerbell.Netboot{AllowPXE: ptrTo(false)},
	}}}}
	h := Handler{Logger: logr.Discard(), Backend: &mockBackend{hw: hw}}
	for _, filename := range []string{"pxelinux.cfg/01-" + mac, "b8-27-eb-00-00-01/config.txt", "b8-27-eb-00-00-01/cmdline.txt"} {
		var buf bytes.Buffer
		handled, err := h.TFTPRoute().TryServe(context.Background(), binary.Request{Filename: filename, Base: path.Base(filename)}, &buf)
		if !handled || !errors.Is(err, binary.ErrNetbootNotAllowed) || buf.Len() != 0 {
			t.Errorf("%s: handled = %v, err = %v, served %d bytes; want it handled with ErrNetbootNotAllowed", filename, handled, err, buf.Len())
		}

		router := binary.Router{Log: logr.Discard(), Routes: []binary.Route{h.TFTPRoute(), servesAnything{}}}
		if err := router.Handle(context.Background(), binary.Request{Filename: filename, Base: path.Base(filename)}, &buf); !errors.Is(err, binary.ErrNetbootNotAllowed) || buf.Len() != 0 {
			t.Errorf("%s: Router.Handle = %v, served %d bytes; want ErrNetbootNotAllowed and nothing served", filename, err, buf.Len())
		}
	}
}

// servesAnything stands for a later route, such as the OSIE image directory, that holds a file of
// the requested name.
type servesAnything struct{}

func (servesAnything) Name() string { return "serves-anything" }

func (servesAnything) TryServe(_ context.Context, _ binary.Request, w io.ReaderFrom) (bool, error) {
	_, err := w.ReadFrom(strings.NewReader("stray"))
	return true, err
}
