# Adopting upstream's v1alpha2 types (merge 2 of the 2026-12 upstream sync)

Status: proposed, 2026-12-03. Implementation plan:
`docs/superpowers/plans/2026-12-03-adopt-upstream-v1alpha2.md`.

## Context

- **Merge 1** (5c9ee971 on `upstream-sync-2026-12`) brought in upstream main up to 6c3cb63c: everything before
  PR #797.
- **Merge 2** brings in the rest of upstream main (39b5624f):
  - #797 (cc65dcfa), "Rework the v1alpha2 API types";
  - a bmclib bump (bc66972f);
  - Rufio `providerOptions.providers` (#1229, 39b5624f).

#797 reshapes Hardware, Workflow, Task, Policy and bmc Job "before any component implements them". Upstream has no
runtime for the new shape. The fork already runs a complete runtime on the earlier shape:
- v1alpha2 is the storage version;
- a conversion webhook keeps v1alpha1 served;
- Rufio, tink, smee, tootles, secondstar and the UI read v1alpha2.

Adopting #797 therefore means re-porting that runtime, migrating the objects stored in live clusters, and porting
CAPT.

Two read-only analyses (archived next to this file) cover every field and every consumer, with envtest evidence:

- `hardware-bmc-report.md`: Hardware and bmc Job. Feature table, fork-only capabilities, path-by-path mapping
  (section 3), consumer impact (section 4), validation risks (section 5), storage migration (section 6).
- `workflow-task-policy-report.md`: Workflow, Task and Policy. Feature table and proposals P1-P8 (section 1),
  path-by-path mapping (section 2), consumer impact (section 3), validation risks (section 4), migration (section 5).

Those reports are the field-level specification. This document records the decisions taken on their open
questions; where a report offers alternatives, the decision here wins.

## Goal

The fork's `api/v1alpha2` is upstream's `api/v1alpha2` plus a short, named list of fork extensions. The fork's
runtime implements upstream's documented semantics. Live clusters move to the new shape at the first start of the
new release, without losing data, and with in-flight Workflows continuing.

## Decisions

| # | Question | Decision | Why |
|---|---|---|---|
| D1 | Unset `bmc.tls`: verify with system CAs (upstream doc) or follow `--rufio-verify-bmc-tls`? | Follow the flag (default off). An explicit `verificationDisabled: false` forces verification. `caBundleConfigMapRef` is implemented. The fork changes the doc comment. | Migrated BMCs with self-signed certificates keep working. API_STYLE_GUIDE rule 9 allows "unset inherits a global setting". |
| D2 | `instance.sshKeys` | Keep as a fork extension (`+listType=set`, MaxItems 32, item length 1..16384). Secondstar reads `bmc.serialConsole.authorizedKeys` first, then `sshKeys`. | Tootles NoCloud `public-keys` and secondstar use it, and upstream has no replacement. |
| D3 | Lossy mappings (cross-namespace refs or credentials, unmappable values) | The migration fails loudly and lists every such object. `--migration-allow-lossy` proceeds: it annotates `tinkerbell.org/migration-dropped` with the dropped paths (names only) and emits a Warning Event. | Silently pruning `bmc.connection` would make every BMC unreachable. |
| D4 | `api/v1alpha2/tinkerbell/inventory` package | Keep it as a type-alias shim for one release. Remove it in the next. | External importers keep compiling for one release. |
| D5 | Release shape | One release. At startup, `MigrateAndReady` applies bridge CRDs, migrates, then applies strict CRDs, all before any controller starts. Upgrades require `replicas: 1` and the chart's existing `maxSurge: 0`. A backup Secret per object is written before any rewrite. Rollback means restoring the backup and the previous release. | The fork already documents "no rollback after upgrade" for v0.26. A long-lived bridge doubles the runtime's work. |
| D6 | Hardware condition vocabulary (metav1.Condition) | `Contactable` (reasons Reachable, Unreachable, Unknown), `PoweredOn` (On, Off, Unknown), `Healthy` (ComponentsHealthy, ComponentWarning, ComponentCritical; absent when the BMC reports none). | No external consumer reads Hardware conditions (checked: CAPT reads none); the UI is ported. |
| D7 | Combined Hardware CRD is 266 KB, over the 256 KiB client-side apply limit | Trim with `script/crdtrim` until it is under 256 KiB (drop descriptions from the v1alpha1 view first). A test asserts the size. | `kubectl apply` of the CRDs keeps working. |
| D8 | Agents without Hardware (Policy auto-enrollment, administrative Agents) | P1. `WorkflowAgentAuthentication` gets an optional `enrollment` member next to an optional `wireguard`, with CEL "exactly one". Only `enrollment` may be written by a Policy. | Keeps a capability the fork ships without weakening upstream's WireGuard form. |
| D9 | CAPT per-task agent override (`lookupID` differs from the Hardware's agent) | Not added. A Hardware target always runs on `Hardware.spec.agent.id`. CAPT patches the Hardware's agent ID instead. | Upstream's XOR target is deliberate. P2 rejected. |
| D10 | Task-level `vars` visibility | For Workflow Task *i*, `.workflow.spec.vars` = Workflow vars overlaid by task *i*'s vars (same rule as env). Documented in templating.md. | Otherwise a Workflow Task's vars cannot be addressed from a Task template. |
| D11 | Render failure | Retryable: condition `TemplateRenderedSuccess=False` (kept as an extra condition type), Task stays Pending, the error is in its message. Becomes terminal only on the Workflow timeout. | CAPT reads the condition, and the fork treats a missing reference as transient. |
| D12 | Policy event and selection | Policies match upstream's `Attributes` shape (built by `inBandAttributesFromAgent`). v1alpha1 RuleSets keep the legacy `pkg/data` event and "most patterns matched wins". Selection: highest priority first (RuleSets have priority 0), then namespace, Policy and rule name. Among RuleSets of equal priority, more matched patterns wins. | Upstream's rule for Policies; the v1alpha1 contract for RuleSets. |
| D13 | Action `namespaces.mount`/`ipc`, `privilegedModeDisabled` | Rejected at render with `RenderFailed` and a message naming the field, until the agent supports them. They remain in the API. | Silently ignoring a security-relevant field is wrong, and extending the proto and three runtimes is a separate feature. |
| D14 | CAPT API coupling | CAPT gets its own copies of the task and boot types it embeds in `TinkerbellMachine` (`spec.tasks[]`). It converts them to Tinkerbell types when it creates objects. | CAPT's API stops changing whenever Tinkerbell's does. CAPT is ported in its own plan, written once the Tinkerbell API is final. |
| D15 | `rewriteToTasks` (spec update after create) versus upstream's immutable spec | Dropped. Workflows created through v1alpha1 run in compat mode until they finish. The Template CRD stays while any compat Workflow has not finished. | It is the least deviation from upstream. CAPT already creates native Workflows. |
| D16 | `renderPolicy: OnCheckIn` | Implemented. Status tasks exist from creation with state Pending and no actions; actions are rendered when the Agent checks in. | It is upstream API with defined semantics. |
| D17 | `bmc.connection.port` (top-level, never read by Rufio) | Dropped. The migration moves it into the provider's own port field when exactly one provider with a port field is named; otherwise it reports the port as a lossy value (D3). | It duplicates provider ports. |
| D18 | Fork deltas kept on upstream's types | Action `command` pattern `^\S+$` (translated Templates use `sh`); retry semantics (N and 1 both mean one run); `.metadata_url` template datum; `TemplateRenderedSuccess` condition; `tinkerbell.org/v1alpha1-template` and `bmc.tinkerbell.org/machine` annotations; `instance.sshKeys` (D2); `authentication.enrollment` (D8); the TLS doc line (D1). | Every other deviation from upstream's types is a bug. |

## Storage migration (summary; details in both reports, sections 6 and 5)

Inside `crd.Tinkerbell.MigrateAndReady`, after the existing `MigrateStorage`, and before any controller or server
starts (the pod is not ready until it finishes). Each step is skipped when the CRD carries the annotation
`tinkerbell.org/storage-schema: "2"`.

1. **Back up.** One Secret per object, `tinkerbell-migration-backup-<uid>`, in the object's namespace, holding the
   stored JSON. Labelled `tinkerbell.org/migration-backup=2`.
2. **Bridge CRDs** for Hardware, Workflow, Task, Policy and bmc Job: the v1alpha2 `spec` and `status` are
   schemaless (`type: object`, `x-kubernetes-preserve-unknown-fields: true`); the v1alpha1 view and the conversion
   webhook entry are unchanged.
3. **Migrate** in the order Tasks, Policies, Hardware, Workflows, Jobs, with the dynamic client:
   - decode each object with frozen copies of the fork's current types (`crd/internal/legacy`);
   - convert it with `api/conversion` migration functions;
   - `Update`, then `UpdateStatus`, with field manager `tinkerbell-storage-migration`, retrying on conflict, in
     pages of 250;
   - stamp the annotation `tinkerbell.org/api-shape: "2"`.
   Finished Jobs are deleted rather than rewritten. Objects that cannot be mapped follow D3: the step fails and
   lists them, or, with the flag, they are annotated.
   Also in this pass:
   - Task, Workflow and Policy template text is rewritten to the new paths;
   - the v1alpha1 stash annotations are re-hashed and version-tagged.
4. **Strict CRDs.** Applied only when every object carries the shape annotation. Then the CRDs are annotated
   `tinkerbell.org/storage-schema: "2"`.

In-flight Workflows keep:
- their task and action ULIDs, and their agent IDs;
- `startTime`, so the deadline is unchanged;
- their bmc Job names in `tasks[].boot.jobs`.

While the pod is not ready, agents retry their reports and running containers keep running. The server answers
reports for not-yet-ready state with `Unavailable`.

Upgrade procedure, added to MIGRATION.md:
1. Scale CAPT and other Hardware writers to 0. CAPT older than the matching release writes the old shape, which
   the strict CRD rejects.
2. Upgrade Tinkerbell with 1 replica.
3. Upgrade CAPT to the release built on the new api module.
4. Force one server-side-apply reconcile in Flux or Argo, which otherwise conflicts with
   `tinkerbell-storage-migration` on migrated fields.

## Out of scope

- The CAPT port itself: a separate plan, gated on this plan's api module tag.
- Agent support for the `mount` and `ipc` namespaces and for `privilegedModeDisabled` (D13).
- Policy `referenceAccess` enforcement. The migration carries the data, and the backend's flag rules stay the
  enforcement.
