# Moving from v1alpha1 to v1alpha2

Tinkerbell stores its objects as `v1alpha2`, upstream's `v1alpha2` types plus the few fork
extensions listed in [FORK_EXTENSIONS.md](FORK_EXTENSIONS.md), and still serves `v1alpha1`, so
existing clients (Cluster API Provider Tinkerbell, the BMC discovery controller, manifests, scripts)
keep working while they move to `v1alpha2`. This document describes what happens on upgrade, how the
two versions map, and what does not carry over.

## Upgrading from a release that stored the fork's earlier v1alpha2

Fork releases v0.27.x and v0.28.x stored an earlier `v1alpha2` shape. v0.29.x moved those objects
to upstream's shape at startup; later releases no longer do, and cannot read the earlier shape.
Upgrade such a cluster to v0.29.x first, following that release's MIGRATION.md, wait until its pod
is ready and every Hardware, Workflow, Task, Policy and bmc Job CRD carries the annotation
`tinkerbell.org/storage-schema: "2"`, and only then upgrade to this release. The paths that changed
between the two shapes are listed in [Fields that moved](#fields-that-moved).

The annotations `tinkerbell.org/storage-schema`, `tinkerbell.org/api-shape` and
`tinkerbell.org/migration-dropped` that v0.29.x left on CRDs and objects are no longer read. The
backup Secrets it wrote (label `tinkerbell.org/migration-backup=2`, in Tinkerbell's namespace) are
not read either; delete them once you will not roll back to v0.28.x:

```sh
kubectl delete secret -n <tinkerbell namespace> -l tinkerbell.org/migration-backup=2
```

## What happens on upgrade

With `--enable-crd-migrations` (the Helm chart's default), Tinkerbell does the following at startup,
before any controller or server starts:

1. It loads the conversion webhook's CA and serving certificate from a Secret
   (`--conversion-webhook-cert-secret`), creating them on first start. The serving
   certificate is re-signed by the same CA before it expires, so the CA bundle in the CRDs
   stays valid.
2. It starts the conversion webhook (`--conversion-webhook-bind-addr`, default `:9443`).
3. It installs or updates the CRDs. Hardware, Workflow and bmc Job serve both versions and
   store `v1alpha2`; the API server reaches the webhook through the
   `--conversion-webhook-service-*` Service, or `--conversion-webhook-url` when it cannot
   reach Services.
4. It rewrites every Hardware, Workflow and Job so it is stored as `v1alpha2`, then sets the
   CRDs' `status.storedVersions` to `v1alpha2`. Reading the objects stored as `v1alpha1` needs
   the webhook, so the pod becomes ready only after this step, and the chart's webhook Service
   publishes the pod before it is ready (`publishNotReadyAddresses`). Until the API server
   reaches the webhook, Tinkerbell retries the rewrite for up to five minutes. Releases before
   v0.28.2 lacked both, so their pod could not finish this step behind the Service and
   restarted until it was replaced. Do not roll back to v0.26 or earlier: it cannot read
   objects whose CRDs already point at the webhook.
5. It translates the kinds that only exist in `v1alpha1` (see below) and keeps translating
   them while they exist: the Tink controller translates Templates and rule sets, Rufio
   translates bmc Machines and bmc Tasks.
6. With `--enable-deprecated-crd-removal`, it removes the CRDs of those kinds once their
   objects have moved (see [Removing the v1alpha1-only CRDs](#removing-the-v1alpha1-only-crds)).

Running it again does nothing. Without `--enable-crd-migrations` (the default with
`--backend-kube-namespace`, whose namespaced credential cannot write CRDs) the webhook still runs,
for CRDs managed elsewhere: point their `spec.conversion` at it. Tinkerbell reads upstream's
`v1alpha2`, so CRDs managed elsewhere must be updated to these versions (`crd/bases`), and their
stored objects moved, before Tinkerbell is upgraded; with the old `v1alpha1`-only CRDs it does not
start. To move the objects, start this release once with `--enable-crd-migrations` and a credential
that can write the CRDs, then go back to the namespaced setup. A new installation has nothing to
move.

All `v1alpha1` versions are deprecated; clients get a warning naming the replacement.

### Upgrading the chart

Rufio, the Tink controller and Smee's DHCP each run leader election, so
only one Tinkerbell acts at a time, even while an old and a new pod both run. From chart v0.28.5
on, the chart's rolling update stops the old pod before it starts the new one (`maxSurge: 0`,
`maxUnavailable: 1`), so a plain `helm upgrade` to it works on any release, also on a single
node, where the chart's required pod anti-affinity kept the new pod of the earlier default, which
surged, from ever being scheduled. Keep those two settings if you override `deployment.strategy`.

With chart v0.28.4 or earlier on a single node, use `Recreate` instead. A release installed by
chart v0.28.1 or earlier cannot be switched to `Recreate` by Helm alone: the Deployment keeps the
`rollingUpdate` settings the API server defaulted, which `Recreate` rejects. Switch it once before
the upgrade:

```sh
kubectl -n <namespace> patch deployment <release> --type=merge \
  -p '{"spec":{"strategy":{"type":"Recreate","rollingUpdate":null}}}'
helm upgrade <release> ... --set deployment.strategy.type=Recreate
```

From chart v0.28.2 on, the chart sets `rollingUpdate` itself, so Helm switches between the two.
After that patch, `kubectl-patch` owns the strategy type, so Helm 4, which applies on the server,
refuses to change it back with a conflict: keep `--set deployment.strategy.type=Recreate`, or add
`--force-conflicts` to the `helm upgrade` that returns to the default.

## Templated Hardware

With `--backend-kube-rendering-enabled`, Tinkerbell renders templates in a Hardware's spec
before serving it. Hardware created through `v1alpha1` (it has the `conversion.tinkerbell.org/v1alpha1`
annotation) is rendered as before, against its `v1alpha1` form, so existing templates keep
working. Other Hardware is rendered in its `v1alpha2` form: templates see `.hardware` (the
Hardware) and `.references`, and the paths in the `tinkerbell.org/render-skip` annotation are
`v1alpha2` paths, with `*` matching any key of a map (for example
`spec.networkInterfaces.*.ipam.hostname`).

## Kinds

| v1alpha1                       | v1alpha2                          | How                                      |
| ------------------------------ | --------------------------------- | ---------------------------------------- |
| `Hardware`                     | `Hardware`                        | Same object, converted by the webhook    |
| `Workflow`                     | `Workflow`                        | Same object, converted by the webhook    |
| `bmc.tinkerbell.org` `Job`     | `bmc.tinkerbell.org` `Job`        | Same object, converted by the webhook    |
| `Template`                     | `Task`                            | Translated, when possible (see below)    |
| `WorkflowRuleSet`              | `Policy` (`workflowAutoCreation`) | Translated                               |
| `bmc.tinkerbell.org` `Machine` | `Hardware.spec.bmc`               | Translated into the Hardware that refers to it |
| `bmc.tinkerbell.org` `Task`    | `bmc.tinkerbell.org` `Job`        | Translated into a Job the Task controls  |

## How the versions map

Each conversion records, in an annotation on the object it produces, what the target version
cannot represent (`conversion.tinkerbell.org/v1alpha1` on `v1alpha2` objects,
`conversion.tinkerbell.org/v1alpha2` on `v1alpha1` objects). An object that is not changed in
between converts back exactly as it was. When it is changed, the change wins and the data only
the other version can hold is kept. A stash written by a release before v0.29 (it holds the earlier
`v1alpha2` shape) is ignored, not restored. Do not edit these annotations.

### Hardware

| v1alpha1                                           | v1alpha2                                                           |
| -------------------------------------------------- | ------------------------------------------------------------------ |
| `interfaces[]` (keyed by `dhcp.mac`)               | `networkInterfaces` (map keyed by MAC, lower case)                 |
| `dhcp.ip` `address`, `netmask`, `gateway`          | `ipam.ipv4` (or `ipam.ipv6`) `address`, `prefix` (an integer), `gateway` |
| `dhcp.hostname`, `vlan_id`                         | `ipam.hostname`, `ipam.vlanID` (an integer): one per interface, not per address family |
| `dhcp.name_servers`, `time_servers`, `classless_static_routes` | `ipam.ipv4` (or `ipv6`, by the family of each entry) `nameservers`, `ntpServers`, `classlessStaticRoutes` |
| `dhcp.domain_name`                                 | first entry of `ipam.ipv4.domainSearchList`                        |
| `dhcp.lease_time`                                  | `dhcp.ipv4.leaseTimeSeconds` (IPv6: `dhcp.ipv6.validLifetimeSeconds`) |
| `dhcp.tftp_server_name`, `boot_file_name`          | `netboot.ipv4` `tftpServerName`, `bootFileName`                    |
| `dhcp.arch`                                        | `platform.arch`                                                    |
| `disableDhcp`                                      | `dhcp.ipv4.disabled` and `dhcp.ipv6.disabled`                      |
| `netboot.allowPXE`                                 | `netboot.disabled` (inverted; an unset `allowPXE` means disabled)  |
| `netboot.ipxe` `url`, `contents`, `binary`         | `netboot.ipxe` `url`, `script`, `binary`                           |
| `netboot.pxelinux`, `netboot.rpi`                  | `netboot.pxelinux`, `netboot.rpi` (`serialNum` is `serialNumber`)  |
| `netboot.osie` `baseURL` + `kernel`/`initrd`       | top-level `osie` `kernelURL`/`initrdURL` (see below)               |
| `netboot.osie.kernelParams`                        | `osie.kernelParams`                                                |
| `isoboot.sourceISO`                                | `osie.isoURL`                                                      |
| `metadata.instance.id`                             | `instance.lookupID`                                                |
| `metadata.instance.ssh_keys`                       | `instance.sshKeys` (a fork extension); the serial console uses them while `bmc.serialConsole.authorizedKeys` is empty |
| `metadata.osieFiles`                               | `osie.files`                                                       |
| `userData`, `vendorData`                           | `instance.userData`, `instance.vendorData`                         |
| `disks[].device`                                   | `storageDevices[].name` (`/dev/` is prefixed to a bare name)       |
| `references`                                       | `references` (without `namespace`: a reference is in the object's namespace) |
| `agentID`                                          | `agent.id`                                                         |
| `auto.enrollmentEnabled`                           | `workflows.enrollmentEnabled`                                      |
| `bmcRef` (a bmc `Machine`)                         | `bmc`, filled in from the Machine by translation                   |
| `dhcp.uefi` (any interface)                        | `platform.firmware` (`UEFI` or `BIOS`)                             |
| `status.attributes`                                | `status.attributes`                                                |

v1alpha1 configures the OSIE per interface, v1alpha2 per Hardware: the first interface that sets
it wins. A v1alpha1 `baseURL` with no `kernel` becomes `<baseURL>/vmlinuz-${arch}` (likewise
`initramfs-${arch}`), the names Smee uses by default; iPXE expands `${arch}`. A `kernel` with no
`baseURL` is a relative URL, which v1alpha2 does not accept (OSIE URLs must be absolute http or
https): it stays only in the v1alpha1 annotation.

`dhcp.uefi` and `platform.firmware` both say whether the Hardware boots with UEFI: v1alpha1 per
interface, v1alpha2 once, and unset means UEFI. A v1alpha1 Hardware with DHCP data and no
`dhcp.uefi` converts to `platform.firmware: BIOS`, as before (unless its architecture is arm, which
has no BIOS); a v1alpha1 client that changes `dhcp.uefi` changes `platform.firmware`. Rufio uses
the firmware to set boot devices to EFI or not.

Only in v1alpha1, kept in the annotation: values with no valid v1alpha2 form (interfaces without a
MAC, IP addresses without a prefix, gateways outside their subnet, hostnames as name servers or NTP
servers, VLANs beyond the first or outside 1 to 4094, relative or non-http(s) OSIE and ISO URLs,
invalid iPXE scripts or URLs, a Raspberry Pi serial that is not 8 or 16 hex digits, a half-set TFTP
server and boot file pair, cross-namespace references, unsupported architectures), `dhcp.iface_name`,
`netboot.allowWorkflow`, every other `metadata` field (facility, plan, operating system, storage, ...),
`tinkVersion`, `resources`, `status.state`. Smee used `metadata.facility.facility_code` for the
`facility` kernel argument; v1alpha2 has no facility.

Only in v1alpha2: a second address family per interface, DHCPv6 lifetimes, `netboot.ipv6`,
extra search domains, `bmc` (with `jobs`, `serialConsole` and `virtualMediaDevice`), `platform`,
`instance` `metaData` and `networkConfig`, `vars`, `workflows`, `status.conditions`.

### Workflow

A v1alpha1 Workflow runs a Template; a v1alpha2 Workflow runs a list of Tasks. A Workflow
created through v1alpha1 becomes a v1alpha2 Workflow with:

- the annotation `tinkerbell.org/v1alpha1-template: <template name>`,
- `vars` set to the v1alpha1 `hardwareMap` (`globals.templateMap` no longer exists),
- one `tasks` entry named `template`, holding `target.hardwareRef` and `boot` and no `taskRef`.

Such a Workflow runs in **v1alpha1 compatibility mode**, until it finishes: the Template is
rendered with the v1alpha1 template data (`.Hardware`, `.hardware` as the v1alpha1 Hardware, the
`hardwareMap` keys, `.references`, `.metadata_url`), exactly as before. Its status is written in
v1alpha2 form and reads back as v1alpha1 status. Upstream's Workflow spec is immutable, so the
engine no longer rewrites such a Workflow onto the Template's Tasks; Workflows that CAPT or you
create as `v1alpha2` Workflows with `taskRef`s run Tasks.

The Tink controller's metrics count these Workflows: `tinkerbell_compat_workflows{finished="false"}`
for those that have not finished and `{finished="true"}` for those that have. The Template CRD can
be removed once none has not started (see the removal gate below); a later release drops
compatibility mode itself, which needs both counts at zero.

Boot options map field for field (`toggleAllowNetboot` is `boot.netbootPolicy: EnabledDuringTask`;
boot mode `netboot`, `isoboot`, `customboot` is `boot.method`; `isoURL` is `boot.isoBoot.url`, and
an ISOBoot without a URL uses the Hardware's `osie.isoURL`). The status maps state by state:
`metadata.workflow.state` is the v1alpha1 `state`, `metadata.task` and `metadata.action` are
`currentState`, `renderedTasks` are `tasks`. The v1alpha1 view of a running Workflow shows an action
`RUNNING` as soon as the Agent has been served it. A v1alpha1 action `command` becomes `command`
(its first element) and `args` (the rest). The Tink Agent receives them as one list and passes
it to the container as its command, as before; the v1alpha2 meaning of `command` (overriding the
image's entrypoint) needs an Agent protocol change and is not implemented.

A Workflow's global timeout is `spec.timeoutSeconds`, measured from `status.startTime` (see
[Behavior that changes](#behavior-that-changes)). `spec.disabled` is the annotation
`tinkerbell.org/disabled`: its non-empty value is the reason, and a v1alpha1 client that sets
`disabled` sets it. A Workflow's spec cannot be edited after it is created.

### bmc Job

`tasks` become `operations`. A v1alpha2 operation does one thing, so a v1alpha1 action that sets
several fields becomes several operations, in the order Rufio applies them; the deprecated
`oneTimeBootDeviceAction` becomes a non-persistent `bootDevice`. A power action maps to `power`
(`on` to `On`, `off` to `Off`, `soft` to `GracefulShutdown`, `cycle` to `PowerCycle`, `reset` to
`ForceRestart`; `status` has no equivalent and is dropped). A boot device's `efiBoot` is its `mode`:
`true` is `UEFI` and `false` is `BIOS`; an unset `mode` follows the Hardware's `platform.firmware`,
else UEFI. `machineRef` is kept in the annotation `bmc.tinkerbell.org/machine: <namespace>/<name>`;
Rufio reads the BMC connection from that Machine for Jobs that have no `connection` or `hardwareRef`.

### bmc connection

A v1alpha1 Machine's `connection` and the connection of a Hardware's `spec.bmc` have the same fields
in `v1alpha2`:

| v1alpha1 Machine `connection`                  | v1alpha2 `Hardware.spec.bmc`                                       |
| ---------------------------------------------- | ------------------------------------------------------------------ |
| `host`                                         | `host`                                                             |
| `port`                                         | none: dropped (see below)                                          |
| `authSecretRef`                                | `credentialsSecretRef` (a Secret in the Hardware's namespace, keys `username` and `password` unless `usernameKey` and `passwordKey` say otherwise) |
| `insecureTLS: true`                            | `tls.verificationDisabled: true`                                   |
| `insecureTLS: false`                           | no `tls`: unset follows `--rufio-verify-bmc-tls` (see [BMC TLS](../rufio/BMC_TLS.md)) |
| `providerOptions.preferredOrder`               | `providerSelection: {policy: Prefer, providers: [...]}`            |
| `providerOptions.providers`                    | `providerSelection: {policy: Only, providers: [...]}`              |
| `providerOptions.ipmi` (`port`, `cipherSuite`) | `providerOptions.ipmiTool`                                         |
| `providerOptions.redfish`, `intelAMT`, `rpc`   | the same, with `redfish.disableEtagMatch` as `etagMatchDisabled`, and RPC HMAC secrets as `secretRefs` of `{name, key}` |
| `providerOptions.homeassistant`                | `providerOptions.homeAssistant`                                    |

Provider names are `Redfish` (bmclib's `gofish`), `IPMITool`, `IPMI`, `IntelAMT`, `Dell`,
`Supermicro`, `OpenBMC`, `ASRockRack`, `Lenovo`, `Compal`, `HomeAssistant` and `RPC`; a v1alpha1 `ipmi`
becomes both `IPMITool` and `IPMI`, under `Prefer` and under `Only` alike (so an `Only` selection
allows one provider more than the v1alpha1 list did).

### Fields that moved

Clients that wrote the `v1alpha2` shape of fork releases v0.27.x and v0.28.x (Terraform, scripts,
Flux or Argo manifests, `kubectl apply -f` files, Tasks and Workflows with template text) have to
write these paths now. The CRDs reject, or prune, the old ones. Template text written against the
old paths can be rewritten with `conversion.RewriteTemplatePaths` of the `api` module.

| Earlier `v1alpha2` (fork)                                   | Now                                                        |
| ----------------------------------------------------------- | ---------------------------------------------------------- |
| Hardware `spec.agentID`                                     | `spec.agent.id`                                            |
| Hardware `spec.arch`                                        | `spec.platform.arch` (`x86_64`, `aarch64`; `x86`, `i386`, `arm` omitted) |
| Hardware `spec.auto.enrollmentEnabled`                      | `spec.workflows.enrollmentEnabled`                         |
| Hardware `spec.bmc.bootMode`                                | `spec.platform.firmware`                                   |
| Hardware `spec.bmc.connection.host`, `credentialsRef`       | `spec.bmc.host`, `credentialsSecretRef` (same namespace)   |
| Hardware `spec.bmc.connection.port`                         | none (dropped)                                             |
| Hardware `spec.bmc.connection.insecureTLS`                  | `spec.bmc.tls.verificationDisabled`                        |
| Hardware `spec.bmc.connection.providerOptions.preferredOrder` | `spec.bmc.providerSelection` (`Prefer` or `Only`, with provider names `Redfish`, `IPMITool`, ...) |
| Hardware `...providerOptions.ipmi`, `homeassistant`         | `...providerOptions.ipmiTool`, `homeAssistant`             |
| Hardware `spec.instance.userdata`, `vendordata`, `metadata` | `spec.instance.userData`, `vendorData`, `metaData`         |
| Hardware `spec.instance.vars`                               | `spec.vars`                                                |
| Hardware `spec.instance.osie.*`                             | `spec.osie.*`                                              |
| Hardware interface `ipam.ipv4.hostname`, `ipam.ipv4.vlanID` (a string) | `ipam.hostname`, `ipam.vlanID` (an integer)    |
| Hardware interface `ipam.ipv4.prefix` (a string)            | `ipam.ipv4.prefix` (an integer)                            |
| Hardware interface `dhcp.ipv6.informationRefreshTime`, `preferredLifetime`, `validLifetime` | `...informationRefreshTimeSeconds`, `preferredLifetimeSeconds`, `validLifetimeSeconds` |
| Hardware interface `netboot.rpi.serialNum`                  | `netboot.rpi.serialNumber`                                 |
| Hardware `status.conditions` (`PowerState`, free-form)      | `metav1` conditions `Contactable`, `PoweredOn`, `Healthy`  |
| Workflow `spec.disabled`                                    | the annotation `tinkerbell.org/disabled` (non-empty reason) |
| Workflow `spec.globals.env`, `volumes`, `templateMap`       | `spec.env`, `volumes`, `vars`                              |
| Workflow task `agentID`                                     | `target.agentID`, with an entry in `spec.agents`           |
| Workflow task `hardware.hardwareRef`, `hardware.bootOptions` | `target.hardwareRef`, `boot`                              |
| Workflow task `extra.env`, `templateMap`, `volumes`         | `env`, `vars`, `volumes`                                   |
| Workflow `status.metadata`, `renderedTasks`                 | `status.tasks[]` (with `state` and `actions[]`) and the `Succeeded` condition |
| Workflow `status.globalTimeout`, `globalExecutionStop`      | `spec.timeoutSeconds`, `status.startTime`                  |
| Task text `.workflow.spec.globals.templateMap.x`            | `.workflow.spec.vars.x`                                    |
| Template text `.hardware.spec.arch`, `.hardware.spec.agentID`, `.hardware.spec.instance.userdata` | `.hardware.spec.platform.arch`, `.hardware.spec.agent.id`, `.hardware.spec.instance.userData` |
| Policy `spec.rules.workflowAutoCreation[]` (one rule, a list of patterns), `spec.rules.referenceAccess` | `spec.workflowAutoCreation.rules[]`: one named rule per pattern, with `priority` and one `attributesPattern`, and `spec.referenceAccess.rules[]`; see [Auto enrollment](../AUTO_ENROLLMENT.md) |
| Policy pattern `networkInterfaces.mac`, `cpu.processors`, `chassis.serial` | `networkInterfaces.ports.mac`, `cpu.sockets`, `chassis.serialNumber` (upstream's attribute names) |
| Job `spec.hardwareRef.namespace`, `operations[].powerAction` | `hardwareRef` by name only; `power: On\|Off\|GracefulShutdown\|PowerCycle\|ForceRestart` |

## Translated kinds

**Template to Task.** A Template's `data` is Go-templated YAML, so it can only be turned into
Tasks when its structure does not depend on the template: every `{{ }}` sits inside a string
value, with no `range`, `if`, `with`, `define`, `template` or `block` around tasks or actions,
and every variable it uses has a v1alpha2 equivalent. Such a Template becomes one Task per
template task, named `<template>-<task>`, owned by the Template. Otherwise the Template is
annotated `tinkerbell.org/v1alpha2-translation: <reason>` and an event says why; Workflows that
use it keep running in v1alpha1 compatibility mode.

**Workflows stay as created.** Upstream's Workflow spec is immutable, so the Workflow engine no longer
rewrites a Workflow created through v1alpha1 onto its Template's Tasks (earlier releases did, before the
Workflow started). Such a Workflow runs the Template in v1alpha1 compatibility mode until it finishes,
and a Template stays while a Workflow that has not started needs it. Clients that create `v1alpha2`
Workflows with `taskRef`s (CAPT does) are not affected.

**WorkflowRuleSet to Policy.** A rule set whose Template converts, and whose tasks all run on
the enrolling Agent (each task's worker is the rule set's `agentValue`), becomes a Policy of the
same name, owned by it, with one `workflowAutoCreation` rule running the Template's Tasks. The
rule's Workflows are created in the Policy's namespace, as v1alpha1 rule sets now do. A rule set
with a Policy enrolls Agents only through that Policy, so no Workflow is created twice. Other
rule sets are annotated `tinkerbell.org/v1alpha2-translation: <reason>` and keep enrolling as
before, creating Workflows that run in compatibility mode.

**bmc Machine to Hardware.** A Hardware whose `bmcRef` names a Machine gets
`spec.bmc` from it (host, credentials, TLS, provider selection and options; see
[bmc connection](#bmc-connection)), unless it already has one, and the annotation
`bmc.tinkerbell.org/machine: <namespace>/<name>`. A credentials Secret in another namespace than the
Hardware's cannot be named in `v1alpha2`, so such a Machine is not translated. The Machine's port
is not carried over (see [Behavior that changes](#behavior-that-changes)). While the
annotation is there, the connection follows the Machine and the Hardware's `status.conditions`
(`Contactable`, `PoweredOn`, `Healthy`) show the Machine's state: Rufio keeps polling the Machine and does
not poll the BMC a second time. A connection without the annotation is never changed; remove the
annotation to manage the connection on the Hardware. Hardware with its own connection is polled
by Rufio directly, which also collects its out-of-band inventory. Removing a translated connection
sets `spec.bmc` to nothing, which also drops the `jobs`, `serialConsole` and `virtualMediaDevice`
settings of that Hardware.

**bmc Jobs no longer create Tasks.** Rufio runs a Job's operations itself, in order, and records
progress in `status.completedOperations`; the conditions are the same as before (`Running`, then
`Completed` or `Failed`). A Job started by an older Rufio before the upgrade is taken over: its
completed Tasks count as done.

**bmc Tasks run as Jobs.** `v1alpha2` has no bmc Task. Rufio translates a Task into a `v1alpha2` Job
of the same name, with the Task's connection and its action's operations, which the Task controls;
the Task is annotated `bmc.tinkerbell.org/job` and follows the Job's status (`startTime`,
`completionTime`, `Completed` or `Failed`). The Job waits for the other Jobs of the BMC and obeys
`spec.bmc.jobs.disabled`, which a Task running on its own did not. Tasks that started before the
upgrade, Tasks an older Rufio created for a Job, and Tasks that do not translate (a `powerAction`
of `status`, a connection without a host, a Secret in another namespace) still run their action
themselves.

## Removing the v1alpha1-only CRDs

With `--enable-deprecated-crd-removal` (chart value `enableDeprecatedCRDRemoval`, off by default)
and `--enable-crd-migrations`, the startup migration also removes the CRDs of the kinds that only
exist in `v1alpha1`, once their objects have moved to `v1alpha2`. Deleting a CRD deletes all its
objects, so a CRD is only removed when nothing is lost or still needs it:

| CRD                               | Kept while                                                                                         |
| --------------------------------- | -------------------------------------------------------------------------------------------------- |
| `workflowrulesets.tinkerbell.org` | a rule set has no `Policy` translated from it                                                       |
| `templates.tinkerbell.org`        | the `WorkflowRuleSet` CRD exists; a Template has no `Task` translation (or not all its Tasks yet); a Workflow that has not started runs a Template in v1alpha1 compatibility mode |
| `machines.bmc.tinkerbell.org`     | a Machine is not translated into any Hardware; a Hardware refers to a Machine and has no connection yet; a Job that has not finished reads its connection from a Machine |
| `tasks.bmc.tinkerbell.org`        | a Task that runs its action itself has not finished; a Job that has not finished continues from the Tasks an older Rufio created |

A CRD that is kept is logged with the reasons (`keeping deprecated CRD`), and checked again the
next time Tinkerbell starts: the Tink controller and Rufio keep translating while it runs. Delete
or fix the objects named there to let it go.

Before deleting a CRD, Tinkerbell detaches what moved from it: it removes owner references to its
kind from the other Tinkerbell objects, so the garbage collector does not delete the Tasks of a
Template, the Policy of a rule set, or the Workflows a rule set created; and it removes the
`bmc.tinkerbell.org/machine` annotation from Hardware, whose translated connection becomes their
own, polled by Rufio directly. A removed CRD is not installed again. With the CRDs gone, the
controllers of those kinds do not run, Workflows still created through v1alpha1 fail with
`template not found`, and Hardware and Jobs need a BMC connection of their own.

Owner references in objects that are not Tinkerbell's are not touched. Move every client that
still creates or reads these kinds to `v1alpha2` before turning this on, and stop it, as objects it
creates between the check and the deletion are deleted with the CRD:

- Cluster API Provider Tinkerbell v0.9.1 and earlier can neither provision nor delete machines
  once the Template CRD is gone: they look for the machine's Template first and only treat "not
  found" as no Template. Even without that, CAPT needs a Template for a template that does not
  translate (it runs it in compatibility mode) and for a `templateRef`; before v0.9 it creates a
  Template for every machine.
- The BMC discovery controller creates bmc Machines.

## Behavior that changes

### Hardware and the BMC

Hardware created through `v1alpha1` is served as before, except:

- An interface without a `netboot` block got no DHCP reply at all; it now gets DHCP without
  netboot options.
- An interface with an IP address but no MAC cannot be found by its IP any more (v1alpha2
  identifies interfaces by MAC; the interface only survives in the conversion annotation).
- A non-contiguous `v1alpha1` netmask has no prefix form and is now an error.
- When interfaces set different OSIE settings, the first interface's apply to all of them.
- An OSIE `baseURL` with no path no longer takes the default OSIE URL's path, and Smee's
  configured default kernel and initrd names no longer apply to Hardware that names its OSIE
  base URL. Set `osie.kernelURL`/`initrdURL` explicitly if you relied on either.

Everywhere:

- **The top-level BMC connection `port` is dropped** (D17). Rufio and SecondStar never read it, only
  the providers' own ports (`providerOptions.redfish.port`, `ipmiTool.port`, `intelAMT.port`), and
  upstream has no such field. A converted Hardware keeps no copy, and a v1alpha1 Machine keeps its own. SecondStar's IPMI port is `providerOptions.ipmiTool.port`,
  default 623.
- **`insecureTLS` is `tls.verificationDisabled`** (D1). `insecureTLS: false` or unset becomes no `tls`, and
  unset `tls` follows Rufio's `--rufio-verify-bmc-tls` flag, which is off by default: a BMC with a
  self-signed certificate keeps working after the upgrade. Only an explicit
  `verificationDisabled: false` forces verification whatever the flag says. See
  [BMC TLS](../rufio/BMC_TLS.md).
- **Firmware defaults to UEFI.** `platform.firmware` unset means UEFI (`bmc.bootMode`, which it replaces,
  defaulted to UEFI only on a Hardware that had a `spec.bmc`; an empty Hardware gave BIOS). A v1alpha1 Hardware with DHCP data and
  no `dhcp.uefi` is converted to `platform.firmware: BIOS`, so it keeps booting BIOS; a Hardware created
  as `v1alpha2` without `platform` now boots UEFI. A bmc Job's boot device with `efiBoot: false` is
  `BIOS`, and one with no mode follows the Hardware's firmware, else UEFI.
- **An unset DHCPv4 lease time is 7 days** (604800 seconds, upstream's default). It was 86400. Hardware
  that set a lease time keeps it.
- **Host name and VLAN are per interface** (`ipam.hostname`, `ipam.vlanID`), not per address family, so a
  DHCPv6 or Tootles request from the IPv6 address gets the interface's one name. DHCPv6 data carries them only when the interface has
  `ipam.ipv6`. Name server and NTP lists are one address family each: DHCPv4 option 42 no longer
  carries IPv6 NTP servers.
- **Cross-namespace references and Secrets are refused** (D3). A `credentialsSecretRef`, an HMAC Secret
  reference, a `hardwareRef` or `taskRef`, and a `references` entry name an object in the namespace
  of the object that holds the reference, and nothing else. A `v1alpha1` reference to another namespace
  is kept only in the conversion annotation, and a bmc Machine or Task whose Secret is in another
  namespace is not translated (see [Translated kinds](#translated-kinds)). A cluster-scoped object can no longer be a reference. `hardwareRef` and `taskRef` are names.
- **`spec.bmc.jobs.disabled: true` fails every bmc Job on that Hardware's BMC**, as upstream documents it:
  Jobs that refer to the Hardware and, in its namespace, Jobs that reach its BMC host through a
  connection of their own or a Machine (including the Jobs of bmc Tasks). A Job
  that has not started gets `Failed=True` and a Warning Event `JobsDisabled`, without contacting the
  BMC; a running Job stops before its next operation; either leaves the per-BMC queue. It used to disable only Rufio's
  reboot Jobs. Rufio reads the Hardware once per reconcile, so a change takes effect at the next one.
- **Hardware conditions are `metav1` conditions**: `Contactable` (reasons `Reachable`, `Unreachable`,
  `Unknown`), `PoweredOn` (`On`, `Off`, `Unknown`) and `Healthy` (`ComponentsHealthy`, `ComponentWarning`,
  `ComponentCritical`). The old `PowerState` condition is gone. See [Rufio](../rufio/README.md).
- Tootles serves one host name per interface; v1alpha2 has no equivalent of `public-ipv4`, `plan`,
  `facility`, `tags`, `iqn` or `operating-system`.
- A `v1alpha2` Hardware's Raspberry Pi serial (`netboot.rpi.serialNumber`) is 8 or 16 lower-case hex
  digits.

### Workflows

- **`spec.disabled` is the annotation `tinkerbell.org/disabled`.** Its value is the reason, and it
  holds a Workflow only when it is not empty. A v1alpha1 client that sets `disabled` still sets
  it. A Workflow's spec cannot be edited after it is created. A hand-set empty annotation shows as disabled in the v1alpha1 view
  but holds nothing.
- **`spec.workflows.disabled: true` on a Hardware holds every Workflow that references it**
  (`spec.tasks[].target.hardwareRef`) and has not started, boot operations included, as upstream
  documents it. The Workflow shows the `Disabled` condition naming the Hardware, and starts when the
  flag is cleared. A started Workflow is not interrupted. When both apply, the
  `tinkerbell.org/disabled` annotation's reason is shown.
- **The Workflow's global timeout runs from `status.startTime`**, the first boot operation or the
  Agent's pickup, so the time the boot takes counts against it; it used to start with the first action.
  A timeout of 0 or unset means no deadline (a compat Template's `global_timeout: 0` used
  to time out at once; it is kept in the annotation `tinkerbell.org/v1alpha1-global-timeout`).
  While a Workflow cannot render, the clock runs from its creation.
- **Rendering failures are retried** (D11): the condition `TemplateRenderedSuccess` is False with the error,
  the Tasks stay `Pending`, and rendering is retried every 10 seconds; the failure becomes final only when the
  Workflow times out. A Task that sets `namespaces.mount`, `namespaces.ipc` or `privilegedModeDisabled`
  is not retried: it fails with `RenderFailed`, since the Agent does not support them (D13).
  A Task that renders no Actions succeeds at once and skips its boot.
- **Task `vars` overlay the Workflow's `vars`** while that task renders (D10); see [templating](templating.md).
- **Policy and RuleSet selection** follows [Auto enrollment](../AUTO_ENROLLMENT.md): highest priority,
  then namespace and name, with most matched patterns deciding only among WorkflowRuleSets. A Policy
  rule matches the Agent's attributes in upstream's shape (`networkInterfaces.ports.mac`).
- **Agents without Hardware** are listed in `spec.agents` with `authentication: {enrollment: {}}`, and
  tasks target them with `target.agentID` (D8). A task that names an Agent other than its Hardware's
  runs on the Hardware's Agent (D9); CAPT patches the Hardware's `agent.id` instead of overriding it per task.
- **The v1alpha1 view shows an action `RUNNING` as soon as it has been served**, and `SUCCESS` (not `POST`)
  after the last action of a Workflow without post-boot operations. Serving an Action writes the
  Workflow's status every time, re-serves included (one status write per poll).
- Workflow states are the `Succeeded` condition (`Unknown` with reason `Pending` or `Running`, `True`, or
  `False` with reason `TimedOut`, `BootFailed`, `RenderFailed` or `ActionFailed`) and, per task, `Pending`,
  `Preparing`, `WaitingForAgent`, `Running`, `Finishing`, `Succeeded`, `Failed`. A timeout shows as `Failed`
  with reason `TimedOut`. The UI shows these.
- `renderPolicy: OnCheckIn` is implemented: the Task's actions are rendered when its Agent checks in.

## Workflow engine notes

- When a task's last action succeeds, the Workflow moves to the next task's Agent right away, so a
  v1alpha1 client sees `currentState.agentID` equal to `status.agentID`.
- A deprecated v1alpha1 action `pid` reads back as `namespaces.pid`; the Agent gets the same value.
- Choices for native v1alpha2 Workflows, where upstream's documentation leaves room: a Workflow may only
  use Hardware in its own namespace; a task's `.hardware` is the Hardware its `target` names, and a task
  that targets an Agent only has none; a task whose actions are all skipped (`if`) counts as done.
- The boot Jobs of a Workflow are owned by it and labelled `tink-controller-auto-created`: netboot is
  Off, bootDevice PXE (with the mode), On; isoboot is Off, virtualMedia Ejected, Inserted (`isoBoot.url`,
  else `osie.isoURL`), bootDevice CDROM, On, then an eject Job; customboot runs its `preOperations` and
  `postOperations`, with an unset boot mode filled from the Hardware.
- One Workflow at a time runs on a Hardware. A Workflow has started when `status.startTime` is set, and
  finished when its `Succeeded` condition is `True` or `False`. A Workflow that has started and not
  finished always holds its Hardware, whatever its age or its `tinkerbell.org/disabled` annotation, until it
  finishes or is deleted. Workflows that have not started queue by creation time, then name: a new
  Workflow whose tasks target (`spec.tasks[].target.hardwareRef`) a Hardware that a started Workflow, or
  an older enabled one, also targets waits, untouched: its boot options are not run, so a machine is not
  rebooted mid-install. An older Workflow that is disabled by the annotation, or cannot render (its
  `TemplateRenderedSuccess` condition is False, for example for a Task that does not exist yet) does not
  hold the Hardware. While it waits the Workflow shows a `Queued` condition with reason
  `WaitingForWorkflow` whose message names the Workflow it waits for. When it starts the condition becomes
  False with reason `Started`. A Workflow that targets several Hardware waits for any of them. A Workflow
  that never finishes keeps the later ones queued: delete it to release the queue. The Tink server serves a
  Running Workflow first and otherwise the oldest Pending one, and auto enrollment does not create a
  Workflow for a Hardware that has one that has not finished. Workflows that name only an `agentID`,
  and v1alpha1 Workflows still run in compatibility mode, are not queued by Hardware.

Tootles also serves the cloud-init NoCloud datasource now (`/nocloud/...`), from the Hardware's
`instance` `metaData`, `userData`, `vendorData` and `networkConfig`. Without `networkConfig`, it
builds the network-config from the static addresses of `networkInterfaces`, Hardware created
through v1alpha1 included; see [Ports and endpoints](../PORTS_AND_ENDPOINTS.md).

## Changes to v1alpha2 made here

The fork's `api/v1alpha2` is upstream's, with a short list of extensions; see
[FORK_EXTENSIONS.md](FORK_EXTENSIONS.md). The `api/v1alpha2/tinkerbell/inventory` package is a type-alias
shim for one release, and goes in the release after.
