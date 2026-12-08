# Fork extensions to the v1alpha2 API

The fork's `api/v1alpha2` is upstream's `api/v1alpha2` (Tinkerbell PR #797, taken at upstream commit a6e26721) plus the
deltas below, and nothing else. Every other difference from upstream is a bug. Each delta carries a `// Fork:` comment in
the Go source, so `grep -rn "Fork:" api/v1alpha2` lists them. The decision numbers (D1-D23) refer to
`docs/superpowers/specs/2026-12-03-upstream-v1alpha2/design.md`. A delta stays until upstream takes an equivalent.

## Schema

**Action `command` pattern** (`Action.Command`, D18). Upstream accepts only an absolute path (`^(/[^/ ]*)+$`). The fork
accepts any value without whitespace (`^\S+$`): v1alpha1 Templates name programs such as `sh`, resolved through the image's
PATH as Docker does, and the translation of a Template must not fail on them. The pattern applies to
`status.tasks[].actions[].command` too, which has the same Go type, so a rendered Action that violates it cannot block the
status write.

**Action retries** (`Action.Retries`, D18). Documentation only. In the fork, zero and one both mean the Action is run once,
which is how v1alpha1 Workflows ran it; upstream's text says zero means no retries. The fork's runtime keeps its behaviour.

**`instance.sshKeys`** (`Instance.SSHKeys`, D2). A set of at most 32 public SSH keys, each 1 to 16384 characters, the same
bounds as `bmc.serialConsole.authorizedKeys`. Tootles serves them as the NoCloud `public-keys`, and the serial console
proxy (secondstar) reads `bmc.serialConsole.authorizedKeys` first and falls back to them. Upstream has no replacement.

**`authentication.enrollment`** (`WorkflowAgentAuthentication.Enrollment`, `WorkflowAgentEnrollment`, D8). A Workflow-scoped
Agent is authenticated by exactly one of `wireguard` and `enrollment`, enforced by the CEL rule
`has(self.wireguard) != has(self.enrollment)`. `enrollment: {}` means the Agent identified itself with its `id` to the Tink
server when it enrolled, and has no key. It is the only form a Policy may write, so that an Agent that has no Hardware can
still be given Workflows by auto-enrollment. `wireguard` is unchanged, only optional.

**`intelAMT.pinnedCertSHA256`** (`bmc.IntelAMTOptions.PinnedCertSHA256`, D20). The hex SHA-256 fingerprint of the Intel AMT
device's DER certificate, colons allowed. AMT devices present self-signed certificates that no CA verifies, so a pin is the
only way to authenticate one; `tls.caBundleConfigMapRef` does not replace it. With the pin set the connection fails unless
the device presents that certificate, and Intel AMT is used even when Rufio verifies BMC certificates. The CEL rule
`!has(self.pinnedCertSHA256) || (has(self.hostScheme) && self.hostScheme == 'https')` requires `hostScheme: https`, because
a pin is only checked on a TLS connection. Open: whether `tls.verificationDisabled: true` also turns the pin off.

## Meaning of an existing field

**Unset `bmc.tls`** (`bmc.Connection.TLS`, `bmc.TLS.VerificationDisabled`, D1). Upstream's unset `tls` verifies the
certificate against the system CAs. In the fork, unset follows Rufio's `--rufio-verify-bmc-tls` flag, which defaults to not
verifying, so a migrated BMC with a self-signed certificate keeps working. An explicit `verificationDisabled: false` forces
verification whatever the flag says. `caBundleConfigMapRef` is implemented, and with `verificationDisabled` unset it implies
verification even with the flag off; Rufio adds the bundle to the system CAs and the `--rufio-bmc-ca-file` ones, where the
type's documentation says "instead of the system's trusted CAs". Only the documentation differs; the schema is upstream's.

## Conditions (no schema change)

These are `metav1.Condition` types and reasons, so the CRDs are upstream's. They are constants in the Go package so that
writers and readers share the names.

**`TemplateRenderedSuccess`** (`tinkerbell.TemplateRenderedSuccess`, D11, D18). A Workflow condition that is False, with the
error as its message, while a Workflow Task cannot render: a Task, Hardware or reference it needs is missing, or its template
fails. The Task stays Pending and rendering is retried. The failure becomes final only when the Workflow times out. CAPT reads
this condition, and the fork treats a missing reference as transient.

**Hardware conditions** (`tinkerbell.HardwareConditionContactable`, `HardwareConditionPoweredOn`, `HardwareConditionHealthy`
and the `HardwareReason*` constants, D6). Written by Rufio from the BMC. `Contactable` is True, False or Unknown with reasons
`Reachable`, `Unreachable`, `Unknown`. `PoweredOn` has reasons `On`, `Off`, `Unknown`. `Healthy` has reasons
`ComponentsHealthy`, `ComponentWarning`, `ComponentCritical`, and is absent when the BMC reports no component health. When
the BMC is unreachable and a `Healthy` condition exists, Rufio sets it to `Unknown` with reason `Unknown` and a message that
starts with `BMCUnreachable:` (D6 names no reason for it), and removes it when there was none.

**Job `Queued`** (`bmc.ConditionTypeQueued`, D21). A bmc Job condition that is True while the Job has not started because
another Job of the same BMC is ahead of it, with a message naming that Job, and False once it started. Job conditions keep
upstream's `bmc.Condition` type.

**Workflow `Queued`** (`tinkerbell.Queued`, `QueuedReasonWaitingForWorkflow`, `QueuedReasonStarted`, D21, D22). A Workflow
condition that is True, with reason `WaitingForWorkflow` and a message naming the Workflow ahead, while the Workflow waits,
before it touches anything, for an older Workflow of the same Hardware to finish. It is False with reason `Started` once the
Workflow no longer waits, and absent on a Workflow that never queued.

## Not in the schema

**`.metadata_url` template datum** (D18). Task templates can read `.metadata_url`, the base URL of the Tootles metadata
service (`--tink-controller-metadata-url`, or derived from the public IP and the HTTP port when Tootles is enabled). Using it
is an error when the controller does not know the URL. See `templating.md`.

**Annotations** (D18). `tinkerbell.org/v1alpha1-template` on a Workflow marks one created from a v1alpha1 Template, which runs
in v1alpha1 compatibility mode until it finishes. `bmc.tinkerbell.org/machine` on a Job names the v1alpha1 Machine whose
connection it uses, so that Rufio, whichever API version it reads, uses the same BMC. `bmc.tinkerbell.org/job` on a v1alpha1
bmc Task names the v1alpha2 Job Rufio translated it into. All are constants in `api/conversion`.

**`inventory` package** (D4). The attribute types moved into package `tinkerbell` with upstream's Hardware rework.
`api/v1alpha2/tinkerbell/inventory` aliases them for one release, so external importers keep compiling, and is removed in the
release after. `Attributes.PruneEmpty` (`prune.go`) and the hand-written `HardwareApplyConfiguration`
(`hardware_applyconfiguration.go`, server-side apply of `status.attributes`) are the fork's and are not in upstream's v1alpha2.

## Not carried

**`bmcReset`** (D19). The fork's Job operation `{type: Warm|Cold}` is dropped. Upstream's `power` values all act on the host.
A misbehaving BMC is recovered at its PDU outlet.
