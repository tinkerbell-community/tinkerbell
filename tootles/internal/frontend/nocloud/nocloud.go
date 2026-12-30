// Package nocloud serves the cloud-init NoCloud datasource over HTTP: the meta-data, user-data,
// vendor-data and network-config files cloud-init reads from a seedfrom URL.
//
//	https://cloudinit.readthedocs.io/en/latest/reference/datasources/nocloud.html
//
// The files are served at /nocloud/ for the Hardware with the request's source address and, when
// enabled, at /nocloud/<lookupID>/ for the Hardware with that spec.instance.lookupID:
//
//	ds=nocloud;s=http://tootles:8080/nocloud/
//	ds=nocloud;s=http://tootles:8080/nocloud/<lookupID>/
package nocloud

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/tinkerbell/tinkerbell/tootles/internal/http/request"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// ErrInstanceNotFound indicates no Hardware matches a request.
var ErrInstanceNotFound = errors.New("instance not found")

// Instance is the NoCloud data of a Hardware.
type Instance struct {
	MetaData   string
	UserData   string
	VendorData string
	// NetworkConfig is nil when the Hardware has no network-config.
	NetworkConfig *string
	// NetworkConfigErr is why the network-config could not be built, if it could not. It fails
	// only the network-config file.
	NetworkConfigErr error
}

// errNoNetworkConfig is the error serving the network-config of a Hardware that has none.
var errNoNetworkConfig = errors.New("hardware has no network-config")

// Client is a backend for retrieving NoCloud data. Both methods return an error wrapping
// ErrInstanceNotFound, or a Kubernetes not found error, when no Hardware matches.
type Client interface {
	// GetNoCloudInstance returns the NoCloud data of the Hardware with the address ip.
	GetNoCloudInstance(ctx context.Context, ip string) (Instance, error)
	// GetNoCloudInstanceByLookupID returns the NoCloud data of the Hardware with the
	// spec.instance.lookupID lookupID.
	GetNoCloudInstanceByLookupID(ctx context.Context, lookupID string) (Instance, error)
}

// prefix is the path every NoCloud route starts with.
const prefix = "/nocloud/"

// files are the files of a NoCloud seed. cloud-init fails the datasource when meta-data or
// user-data cannot be read, and retries the others before going without them, so these are
// served, empty when the Hardware has none.
//
// network-config is the exception: a Hardware without one gets 404. Talos fails on an empty
// network-config, and cloud-init reads an empty one as none, so an empty body would serve only
// cloud-init, which goes without after its retries, about ten seconds.
var files = []struct {
	name string
	get  func(Instance) (string, error)
}{
	{name: "meta-data", get: func(i Instance) (string, error) { return i.MetaData, nil }},
	{name: "user-data", get: func(i Instance) (string, error) { return i.UserData, nil }},
	{name: "vendor-data", get: func(i Instance) (string, error) { return i.VendorData, nil }},
	{name: "network-config", get: func(i Instance) (string, error) {
		switch {
		case i.NetworkConfigErr != nil:
			return "", i.NetworkConfigErr
		case i.NetworkConfig == nil:
			return "", errNoNetworkConfig
		}
		return *i.NetworkConfig, nil
	}},
}

// Configure adds the NoCloud routes to router. The routes for a lookup ID are added only with
// lookupIDEndpoint: like the EC2 instance ID endpoint, they serve any Hardware's data to whoever
// knows its lookup ID.
func Configure(router gin.IRouter, client Client, lookupIDEndpoint bool) {
	for _, f := range files {
		router.GET(prefix+f.name, func(ctx *gin.Context) {
			ip, err := request.RemoteAddrIP(ctx.Request)
			if err != nil {
				_ = ctx.AbortWithError(http.StatusBadRequest, errors.New("invalid remote address"))
				return
			}
			i, err := client.GetNoCloudInstance(ctx, ip)
			write(ctx, i, err, f.get, "source ip: "+ip)
		})

		if lookupIDEndpoint {
			router.GET(prefix+":lookupID/"+f.name, func(ctx *gin.Context) {
				lookupID := ctx.Param("lookupID")
				if strings.TrimSpace(lookupID) == "" {
					_ = ctx.AbortWithError(http.StatusNotFound, errors.New("lookup ID is empty"))
					return
				}
				i, err := client.GetNoCloudInstanceByLookupID(ctx, lookupID)
				write(ctx, i, err, f.get, fmt.Sprintf("lookup ID: '%s'", lookupID))
			})
		}
	}
}

// write writes the file get returns from i, or the error looking i up for the Hardware lookup
// describes.
func write(ctx *gin.Context, i Instance, err error, get func(Instance) (string, error), lookup string) {
	switch {
	case errors.Is(err, ErrInstanceNotFound) || apierrors.IsNotFound(err):
		_ = ctx.AbortWithError(http.StatusNotFound, fmt.Errorf("no hardware found for %s", lookup))
		return
	case err != nil:
		_ = ctx.AbortWithError(http.StatusInternalServerError, err)
		return
	}

	body, err := get(i)
	switch {
	case errors.Is(err, errNoNetworkConfig):
		_ = ctx.AbortWithError(http.StatusNotFound, fmt.Errorf("%w, %s", err, lookup))
	case err != nil:
		_ = ctx.AbortWithError(http.StatusInternalServerError, err)
	default:
		ctx.String(http.StatusOK, body)
	}
}
