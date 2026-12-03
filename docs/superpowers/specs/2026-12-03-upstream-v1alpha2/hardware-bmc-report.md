# Hardware and BMC API: fork v1alpha2 vs upstream PR #797

> Archived 2026-12-03 from the analysis session. Paths under the session scratchpad (`S`, `.../scratchpad/`) now live in `evidence/` next to this file: `cases/`, `envtest-probe/`, `harness-hwbmc/`, `crd/` and the `*.txt`/`*.log` results. Go sources there carry a `.go.txt` suffix so the module build ignores them. Large binaries and exported type trees were not kept; regenerate them with `git show`. Decisions on the open questions are recorded in `design.md`.

Scope: `api/v1alpha2/tinkerbell/{hardware,attributes,bmc}.go`, `inventory/`, `bmc/{bmc,operations,provider,job}.go`, the Hardware and bmc Job CRDs, and the docs.
Fork = `v1alpha2-migration` (d5469733). Upstream = `upstream/main` (39b5624f, PR #797 merge cc65dcfa).
Nothing in any repo was modified. Scratch worktrees under S were created for experiments and removed.

S = `/tmp/claude-1000/-home-appkins-src-sidero-community-cluster-api-bootstrap-provider-talos/dafae8c6-3632-4b7f-acd3-bfc2fd167f52/scratchpad`

Evidence files (all under S):

| File | What it holds |
| --- | --- |
| `fk/`, `up/`, `export.sh` | Type files exported with `git show` from both refs |
| `crds-fk/`, `crds-up/`, `crds-combined/`, `gen-up/` | Fork CRDs (v1alpha1 + fork v1alpha2), upstream-only v1alpha2 CRDs, upstream v1alpha2 + fork v1alpha1 view, freshly generated upstream CRDs |
| `crds-head/{128,256,512,1024,4096}/` | Upstream Hardware CRD with `networkInterfaces` maxProperties varied (CEL cost probe) |
| `hwbmc-crd-install.txt` | Install results of the CRDs above in envtest (k8s 1.37) |
| `cases/*.json`, `hwbmc-case-results.txt` | 36 Hardware and 13 Job objects POSTed to the upstream CRDs in envtest, with the API server's verdict |
| `hwbmc-status-conditions.txt` | Hardware `status.conditions` written in fork form against the upstream CRD |
| `crd-exp-*.yaml`, `hwbmc-migration-experiments.txt`, `hwbmc-migration-managedfields.txt` | Storage-migration experiments (see section 6) |
| `hwbmc-errs-nontest.txt`, `hwbmc-errs-short.txt`, `hwbmc-typeerrs.txt`, `capt-short.txt`, `capt-typeerrs.txt` | go/packages type-check of the fork tree and of CAPT origin/main with upstream's `api/v1alpha2` swapped in |
| `harness-hwbmc/` | The Go harnesses (`tmpcheck` type-checker, `tmpenv*` envtest runners) and the `inventory` alias shim |

Key structural fact: upstream main contains the v1alpha2 *types and CRDs only*. `git grep 'api/v1alpha2' upstream/main -- ':!api' ':!docs' ':!crd'` finds only the Makefile. No upstream controller (rufio, tink, smee, tootles) consumes these types yet. So every semantic comment in upstream's doc strings ("Unset means ...") is a specification that the fork's runtime has to implement, not behaviour that exists somewhere to copy.

---------------------------------------------------------------------------------------------------

## 1. Feature table

Legend for the last column: UP = take upstream shape, FORK = keep the fork shape, COMBINE = upstream shape plus a fork extension.

### 1.1 Hardware

| Capability | Fork shape | Upstream shape | Verdict |
| --- | --- | --- | --- |
| Agent identity | `spec.agentID` string | `spec.agent.id`, plus `spec.agent.authentication.{tpm.ekPublicKeyHash, wireguard.publicKey}` (hash and key patterns validated) | UP. Authentication is a new upstream capability with no fork runtime yet (tink server enrollment would need to read it): add the fields, implement later. |
| Auto enrollment | `spec.auto.enrollmentEnabled` bool with CRD `default=false` | `spec.workflows.enrollmentEnabled *bool` | UP. `default=false` stored `false` explicitly; migration drops `false`, keeps `true`. |
| Disabling Workflows on a Hardware | Annotation `tinkerbell.org/disabled` (constant `DisabledAnnotation`, print column "Disabled") | `spec.workflows.disabled *bool` | COMBINE. Honour the field; keep reading the annotation as a legacy alias (tink controller and UI), keep the print column. |
| Network interfaces | `spec.networkInterfaces` map keyed by lower-case MAC, MaxProperties 64 | Identical key type, MaxProperties 64 | Same. |
| IPAM per interface | `ipam.{ipv4,ipv6}` of type `IP`; `prefix` and `vlanID` are strings; `hostname` pattern without dots | `ipam.{hostname, vlanID int32, ipv4, ipv6}`; `IPConfig.prefix int32`; FQDN hostname allowed; 9 CEL rules on IPAM (family checks, prefix required with address, gateway in subnet) | UP. Upstream is typed and validated; it rejects some data the fork accepts (section 5). |
| VLAN | `vlanID` per address family, string, pattern allows 0-4096 and a comma list | One `vlanID` per interface, int32 1-4094 | UP (lossy, see section 3: multi-VLAN lists, 0, 4095, 4096, different VLAN per family). |
| DHCP | `dhcp.ipv4.{disabled bool, leaseTimeSeconds *int64 default 86400}`, `dhcp.ipv6.{disabled bool, informationRefreshTime, preferredLifetime, validLifetime}` (no unit suffix, min 0) | `disabled *bool`, `leaseTimeSeconds` (unset means 7 days), `informationRefreshTimeSeconds` (min 600), `preferredLifetimeSeconds`, `validLifetimeSeconds` (max 2^32-1, CEL preferred <= valid, default valid 604800) | UP. Style guide rules 1 and 8/9. Behaviour change: unset lease is 7 days upstream versus the fork's stored 86400 (already materialized in existing objects, so they keep it). |
| Netboot | `netboot.{disabled bool, ipv4{bootFileName,tftpServerName}, ipv6{bootFileURL,bootFileParams}, ipxe, pxelinux, rpi{serialNum}}` | Same tree. `disabled *bool`; `rpi.serialNumber` with `^([0-9a-f]{8}|[0-9a-f]{16})$`; `ipv6.bootFileURL` MaxLength 2048 + URL pattern + tftp/http/https CEL; `ipxe.url` tftp/http/https + MaxLength 2048; `ipv4` fields MaxLength 255; lists `+listType=atomic` | UP. |
| Platform / arch | `spec.arch` free string | `spec.platform.arch` enum `x86_64|amd64|aarch64|arm64` (unset means x86_64) | UP. Normalise on conversion (section 3). |
| Firmware (UEFI/BIOS) | `spec.bmc.bootMode` enum UEFI/BIOS, CRD default UEFI. Only present when `spec.bmc` exists; conversion has a fallback to `dhcp.uefi` kept in the v1alpha1 stash (`HardwareFirmwareMode`, `V1Alpha1FirmwareMode`, `TranslatedBootModePending`, `BootModeChosen`) | `spec.platform.firmware` enum UEFI/BIOS (unset means UEFI), CEL "BIOS requires x86_64 or amd64 arch" | UP. This removes a whole class of fork conversion machinery: the firmware mode no longer depends on whether `spec.bmc` exists. Keep `HardwareFirmwareMode` as a thin wrapper reading `platform.firmware`, and keep the v1alpha1 `dhcp.uefi` fallback only for objects that never got a `platform`. |
| BMC connection | `spec.bmc.connection` (a `*Connection` nested under `BMC{bootMode, connection}`) | `spec.bmc` IS the connection: `HardwareBMC{Connection inline, jobs, serialConsole, virtualMediaDevice}` | UP. One level flatter. |
| BMC credentials | `credentialsRef{name, namespace}` (any namespace) | `credentialsSecretRef{name, usernameKey, passwordKey}` (same namespace as the Hardware; keys default to `username`/`password`, CEL: keys must differ) | UP. Cross-namespace credentials are lost (audit, section 5). |
| BMC host/port | `host`, plus top-level `port int` | `host` only; ports live in `providerOptions.{redfish,ipmiTool,intelAMT}.port` (int32 1-65535) | UP; the top-level `port` is fork-only (section 2). Rufio never read it; only the UI printed it. |
| TLS | `insecureTLS bool`; plus cluster-wide flags `--rufio-verify-bmc-tls`, `--rufio-bmc-ca-file` | `tls{caBundleConfigMapRef{name,key}, verificationDisabled *bool}`, CEL: CA bundle and verificationDisabled=true are exclusive. Doc: unset means verified against system CAs | COMBINE (section 2.5). The semantics of "unset" differ from what the fork runs today. |
| Provider selection | `providerOptions.preferredOrder []ProviderName` (names: ipmi, asrockrack, gofish, IntelAMT, dell, supermicro, openbmc; case-insensitive pattern) = "move to the front" | `providerSelection{policy Prefer|Only, providers[1..12] unique}`; names ASRockRack, Compal, Dell, HomeAssistant, IntelAMT, IPMI, IPMITool, Lenovo, OpenBMC, Redfish, RPC, Supermicro | UP. `Only` is new (the bmclib fork already has `WithProviders` and `ProviderNames()`). Name mapping in section 3.3. |
| Provider options | `ipmi`, `redfish{port,useBasicAuth,systemName}`, `intelAMT{port,hostScheme default http}`, `rpc`, `homeassistant{switchEntityID,powerOperationDelaySeconds uint32}` | `ipmiTool`, `redfish{... , etagMatchDisabled}`, `intelAMT{hostScheme, no CRD default}`, `rpc` (HMAC `secretRefs` with keys, `algorithmPrefixDisabled`, `appendAlgorithmToHeaderDisabled`, httpMethod enum POST/PUT/PATCH, consumerURL http(s) CEL), `homeAssistant` | UP. HomeAssistant, etag and RPC changes need rufio work (section 4). |
| Redfish ETag | not in v1alpha2 (v1alpha1 has `disableEtagMatch`, comes with merge 1) | `redfish.etagMatchDisabled *bool` | UP. |
| Intel AMT | `intelAMT.{port, hostScheme}` | Same, `int32` port, no default | UP. |
| Serial console | none (secondstar reads `instance.sshKeys`) | `bmc.serialConsole.authorizedKeys` (MinItems 1, MaxItems 32, set, item 1-16384 chars) | COMBINE (section 2.2). |
| Virtual media device | none | `bmc.virtualMediaDevice` CDROM/USBCDROM/USB, descriptive only | UP. Rufio can use it to pick the boot device after inserting media. |
| BMC jobs switch | none | `bmc.jobs.disabled *bool` | UP. Rufio Job controller should refuse Jobs whose Hardware says disabled. |
| OSIE | `spec.instance.osie` (initrdURL, isoURL, kernelParams, kernelURL, files) | `spec.osie`, same members; URLs validated as http(s) absolute (`isURL`); `kernelParams` is `+listType=atomic`; doc says kernelParams are "additional" (the fork already treats them as extra params in the iPXE script) | UP. |
| OSIE files | `files` MaxItems 64, path/mode validation | Identical rules | Same. |
| Instance data | `instance.{lookupID, metadata, networkConfig, userdata, vendordata *string; sshKeys; vars; osie}` | `instance.{lookupID, metaData, networkConfig, userData, vendorData}`; `spec.vars` moved to top; `spec.osie` moved to top; no sshKeys | UP with the rename. `sshKeys` is fork-only (2.2). |
| Template data | Templates read `.hardware.spec.*` and `.references.*` (the fork's docs have stale `.hardware.instance.*` examples in the Go comments) | `.hardware.spec.*`, `.references.*`, doc says "MetaData/NetworkConfig/UserData/VendorData can be Go templates" | Same engine. Template text that names moved fields breaks (section 3.6). |
| References | `references` map; entries `{group, name, namespace, resource, version}` | Same minus `namespace`; map key CEL `^[A-Za-z_][A-Za-z0-9_]*$`; MaxProperties 64; `resource` MaxLength 63 + DNS pattern | UP (namespace is a style-guide violation, rule 6). |
| Storage devices | `storageDevices[].name` free string | `+listType=map`, key `name`, pattern `^/dev/.+$` | UP. |
| Status: inventory attributes | `status.attributes.{outOfBand,inBand}` in package `inventory`; counts `uint32`; `PruneEmpty()` helper; `HardwareApplyConfiguration` for SSA | Same JSON tree in package `tinkerbell` (`attributes.go`); counts `int32`; renamed Go types `AttributeNetworkInterface`, `AttributeBMC`, `AttributeTPM`; no PruneEmpty, no apply configuration | UP for the types (JSON is identical, so no stored-data change). Keep `PruneEmpty` and the apply configuration as fork additions living in the `tinkerbell` package. |
| Status: conditions | `[]bmc.Condition{type, status, message, lastUpdateTime, observedGeneration}`; types Contactable, PowerState (status On/Off), Healthy | `[]metav1.Condition` with `+listType=map` key `type` | UP, with a rufio rewrite (2.4). Envtest: the fork's current writes are all rejected (section 5). |
| Agent attribute patterns | `attributes.go` `AgentAttributes` (Quamina patterns for Policy rules) | Same file keeps `AgentAttributes` | Same (belongs to the Policy report). |
| CEL | IPAM: 2 route-family rules; Netbootv4 pair rule; IPXE exclusivity; OSIE files rules | Those plus 7 more IPAM rules, DHCPv6 lifetimes rule, Platform rule, TLS rule, references key rule, serialConsole/providers rules | UP, but see risks in section 5. |

### 1.2 bmc Job

| Capability | Fork shape | Upstream shape | Verdict |
| --- | --- | --- | --- |
| Target | `hardwareRef{name, namespace}` XOR `connection` (CEL) | `hardwareRef{name}` (same namespace) XOR `connection` (CEL) | UP. `SimpleReference` in package bmc loses `namespace`. |
| Operation container | `Operations{powerAction, bootDevice, virtualMediaAction, networkBootConfig, timeoutSeconds int64}`; CEL exactly one of 4; no MaxItems; `operations` MinItems 1 | `Operation{power, bootDevice, virtualMedia, networkBootConfig, secureBoot, timeoutSeconds *int64 >=1}`; CEL exactly one of 5; `operations` MaxItems 32 | UP. |
| Power | `powerAction` enum on/off/soft/status/cycle/reset | `power` enum On/Off/GracefulShutdown/ForceRestart/PowerCycle (no status) | UP. `status` has no v1alpha2 form; no v1alpha2 consumer used it (rufio only reads state via `operationDone`). |
| Boot device | `bootDevice{name (no enum), persistent bool, efiBoot bool}` | `bootDevice{name enum PXE|Disk|BIOS|CDROM|Safe|USB|USBCDROM|UEFIHTTP, override Once|Persistent, mode UEFI|BIOS}` | UP. `mode` unset means the Hardware's `platform.firmware`, which lets rufio drop the `efiBoot` plumbing. |
| Virtual media | `virtualMediaAction{mediaURL, kind}`, empty URL = eject | `virtualMedia{kind, state Inserted|Ejected, url}` with CEL (url iff Inserted) | UP. |
| NetworkBootConfig | flat `{httpBootEnabled, pxeBootEnabled, httpBootURL, httpBootTLSMode}` | nested `{pxe{enabled}, http{enabled, url, tlsMode}}`, MinProperties 1 | UP. |
| Secure Boot | none in v1alpha2 (v1alpha1 gets `secureBoot` from merge 1) | `secureBoot{enabled, policy Standard|Custom, resetKeys{database, resetType}, certificateImport{database, certificatePEMConfigMapRef}}`, exactly one field | UP. Needs rufio (merge 1 already brings the v1alpha1 implementation to adapt). |
| Connection (inline) | Same `Connection` as Hardware | Same `Connection` as Hardware | See 1.1. |
| Status | `conditions []bmc.Condition`, `startTime`, `completionTime`, `completedOperations int32` | Identical | Same. Job conditions stay `bmc.Condition` upstream (only Hardware status switched to metav1.Condition). |
| Condition types | Contactable, PowerState, Healthy, Completed, Failed, Running | Contactable, PowerState, Completed, Failed, Running | `Healthy` is fork-only (2.4). |

---------------------------------------------------------------------------------------------------

## 2. Fork-only capabilities and how to add them to the upstream shape

Each proposal follows `docs/API_STYLE_GUIDE.md` (camelCase JSON, `...Seconds`, int32/int64, `+optional`/`+required`, `+listType`, no namespace in refs, `*bool` with Disabled/Enabled names and no CEL `default=false`).

2.1 `bmc.connection.port` (top-level)
- Never read by rufio (only `ui/internal/http/hardware_view.go` prints it). Discovery sets the port in v1alpha1 Machines, where it is also unused by rufio's provider options.
- Proposal: do not add. Map into the per-provider port when the connection names exactly one provider with a port field (Redfish 443-style ports, IPMI 623, AMT 16992/16993); otherwise drop and keep in the v1alpha1 stash.
- If the coordinator wants it anyway: `connection.port *int32` (min 1, max 65535, optional, "applies to every provider unless that provider's options set a port") and a CEL rule that it is not combined with `providerSelection.policy=Only` of a provider that ignores it. I recommend against it: it duplicates provider ports and violates the intent of #797.

2.2 `instance.sshKeys`
- Fork-only; used by tootles (NoCloud `public-keys`, `tootles/internal/backend/backend.go`) and by secondstar (`pkg/backend/kube/secondstar.go`, serial console authorized keys). Docs: `PORTS_AND_ENDPOINTS.md` lines 201 and 431, `SECONDSTAR.md`.
- Proposal: keep `spec.instance.sshKeys []string` as a fork extension: `+optional`, `+listType=set`, `+kubebuilder:validation:MaxItems=32`, `items:MinLength=1`, `items:MaxLength=16384` (same bounds as serialConsole).
- Secondstar reads `bmc.serialConsole.authorizedKeys` first and falls back to `instance.sshKeys`. The migration copies `sshKeys` into `bmc.serialConsole.authorizedKeys` only when `spec.bmc` exists and `sshKeys` is non-empty (this preserves today's behaviour: those keys can open the serial console today). `MinItems=1` means never write an empty list.
- Tootles NoCloud `public-keys` keeps reading `instance.sshKeys`; upstream gives no replacement.

2.3 `references[].namespace` (cross-namespace and cluster-scoped references)
- Fork-only; used by `pkg/backend/kube/reference.go`, `render_store.go`, `tink/controller` render, `rufio/job.go` (hardwareRef).
- Upstream forbids it (style guide rule 6). Do not add. A Hardware reference whose namespace differs from the Hardware's is lossy: migration must list these objects and refuse to rewrite them without an operator decision (copy the referent into the Hardware's namespace, or use the Policy `referenceAccess` rules from the Workflow report, if the Workflow team adopts them for Hardware).

2.4 Hardware status conditions (Healthy, PowerState On/Off, Contactable with lastUpdateTime)
- Upstream's `[]metav1.Condition` rejects the fork's writes (envtest, section 5). Proposal, all `metav1.Condition` with `reason` in CamelCase and a non-empty `message`:
  - `Contactable`: True/False/Unknown, reason `Reachable|Unreachable|Unknown`.
  - `PoweredOn` (replaces `PowerState` On/Off): True/False/Unknown, reason `On|Off|Unknown`. Keep the type name `PowerState` if UI/CAPT consumers depend on it, but status must then be True/False with the reason carrying "On"/"Off".
  - `Healthy`: True/False, reason `ComponentsHealthy|ComponentWarning|ComponentCritical`; absent when the BMC reports no health (as today).
- `observedGeneration` is a field of `metav1.Condition`, so the fork's `observedGeneration` keeps working.
- Job status keeps `bmc.Condition`; add no `Healthy` there.
- Rufio `hardware.go`, `health.go`, `controller.go` (`patchConditions`) change; UI `hardware_view.go` reads them.

2.5 TLS verification semantics
- Fork runtime today: connection `insecureTLS` plus two process-wide flags; verification is OFF by default; with the flag ON, IPMI and AMT are excluded unless named.
- Upstream doc: unset `tls` means verified against system CAs. That would silently turn verification ON for every migrated object with `insecureTLS: false`, and break self-signed BMCs.
- Proposal: keep `tls` exactly as upstream in the schema, and give "unset" the meaning "follow `--rufio-verify-bmc-tls`" (default off). Style guide rule 9 explicitly allows this ("lets a later API version give unset its own meaning, such as inheriting a global setting"). Adjust the doc comment on `TLS` in the fork (one line). `verificationDisabled: false` explicitly forces verification regardless of the flag.
- Implement `caBundleConfigMapRef` in rufio (read the ConfigMap key, add to the `x509.CertPool`); `--rufio-bmc-ca-file` stays as the process-wide additional CA set.
- Migration: `insecureTLS: true` becomes `tls.verificationDisabled: true`. `insecureTLS` false or unset becomes no `tls` (keeps following the flag), NOT an explicit false.

2.6 Operation behaviours the fork runs that upstream types do not spell out
- `efiBoot` on boot devices: replaced by `bootDevice.mode`; unset means the Hardware's firmware. Rufio computes this from `platform.firmware` (and `hardwareRef`), so the tink controller no longer needs `efiBoot(hw)`.
- Tink controller builds boot Jobs from `[power Off, bootDevice PXE (mode), power On]` and ISO Jobs from `[Off, virtualMedia Ejected, virtualMedia Inserted(url), bootDevice CDROM (or the Hardware's `virtualMediaDevice`), On]`.

2.7 Fork-only items to carry, in one place
- `status.conditions[type=Healthy]` (2.4), `instance.sshKeys` (2.2), `inventory.Attributes.PruneEmpty()` and `HardwareApplyConfiguration` (SSA of status attributes; hand-written in `hardware_applyconfiguration.go`), `FirmwareMode` helpers in `api/conversion` (become wrappers), `conversion.AnnotationMachine`, `HardwareBMCRef`.
- Fork additions already covered upstream: OSIE files, `networkBootConfig`, HomeAssistant, Agent attribute names, HTTP boot TLS mode.

---------------------------------------------------------------------------------------------------

## 3. Field mapping, fork v1alpha2 to upstream v1alpha2

Marks: `=` lossless rename or retype; `~` lossless with a rule; `L` lossy; `?` ambiguous (needs a decision); `X` has no target, dropped.

### 3.1 Hardware spec

| Fork path | Upstream path | Mark | Rule |
| --- | --- | --- | --- |
| `spec.agentID` | `spec.agent.id` | = | |
| `spec.arch` | `spec.platform.arch` | L | Lower-case, map `x86`/`i386`/`i686`/empty to omitted, `x86_64|amd64|aarch64|arm64` as is, `arm`/`aarch64_be` to omitted. Any other value: drop and record in the v1alpha1 stash (envtest h09: `x86` is rejected). |
| `spec.auto.enrollmentEnabled` | `spec.workflows.enrollmentEnabled` | ~ | Write only when true. |
| annotation `tinkerbell.org/disabled` | `spec.workflows.disabled` | ? | Keep the annotation (still read at runtime). Optionally set the field `true` when the annotation exists. |
| `spec.bmc.bootMode` | `spec.platform.firmware` | ~ | `UEFI`/`BIOS` as is. If `spec.bmc` is absent: take the mode from `conversion.V1Alpha1FirmwareMode` (v1alpha1 `dhcp.uefi`) and write `platform.firmware` only when it is BIOS (UEFI is the default); BIOS together with arm64/aarch64 fails CEL: drop `firmware` and record. |
| `spec.bmc.connection.host` | `spec.bmc.host` | = | Required, MinLength 1. |
| `spec.bmc.connection.credentialsRef.name` | `spec.bmc.credentialsSecretRef.name` | = | |
| `spec.bmc.connection.credentialsRef.namespace` | (none) | L | If different from the Hardware namespace: cannot migrate; report. The migrator may copy the Secret into the Hardware's namespace only with an explicit flag. |
| `spec.bmc.connection.port` | `providerOptions.<single provider>.port` | L | See 2.1. Dropped when no unique provider. |
| `spec.bmc.connection.insecureTLS` | `spec.bmc.tls.verificationDisabled` | ~ | true to true; false or unset: no `tls` (2.5). |
| `...providerOptions.preferredOrder` | `spec.bmc.providerSelection{policy: Prefer, providers}` | ~ | Name map in 3.3. Unknown or duplicate names dropped. |
| `...providerOptions.ipmi.{port,cipherSuite}` | `...providerOptions.ipmiTool.{port,cipherSuite}` | = | Port retyped to int32, range 1-65535 (port 0 becomes omitted). |
| `...providerOptions.redfish.{port,useBasicAuth,systemName}` | same | ~ | `useBasicAuth` false becomes omitted (`*bool`). |
| `...providerOptions.intelAMT.{port,hostScheme}` | same | ~ | `hostScheme: http` (the fork CRD default, materialized on every stored object) becomes omitted (upstream: unset means http). |
| `...providerOptions.homeassistant.{switchEntityID,powerOperationDelaySeconds}` | `...providerOptions.homeAssistant.{...}` | = | Key renamed to camelCase; uint32 to int32 (>2^31-1 dropped). |
| `...providerOptions.rpc.*` | `...providerOptions.rpc.*` | ~ | `consumerURL` must be http(s) (CEL); `request.httpMethod` must be POST/PUT/PATCH; `logNotificationsDisabled`, `signature.appendAlgoToHeaderDisabled` (to `appendAlgorithmToHeaderDisabled`), `hmac.prefixSigDisabled` (to `algorithmPrefixDisabled`) become `*bool`, false omitted. |
| `...rpc.hmac.secrets{alg: [{name,namespace}]}` | `...rpc.hmac.secretRefs{alg: [{name,key}]}` | ~ | `key` = `secret` (the key rufio reads today, `secret.Data["secret"]`); namespace must equal the Hardware's; only `sha256`/`sha512` keys, at most 2. |
| (none) | `spec.bmc.jobs.disabled` | new | |
| (none) | `spec.bmc.serialConsole.authorizedKeys` | new | From `instance.sshKeys` (2.2). |
| (none) | `spec.bmc.virtualMediaDevice` | new | Omit (default CDROM). |
| `spec.instance.lookupID` | `spec.instance.lookupID` | = | |
| `spec.instance.metadata` | `spec.instance.metaData` | = | |
| `spec.instance.networkConfig` | `spec.instance.networkConfig` | = | |
| `spec.instance.userdata` | `spec.instance.userData` | = | |
| `spec.instance.vendordata` | `spec.instance.vendorData` | = | |
| `spec.instance.sshKeys` | `spec.instance.sshKeys` (fork extension) and `spec.bmc.serialConsole.authorizedKeys` | ~ | 2.2. |
| `spec.instance.vars` | `spec.vars` | = | |
| `spec.instance.osie.*` | `spec.osie.*` | ~ | URLs must be absolute http(s): relative values (envtest h12; the fork conversion creates them for a v1alpha1 `osie.kernel` with no `baseURL`) are dropped and recorded; values with `${arch}` and an absolute base are accepted (h13). |
| `spec.networkInterfaces[mac].dhcp.ipv4.disabled` | `...dhcp.ipv4.disabled` | ~ | `*bool`, false omitted. |
| `...dhcp.ipv4.leaseTimeSeconds` | same | = | Keep stored value (86400 is already explicit in stored objects). Note the new default for unset is 604800. |
| `...dhcp.ipv6.disabled` | same | ~ | |
| `...dhcp.ipv6.informationRefreshTime` | `...informationRefreshTimeSeconds` | L | Values below 600 raised to 600 (envtest h07) or dropped; choose one: raise. |
| `...dhcp.ipv6.preferredLifetime` | `...preferredLifetimeSeconds` | L | If greater than the valid lifetime (stored or default 604800): lower it to the valid lifetime (CEL, h08). |
| `...dhcp.ipv6.validLifetime` | `...validLifetimeSeconds` | = | |
| `...ipam.ipv4.address` | `...ipam.ipv4.address` | ~ | Must be an IPv4 literal (CEL). A non-IPv4 value in `ipv4` is moved to `ipv6` when it is an IPv6 literal, else reported. |
| `...ipam.ipv4.prefix` (string) | `...ipam.ipv4.prefix` (int32) | ~ | Parse; "" with an address set cannot satisfy "prefix required" (h05): derive from the stored v1alpha1 netmask if present, else report. Prefix > 32 for v4, 0 and values outside 1-128: reported. |
| `...ipam.ipv4.gateway` | same | L | CEL: must be inside address/prefix (h02: /32 with an outside gateway is rejected). Report; do not rewrite silently. IPv6: link-local is allowed. |
| `...ipam.ipv4.hostname` (`*string`, no dots) | `...ipam.hostname` | ~ | Moves up one level (shared by both families). If ipv4 and ipv6 hostnames differ: take ipv4's, record the other (L). |
| `...ipam.ipv4.vlanID` (string) | `...ipam.vlanID` (int32) | L | Single value 1-4094 as int. A comma list: take the first, record the rest. 0, 4095, 4096: dropped (h21: 4095 rejected). Differing ipv4/ipv6 values: ipv4's. |
| `...ipam.ipv4.nameservers` / `ntpServers` | same | L | Each entry must be an IP of the family. Hostname entries (h03, h06) are dropped and recorded; IPv6 entries found under `ipv4` (and vice versa; h04) move to the other family. |
| `...ipam.ipv4.domainSearchList` | same | = | |
| `...ipam.ipv4.classlessStaticRoutes` | same | L | Each route's destination and router must be the family of the enclosing field (h22); misplaced routes move to the right family. |
| `...netboot.disabled` | `...netboot.disabled` | ~ | `*bool`. |
| `...netboot.ipv4.{bootFileName,tftpServerName}` | same | = | Both-or-neither CEL is in both shapes. |
| `...netboot.ipv6.*` | same | ~ | `bootFileURL` must be tftp/http/https with the URL pattern (h26 accepts a non-standard but valid URL). |
| `...netboot.ipxe.url` | same | L | Scheme must be tftp/http/https (h25: ftp rejected). |
| `...netboot.rpi.serialNum` | `...netboot.rpi.serialNumber` | L | Lower-case; must be 8 or 16 hex chars (h11: upper case rejected). |
| `...netboot.{pxelinux,ipxe.script,ipxe.binary,rpi.configTxt,rpi.firmwarePath}` | same | = | |
| `spec.references[k]` | `spec.references[k]` | L | Drop `namespace` (2.3). Keys must match `^[A-Za-z_][A-Za-z0-9_]*$` (h14: dash keys rejected): rename needs template rewrites (3.6); otherwise report. |
| `spec.storageDevices[].name` | same | L | Pattern `^/dev/.+$`, unique (list-map): prefix bare names such as `sda` with `/dev/`, dedupe. |
| `status.attributes.*` | `status.attributes.*` | = | JSON identical; `uint32` to `int32` in Go only. |
| `status.conditions[]` (fork form) | `status.conditions[]` (metav1) | L | See 2.4. `lastUpdateTime` to `lastTransitionTime`; `status: On/Off` is invalid. The migrator can drop the old conditions: rufio recomputes them within one reconcile. |

### 3.2 Job spec

| Fork path | Upstream path | Mark | Rule |
| --- | --- | --- | --- |
| `spec.hardwareRef.name` | `spec.hardwareRef.name` | = | |
| `spec.hardwareRef.namespace` | (none) | L | Pruned silently (envtest j02 only warns). Safe iff it equals the Job's namespace, which holds for tink-created and CAPT-created Jobs; verify. |
| `spec.connection` | `spec.connection` | = | Same mapping as 3.1 for the connection. |
| `spec.operations[].powerAction` on | `...power: On` | ~ | |
| `... off` | `... Off` | ~ | |
| `... soft` | `... GracefulShutdown` | ~ | |
| `... cycle` | `... PowerCycle` | ~ | |
| `... reset` | `... ForceRestart` | ~ | |
| `... status` | (none) | X | Drop the operation; if it was the only one, the Job is deleted (nothing to do). Rejected by envtest j12. |
| `...bootDevice.name` pxe/disk/bios/cdrom/safe | `...bootDevice.name` PXE/Disk/BIOS/CDROM/Safe | ~ | The fork has no enum, so stored values may also be `usb`, `usb_cdrom`, `uefi_http`: map to `USB`, `USBCDROM`, `UEFIHTTP`; unknown: drop the Job. |
| `...bootDevice.persistent` | `...bootDevice.override` | ~ | true to `Persistent`, false to omitted (Once). |
| `...bootDevice.efiBoot` | `...bootDevice.mode` | L | true to `UEFI`; false to `BIOS` only if the Hardware's firmware says otherwise, else omit (mode unset means the Hardware's firmware). |
| `...virtualMediaAction{mediaURL, kind}` | `...virtualMedia{kind, state, url}` | ~ | Empty `mediaURL` to `state: Ejected`, no url; otherwise `Inserted` + url (must be a valid URI). |
| `...networkBootConfig.httpBootEnabled` | `...networkBootConfig.http.enabled` | ~ | |
| `...networkBootConfig.pxeBootEnabled` | `...networkBootConfig.pxe.enabled` | ~ | `pxe.enabled` is `+required` when `pxe` is present. |
| `...networkBootConfig.httpBootURL` | `...networkBootConfig.http.url` | ~ | http(s) only (same CEL). |
| `...networkBootConfig.httpBootTLSMode` | `...networkBootConfig.http.tlsMode` | = | None/OneWay. |
| `...timeoutSeconds` (int64, 0 means default) | `...timeoutSeconds` (`*int64`, min 1) | ~ | 0 becomes omitted (j07 rejects 0). |
| (none) | `...secureBoot` | new | See 3.5 for the v1alpha1 mapping. |
| `spec.operations` length > 32 | MaxItems 32 | L | Split into several Jobs or report (j08). |
| `status.conditions`, `startTime`, `completionTime`, `completedOperations` | same | = | |

### 3.3 Provider names

| Fork `preferredOrder` entry (case-insensitive) | Upstream `providerSelection.providers` |
| --- | --- |
| `ipmi` | `IPMITool` (the fork's `ipmi` block configures ipmitool port and cipher suite). bmclib registers two providers, `ipmi` and `ipmitool`; the fork's `PreferDriver("ipmi")` and `verifiedDrivers` treat the name as both. Ambiguous: emit `IPMITool`, or both `IPMITool, IPMI`; recommend both when `policy: Prefer` (the same effect as today). |
| `asrockrack` | `ASRockRack` |
| `gofish` | `Redfish` |
| `intelamt` | `IntelAMT` |
| `dell` | `Dell` |
| `supermicro` | `Supermicro` |
| `openbmc` | `OpenBMC` |
| (not in the fork enum) | `Compal`, `Lenovo`, `HomeAssistant`, `RPC` (the last two are registered by bmclib only when configured, and then alone, so a selection naming them is only meaningful together with their `providerOptions`). |

v1alpha1 `providers` (the "limit" list that merge 1 brings) maps to `policy: Only`; `preferredOrder` to `Prefer`; when both are set: `Only` with `providers` reordered so the preferred ones come first (L: the pure ordering semantics of "Only" are the same as the v1alpha1 implementation).

### 3.4 Conversions that the fork code computes, by file

`api/conversion/hardware.go` (about 950 lines, 47 hits of changed symbols) must be rewritten. The v1alpha1 side stays as is; the v2 side changes:
- `hardwareSpecToV2`: `AgentID` to `Agent.ID`; `Auto` to `Workflows`; `Instance.{Userdata,Vendordata}` to `UserData/VendorData`; `Instance.SSHKeys` kept (2.2); `Instance.OSIE` to `Spec.OSIE`; `d.Arch` to `Platform.Arch` through a normaliser; VLAN, prefix, hostname become typed and hoisted (3.1).
- `interfaceToV2` builds an `IPConfig` per family. `netmaskToPrefix` returns int32 and, for a v1alpha1 interface that has `IP.Address` but a missing or non-contiguous netmask, must NOT produce an invalid object: new rule, leave `ipam.<family>.address` empty and keep the whole `dhcp.ip` in the v1alpha1 stash only (and log), or reject the v1alpha1 write with a clear message (the fork's MIGRATION.md already says non-contiguous netmask "is now an error"; today it is silently turned into prefix ""). Split `name_servers`/`time_servers` by address family, drop hostnames, put routes in the matching family, normalise `dhcp.arch`, drop relative OSIE URLs.
- `restoreHardwareV2`, `restoreHardwareV1`, `normalizeHardwareV2/normalizeInterface/normalizeConnection`: rename fields; `normalizeInterface` default 86400 stays (existing semantics), but `IntelAMT.HostScheme` default must be removed (upstream has no CRD default), and `BootMode` default UEFI becomes `Platform.Firmware` (UEFI when unset).
- `HardwareFirmwareMode`, `V1Alpha1FirmwareMode`, `BootModeChosen`, `TranslatedBootModePending`, `translateBootMode` (rufio): port to `platform.firmware`. The managed-fields heuristic `BootModeChosen` looks for `f:spec/f:bmc/f:bootMode`: change it to `f:spec/f:platform/f:firmware`. Objects migrated by the storage rewrite have the migration manager owning that field, so the heuristic has to treat `tinkerbell-storage-migration` like the translation manager.
- `stash.go`: the stash JSON holds a full serialized v1alpha2 spec in fork form (annotation `conversion.tinkerbell.org/v1alpha2` on v1alpha1-served objects) and a hash (annotation `.../v1alpha1` on v1alpha2 objects: `hashOf(normalizeHardwareV2(dst.Spec))`). After the shape change, (a) a v1alpha1 client that cached an object across the upgrade writes back a fork-shape stash, which new code decodes into upstream types (`prefix: "24"` into int32 fails the whole conversion; the API server returns 500 to the client); (b) every stored hash mismatches, so every conversion takes the "changed" path (`restoreHardwareV1`) and loses the "unchanged converts back exactly" guarantee. Fix: add a `schema` integer to the stash, ignore (treat as not found) stashes without `schema: 2`, and have the storage migration rewrite the annotation with the new hash (it has both specs at hand; export a `RefreshStash(obj)` helper from `api/conversion`).
- `translate.go` (`MachineConnectionToV1Alpha2`): produces `bmc.Connection` from a v1alpha1 Machine: map `authSecretRef` (name only; namespace must equal the Hardware's, else report), `insecureTLS` to `tls`, `port` to the provider option (2.1), `providerOptions.preferredOrder/providers` to `providerSelection`, `providerOptions.redfish.disableEtagMatch` to `etagMatchDisabled`.

`api/conversion/job.go` (15 hits):
- `actionsToOperations` / `operationsToActions`: new mapping tables in 3.2 (v1alpha1 `powerAction` values are on/off/soft/status/cycle/reset; v1alpha1 boot devices pxe/disk/cdrom/usb/usb_cdrom/uefi_http/bios/safe).
- `Operations` becomes `Operation`, so `[]bmcv2.Operations` slices change type everywhere.
- Status: also copy `CompletedOperations` (the fork conversion does not).
- `normalizeJobV2` (calls `normalizeConnection`) loses the AMT default.

### 3.5 v1alpha1 Job Secure Boot (arrives with merge 1) to upstream v1alpha2

| v1alpha1 `secureBoot` field | v1alpha2 `secureBoot` field |
| --- | --- |
| `enable` | `enabled` |
| `allowCustomKeys` true/false | `policy: Custom` / `Standard` (1:1) |
| `resetKeys{resetType}` (all databases, PK included) | `resetKeys{resetType}` with no `database` |
| `databaseResetKeys{database db|KEK|dbx, resetType}` | `resetKeys{database, resetType}` (`DeletePK` can only be used with no database; the v1alpha1 enum for databases has no DeletePK, so no collision) |
| `certificateImport{database, certificatePEMConfigMapRef}` | identical |

### 3.6 Templates and annotations that name fork paths

Template text inside `userData`, `vendorData`, `metaData`, `networkConfig`, `osie.files[].contents`, `ipxe.script` that names moved fields breaks after the rewrite, and `missingkey=error` makes rendering fail rather than render empty:

| Fork reference in a template | Upstream |
| --- | --- |
| `.hardware.spec.instance.userdata` etc. | `.hardware.spec.instance.userData` ... |
| `.hardware.spec.instance.vars.X` | `.hardware.spec.vars.X` |
| `.hardware.spec.instance.osie.X` | `.hardware.spec.osie.X` |
| `.hardware.spec.arch` | `.hardware.spec.platform.arch` |
| `.hardware.spec.agentID` | `.hardware.spec.agent.id` |
| `.hardware.spec.bmc.bootMode` | `.hardware.spec.platform.firmware` |
| `.hardware.spec.bmc.connection.X` | `.hardware.spec.bmc.X` |
| `...ipam.ipv4.vlanID` | `...ipam.vlanID` |
| `...ipam.ipv4.hostname` | `...ipam.hostname` |
| `...netboot.rpi.serialNum` | `...netboot.rpi.serialNumber` |

The migrator should rewrite these literally (regex over the template strings, plus `index` forms) and report anything it could not match. Also rewrite the `tinkerbell.org/render-skip` annotation (paths such as `spec.instance.userdata`, `spec.networkInterfaces.*.ipam.ipv4.hostname`) and the constants in `pkg/backend/kube/render_v1alpha2.go` (`skippedHardwarePathsV1Alpha2`, `protectedHardwarePathsV1Alpha2`: `spec.agentID` becomes `spec.agent.id`, `spec.instance.lookupID` stays). Typed fields (`prefix`, `vlanID`, `leaseTimeSeconds`, `nameservers`, `address`) cannot hold template text under either shape, so nothing is lost there.

---------------------------------------------------------------------------------------------------

## 4. Consumer impact

How measured: I replaced `api/v1alpha2` of a worktree with upstream's and type-checked every package with a go/packages harness (not `go build`, which stops after 10 errors per package). Counts are the Hardware/BMC-related errors from `hwbmc-errs-nontest.txt` after removing the Workflow/Task/Policy ones. They count error sites, not lines of work. Sizes: S under about 0.5 day, M about 1-2 days, L several days.

### 4.1 Fork packages

| Package / files | Changed fields used | Sites | Size |
| --- | --- | --- | --- |
| `api/v1alpha2/tinkerbell` (hardware.go, bmc.go, attributes.go, `hardware_applyconfiguration.go`, deepcopy) and `inventory/` | Replace with upstream's files plus fork additions (2.7); move `PruneEmpty` and the apply configuration into the `tinkerbell` package; decide whether to keep `inventory` as a type-alias shim (I used a 3-line `alias.go` for the experiment, which makes every `inventory.X` caller compile) | n/a | M |
| `api/conversion` (hardware.go, job.go, stash.go, translate.go, tests) | Everything in 3.4 | about 60 (conversion does not compile at all against upstream) | L |
| `pkg/conversionwebhook` | No type use; the handler calls the conversion functions. Check the `Hardware`/`Job` scheme registration only | 0 | S |
| `crd` (`deprecated.go`, `storage.go`, `states.go`) | `hw.Spec.BMC.Connection != nil` becomes `hw.Spec.BMC != nil && hw.Spec.BMC.Host != ""`; new storage migration (section 6) | 1 plus new code | M (the migration itself is the work) |
| `pkg/backend/kube` | `hardware_attributes.go` (apply configuration, 4), `index.go` (`Spec.AgentID`, 3), `secondstar.go` (IPMI options, `CredentialsRef`, `Instance.SSHKeys`, `BMC.Connection`, 9), `reference.go`/`render_store.go` (`Reference.Namespace`, 6), `render_v1alpha2.go` path lists | 22 | M |
| `pkg/backend/file` | `Spec.AgentID`, `IP` type | 2 | S |
| `smee` (`internal/dhcp/conv.go`, `compat.go`, `internal/bootstrap/{config,handler}.go`, `internal/ipxe`, `route_rpi.go` via conv) | `Spec.Arch` to `Platform.Arch`; `Instance.OSIE` to `Spec.OSIE`; `Netboot/DHCP.*.Disabled` bool to `*bool`; DHCPv6 field renames; `RPI.SerialNum` to `SerialNumber`; `IP` to `IPConfig` with int `prefix`; VLAN moved; lease default 7 days | 19 | M |
| `tootles` (`backend.go`, `networkconfig.go`, `nocloud`) | `Instance.{Metadata,Userdata,Vendordata}` renames; `IP` to `IPConfig` and int prefix; VLAN now per interface (network-config builder names `eth<N>.<VLAN>` from `vlanID`) | 9 | S-M (M if the NoCloud network-config tests are ported) |
| `tink/controller/internal/workflow` (`pre.go`, `post.go`, `job.go`, `hardware.go`, `render.go`) | `bmc.Operations` and the four action types to `Operation`; `efiBoot(hw)` to `Platform.Firmware` (with `mode` unset on the operation); `Spec.AgentID` to `Agent.ID`; `BMC.Connection` check; Job `hardwareRef` without namespace | about 50 with the Workflow-type sites removed | M |
| `tink/server/internal/grpc` (`attributes_inband.go`, `discovery.go`, `enrollment.go`, `auto.go`, `grpc.go`) | `uint32` to `int32` inventory fields, `Spec.AgentID`, `Spec.Auto` to `Workflows.EnrollmentEnabled *bool`, `PruneEmpty` | 15 | M |
| `tink/internal/engine` | `Spec.AgentID` only (rest is Workflow) | 2 | S |
| `rufio/internal/controller` (`client.go`, `kube.go`, `operation.go`, `reboot.go`, `task.go`, `translate.go`, `hardware.go`, `health.go`, `inventory.go`, `job.go`, `machine.go`, `controller.go`) | provider options (IPMI to ipmiTool, HMAC secretRefs with keys, AppendAlgo/PrefixSig renames, int32 ports, HomeAssistant int32), `providerSelection` (Prefer/Only through `WithProviders`/`PreferDriver`, `verifiedDrivers` keyed on the new names), TLS (`tls.verificationDisabled`, CA bundle ConfigMap), credentials (key names, same namespace), the whole operation executor (`Operation`, power names, boot `override`/`mode`, virtual media `state`, nested network boot config, new secure boot), Hardware conditions to `metav1.Condition` (Healthy, PowerState remap), inventory int32, `PruneEmpty`, apply configuration, Job `hardwareRef` namespace, `jobs.disabled`, `virtualMediaDevice` | 78 | L |
| `ui/internal/http` (`hardware_view.go`, `job_view.go`, `bmc.go`, `kube.go`) and `ui/templates` (`outofband.go`, `inband.go`, `types.go`) | Instance/OSIE/VLAN/Disabled display, `Connection` fields, operation display, int32 attribute counts (11) | 40 | M |
| `secondstar` | via `pkg/backend/kube/secondstar.go` | included | S |
| `cmd/tinkerbell/flag` | none (flags unchanged); rufio TLS flag semantics note | 0 | S |

Total for the Hardware/BMC share, excluding the Workflow/Task work of the other reports: about 8-12 days for one engineer, dominated by rufio and conversion.

### 4.2 Cluster API Provider Tinkerbell (origin/main)

Type-check against upstream's `api/v1alpha2` (`capt-short.txt`), Hardware/BMC share only:

| File | Changes |
| --- | --- |
| `controller/machine/hardware.go` | `Spec.AgentID`, `Instance.Userdata` (read/write/clear), `BMC.Connection != nil`, `IP` |
| `controller/machine/ipam.go` | `tinkv2.IP` to `IPConfig`; `Prefix` string to int32 (`heldBy` compares address, prefix and gateway; `prefixLength` returns a string today); `clearHardwareAddress`/`withoutAddress` already clear address, prefix and gateway together, which keeps the CEL "prefix required with address" rule satisfied |
| `controller/machine/bmc.go`, `inplace_recovery.go` | `Operations{PowerAction}` to `Operation{Power}` with `PowerOperationOff/On`; `SimpleReference` without namespace; `PowerActionHardOff` to `PowerOperationOff` |
| `controller/machine/tasks.go`, `workflow.go`, `scope.go`, `pkg/workflowref` | Mostly Workflow types (other report); `Reference.Namespace` here too |
| tests (`ipam_test.go`, `hardware_test.go`, `tinkerbellmachine_test.go`, `envtest_test.go`, `bmc_test.go`, `inplace_recovery_test.go`) | About 100 sites, mostly `tinkv2.IP`, `Userdata`, `BMC`, `Operations` |

CAPT writes Hardware with JSON merge patches (`client.MergeFrom`), not server-side apply, so managedFields are irrelevant to it. Port size for the Hardware/BMC share: M (the work is mechanical; the `Prefix` retype touches the claim comparison logic).

CAPT-specific validation risk: `ensureHardwareAddress` writes `address`, `prefix` and `gateway` from the IPAM claim. Upstream CEL rejects the write if the gateway is outside the subnet (h02, e.g. a /32 pool with an off-subnet gateway). Check the UniFi IPAM pools in use (all /24-style networks with in-subnet gateways are fine).

### 4.3 BMC discovery controller (`tinkerbell-bmc-discovery-controller`, branch bmc-manager)

It imports only `github.com/tinkerbell/tinkerbell/api/v1alpha1/{bmc,tinkerbell}` pinned at v0.25.0 (`go.mod`), and creates v1alpha1 Machines (provider order `gofish` for Redfish, `IntelAMT` for AMT, `insecureTLS` for mDNS-found Redfish) and v1alpha1 Hardware (`DesiredHardware`: `Auto.EnrollmentEnabled`, `Metadata.Manufacturer/Instance/Facility`, one interface with `DHCP{MAC,Hostname}`, `Disks` from `drive.LogicalName`). Janitor/resolve code reads and scrubs v1alpha1 `metadata.instance.operating_system`, `userData`, `vendorData`.
- Code port: none (S, zero lines). It keeps working through the conversion webhook as long as the conversion functions stay correct.
- Behavioural risks that flow through the conversion rewrite: Machine translation (`MachineConnectionToV1Alpha2`: `gofish` becomes `Redfish`, `IntelAMT`, `insecureTLS` becomes `tls.verificationDisabled`); Hardware `Disks[].device` must start with `/dev/` or the v1alpha2 `storageDevices` write is rejected (check what `drive.LogicalName` yields: audit); `metadata.instance.*` and `facility` live only in the v1alpha1 stash, so the stash version change in 3.4 matters to it.

---------------------------------------------------------------------------------------------------

## 5. Validation risks

### 5.1 Method

Upstream CRDs (generated with controller-gen v0.22.0 from upstream's types; they matched upstream's committed CRDs byte for byte apart from formatting, see `gen-up/`) were installed in envtest 1.37 (`KUBEBUILDER_ASSETS=~/.local/share/kubebuilder-envtest/k8s/1.37.0-linux-amd64`). I created 36 Hardware and 13 Job objects shaped like data the fork runtime writes or live objects plausibly hold: `cases/*.json`; the verdicts are in `hwbmc-case-results.txt`. controller-gen v0.22.0 cannot parse upstream's `policy.go:208`; this does not affect the Hardware and Job CRDs.

### 5.2 Results (rejected objects, by cause)

| Case | Data | API server verdict | Who writes or holds it |
| --- | --- | --- | --- |
| h02 | `ipv4` address/prefix 32 with a gateway outside the subnet | `ipv4.gateway must be in the subnet of ipv4.address and ipv4.prefix` | CAPT/IPAM, v1alpha1 clients (v1alpha1 has no such check) |
| h03, h06 | hostname in `nameservers` / `ntpServers` | `ipv4.nameservers and ipv4.ntpServers must be IPv4 addresses` | Fork pattern allows hostnames; v1alpha1 `name_servers`, `time_servers` are free strings |
| h04 | IPv6 address in `ipv4.nameservers` | same rule | Fork conversion puts a v1alpha1 interface's whole flat server list under one family |
| h05 | address without prefix | `ipv4.prefix is required when ipv4.address is set` | Fork conversion for a missing/non-contiguous netmask (`netmaskToPrefix` returns "") |
| h07 | `informationRefreshTime: 300` | minimum 600 | Fork allowed 0 and up |
| h08 | preferred lifetime above valid (default 604800) | `preferredLifetimeSeconds must not exceed validLifetimeSeconds` | |
| h09 | arch `x86` | not in `x86_64|amd64|aarch64|arm64` | Fork conversion copies v1alpha1 `dhcp.arch` verbatim (free string) |
| h10 | BIOS with arm64 | `firmware BIOS requires an x86_64 or amd64 arch` | `dhcp.uefi: false` + `arch: arm64` in v1alpha1 |
| h11 | RPi serial in upper case | pattern `^([0-9a-f]{8}|[0-9a-f]{16})$` | |
| h12 | relative `kernelURL`/`initrdURL` (`vmlinuz-${arch}`) | `must be a valid http or https URL` | Fork conversion for a v1alpha1 `osie.kernel` without `baseURL` (documented as "relative URL, resolved against Smee's default OSIE URL") |
| h14 | reference key `net-cfg` | `references names can contain only letters, digits and underscores` | Any user Hardware with dashed keys |
| h15, h16 | storage device `sda`; duplicates | pattern `^/dev/.+$`; list-map duplicate | v1alpha1 `disks[].device` |
| h17 | caBundleConfigMapRef + verificationDisabled | exclusive | n/a (new field) |
| h18 | fork-shape `spec.bmc{bootMode, connection{...}}` | `spec.bmc.host: Required value`; `connection`, `bootMode` pruned with warnings | Every fork object created natively in v1alpha2 |
| h21 | VLAN 4095 | max 4094 | Fork pattern allows 0 to 4096 |
| h22 | IPv6 route under `ipv4` | route family rule | Fork conversion places all v1alpha1 routes in the interface's address family |
| h23 | `tftpServerName` without `bootFileName` | both-or-neither | Already enforced by the fork's CRD (same rule); no new risk |
| h25 | `ftp://` iPXE URL | tftp/http/https only | |
| h27 | IPv6 gateway outside the subnet and not link-local | CEL | |
| h28 | IPv6 prefix 0 | min 1 | |
| h34 | `serialConsole.authorizedKeys: []` | MinItems 1 | n/a (new field) |
| j03 | virtual media Inserted without URL | CEL | |
| j05 | fork-shape Job (`powerAction`, `hardwareRef.namespace`) | `exactly one of power, bootDevice, ... must be specified` | Every fork Job |
| j07 | `timeoutSeconds: 0` | min 1 | |
| j08 | 33 operations | MaxItems 32 | |
| j09 | `connection` and `hardwareRef` | exclusive | same rule in both shapes |
| j11 | `bootDevice.name: pxe` (lower case), `efiBoot`, `persistent` | enum; the two fields pruned with warnings | Every fork Job |
| j12 | `power: Status` | enum | |

Accepted (no issue): h00, h01 (minimal CAPT-style object), h13 (absolute OSIE URL with `${arch}`), h19, h20, h24 (FQDN hostname), h26, h29, h30 (lease time 0), h31, h32 (upper-case MAC), h33, h35, j00, j01, j02, j04, j06, j10. Silent pruning with only a warning on create: `spec.references.*.namespace` (h31), `spec.instance.sshKeys` (h35), `spec.hardwareRef.namespace` (j02).

Hardware `status.conditions` in fork form against the upstream CRD (`hwbmc-status-conditions.txt`):
- `PowerState` with `status: On`: rejected (status must be True/False/Unknown; `reason` and `lastTransitionTime` required).
- `Contactable` without `reason`/`message`/`lastTransitionTime`: rejected.
- `Healthy` with a free-text reason ("critical component"): rejected (reason pattern `^[A-Za-z]([A-Za-z0-9_,:]*[A-Za-z0-9_])?$`).
- A well-formed `metav1.Condition` is accepted; duplicate `type` entries are rejected (list-map).
- `status.attributes` (CPU/memory numbers) accepted.
So rufio's Hardware reconciler, as written, would fail every status patch against the upstream schema.

### 5.3 CEL cost budget and size

- Installing the upstream Hardware CRD succeeds in envtest at `networkInterfaces` maxProperties 64 (the committed value), 128, 256, 512 and 1024, and FAILS at 4096: `spec.validation.openAPIV3Schema.properties[spec].properties[networkInterfaces].additionalProperties.properties[ipam].x-kubernetes-validations[0].rule: Forbidden: estimated rule cost exceeds budget` (`hwbmc-crd-install.txt`). So there is about a 16x headroom today, and any new rule on `ipam` (it is evaluated once per interface and its estimate multiplies by `maxProperties`) uses part of it.
- Upstream already worked around the problem the fork hit in 9c4efbf9: the gateway rules spell the prefix out as digit lists instead of `string(self.prefix)` because "CEL has no size estimate for string(int)", so the cost estimator treats it as unbounded. Reuse that trick and put new rules on leaf types (`IPConfig`, `DHCPv6`) rather than on `IPAM` or `NetworkInterface`.
- Upstream's own `crd/crd_test.go` (`TestCRDsPassAPIServerValidation`, `newCRValidator`) validates the CRDs, cost estimation included; take it in the merge (the fork's CRD tests do not cover cost).
- Combined CRD (fork v1alpha1 view + upstream v1alpha2) installs OK (`crds-combined`), as do the fork's current CRDs (`crds-fk`).
- Size: fork `tinkerbell.org_hardware.yaml` 243,352 bytes; the same CRD with upstream's v1alpha2 is 266,074 bytes. That is above the 262,144-byte limit of the `kubectl.kubernetes.io/last-applied-configuration` annotation, so a client-side `kubectl apply` of the combined CRD fails (the fork's installer and `kubectl apply --server-side` or `create`/`replace` are fine). Upstream-only v1alpha2 is 148,784 bytes. Options if the size matters: trim descriptions in the generated v1alpha1 view (`script/crdtrim` is the existing post-processor), or document server-side apply.

### 5.4 Live-object audit (read-only recipes; I did not touch the user's cluster)

Run these against the live API before the migration (all use `kubectl get ... -o json | jq`):

```
# Hardware that would be rejected or pruned
kubectl get hardware -A -o json | jq -r '.items[] | select(.spec.arch // "" | IN("","x86_64","amd64","aarch64","arm64") | not) | "\(.metadata.namespace)/\(.metadata.name) arch=\(.spec.arch)"'
kubectl get hardware -A -o json | jq -r '.items[] | select(.spec.references // {} | keys[] | test("^[A-Za-z_][A-Za-z0-9_]*$") | not) | "\(.metadata.namespace)/\(.metadata.name)"'
kubectl get hardware -A -o json | jq -r '.items[] | select(.spec.references // {} | to_entries[] | .value.namespace // "" | . != "" ) | "\(.metadata.namespace)/\(.metadata.name) cross-ns reference"'
kubectl get hardware -A -o json | jq -r '.items[] | select(.spec.bmc.connection.credentialsRef.namespace // .metadata.namespace | . != $ns) ' --arg ns x   # compare credentialsRef.namespace with .metadata.namespace
kubectl get hardware -A -o json | jq -r '.items[] | .metadata as $m | .spec.networkInterfaces // {} | to_entries[] | .key as $mac | .value.ipam // {} | (.ipv4, .ipv6) // empty | select((.prefix // "") == "" and (.address // "") != "") | "\($m.namespace)/\($m.name) \($mac) address without prefix"'
kubectl get hardware -A -o json | jq -r '.items[] | .metadata as $m | .spec.networkInterfaces // {} | to_entries[] | .value.ipam // {} | (.ipv4, .ipv6) // empty | (.nameservers // [])[], (.ntpServers // [])[] | select(test("^[0-9a-fA-F:.]+$") | not)'   # hostnames in server lists
kubectl get hardware -A -o json | jq -r '.items[] | .spec.networkInterfaces // {} | to_entries[] | .value.ipam // {} | (.ipv4, .ipv6) // empty | .vlanID // empty | select(test("^[1-9][0-9]{0,3}$") | not)'
kubectl get hardware -A -o json | jq -r '.items[] | select((.spec.storageDevices // [])[] | .name | startswith("/dev/") | not) | .metadata.name'
kubectl get hardware -A -o json | jq -r '.items[] | select(.spec.instance.osie.kernelURL // "" | test("^$|^https?://") | not) | .metadata.name'
kubectl get hardware -A -o json | jq -r '.items[] | .metadata as $m | .status.conditions // [] | map(.type + "=" + .status) | "\($m.name) \(join(","))"'
# annotations that name fork paths
kubectl get hardware -A -o json | jq -r '.items[] | select(.metadata.annotations["tinkerbell.org/render-skip"] != null) | "\(.metadata.name) \(.metadata.annotations["tinkerbell.org/render-skip"])"'
# templates that name moved fields
kubectl get hardware -A -o json | jq -r '.items[] | select([.spec.instance.userdata, .spec.instance.vendordata, .spec.instance.metadata, .spec.instance.networkConfig] | map(. // "") | join(" ") | test("\\.hardware\\.spec\\.(instance\\.(vars|osie|userdata|vendordata|metadata)|arch|agentID|bmc)")) | .metadata.name'
# jobs
kubectl get jobs.bmc.tinkerbell.org -A -o json | jq -r '.items[] | select((.spec.operations | length) > 32 or any(.spec.operations[]; .bootDevice.name // "" | test("^(pxe|disk|bios|cdrom|safe)$") | not) ) | .metadata.name'
```

(The `credentialsRef.namespace` filter above needs a per-object comparison; write it with `.metadata.namespace as $ns | select(.spec.bmc.connection.credentialsRef.namespace != $ns)`.)

### 5.5 Other validation facts

- Validation ratcheting (k8s 1.33+, on in envtest 1.37): updates that do not touch a failing field are accepted. This is what lets the `crd/states.go` precedent work, and it is why status writes to old, invalid objects succeed under the final CRD only when the rewrite has not yet happened. It does not help with type changes (a string where an int is declared) or with `required` fields that are missing.
- Unknown-field handling: objects written through the typed Go client with upstream types never carry fork fields, so no pruning surprises appear after the code switch. The pruning risk is only for stored data and for external clients (GitOps manifests, scripts, CAPT versions before the port).

---------------------------------------------------------------------------------------------------

## 6. Storage migration of live fork-shape v1alpha2 objects

Problem: the shape change keeps the version name `v1alpha2`. The API server decodes objects from etcd with the CURRENT schema and prunes unknown fields at read time. A plain CRD swap therefore changes what every read returns, and the data is lost the next time anything writes the object (and is already hidden on reads).

### 6.1 What the experiments showed (`hwbmc-migration-experiments.txt`)

A fork-shape Hardware (`old1`: agentID, arch, auto, bmc.connection with credentials/port/insecureTLS/providerOptions, instance with userdata/sshKeys/vars/osie, an interface with string `prefix` "24", `vlanID` "110", hostname nameserver, RPi serialNum; status PowerState) was created under the fork CRD. Then the CRD was swapped:

1. Swap straight to the final (upstream) CRD: reads return `spec={"bmc":{},"instance":{"lookupID":"hw01"},"networkInterfaces":{... "ipam":{"ipv4":{"address":"10.0.0.10","gateway":"10.0.0.1","nameservers":["dns.example.com"],"prefix":"24"}} ...,"netboot":{"rpi":{}}}}`. Lost: `agentID`, `arch`, `auto`, `bmc.*`, `instance.{userdata,sshKeys,vars,osie}`, `hostname`, `vlanID`, `rpi.serialNum`, and the old status condition shape is truncated. `prefix` survives as the STRING "24" because only the name matches, but the new type is int32: typed clients and server-side apply fail to decode the object (`.spec.networkInterfaces.<mac>.ipam.ipv4.prefix: expected numeric (int or float), got string`). A typed List call over such an object fails for the whole list, which would take every controller down.
2. Transitional CRD with `x-kubernetes-preserve-unknown-fields: true` only on `spec` (the typed upstream schema below it): the top-level keys survive (`agentID`, `arch`, `auto`) but every nested object that has a typed schema is still pruned (`bmc:{}`, `instance` reduced to `lookupID`, interface data trimmed). Preserve-unknown-fields must be set on EVERY object node to preserve nested data.
3. Transitional CRD with preserve-unknown-fields on every node but the typed upstream validation kept (`crd-exp-trans-all.yaml`): old data is preserved on read, but the migration's own PUT fails, because the old data violates the typed rules: `status.conditions[0].{lastTransitionTime,message,reason}: Required value`, and the CEL rules fail on the string prefix (`invalid data, expected int, got string evaluating rule: ipv4.prefix must be at most 32`). Writes of the new shape are blocked by the old data still in the object.
4. Transitional CRD whose `spec` and `status` are completely schemaless (`type: object` + `x-kubernetes-preserve-unknown-fields: true`, `crd-exp-trans-schemaless.yaml`; `metadata` stays typed): read returns everything, the migration `Update` and `UpdateStatus` (field manager `tinkerbell-storage-migration`) succeed, the new shape is stored (`spec={"agent":{"id":...},"bmc":{"credentialsSecretRef":{"name":"c"},"host":"10.0.0.5","tls":{"verificationDisabled":true}},"instance":{"lookupID":"hw01","userData":...},"networkInterfaces":{... "ipam":{"hostname":"n1","ipv4":{"address":"10.0.0.10","gateway":"10.0.0.1","prefix":24},"vlanID":110}},"platform":{"arch":"x86_64","firmware":"UEFI"},"workflows":{"enrollmentEnabled":true}}`, status conditions in metav1 form), and swapping to the final CRD afterwards changes nothing in what reads return.

Managed fields (`hwbmc-migration-managedfields.txt`):
- If the migration keeps the stored `managedFields`, the old managers' entries shrink to the fields that still exist (e.g. `capt` keeps `bmc`, `instance.lookupID`, `ipam.ipv4.{address,gateway}`), and the migration manager owns the new fields. A later server-side apply by another manager on a migrated field conflicts with `tinkerbell-storage-migration` unless it forces ownership.
- If the migration resets `managedFields` to `[{}]`, the conflict names `before-first-apply` instead.
- With `force: true` the apply succeeds either way. CAPT uses merge patches and is unaffected; GitOps tools (Flux, Argo) that use server-side apply need one forced reconcile.

### 6.2 Options

(a) Transitional CRD with schemaless `spec`/`status` plus a rewrite at startup (extension of the existing `crd.Tinkerbell.MigrateAndReady` flow and of the `NameWorkflowStates` precedent).
- Works (experiment 4). Needs no frozen copy of the CRD schema. Cost: during the transitional window there is no admission validation, no defaults and no CEL on Hardware/Job, and typed clients that read a not-yet-migrated object see the old shape (string prefix, no `agent`), so the controllers must not run (or must read unstructured) until the rewrite has finished.
- Risk: a failure between "apply transitional CRD" and "apply final CRD" leaves the cluster with schema-less Hardware and Job. Mitigate by making the sequence idempotent and resumable and by gating pod readiness on its completion (the same pattern as step 4 of "What happens on upgrade" in `MIGRATION.md`).

(b) A frozen copy of the old Go types (`crd/internal/forkv2`, about 1,100 lines of structs without CEL markers) used to decode the stored JSON and convert to the new types.
- This is not an alternative to (a); it is the decoder inside (a). Typed decode gives compile-time-checked field handling and unit tests with golden fixtures (use `cases/` plus real exports). The alternative, a pure `map[string]any` transform, is shorter but has no compiler help on 60-odd paths.
- Recommend (a) with (b) as the decoder.

(c) Read the objects through the still-served v1alpha1 view (the conversion webhook) and rewrite from that.
- Rejected. The API server calls the conversion webhook with the object already decoded and pruned against the stored version's current schema, so the webhook cannot return data the schema has already dropped. The only information that survives is what the v1alpha1 stash annotation holds (the original v1alpha1 spec minus `userData`, `vendorData` and OSIE file contents, which `stripHardwareV1` removes to keep the annotation small, plus the `dhcp.iface_name`, facility and so on). For Hardware created natively in v1alpha2 (no stash) nothing survives: `bmc.connection`, `instance.vars`, `sshKeys` and similar are gone. It also makes the rewrite depend on the very code being replaced.

### 6.3 Recommendation

Do (a)+(b), as a three-step, stop-the-world release that is distinct from the release that switches the controllers' code to the new types, or as a single release whose startup does the following before any controller starts:

1. Take a backup. Write `kubectl get hardware,jobs.bmc.tinkerbell.org -A -o yaml` (or one Secret per object) to a ConfigMap/Secret or a file before changing anything. The migration is one-way: the old release cannot read the new shape (it fails on `agent`/`platform`), and `userData` can be large, so do not put a copy in an annotation (256 KiB per object). State this in the upgrade notes: rollback means restoring the backup, not downgrading the image.
2. Stop writers. Require `replicas: 1` with `strategy: Recreate` for this upgrade (the chart should enforce it), scale CAPT and any other Hardware writer to zero or accept merge-patch conflicts, and pause rufio status writes (they are inside the same binary, so they stop with the pod).
3. Apply the transitional CRDs: `hardware.tinkerbell.org` and `jobs.bmc.tinkerbell.org` with `spec`/`status` schemaless (v1alpha2 storage version, the existing v1alpha1 view and conversion webhook entry kept).
4. Rewrite every Hardware (and Job) with the dynamic client, in pages (`Limit: 250`, as `NameWorkflowStates` does), using `Update` and `UpdateStatus` with field manager `tinkerbell-storage-migration`, retry on conflict (re-read, re-transform), keep `managedFields` as they are, keep `metadata.resourceVersion` for optimistic locking, detect already-migrated objects structurally (presence of `spec.agent`/`spec.platform`/`spec.bmc.host`, or `prefix` as a number) AND stamp `tinkerbell.org/schema-version: "2"` for fast skipping. The transform is the mapping of section 3. Also in this write: refresh the stash annotation hash (3.4), rewrite templates and `render-skip` (3.6), drop the old status conditions (rufio recomputes), copy `sshKeys` to `serialConsole.authorizedKeys` (2.2), set `tls`. For objects it cannot map (cross-namespace credentials or references, an operator-visible lossy case in 3.1) the default is to FAIL the migration with a list of those objects, not to drop data. A flag (`--migration-allow-lossy`) may continue and write the dropped values to an Event and a `tinkerbell.org/migration-dropped` annotation (small, JSON of paths only, not contents).
5. Jobs: prefer deletion over rewrite for finished Jobs (conditions Completed or Failed): they are history and the Job controller does not revisit them. Rewrite only the in-flight ones with the exact operation mapping (3.2). A Job whose operations cannot be mapped (an unknown boot device, `power: status` only) is failed in place (status condition) and left.
6. Apply the final CRDs (strict schema, CEL). From here pruning removes any leftover old field. Verify with a post-check: list all Hardware and Jobs with the typed client and run `Validate`-style dry-run updates (`dryRun=All` Update of each object) to find objects the strict schema rejects; log them. Mark completion on the CRD (annotation `tinkerbell.org/storage-schema=2`), which makes later startups skip the whole procedure.
7. Controllers start only after step 6 (pod readiness, as today).

### 6.4 Concrete risks

1. Window of no validation (between steps 3 and 6): a client that writes Hardware then gets no CEL. Keep the window to one pass; prevent it from spanning pod restarts by making step 3 conditional on the CRD annotation not being 2, and by re-running 4-6 on restart.
2. Typed-decode failure: if anything reads Hardware with new types while some objects still have string `prefix` (for example a second replica, a stale controller, `kubectl get -o` through a typed client, the UI), the whole List fails. Single replica + Recreate during the upgrade, and the UI reading unstructured during the migration.
3. Rolling-upgrade skew: an old pod serving the webhook while the new pod migrates would convert with fork types. Stop-the-world (Recreate) removes this; the webhook Service already has `publishNotReadyAddresses`, so a new pod serves conversions while migrating: that is intended.
4. Stale v1alpha1 clients: stash written in fork shape returns on a v1alpha1 `PUT` (3.4); version-tag the stash and ignore old versions.
5. Lossy and ambiguous mappings (3.1/3.2): `credentialsRef` and reference namespaces, VLAN lists, multi-family hostname differences, `bootDevice.efiBoot=false`, `ipmi` provider name, relative OSIE URLs, bad arch values, 4095/4096 VLANs, address with no prefix, gateway outside subnet. These must fail loudly or be reported; silently dropping `bmc.connection` (which pruning does on a plain swap) would make every BMC unreachable.
6. TLS default: writing no `tls` while the semantics of "unset" are still "verify with system CAs" (the upstream doc) would turn verification on for BMCs with self-signed certificates. Implement 2.5 (unset = flag-controlled, default off) in the same release as the CRD swap, or write `verificationDisabled: true` explicitly for every migrated connection when `--rufio-verify-bmc-tls` is off.
7. Server-side apply ownership: migrated fields are owned by `tinkerbell-storage-migration`; Flux/Argo applying the same objects get conflicts until they force once. Document it.
8. `kubectl apply` of the combined CRD hits the 262,144-byte annotation limit (5.3).
9. Template breakage (3.6): templates rendered at read time (`--backend-kube-rendering-enabled`) use `missingkey=error`, so a missed rewrite shows up as a render error for that Hardware (DHCP, iPXE, metadata all fail for it), not an empty value. The audit queries in 5.4 find them beforehand.
10. Memory and time: Hardware objects embed OSIE files and `userData`; paging at 250 keeps memory bounded; one object takes two writes (spec, status). Expect seconds per hundred objects; the pod becomes ready later than today on first start.
11. Etcd compatibility: `status.storedVersions` stays `["v1alpha2"]`; no extra storage-version migration is needed.
12. `inventory` package removal: any module that imports `github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/inventory` (rufio, tink server, UI) breaks unless the alias shim stays; the CAPT module does not import it.

---------------------------------------------------------------------------------------------------

## 7. Decisions needed from the coordinator

1. Adopt upstream's TLS doc or the fork's "unset follows the flag" semantics (2.5); recommended: the flag semantics.
2. Keep `instance.sshKeys` as a fork extension (2.2) or drop it and move tootles' `public-keys` into templates; recommended: keep it.
3. Lossy-mapping policy for the migration: fail the migration on cross-namespace credentials or references (recommended) or allow with a flag.
4. Whether to keep `package inventory` as an alias shim for one release.
5. Whether the storage migration ships in the same release as the controller switch (recommended: same release, migration before controllers) or as a separate bridge release.
6. The `Hardware.status.conditions` vocabulary in 2.4, which UI and CAPT consume.
7. The size of the combined Hardware CRD (266 KB): accept it, or add trimming.
