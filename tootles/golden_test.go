package tootles

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"github.com/tinkerbell/tinkerbell/pkg/data"
)

type fixedHardware struct{ hw *v1alpha2.Hardware }

func (f fixedHardware) FilterHardware(context.Context, data.HardwareFilter) (*v1alpha2.Hardware, error) {
	return f.hw, nil
}

// response is one served file.
type response struct {
	Request string `json:"request"`
	Status  int    `json:"status"`
	Body    string `json:"body"`
}

// ec2Paths are the EC2 metadata endpoints Tootles serves under /2009-04-04, the data routes and
// the directory listings between them.
var ec2Paths = []string{
	"", "/", "/user-data", "/meta-data", "/meta-data/",
	"/meta-data/instance-id", "/meta-data/hostname", "/meta-data/local-hostname", "/meta-data/iqn",
	"/meta-data/plan", "/meta-data/facility", "/meta-data/tags", "/meta-data/public-ipv4",
	"/meta-data/public-ipv6", "/meta-data/local-ipv4", "/meta-data/public-keys",
	"/meta-data/operating-system", "/meta-data/operating-system/slug",
	"/meta-data/operating-system/distro", "/meta-data/operating-system/version",
	"/meta-data/operating-system/image_tag", "/meta-data/operating-system/license_activation",
	"/meta-data/operating-system/license_activation/state",
}

var nocloudFiles = []string{"meta-data", "user-data", "vendor-data", "network-config"}

// goldenCases are the Hardware fixtures; ips are the addresses requests come from.
var goldenCases = []struct {
	name     string
	lookupID string
	ips      []string
}{
	{name: "hardware-bmc", lookupID: "node-1", ips: []string{"10.0.1.20", "10.9.9.9"}},
	{name: "tootles-multi", lookupID: "multi-lookup", ips: []string{"10.0.1.20", "10.0.2.20", "2001:db8:1::20", "10.9.9.9"}},
	{name: "tootles-native", lookupID: "native-lookup", ips: []string{"10.0.1.20", "10.0.2.20", "2001:db8:1::20", "10.9.9.9"}},
	{name: "tootles-explicit", lookupID: "explicit-lookup", ips: []string{"10.0.1.20", "10.9.9.9"}},
}

// mandatedDifferences are the responses that differ from the golden by design. v1alpha2 has one
// hostname per interface (ipam.hostname), where the fork's had one per address family: migrating
// takes the IPv4 one, so the hostname of a request that came from the IPv6 address of an interface
// whose two families had different hostnames is the IPv4 one. The fleet gives both the same name.
// Each entry names the golden's text and its replacement, so the golden stays what the fork served.
var mandatedDifferences = map[string]map[string][2]string{
	"tootles-multi":  ipv6HostnameDifference,
	"tootles-native": ipv6HostnameDifference,
}

var ipv6HostnameDifference = map[string][2]string{
	"GET /2009-04-04/meta-data/hostname from 2001:db8:1::20":       {"multi-1-v6", "multi-1"},
	"GET /2009-04-04/meta-data/local-hostname from 2001:db8:1::20": {"multi-1-v6", "multi-1"},
	"GET /nocloud/meta-data from 2001:db8:1::20":                   {"local-hostname: multi-1-v6", "local-hostname: multi-1"},
}

func serve(t *testing.T, h http.Handler, path, remote string) response {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if strings.Contains(remote, ":") {
		req.RemoteAddr = "[" + remote + "]:4242"
	} else {
		req.RemoteAddr = remote + ":4242"
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return response{Request: "GET " + path + " from " + remote, Status: rec.Code, Body: rec.Body.String()}
}

// capture serves every endpoint of hw.
func capture(t *testing.T, hw *v1alpha2.Hardware, lookupID string, ips []string) []response {
	t.Helper()
	cfg := NewConfig(Config{InstanceEndpoint: true})
	cfg.SetBackendFromFilterer(fixedHardware{hw})
	ec2, hack, nocloud := cfg.EC2MetadataHandler(), cfg.HackMetadataHandler(), cfg.NoCloudHandler()

	var out []response
	for _, ip := range ips {
		for _, p := range ec2Paths {
			out = append(out, serve(t, ec2, "/2009-04-04"+p, ip))
		}
		out = append(out, serve(t, hack, "/metadata", ip))
		for _, f := range nocloudFiles {
			out = append(out, serve(t, nocloud, "/nocloud/"+f, ip))
		}
	}
	for _, p := range ec2Paths {
		out = append(out, serve(t, ec2, "/tootles/instanceID/"+lookupID+"/2009-04-04"+p, "10.9.9.9"))
	}
	for _, f := range nocloudFiles {
		out = append(out, serve(t, nocloud, "/nocloud/"+lookupID+"/"+f, "10.9.9.9"))
	}
	return out
}

// TestNoCloudFromUpstreamShape compares what Tootles serves for the fixtures, after migration to
// upstream's v1alpha2 shape, with what the fork served for them before (golden files captured from
// 8c090ce5). The *.upstream.json fixtures are kept equal to the migration of the old-shape fixtures
// by crd/internal/migrate/tootles_fixture_test.go. UPDATE_TOOTLES_GOLDEN=1 rewrites the golden files.
func TestNoCloudFromUpstreamShape(t *testing.T) {
	for _, tc := range goldenCases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("testdata", tc.name+".upstream.json"))
			if err != nil {
				t.Fatal(err)
			}
			hw := &v1alpha2.Hardware{}
			if err := json.Unmarshal(raw, hw); err != nil {
				t.Fatal(err)
			}
			got, err := json.MarshalIndent(capture(t, hw, tc.lookupID, tc.ips), "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, '\n')
			path := filepath.Join("testdata", tc.name+".golden.json")
			if os.Getenv("UPDATE_TOOTLES_GOLDEN") != "" {
				if err := os.WriteFile(path, got, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var w, g []response
			if err := errors.Join(json.Unmarshal(want, &w), json.Unmarshal(got, &g)); err != nil {
				t.Fatal(err)
			}
			for i := range w {
				if d, ok := mandatedDifferences[tc.name][w[i].Request]; ok {
					if !strings.Contains(w[i].Body, d[0]) {
						t.Fatalf("%s: golden is %q, which lacks %q", w[i].Request, w[i].Body, d[0])
					}
					w[i].Body = strings.Replace(w[i].Body, d[0], d[1], 1)
				}
			}
			if !slices.Equal(g, w) {
				for i := range min(len(w), len(g)) {
					if w[i] != g[i] {
						t.Errorf("%s\n want %d %q\n  got %d %q", w[i].Request, w[i].Status, w[i].Body, g[i].Status, g[i].Body)
					}
				}
				if len(w) != len(g) {
					t.Errorf("served %d responses, want %d", len(g), len(w))
				}
			}
		})
	}
}
