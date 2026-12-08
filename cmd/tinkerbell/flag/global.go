package flag

import (
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v4/ffval"
	"github.com/tinkerbell/tinkerbell/pkg/constant"
	"github.com/tinkerbell/tinkerbell/pkg/flag/delimitedlist"
	ntip "github.com/tinkerbell/tinkerbell/pkg/flag/netip"
	"k8s.io/apimachinery/pkg/util/validation"
)

type GlobalConfig struct {
	LogLevel              int
	Backend               string
	BackendFilePath       string
	BackendKubeConfig     string
	BackendKubeNamespaces []string
	OTELEndpoint          string
	OTELInsecure          bool
	TrustedProxies        []netip.Prefix
	ListenerFamilies      constant.ListenerFamilies
	PublicIP              netip.Addr
	PublicIPv6            netip.Addr
	BindAddr              netip.Addr
	BindAddrV6            netip.Addr
	HTTPPort              int
	HTTPPortV6            int
	HTTPSPort             int
	HTTPSPortV6           int
	EnableSmee            bool
	EnableTootles         bool
	EnableTinkServer      bool
	EnableTinkController  bool
	EnableRufio           bool
	EnableSecondStar      bool
	EnableUI              bool
	EnableCRDMigrations   bool
	// EnableDeprecatedCRDRemoval removes the CRDs of the kinds that only exist
	// in v1alpha1 once their objects have moved to v1alpha2. It needs
	// EnableCRDMigrations.
	EnableDeprecatedCRDRemoval bool
	// MigrationAllowLossy lets the CRD migration drop the parts of stored
	// objects that have no place in upstream's v1alpha2 shape. It needs
	// EnableCRDMigrations.
	MigrationAllowLossy bool
	// MigrationBackupNamespace is the namespace the CRD migration writes its
	// backup Secrets in. Empty means the pod's namespace, else "default".
	MigrationBackupNamespace string
	MaxprocsEnable           bool
	MemlimitRatio            float64
	EmbeddedGlobalConfig     EmbeddedGlobalConfig
	BackendKubeOptions       BackendKubeOptions
	ConversionWebhook        ConversionWebhookConfig
	TLS                      TLSConfig
	PrintVersion             bool
}

type EmbeddedGlobalConfig struct {
	EnableKubeAPIServer bool
	EnableETCD          bool
	KubeAPIServerPKIDir string
}

type BackendKubeOptions struct {
	QPS                             float32
	Burst                           int
	HardwareReferenceAllowListRules []string
	HardwareReferenceDenyListRules  []string
	Rendering                       bool
	APIServerHealthTimeout          time.Duration
	APIServerHealthPollInterval     time.Duration
}

// ConversionWebhookConfig configures the CRD conversion webhook the API server
// calls to serve v1alpha1 for Tinkerbell objects stored as v1alpha2.
type ConversionWebhookConfig struct {
	BindAddr         string
	ServiceName      string
	ServiceNamespace string
	ServicePort      int
	URL              string
	CertSecretName   string
}

type TLSConfig struct {
	CertFile                   string
	KeyFile                    string
	DisableHTTPToHTTPSRedirect bool
}

const (
	logLevelUsage = "the higher the number the more verbose, level 0 inherits the global log level, a negative number disables logging"
)

func RegisterGlobal(fs *Set, gc *GlobalConfig) {
	fs.Register(BackendConfig, ffval.NewEnum(&gc.Backend, "kube", "file", "none"))
	fs.Register(ListenerFamiliesConfig, &ffval.Enum[constant.ListenerFamilies]{
		ParseFunc: func(s string) (constant.ListenerFamilies, error) { return constant.ListenerFamilies(s), nil },
		Valid:     []constant.ListenerFamilies{constant.ListenerFamiliesIPv4, constant.ListenerFamiliesIPv6, constant.ListenerFamiliesDual},
		Pointer:   &gc.ListenerFamilies,
		Default:   gc.ListenerFamilies,
	})
	fs.Register(BackendFilePath, ffval.NewValueDefault(&gc.BackendFilePath, gc.BackendFilePath))
	fs.Register(KubeBurst, ffval.NewValueDefault(&gc.BackendKubeOptions.Burst, gc.BackendKubeOptions.Burst))
	fs.Register(BackendKubeConfig, ffval.NewValueDefault(&gc.BackendKubeConfig, gc.BackendKubeConfig))
	fs.Register(BackendKubeNamespace, delimitedlist.NewParsed(&gc.BackendKubeNamespaces, ',', parseNamespace,
		delimitedlist.Accumulate[string](),
		delimitedlist.Dedupe[string](),
		delimitedlist.Placeholder[string]("NAMESPACES"),
	))
	fs.Register(KubeQPS, ffval.NewValueDefault(&gc.BackendKubeOptions.QPS, gc.BackendKubeOptions.QPS))
	fs.Register(BackendKubeHardwareReferenceAllowListRules, delimitedlist.New(&gc.BackendKubeOptions.HardwareReferenceAllowListRules, '|'))
	fs.Register(BackendKubeHardwareReferenceDenyListRules, delimitedlist.New(&gc.BackendKubeOptions.HardwareReferenceDenyListRules, '|'))
	fs.Register(KubeRendering, ffval.NewValueDefault(&gc.BackendKubeOptions.Rendering, gc.BackendKubeOptions.Rendering))
	fs.Register(KubeAPIServerHealthTimeout, ffval.NewValueDefault(&gc.BackendKubeOptions.APIServerHealthTimeout, gc.BackendKubeOptions.APIServerHealthTimeout))
	fs.Register(KubeAPIServerHealthPollInterval, ffval.NewValueDefault(&gc.BackendKubeOptions.APIServerHealthPollInterval, gc.BackendKubeOptions.APIServerHealthPollInterval))
	fs.RegisterFamily(BindAddr, V4, &ntip.Addr{Addr: &gc.BindAddr})
	fs.RegisterFamily(BindAddr, V6, &ntip.Addr{Addr: &gc.BindAddrV6})
	fs.RegisterFamily(HTTPPort, V4, ffval.NewValueDefault(&gc.HTTPPort, gc.HTTPPort))
	fs.RegisterFamily(HTTPPort, V6, ffval.NewValueDefault(&gc.HTTPPortV6, gc.HTTPPortV6))
	fs.RegisterFamily(HTTPSPort, V4, ffval.NewValueDefault(&gc.HTTPSPort, gc.HTTPSPort))
	fs.RegisterFamily(HTTPSPort, V6, ffval.NewValueDefault(&gc.HTTPSPortV6, gc.HTTPSPortV6))
	fs.Register(EnableSmee, ffval.NewValueDefault(&gc.EnableSmee, gc.EnableSmee))
	fs.Register(EnableTootles, ffval.NewValueDefault(&gc.EnableTootles, gc.EnableTootles))
	fs.Register(EnableTinkServer, ffval.NewValueDefault(&gc.EnableTinkServer, gc.EnableTinkServer))
	fs.Register(EnableTinkController, ffval.NewValueDefault(&gc.EnableTinkController, gc.EnableTinkController))
	fs.Register(EnableRufioController, ffval.NewValueDefault(&gc.EnableRufio, gc.EnableRufio))
	fs.Register(EnableSecondStar, ffval.NewValueDefault(&gc.EnableSecondStar, gc.EnableSecondStar))
	fs.Register(EnableUI, ffval.NewValueDefault(&gc.EnableUI, gc.EnableUI))
	fs.Register(EnableCRDMigrations, ffval.NewValueDefault(&gc.EnableCRDMigrations, gc.EnableCRDMigrations))
	fs.Register(EnableDeprecatedCRDRemoval, ffval.NewValueDefault(&gc.EnableDeprecatedCRDRemoval, gc.EnableDeprecatedCRDRemoval))
	fs.Register(MigrationAllowLossy, ffval.NewValueDefault(&gc.MigrationAllowLossy, gc.MigrationAllowLossy))
	fs.Register(MigrationBackupNamespace, ffval.NewValueDefault(&gc.MigrationBackupNamespace, gc.MigrationBackupNamespace))
	fs.Register(LogLevelConfig, ffval.NewValueDefault(&gc.LogLevel, gc.LogLevel))
	fs.Register(OTELEndpoint, ffval.NewValueDefault(&gc.OTELEndpoint, gc.OTELEndpoint))
	fs.Register(OTELInsecure, ffval.NewValueDefault(&gc.OTELInsecure, gc.OTELInsecure))
	fs.RegisterFamily(PublicIP, V4, &ntip.Addr{Addr: &gc.PublicIP})
	fs.RegisterFamily(PublicIP, V6, &ntip.Addr{Addr: &gc.PublicIPv6})
	fs.Register(ConversionWebhookBindAddr, ffval.NewValueDefault(&gc.ConversionWebhook.BindAddr, gc.ConversionWebhook.BindAddr))
	fs.Register(ConversionWebhookServiceName, ffval.NewValueDefault(&gc.ConversionWebhook.ServiceName, gc.ConversionWebhook.ServiceName))
	fs.Register(ConversionWebhookServiceNamespace, ffval.NewValueDefault(&gc.ConversionWebhook.ServiceNamespace, gc.ConversionWebhook.ServiceNamespace))
	fs.Register(ConversionWebhookServicePort, ffval.NewValueDefault(&gc.ConversionWebhook.ServicePort, gc.ConversionWebhook.ServicePort))
	fs.Register(ConversionWebhookURL, ffval.NewValueDefault(&gc.ConversionWebhook.URL, gc.ConversionWebhook.URL))
	fs.Register(ConversionWebhookCertSecret, ffval.NewValueDefault(&gc.ConversionWebhook.CertSecretName, gc.ConversionWebhook.CertSecretName))
	fs.Register(TLSCertFile, ffval.NewValueDefault(&gc.TLS.CertFile, gc.TLS.CertFile))
	fs.Register(TLSKeyFile, ffval.NewValueDefault(&gc.TLS.KeyFile, gc.TLS.KeyFile))
	fs.Register(DisableHTTPToHTTPSRedirect, ffval.NewValueDefault(&gc.TLS.DisableHTTPToHTTPSRedirect, gc.TLS.DisableHTTPToHTTPSRedirect))
	fs.Register(TrustedProxies, &ntip.PrefixList{PrefixList: &gc.TrustedProxies})
	fs.Register(PrintVersion, ffval.NewValueDefault(&gc.PrintVersion, gc.PrintVersion))
	fs.Register(MaxprocsEnable, ffval.NewValueDefault(&gc.MaxprocsEnable, gc.MaxprocsEnable))
	fs.Register(MemlimitRatio, ffval.NewValueDefault(&gc.MemlimitRatio, gc.MemlimitRatio))
}

func RegisterEmbeddedGlobals(fs *Set, gc *GlobalConfig) {
	fs.Register(EnableKubeAPIServer, ffval.NewValueDefault(&gc.EmbeddedGlobalConfig.EnableKubeAPIServer, gc.EmbeddedGlobalConfig.EnableKubeAPIServer))
	fs.Register(EnableETCD, ffval.NewValueDefault(&gc.EmbeddedGlobalConfig.EnableETCD, gc.EmbeddedGlobalConfig.EnableETCD))
	fs.Register(KubeAPIServerPKIDir, ffval.NewValueDefault(&gc.EmbeddedGlobalConfig.KubeAPIServerPKIDir, gc.EmbeddedGlobalConfig.KubeAPIServerPKIDir))
}

// All these flags are used by at least two services or
// are used to create objects that are used by multiple services.
var LogLevelConfig = Config{
	Name:  "log-level",
	Usage: "the higher the number the more verbose, a negative number disables logging",
}

// BackendConfig flags.
var BackendConfig = Config{
	Name:  "backend",
	Usage: "backend to use (kube, file, none)",
}

// ListenerFamiliesConfig selects the address families every listener serves.
// Per-service enable flags still decide which services run.
var ListenerFamiliesConfig = Config{
	Name:  "listener-families",
	Usage: "IP address families to listen on (ipv4, ipv6, dual)",
}

var BackendFilePath = Config{
	Name:  "backend-file-path",
	Usage: "[file] path to the file backend, this is only implemented when running only the Smee service",
}

// Kube backend flags.
var BackendKubeConfig = Config{
	Name:  "backend-kube-config",
	Usage: "[kube] path to the kubeconfig file",
}

var BackendKubeNamespace = Config{
	Name:  "backend-kube-namespace",
	Usage: "[kube] namespace all services read and write; repeat or comma-separate for several; empty means all namespaces",
}

// parseNamespace validates one Kubernetes namespace name.
func parseNamespace(s string) (string, error) {
	if errs := validation.IsDNS1123Label(s); len(errs) > 0 {
		return "", fmt.Errorf("invalid namespace %q: %s", s, strings.Join(errs, "; "))
	}
	return s, nil
}

var KubeQPS = Config{
	Name:  "backend-kube-qps",
	Usage: "[kube] maximum queries per second to the Kubernetes API server. A 0 value equates to 5 (client sdk constraint). A negative value disables client-side ratelimiting.",
}

var KubeBurst = Config{
	Name:  "backend-kube-burst",
	Usage: "[kube] maximum burst for throttle in the Kubernetes client. A 0 value equates to 10 (client sdk constraint). A negative value disables client-side burst limiting.",
}

var BackendKubeHardwareReferenceAllowListRules = Config{
	Name:  "backend-kube-hardware-reference-allow-list-rules",
	Usage: "[kube] rules for which Hardware Reference objects are accessible",
}

var BackendKubeHardwareReferenceDenyListRules = Config{
	Name:  "backend-kube-hardware-reference-deny-list-rules",
	Usage: "[kube] rules for which Hardware Reference objects are not accessible, defaults to deny all",
}

var KubeRendering = Config{
	Name:  "backend-kube-rendering-enabled",
	Usage: "[kube] render templates in Hardware specs",
}

var KubeAPIServerHealthTimeout = Config{
	Name:  "backend-kube-apiserver-health-timeout",
	Usage: "[kube] maximum time to wait for the API server to become healthy during startup. This prevents permanent error loops on first boot with embedded API server.",
}

var KubeAPIServerHealthPollInterval = Config{
	Name:  "backend-kube-apiserver-health-poll-interval",
	Usage: "[kube] interval between API server health checks during startup.",
}

// OTEL flags.
var OTELEndpoint = Config{
	Name:  "otel-endpoint",
	Usage: "[otel] OpenTelemetry collector endpoint",
}

var OTELInsecure = Config{
	Name:  "otel-insecure",
	Usage: "[otel] OpenTelemetry collector insecure",
}

// Shared flags.
var TrustedProxies = Config{
	Name:  "trusted-proxies",
	Usage: "list of trusted proxies in CIDR notation",
}

var PublicIP = Config{
	Name:  "public-ip",
	Usage: "public address to advertise to clients",
}

var EnableSmee = Config{
	Name:  "enable-smee",
	Usage: "enable Smee service",
}

var EnableTootles = Config{
	Name:  "enable-tootles",
	Usage: "enable Tootles service",
}

var EnableTinkServer = Config{
	Name:  "enable-tink-server",
	Usage: "enable Tink Server service",
}

var EnableTinkController = Config{
	Name:  "enable-tink-controller",
	Usage: "enable Tink Controller service",
}

var EnableRufioController = Config{
	Name:  "enable-rufio-controller",
	Usage: "enable Rufio Controller service",
}

var EnableSecondStar = Config{
	Name:  "enable-secondstar",
	Usage: "enable SecondStar service",
}

var EnableUI = Config{
	Name:  "enable-ui",
	Usage: "enable UI service",
}

var EnableKubeAPIServer = Config{
	Name:  "enable-embedded-kube-apiserver",
	Usage: "enables the embedded kube-apiserver",
}

var EnableETCD = Config{
	Name:  "enable-embedded-etcd",
	Usage: "enables the embedded etcd",
}

var KubeAPIServerPKIDir = Config{
	Name: "kube-apiserver-pki-dir",
	Usage: "directory holding the embedded kube-apiserver's CA, serving certificate, service account key, and admin kubeconfig; " +
		"they are generated on first start unless --kube-apiserver-tls-cert-file, --kube-apiserver-tls-private-key-file, --client-ca-file, " +
		"--service-account-key-file, --service-account-signing-key-file, or --backend-kube-config is set to a non-empty value; " +
		"it and its files must not be writable by other users",
}

var EnableCRDMigrations = Config{
	Name:  "enable-crd-migrations",
	Usage: "create CRDs in the cluster and move stored objects to the current API version; defaults to false when the backend namespace is set",
}

var EnableDeprecatedCRDRemoval = Config{
	Name:  "enable-deprecated-crd-removal",
	Usage: "with --enable-crd-migrations, remove the CRDs of the kinds that only exist in v1alpha1 (Template, WorkflowRuleSet, bmc Machine and Task) once their objects have moved to v1alpha2; clients that still create those kinds must move to v1alpha2 first",
}

var MigrationAllowLossy = Config{
	Name:  "migration-allow-lossy",
	Usage: "with --enable-crd-migrations, let the move of stored objects to upstream's v1alpha2 shape drop what has no place in it (a credentials Secret in another namespace, an interface without a valid MAC, ...), noting the dropped paths in the annotation tinkerbell.org/migration-dropped; without it the migration fails and lists the objects; it does not override an object whose backup does not fit in a Secret",
}

var MigrationBackupNamespace = Config{
	Name:  "migration-backup-namespace",
	Usage: "with --enable-crd-migrations, the namespace the move of stored objects to upstream's v1alpha2 shape writes its backup Secrets in (one per object); default: the namespace of Tinkerbell's pod, or default outside a pod; Tinkerbell needs to create, get and update Secrets there",
}

var ConversionWebhookBindAddr = Config{
	Name:  "conversion-webhook-bind-addr",
	Usage: "[conversion webhook] address the CRD conversion webhook listens on; the API server calls it to serve v1alpha1 Tinkerbell objects",
}

var ConversionWebhookServiceName = Config{
	Name:  "conversion-webhook-service-name",
	Usage: "[conversion webhook] name of the Service the API server reaches the conversion webhook through",
}

var ConversionWebhookServiceNamespace = Config{
	Name:  "conversion-webhook-service-namespace",
	Usage: "[conversion webhook] namespace of the conversion webhook Service and certificate Secret; defaults to the pod's namespace",
}

var ConversionWebhookServicePort = Config{
	Name:  "conversion-webhook-service-port",
	Usage: "[conversion webhook] port of the conversion webhook Service",
}

var ConversionWebhookURL = Config{
	Name:  "conversion-webhook-url",
	Usage: "[conversion webhook] URL the API server calls the conversion webhook at, instead of the Service; for API servers outside the cluster network",
}

var ConversionWebhookCertSecret = Config{
	Name:  "conversion-webhook-cert-secret",
	Usage: "[conversion webhook] Secret that holds the conversion webhook's CA and serving certificate; created when missing",
}

var BindAddr = Config{
	Name:  "bind-address",
	Usage: "default address to which to bind shared services",
}

// TLS flags
var TLSCertFile = Config{
	Name:  "tls-cert-file",
	Usage: "[tls] path to the TLS certificate file",
}

var TLSKeyFile = Config{
	Name:  "tls-key-file",
	Usage: "[tls] path to the TLS key file",
}

var DisableHTTPToHTTPSRedirect = Config{
	Name:  "disable-http-to-https-redirect",
	Usage: "[tls] disable HTTP to HTTPS redirects even when TLS is configured",
}

var HTTPPort = Config{
	Name:  "http-port",
	Usage: "port for the HTTP server",
}

var HTTPSPort = Config{
	Name:  "https-port",
	Usage: "port for the HTTPS server, unused when no TLS cert and key are provided",
}

var PrintVersion = Config{
	Name:  "version",
	Usage: "print the version and exit",
}

var MaxprocsEnable = Config{
	Name:  "maxprocs-enable",
	Usage: "automatically set GOMAXPROCS to match Linux container CPU quota via automaxprocs",
}

var MemlimitRatio = Config{
	Name:  "memlimit-ratio",
	Usage: "ratio (0.0-1.0) of cgroup memory limit to use as GOMEMLIMIT via automemlimit (default: 0.9)",
}
