# Unification targets after the 2026-12 upstream sync

The 2026-12 sync merged upstream tinkerbell/tinkerbell twice into `upstream-sync-2026-12`: merge 1 (5c9ee971, upstream
up to 6c3cb63c) and merge 2 (21d983d2, upstream a6e26721 with the v1alpha2 rework #797). This document lists what the
merged tree does twice, what the fork and upstream each built their own way, and what upstream left out that the fork
still carries. Each entry names where the code is (file and function, as of 21d983d2), what to do, and a rough effort
(S/M/L) and risk. The analysis compared 21d983d2 with a6e26721 on 2026-12-08; nothing in it was built or run except
where an entry says "verified".

Kinds: **Fix** is a bug found during the analysis. **Dup** is the same behaviour implemented twice in the fork's tree.
**Retire** is a compatibility path to delete after a deprecation window. **Upstream** is a fork feature upstream lacks,
a candidate for an upstream pull request that would remove the divergence.

Update the Status column as work lands.

## Tier 1: fix before the next release

| ID | Kind | Target | Where | Plan | Effort / risk | Status |
|----|------|--------|-------|------|---------------|--------|
| U1 | Fix | TFTP path traversal into sibling directories (verified) | `smee/internal/osie/osie.go` `tftpHandler`: `strings.HasPrefix(Clean(path), Clean(dir))` without a separator, so `../images-evil/x` passes for `/var/lib/images` | Delete the handler. Serve the files through upstream's `binary.DiskAssetRoute` (`os.OpenRoot`) behind a wrapper that strips the serial/MAC prefix. Keep `osie.Handle()` for HTTP | S / low | done: files are opened through `os.OpenRoot`, which refuses `..` and symlinks out; since U15 the handler serves through `binary.DiskAssetRoute` behind the serial/MAC prefix strip; 2026-12-16: OSIE over TFTP removed with the Raspberry Pi netboot group, only the HTTP handler (`osie.Handle`) remains |
| U2 | Fix | Chart `optional.migration` template fails to render (verified: `nil pointer evaluating interface {}.deploy`) | `helm/tinkerbell/templates/migration/from-0.6.2.yaml` reads values the fork removed (`rufio.deploy`, `optional.osie`, `optional.hookos`) | Delete the template, the `optional.migration` key and the references to `docs/technical/HELM_VALUES_MIGRATION.md` | S / low | done: template, values key, README pointer and `HELM_VALUES_MIGRATION.md` removed |
| U3 | Fix | The image has no `ipmitool`, so bmclib's ipmitool provider cannot run (verified: bmclib `internal/ipmi/ipmi.go` runs the binary) | `Dockerfile.tinkerbell` builds `FROM scratch` since 504d6b04 (2026-11-05); upstream builds on alpine with `ipmitool` | Go back to an alpine base with `ipmitool`, or remove the provider and document it | S / med | done 2026-12-08: the image stays scratch and gets back the static `ipmitool` that 6a6096fa built from source (a builder stage pinned to ipmitool 6d1393c7; `ENV PATH` so that `exec.LookPath` finds `/usr/sbin/ipmitool`; ipmitool's COPYING shipped). Verified: `ipmitool -V` runs in the linux/amd64 image |
| U4 | Fix | Upstream changes merge 2 recorded but did not carry | #1248 (Smee dashed MAC in iPXE bootstrap URLs, `BootstrapMACAddrFormat`, commits 2a510541 and e8df402d), #1251 (go.mod update, templ v0.3.1118 and the UI regeneration), CI action bumps (setup-go 7.1.0, cosign-installer 4.1.4, install-nix-action v32) | Port them by hand: git counts them as merged, so a later upstream merge will not bring them. #1248 reuses `dhcp.FormatMACAddr` and `macAddrFormatParser`. Take the higher version of each module | S / low | done 2026-12-08: ported by hand. #1248 as `--ipxe-script-bootstrap-mac-addr-format` (chart: `deployment.envs.ipxe.scriptBootstrapMacAddrFormat`); #1251 by taking the higher version per module (k8s.io stays required at v0.37.0 but builds, through the `replace` block, against v0.36.7, was v0.36.4) and regenerating the templ files; setup-go v7.1.0, cosign-installer v4.1.4, install-nix-action v32 (the fork has no `.github/actions` and no sbom-action) |
| U5 | Fix | A v1alpha1 bmc Task skips the per-BMC queue and `jobs.disabled`, and can run alongside a Job on the same BMC | `rufio/internal/controller/task.go`: its own state machine beside `JobReconciler.run` | Done 2026-12-08 on `unification-2026-12`: a Task is translated into a v1alpha2 Job it controls (`conversion.TaskToV1Alpha2Job`, annotation `bmc.tinkerbell.org/job`) and follows its status; `RemoveDeprecated` counts it as moved. The queue and `jobs.disabled` now match Jobs by BMC host in the connection's namespace, however a Job names its BMC. Tasks created by a v1alpha1 Job, already started, or not translatable still run themselves | M / med | done |

## Tier 2: duplicated code in the fork

| ID | Kind | Target | Where | Plan | Effort / risk | Status |
|----|------|--------|-------|------|---------------|--------|
| U6 | Dup | Two BMC pollers | `rufio/internal/controller/machine.go` `MachineReconciler` and `hardware.go` `HardwareReconciler`: client, power state, inventory-if-due, nearly the same | Extract one poll-and-inventory helper. The reconcilers keep only the mapping to their status | M / low | done 2026-12-08: Machine and Hardware pollers share `bmcPoller` (`rufio/internal/controller/poll.go`: power read, inventory-due check, collect and clear); the reconcilers keep only how they connect and map to their status |
| U7 | Dup | `closeBMC` copied, `toPowerState` returns a v1alpha1 type | `job.go` `closeBMC`, copies in `task.go` and `machine.go`; `kube.go` `toPowerState` returns `bmcv1.PowerState` used by v1alpha2 paths | Call `closeBMC` everywhere. Give the power state a type outside v1alpha1 | S / low | done 2026-12-08: `closeBMC` is the only close path; the power state is a rufio-internal `powerState`, mapped to v1alpha1 only at the Machine status edge |
| U8 | Dup | Boot mode filled in twice | `tink/internal/engine/engine.go` `BootMode`/`withMode` and `rufio/internal/controller/operation.go` `resolveOperations`, both from `conversion.HardwareFirmwareMode` | One helper in `api/conversion` that both call | S / low | done 2026-12-08: `conversion.HardwareBootDeviceMode` and `conversion.WithBootDeviceMode`, used by `engine.BootMode` and Rufio `resolveOperations` |
| U9 | Dup | Two Hardware lookups by Machine | `rufio/internal/controller/inventory.go` `findLinkedHardware` and `translate.go` `hardwareOfMachine`, through two different indexes | One lookup that returns both match kinds; goes away with U28 | S / low | skipped 2026-12-08: both lookups serve only bmc Machines and go with U28; merging them would only move code that is going away |
| U10 | Dup | The one-Workflow-per-Hardware rule (D22) exists twice | `tink/controller/internal/workflow/queue.go` `holds`/`cannotRender` and `tink/server/internal/grpc/grpc.go` `holdsHardware` | `engine.HoldsHardware` and `engine.CannotRender`, used by both. The controller keeps the age ordering | S / low | done 2026-12-08: `engine.HoldsHardware` and `engine.CannotRender`, used by the controller queue and the gRPC server; the two copies behaved the same |
| U11 | Dup | Render condition setters split from their readers | `reconciler.go` `renderFailed`/`renderSucceeded`; readers in `queue.go` and the gRPC server | Move them to `engine` next to `SetSucceeded` (with U10) | S / low | done 2026-12-08: `engine.SetRenderFailed` and `engine.SetRenderSucceeded` (reason `engine.ReasonRendered`) |
| U12 | Dup | `.metadata_url` injected in three places | `tink/controller/internal/workflow/render.go` (two places), `api/conversion/template.go` | One `templateData()` for both render paths | S / low | done 2026-12-08: the injection was in two places in `render.go` (`template.go` only rewrites the key); both render paths call `Reconciler.templateData()`, key `conversion.TemplateDataMetadataURL` |
| U13 | Dup | Three conversions of annotated Hardware back to v1alpha1 | `smee/internal/dhcp/compat.go` `v1alpha1CompatFor`, `tootles/internal/backend/backend.go` `toV1Alpha1`, `pkg/backend/kube/render_v1alpha2.go` `hardwareToV1Alpha1` | One `conversion.V1Alpha1View(hw)` with the annotation test | M / med (parity goldens guard it) | done 2026-12-08: `conversion.V1Alpha1View` and `conversion.CreatedThroughV1Alpha1`, used by Smee, Tootles and the kube backend; the copies differed only in error wording |
| U14 | Dup | IPAM address matching copied four times; the Kubernetes index does not unmap IPv4-mapped IPv6 addresses while the others do | `smee/internal/dhcp/conv.go` `interfaceHasIP`, `tootles/internal/backend/backend.go` `interfaceWithAddress`, `pkg/backend/file/hardware.go` `hardwareHasIP`, `pkg/backend/kube/index.go` `normalizeIP` | `IPAM.Addrs()` and `Hardware.HasIP(netip.Addr)` with one normalizer | S / low | done 2026-12-08: `conversion.IPConfigs`, `IPConfigWithAddr`, `HardwareHasIP` and `NormalizeIP` (functions, not methods on the API types); the kube index and lookup now unmap IPv4-mapped IPv6 addresses like the other backends |
| U15 | Dup | `pxelinux.cfg` and Raspberry Pi paths parsed three ways; the template handler returns a bare error instead of `ErrNetbootNotAllowed` | `smee/internal/ipxe/binary/route_pxelinux.go`, `smee/internal/ipxe/script/tftp.go`, `smee/internal/osie/osie.go`, `smee/internal/dhcp/dhcp.go` | One parser in `binary`; make the template handler a `Route` that returns `ErrNetbootNotAllowed` | M / med | done 2026-12-08: one parser in `binary/paths.go` (`ParsePXELinuxPath`, `SplitIdentityPath`, `ParseRPiConfigPath`; `dhcp.PXELinuxPath` builds what it parses); the template handler is a `Route` (`TFTPRoute`) that returns `ErrNetbootNotAllowed`, so a Hardware with netboot off now gets the 403/named TFTP error instead of a bare error; the OSIE TFTP handler serves through `DiskAssetRoute`, and a traversal or symlink escape reads as not found; 2026-12-16: removed with the Raspberry Pi netboot group: `binary/paths.go`, `script/tftp.go` and `osie.TFTPRoute` are gone, and `route_pxelinux.go`, `route_rpi.go` and `dhcp/dhcp.go` are upstream's files again |
| U16 | Dup | Netboot gate re-implemented | `smee/internal/bootstrap/handler.go` `netbootAllowed` versus `hardware.Info.AllowNetboot` | Use the hardware resolver | S / low | done 2026-12-08: `hardware.FromSpec` (also behind `GetByMac`) gates the bootstrap archive; a Hardware whose interface fails DHCP conversion now gets a 500 there, as the iPXE script path already did |
| U17 | Dup | Console kernel arguments defined in five places; the default Hook script ignores the per-Hardware console; `hardware.Info.Console` is never set | `smee/internal/ipxe/script/ipxe.go` `consoleForMAC`, `hook.go`, `script/tftp.go`, `smee/internal/iso/iso.go` | One console resolver keyed on the Hardware; drop `Info.Console` | M / med (changes boot output) | done 2026-12-08: `hardware/console.go` resolves the console for the Hook script, `pxelinux.cfg`, `cmdline.txt` and the ISO from the facility `console=` words; `Info.Console` dropped. Hardware with a facility console now gets exactly that console in all three generated configs (the Hook script used to override it with the default); output without one is unchanged; 2026-12-16: `hardware/console.go` removed: the Hook script has upstream's fixed consoles and the ISO upstream's facility switch again |
| U18 | Dup | `pkg/tftp` router and middleware unused; `binary.Router` dispatches | `pkg/tftp/server/routes.go`, `pkg/tftp/middleware`, `pkg/tftp/handler.NotFoundHandler` | Delete the unused surface | S / low | done 2026-12-08: `Routes`, the logging middleware and `NotFoundHandler` deleted. 2026-12-13: the rest of `pkg/tftp` deleted too, leaving only the route pattern: `binary.TFTP.ListenAndServe` (upstream's shape) runs the server again, with the fork's anticipate window, transfer log and shutdown wait; OSIE is a `binary.Route` (`osie.TFTPRoute`), and `binary.HandlerRoute` is gone; 2026-12-16: the anticipate window (it was never on) and `osie.TFTPRoute` removed; the transfer log and the shutdown wait stay |
| U19 | Dup | Hardware rendering skip/protect lists duplicated per version | `pkg/backend/kube/render.go`, `render_v1alpha2.go` | One list per version now; the v1alpha1 pair goes with U27 | S / low | done 2026-12-08: one locked-paths list per version (`lockedHardwarePaths`, `lockedHardwarePathsV1Alpha2`); the v1alpha1 list goes with U27 |
| U20 | Dup | Default-route lookup copied | `cmd/tinkerbell/broadcast.go` `defaultRouteInterface` and `defaults.go` `autoDetectPublicIpv4WithDefaultGateway` | One `defaultRouteLink()` | S / low | done 2026-12-08: `defaultRouteLinks(family)` and `isDefaultRoute` in `cmd/tinkerbell/route.go`, used by the DHCP fallback interface and both public-address detections; 2026-12-16: `route.go` and the DHCP fallback interface removed with the conduit, and `defaults.go` is upstream's file again |
| U21 | Dup | Two ECDSA CA and leaf generators | `pkg/conversionwebhook/cert.go` and `pkg/kubecerts/kubecerts.go` | Share the key, serial, sign and PEM helpers; keep both storage layers | S / low | done 2026-12-08: `pkg/x509gen` (key, sign, PEM) shared by `pkg/conversionwebhook` and `pkg/kubecerts`; webhook serials now 128-bit, and a serial or key-encoding failure is an error |
| U22 | Dup | The migration repeats the conversion's Hardware and Workflow helpers | `crd/internal/migrate/hardware.go` and `workflow.go` against `api/conversion/hardware.go` and `workflow.go`: the same regexes, prefix/VLAN/URL parsing, `mergeEnv` (byte-identical), `mergeVolumes`, `currentTask`, `jsonCopy`, `ptr` | Export the shared pieces from `api/conversion`; or delete with U29 | S-M / low | done 2026-12-14 with U29: the migration copy is deleted |
| U23 | Dup | Two Go-template rewriters | `api/conversion/template.go` `rewriteNode` and `crd/internal/migrate/templatepaths.go` | One parse-tree walk that takes a rule set; or delete with U29 | M / med | partly done 2026-12-14 with U29: the migration copy is deleted; `api/conversion/templatepaths.go` `RewriteTemplatePaths` stays (Cluster API Provider Tinkerbell rewrites its inline Task text with it) beside `template.go` `rewriteNode` |
| U24 | Dup | Provider-name table not tested against bmclib, and Secret-namespace check done twice | `api/conversion/translate.go` `providerNames`, `sameNamespace`; `crd/internal/migrate/bmc.go` | Test that every bmclib provider name maps into the v1alpha2 enum; let `machineConnection` report dropped paths | S / low | done: `TestProviderNamesCoverBMCLib` checks the table against a real bmclib client both ways (2026-12-08); the migrate Secret-namespace check went with U29 (2026-12-14) |
| U25 | Dup | Three version sources and dead goreleaser flags (verified: no `main.version`, `commit`, `date` or `builtBy` exists) | `.goreleaser.yaml` `-X main.*`, `script/publish-version.sh`, `build.GitRevision()` | Drop the `-X` flags; feed the CI `version` job's output to goreleaser or document that only the chart uses it | S / low | superseded 2026-12-13 by U38: goreleaser is gone; the version comes from `script/version` and `script/publish-version.sh`, as upstream |
| U26 | Dup | Tool versions pinned twice; UI handlers not on the shared list helper | `Makefile` and `.tool-versions` (golangci-lint, goreleaser); `ui/internal/http` `workflows.go`, `workflowrulesets.go`, `templates.go`, `hardware.go`, `bmc.go` versus `list.go` `newListRequest` | Make the Makefile read `.tool-versions`; move the handlers onto `newListRequest` | S-M / low | done 2026-12-08: the Makefile reads golangci-lint from `.tool-versions` (goreleaser stays pinned in the Makefile only); every UI list and detail handler uses `newListRequest`, `detailRequest` and the generic `paginate`, and `pagination.go` is gone. Output now matches Policies everywhere: a missing WorkflowRuleSet is a 404 (was 200), NotFound links carry the base URL, BMC pages cap `per_page` and default to a single namespace, and Hardware handles auth errors like the rest 2026-12-13: `.tool-versions` is gone again (U38); the Makefile pins its tools as upstream does |
| U38 | Dup | The fork ran its own CI, Makefile and release tooling (goreleaser, `go:generate` code generation, `go tool` pins, scratch images, its own lint config) | `.github`, `Makefile`, `.goreleaser.yaml`, `.tool-versions`, `.golangci.yml`, `buf*.yaml`, `Dockerfile.*`, `script/*.sh`, `ui/Makefile`, iPXE build scripts | Use upstream's, deviating only where fork code needs it | M / medium | done 2026-12-13: all of them are upstream's (as of a6e26721) again. Kept deviations: the `manifests` target generates the multi-version CRDs into `crd/bases` and runs `script/crdtrim`; the iPXE `console.h` and `embed.ipxe` customizations. Releases now follow upstream: `release.yaml` on a `v*` tag that is on `main`, binaries as release assets, no `-embedded`/`edge`/`sha-` image tags |

### Tier 2 review (2026-12-08)

An independent review of a839c927..aefc112c found no Critical or Important problem. Fixed after it, on
`unification-retire`:

- U15: the template route refuses its generated files (`config.txt`, `cmdline.txt`,
  `pxelinux.cfg/01-<mac>`) to a Hardware without netboot and ends the route chain, as it did before
  U15; declining let a same-named file in the OSIE image or asset directory be served instead, which
  would keep a provisioned Raspberry Pi off its disk.
- U15: the PXELINUX route takes a MAC address in any form `net.ParseMAC` parses again (U15 had
  narrowed it to dashes).
- U15: a missing or unreadable OSIE image directory is logged as an error when the TFTP handler is
  built (requests only log a V(1) "not found" through `DiskAssetRoute`).
- U19, U26: `designs/HARDWARE_TEMPLATING.md` and `ui/README.md` describe the merged lists and the
  removed `pagination.go`.

Release notes, not bugs:

- U17: with a facility console (`facility: "dc1 console=ttyS0,9600"`) the Hook script no longer
  adds `console=tty0`, and the console words appear twice on the kernel command line (inside
  `facility=` and on their own; Linux takes them once). The ISO now treats only a whole word
  starting with `console=` as a facility console, so `netconsole=` no longer suppresses the
  default consoles.
- U26: Hardware pages answer 500 when the request has no Kubernetes client (they rendered an empty
  table); BMC pages have no "all namespaces" choice for a user who cannot list Namespaces.
- U15: the OSIE prefix strip takes 8-12 hex characters or 4-6 dashed pairs (the old pattern also
  took some mixed forms no firmware sends).

Deferred minors: `TestProviderNamesCoverBMCLib` keeps a hand-written copy of the provider enum
(derive it from the CRD); the OSIE TFTP serve lost its own trace span; no test pins the exact OSIE
prefix grammar.

## Tier 3: compatibility paths to retire

These hold most of the duplicated code. Each goes when the deprecated CRD it serves is removed; `--enable-deprecated-crd-removal`
and its gating already exist.

| ID | Kind | Target | Where | Plan | Effort / risk | Status |
|----|------|--------|-------|------|---------------|--------|
| U27 | Retire | Whole-Template rendering ("Compat") beside the Template-to-Task translation; two Policy/rule-set matchers on different attribute shapes; the v1alpha1 Hardware renderer | `tink/controller/internal/workflow/{template,template_validator,types,convert}.go`, `render.go` `renderCompat`, `engine.Compat` branches; `tink/server/internal/grpc/enrollment.go` `bestRuleSet`/`matchEvent`; `pkg/backend/kube/render.go` | Count Compat Workflows (metric or event); mark translated Policies with a label instead of the owner Kind; delete when the Template and WorkflowRuleSet CRDs go. Do not merge the two renderers | L / med | prepared 2026-12-08: `tinkerbell_compat_workflows{finished}` counts compatibility-mode Workflows (documented in MIGRATION.md); `conversion.Compat` is the one compatibility test (engine and the CRD removal gate used two copies). A label on translated Policies was not added: it would be a fork API extension, and the owner-Kind check goes with the rule-set matcher anyway. Deletion still waits for the Template and WorkflowRuleSet CRDs to go and both counts to reach zero |
| U28 | Retire | Machine poller, Machine-to-Hardware translation, Task state machine | `rufio/internal/controller/machine.go`, `translate.go` `MachineTranslationReconciler`, `hardware.go` `machineConditions`, `task.go` | Delete when the Machine and Task CRDs go; U5 already shrinks `task.go` | M / med | open |
| U29 | Retire | Startup migration from the fork's earlier v1alpha2 shape | `crd/internal/legacy`, `crd/internal/migrate`, `crd/shape*.go`, `crd/bridge.go`, `crd/backup.go` | Delete one release after the release that ships the migration | M / med | done 2026-12-14: deleted with the CLI flags `--migration-allow-lossy` and `--migration-backup-namespace`, the chart's backup Role and `migrationAllowLossy`, the Tink server's storage-schema gate and the backup-Secret cache filter; clusters on v0.27.x or v0.28.x upgrade through v0.29.x |
| U30 | Retire | Upstream's v1alpha1 Job leftovers used only by tests | `api/v1alpha1/bmc` `FormatTaskName`, `Job.SetCondition`/`HasCondition` | Delete if only tests use them; the conversion webhook still needs the v1alpha1 Job type | S / low | skipped 2026-12-08: `api/v1alpha1/bmc/job.go` is upstream's file (one marker differs); deleting its helpers would add a conflict to every upstream sync for about 20 lines, and the file goes with the v1alpha1 Job CRD |

## Tier 4: fork features upstream lacks

| ID | Kind | Target | Where | Plan | Effort / risk | Status |
|----|------|--------|-------|------|---------------|--------|
| U31 | Upstream | Upstream defines the v1alpha2 bmc `Job` and operations but nothing upstream runs them | `rufio/internal/controller/job.go`, `operation.go`, `secrets.go`, `translate.go`: queueing, Secret watch, resume from `completedOperations`, stuck detection, events, `jobs.disabled` | Propose the Job controller upstream. Only the `Queued` condition and the TLS/AMT fields are API deltas | L / med (upstream may reject the queue) | open |
| U32 | Upstream | In-process OSIE serving, the DHCP conduit, Smee leader election | `smee/internal/osie`, `cmd/tinkerbell/broadcast.go`, `smee/smee.go` | Offer upstream as options; add flavor-aware kernel/initrd name defaults that upstream's chart derives (#1167) | M / low | partly closed 2026-12-16: the DHCP conduit and Smee leader election are removed instead of offered upstream (see Fork cleanup below); in-process OSIE serving over HTTP stays, open |
| U33 | Upstream | Rebuilt iPXE binaries (serial console, `debug_shell` gate) conflict on every upstream refresh | `smee/internal/ipxe/binary/file/`, `ipxe-customizations/console.h`, `embed.ipxe` | Propose the source changes upstream | M / low | open |
| U34 | Upstream | UI built with `go:generate` instead of bun and a Makefile | `ui/templates/types.go`, `ui/assets/assets.go`, `script/tailwindcss` | Propose upstream; bump templ to v0.3.1118 first (U4) | M / low | dropped 2026-12-13 (U38): the UI is built with upstream's `ui/Makefile` and bun again |
| U35 | Upstream | Action `retries` text says zero means no retries; the code (fork and upstream) runs once for 0 and 1 | `tink/agent/agent.go`, CRD text in `api/v1alpha2/tinkerbell/task.go` | Fix the text upstream, then drop the `// Fork:` delta | S / low | open |
| U36 | Upstream | Agent attempts and retries | `tink/agent` `actionContext`, `Attempt`, `WillRetry`, the containerd and docker runtime changes | Propose upstream | M / low | open |
| U37 | Upstream | Fork API extensions with partial upstream equivalents | `instance.sshKeys` (upstream reads it on v1alpha1 only); `TemplateRenderedSuccess` (upstream has the reason but treats a render failure as final) | Revisit these two; the other `// Fork:` deltas in `docs/technical/v1alpha2/FORK_EXTENSIONS.md` have no upstream equivalent | S / low | open |

## Fork cleanup (2026-12-16)

Removed, because the fork's deployments reach the DHCP segment through an interface the pod is given
(`--dhcp-bind-interface`) and boot machines with iPXE over HTTP:

- The DHCP conduit and the default-route bind fallback (`cmd/tinkerbell/broadcast.go`, `route.go`; U20, U32).
- Smee's DHCP leader election (U32). Every replica serves DHCP.
- The generated Raspberry Pi and U-Boot netboot files (`config.txt`, `cmdline.txt`, `pxelinux.cfg`), DHCP option 209 and
  the Raspberry Pi DHCP quirks, the per-board consoles and OSIE over TFTP (U1, U15, U17). The `pxelinux.cfg` and Raspberry
  Pi TFTP routes and the DHCP option code are upstream's again, so the U15 and U17 notes in the Tier 2 review above no
  longer describe the tree.
- The TFTP anticipate setting, two unused constants and `automaxprocs` (Go sizes GOMAXPROCS from the cgroup itself).

Kept: in-process OSIE serving over HTTP (U32), Smee reading v1alpha2 Hardware, and the two later Raspberry Pi MAC
prefixes (`2C:CF:67`, `88:A2:9E`) in `isRaspberryPI`, which upstream's list lacks.

## Kept as they are

- The chart is forked on purpose: the generated env scheme and the consolidated RBAC stay. CI, the Makefile and the
  release tooling are upstream's (U38).
- Not duplicated: BMC client construction (one path for Machine, Task, Job and Hardware); boot Job creation and adoption
  in the Tink controller; the DHCPv6 handlers (upstream's); `pkg/template` (identical to upstream); the Tootles NoCloud
  frontend.
