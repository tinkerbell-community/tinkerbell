# Adopt Upstream's v1alpha2 Types (Merge 2) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Merge upstream main 39b5624f (PR #797's v1alpha2 rework, #1239, #1229) into `upstream-sync-2026-12`. Port the fork's runtime onto upstream's v1alpha2 types and migrate stored objects in place at startup.

**Architecture:** The work happens as a series of commits on a port branch, `v1alpha2-upstream-port`.
- Task 2 swaps in upstream's types. Packages outside the API stop compiling until Tasks 6-12 port them, so each task verifies only its own packages.
- The storage migration decodes stored JSON with frozen copies of today's types and converts it with pure functions. It runs inside `crd.Tinkerbell.MigrateAndReady`: bridge CRDs, then the rewrite, then strict CRDs.
- Task 15 records the result as the merge commit of `upstream/main` on `upstream-sync-2026-12`, with a tree identical to the port branch tip. Bisect stays green, and the port branch stays as the review record.

**Tech Stack:** Go 1.26.8, controller-gen (`go tool -n controller-gen`, run via `go generate ./cmd/tinkerbell`), k8s client-go 0.37 (root module) and 0.35.3 (api module), envtest 1.37, golangci-lint 2.15.0, helm + helm-unittest 1.2.1, kind for e2e.

**Spec:** `docs/superpowers/specs/2026-12-03-upstream-v1alpha2/design.md`. Its decisions D1-D23 win over the reports. The field-level specification is in the same directory:
- `hardware-bmc-report.md`, cited below as **HW §n**;
- `workflow-task-policy-report.md`, cited below as **WF §n**.

## Global Constraints

- Upstream's `api/v1alpha2` is taken verbatim. The fork deltas are exactly the D18 list in design.md, and each one carries a `// Fork:` comment.
- `api/go.mod` stays on k8s.io/* v0.35.3, because CAPT uses controller-runtime 0.23.
- Every CRD installs on envtest 1.37 within the CEL cost budget. `crd/bases/tinkerbell.org_hardware.yaml` stays under 262144 bytes (D7).
- Code generation is `(cd cmd/tinkerbell && go generate .)`, then `golangci-lint fmt` on the `zz_generated.deepcopy.go` files, then `git checkout -- pkg/proto`. buf output differs only by formatting; never commit it.
- Verify with `KUBEBUILDER_ASSETS=$HOME/.local/share/kubebuilder-envtest/k8s/1.37.0-linux-amd64`.
- Lint must report `golangci-lint run ./...` 0 issues in the root and in `api/`.
- This clone has rerere enabled with autoupdate, so pass `-c rerere.enabled=false` to every merge and cherry-pick.
- Nothing is pushed, tagged or released by this plan.
- Migration field manager: `tinkerbell-storage-migration`.
- Annotations:
  - `tinkerbell.org/api-shape: "2"` on migrated objects;
  - `tinkerbell.org/storage-schema: "2"` on migrated CRDs;
  - `tinkerbell.org/migration-dropped` for lossy writes;
  - backup Secrets are named `tinkerbell-migration-backup-<uid>` and labelled `tinkerbell.org/migration-backup=2`.
- New flag: `--migration-allow-lossy` (env `TINKERBELL_MIGRATION_ALLOW_LOSSY`, chart `migration.allowLossy`, default false). It goes in `_env_renames.tpl` only if it is ever renamed.

## Review Focus

1. **A Workflow running on an Agent during the upgrade.** The Agent's next `ReportActionStatus` carries the old task and action ULIDs, and it must update the migrated action and advance the Workflow. Test: Task 5 `TestMigrateRunningWorkflowContinues`; Task 14, e2e step 3.
2. **A BMC with a self-signed certificate, `insecureTLS: false`, flag off.** After migration it has no `tls` and must still connect without verification. Test: Task 9 `TestUnsetTLSFollowsVerifyFlag`.
3. **User Task text naming old paths** (`.workflow.spec.globals.templateMap.x`, `.hardware.spec.arch`, `.hardware.spec.instance.userdata`). The migration must rewrite it; otherwise the next Workflow fails to render. Test: Task 4 `TestRewriteTemplatePaths`; Task 5 asserts a stored Task's text was rewritten.
4. **A v1alpha1 client writes after migration over a fork-shape stash.** Example: bmc-discovery updates a v1alpha1 Hardware whose `conversion.tinkerbell.org/v1alpha2` annotation holds old-shape JSON. The stale stash must be ignored, not restored. Test: Task 3 `TestStaleStashIgnored`.
5. **Partially migrated objects.** The pod must stay not-ready, and no typed List may run, until every object carries the shape annotation. Otherwise a string `prefix` makes the whole typed List fail. Test: Task 5 `TestMigrateAndReadyBlocksOnUnmigrated`.

---

### Task 1: Freeze today's v1alpha2 types for the migration decoder

**Files:**
- Create: `crd/internal/legacy/{tinkerbell.go,bmc.go,inventory.go,state.go}`. These are copies of `api/v1alpha2/tinkerbell/*.go`, `bmc/*.go` and `inventory/*.go` at 5c9ee971. Strip kubebuilder markers, deepcopy, `runtime.Object` methods and helpers. Keep the struct fields and JSON tags, and keep `State.UnmarshalJSON` with numeric decoding.
- Create: `crd/internal/legacy/legacy_test.go`, `crd/internal/legacy/testdata/*.json`

**Interfaces:**
- Produces: package `legacy` with types `Hardware`, `Workflow`, `Task`, `Policy`, `Job` (and nested types under the same names as today). Each has `Spec` and `Status`, plus `metav1.ObjectMeta` embedded with the `json:"metadata"` tag.

- [ ] **Step 1: Write `TestLegacyDecodesForkObjects`.** For each kind, randfill (the `sigs.k8s.io/randfill` setup in `api/typemeta_test.go`) 200 current-fork objects, `json.Marshal` each, unmarshal into the `legacy` type, marshal again and assert the two JSON documents are equal. Also write 7 hand-built fixtures to `testdata/` with a `-update` flag:
  - `hardware-bmc.json` (connection with port, insecureTLS, providerOptions; sshKeys; string prefix; vlanID);
  - `workflow-running.json` (metadata pointers mid-action, renderedTasks, bootOptions jobs);
  - `workflow-compat.json` (annotation `tinkerbell.org/v1alpha1-template`);
  - `workflow-numeric-state.json` (v0.27 integer states);
  - `task.json`;
  - `policy.json` (two OR patterns, `config.namespace`);
  - `job-inflight.json`.
- [ ] **Step 2:** `go test ./crd/internal/legacy/` fails (no package).
- [ ] **Step 3:** Copy and strip the types.
- [ ] **Step 4:** `go test ./crd/internal/legacy/ -update && go test ./crd/internal/legacy/` passes, and the fixtures exist.
- [ ] **Step 5:** Replace the randfill comparison with a fixture-only test (the current types disappear in Task 2), then commit: `crd: freeze the fork's v1alpha2 types for the storage migration`.

### Task 2: Take upstream's v1alpha2 types with the fork's deltas

**Files:**
- Replace with upstream/main's files, using `git checkout upstream/main -- <path>`:
  - `api/v1alpha2/`
  - `crd/crd_test.go`, `crd/provider_names_test.go`
  - `docs/API_STYLE_GUIDE.md`, `AGENTS.md`
  - `docs/technical/v1alpha2/{hardware,workflow,task,policy,job}.yaml`, `templating.md`
  - `Makefile` hunks for v1alpha2 only
- Modify (fork deltas, each marked `// Fork:`):
  - `api/v1alpha2/tinkerbell/hardware.go`: `Instance.SSHKeys` (D2); TLS doc line (D1); condition type and reason constants (D6).
  - `api/v1alpha2/tinkerbell/workflow.go`: `WorkflowAgentAuthentication.Enrollment *WorkflowAgentEnrollment`, with `Wireguard` made optional and CEL `has(self.wireguard) != has(self.enrollment)` (D8); the `TemplateRenderedSuccess` constant (D11).
  - `api/v1alpha2/tinkerbell/task.go`: command pattern `^\S+$`, and the retries doc "0 and 1 both mean one run" (D18).
- Create:
  - `api/v1alpha2/tinkerbell/inventory/alias.go` (D4: type aliases to the moved attribute types; see `evidence/harness-hwbmc/inventory-alias.go.txt`);
  - `api/v1alpha2/tinkerbell/prune.go` (`PruneEmpty`, moved from `inventory/prune.go` with its test);
  - `api/v1alpha2/tinkerbell/hardware_applyconfiguration.go` (re-typed);
  - `docs/technical/v1alpha2/FORK_EXTENSIONS.md` (the D18 list, with one paragraph of rationale each).
- Modify: `script/crdtrim` and `cmd/tinkerbell/main.go` go:generate lines (D7). Regenerate CRDs and deepcopy.
- Modify: `go.mod` and `go.sum`. Take #1239's bmclib version as the `require`. The fork replace already contains it (verified ancestor of bfc9f7c).
- Modify: `api/v1alpha1/bmc/machine.go` with #1229's `providerOptions.providers` (upstream 51f7fe2c); regenerate its deepcopy.
- Adapt: upstream's `crd/crd_test.go` (601 lines) and `provider_names_test.go` read `crd/bases/v1alpha{1,2}/`. Point them at the fork's merged `crd/bases/*.yaml`, selecting the version inside each CRD. Keep every upstream test case. The fork's own `crd_test.go` cases are kept alongside.

**Interfaces:**
- Produces: upstream's exported names (`Hardware`, `HardwareSpec.{Agent,Platform,BMC,Instance,OSIE,NetworkInterfaces,...}`, `Workflow`, `WorkflowTask`, `WorkflowTaskTarget`, `Boot`, `TaskInputs`, `WorkflowStatus.Tasks`, `bmc.Operation`, ...), plus:
  - `Instance.SSHKeys []string`
  - `WorkflowAgentAuthentication.Enrollment *WorkflowAgentEnrollment`
  - `const TemplateRenderedSuccess = "TemplateRenderedSuccess"`
  - `const HardwareConditionContactable, HardwareConditionPoweredOn, HardwareConditionHealthy` and their reason constants
  - `func (a *Attributes) PruneEmpty()`
  - `inventory.Attributes = tinkerbell.Attributes` (alias)

- [ ] **Step 1: Write the failing tests** in `crd/crd_test.go`, next to upstream's `TestCRDsPassAPIServerValidation`.
  - `TestHardwareCRDUnderApplyLimit`: `len(raw) < 262144` for `bases/tinkerbell.org_hardware.yaml`.
  - `TestForkDeltasValidate` (envtest; one sub-test per case):
    - a Task action with `command: sh` is accepted;
    - a Workflow agent with `authentication: {enrollment: {}}` is accepted;
    - both `wireguard` and `enrollment` are rejected;
    - `instance.sshKeys: [""]` is rejected.
- [ ] **Step 2:** Run `go test ./crd/ -run 'HardwareCRDUnderApplyLimit|ForkDeltasValidate'`. Expected: FAIL.
- [ ] **Step 3:** Check out upstream's files, apply the deltas, regenerate, and trim.
- [ ] **Step 4:** Run `(cd api && go build ./... && go vet ./... && go test ./...)` and `go test ./crd/ -run 'CRD|ForkDeltas'`. Expected: PASS. Expect `go build ./...` from the root to fail in the consumers; record the failing package list in the commit body.
- [ ] **Step 5:** Commit: `api: take upstream's v1alpha2 types (#797) with the fork's deltas`.

### Task 3: v1alpha1 ⇄ v1alpha2 conversion on the new types

**Files:**
- Modify: `api/conversion/{hardware.go,job.go,workflow.go,stash.go,template.go,translate.go}`. Follow the mapping tables in HW §3.1-3.5 and WF §2.1-2.6, with the provider names in HW §3.3.
- Test: the existing `api/conversion/*_test.go` files, re-fixtured. Keep their test names.

**Interfaces:**
- Produces, with signatures unchanged:
  - `HardwareToV1Alpha2`, `HardwareToV1Alpha1`, `JobToV1Alpha2`, `JobToV1Alpha1`, `WorkflowToV1Alpha2`, `WorkflowToV1Alpha1`
  - `ConvertTemplate`, `TemplateTasks`, `TemplateTaskNames`, `RewriteWorkflowToTasks` (used only before create: CAPT, D15)
  - `WorkflowRuleSetToPolicy` (one rule per OR pattern, priority 0, D12)
  - `MachineConnectionToV1Alpha2InNamespace`, which maps `gofish` to Redfish, provider order to `providerSelection{policy: Prefer}`, `providerOptions.providers` (#1229) to `Only`, and `insecureTLS` to `tls.verificationDisabled`
  - `SecureBootToV1Alpha2`
- Produces, renamed: `StateToV1Alpha1(v1alpha2.WorkflowTaskState) v1alpha1.WorkflowState`, `StateToV1Alpha2(v1alpha1.WorkflowState) v1alpha2.WorkflowTaskState`.
- Produces, new: `const StashSchema = "2"`. The stash JSON gains a `schema` field, and a stash without it is ignored.

- [ ] **Step 1: Write the failing tests.**
  - `TestStaleStashIgnored`: a v1alpha1 Hardware whose `conversion.tinkerbell.org/v1alpha2` annotation holds a fork-shape stash (fixture from Task 1) converts using only its v1alpha1 fields. Assert `dst.Spec.BMC == nil` when v1alpha1 has no BMC, and assert no error.
  - `TestMachineConnectionProviderSelection`, table-driven:
    - providers `[gofish, ipmitool]` → `{Prefer, [Redfish, IPMITool]}`;
    - `providerOptions.providers: [redfish]` → `{Only, [Redfish]}`;
    - `insecureTLS: true` → `tls.verificationDisabled: true`;
    - `insecureTLS: false` → `tls == nil`.
  - `TestWorkflowRuleSetToPolicySplitsOR`: two OR patterns become two rules named `<ruleset>-0` and `<ruleset>-1`, with priority 0.
- [ ] **Step 2:** Run `(cd api && go test ./conversion/)`. Expected: FAIL, compile errors first.
- [ ] **Step 3:** Port each file to the mapping tables. Where a fork value has no upstream equivalent, store it only in the v1alpha1 stash. Do not invent fields.
- [ ] **Step 4:** Run `(cd api && go test ./conversion/ && go vet ./...)`. Expected: PASS, including the fuzz round trips `TestHardwareRoundTripFuzz` and `TestWorkflowAndJobRoundTripFuzz`.
- [ ] **Step 5:** Commit: `conversion: convert v1alpha1 to upstream's v1alpha2 shape`.

### Task 4: Pure migration functions (legacy shape → upstream shape)

**Files:**
- Create: `crd/internal/migrate/{hardware.go,workflow.go,task.go,policy.go,job.go,templatepaths.go,lossy.go}` and tests.

**Interfaces:**
- Consumes: `legacy.*` (Task 1); `v1alpha2.*` and `bmc.*` (Task 2).
- Produces:
  - `type Lossy struct{ Path, Reason string }`
  - `func Hardware(in *legacy.Hardware) (*v1alpha2.Hardware, []Lossy, error)`
  - `func Workflow(in *legacy.Workflow) (*v1alpha2.Workflow, []Lossy, error)`: in-flight state per WF §5.3; IDs, agent IDs, `startTime` and Job names kept.
  - `func Task(in *legacy.Task) (*v1alpha2.Task, []Lossy, error)`
  - `func Policy(in *legacy.Policy) (*v1alpha2.Policy, []Lossy, error)`: one rule per OR pattern; `config.namespace` becomes Lossy unless it equals the Policy's own namespace.
  - `func Job(in *legacy.Job) (out *bmc.Job, drop bool, lossy []Lossy, err error)`: `drop` is true for finished Jobs.
  - `func RewriteTemplatePaths(text string) (string, []Lossy, error)`: the path tables in HW §3.6 and WF §2.3.
  - Every function that returns an object also rewrites the object's `conversion.tinkerbell.org/v1alpha1` stash into the Task 3 `StashSchema` form with a fresh hash.
  - A legacy Workflow task with both `agentID` and `hardware.hardwareRef`, where the agent differs from the Hardware's `agentID`, is `Lossy` (D9).

- [ ] **Step 1: Write the failing tests.**
  - `TestHardware`:
    - `hardware-bmc.json` → `bmc.host`;
    - port 623 with only an IPMI provider → no provider port, and no `Lossy` (D17, amended 2026-12-08);
    - `insecureTLS: true` → `tls.verificationDisabled: true`;
    - `prefix: "24"` → `24`; `vlanID: "110"` → `110`;
    - `sshKeys` copied to `bmc.serialConsole.authorizedKeys`;
    - a credentials namespace different from the object's → one `Lossy` (D3).
  - `TestWorkflowRunning`: `workflow-running.json` → task 0 `Succeeded`, task 1 `Running`, with the current action `Running` and its ULID equal to the fixture's `actionMetadata.id`. `tasks[1].boot.jobs` keeps the Job names. `status.startTime` equals `globalExecutionStop - globalTimeout`.
  - `TestWorkflowNumericState`: integer states decode and map exactly as their names do.
  - `TestWorkflowCompat`: the annotation is kept; the status tasks are the Template's tasks.
  - `TestPolicySplit`.
  - `TestJobFinishedDropped`.
  - `TestRewriteTemplatePaths`, table-driven:
    - `{{ .workflow.spec.globals.templateMap.x }}` → `{{ .workflow.spec.vars.x }}`;
    - `{{ .hardware.spec.arch }}` → `{{ .hardware.spec.platform.arch }}`;
    - `{{ index .hardware.spec.instance "userdata" }}`, a dynamic path → one `Lossy`.
  - `TestStashRehashed`: a migrated Hardware's v1alpha1 stash carries `schema: "2"`, and `HardwareToV1Alpha1` of the result equals the fixture's v1alpha1 view.
  - `TestWorkflowAgentOverrideLossy`.
- [ ] **Step 2:** Run `go test ./crd/internal/migrate/`. Expected: FAIL.
- [ ] **Step 3:** Implement the functions. They are pure: no client, no clock (pass `now` where needed).
- [ ] **Step 4:** Run `go test ./crd/internal/migrate/`. Expected: PASS.
- [ ] **Step 5:** Commit: `crd: migrate the fork's v1alpha2 objects to upstream's shape`.

### Task 5: Storage migration at startup (bridge → rewrite → strict)

**Files:**
- Create: `crd/shape.go` (`MigrateShape`), `crd/bridge.go` (bridge CRD from the strict CRD), `crd/backup.go`, `crd/shape_test.go` (envtest), `crd/testdata/legacy-crds/` (the five CRDs from `git show 5c9ee971:crd/bases/...`).
- Modify:
  - `crd/crd.go`: `MigrateAndReady` calls `MigrateShape` after `MigrateStorage` and drops the `NameWorkflowStates` call. Add an `AllowLossy bool` option, `WithLossyMigration()`.
  - `crd/deprecated.go`: `compat()` and `templateBlockers` use `status.startTime == nil` for "not started".
  - Delete `crd/states.go` and `crd/states_test.go`; `legacy.State` covers numeric states.
  - `cmd/tinkerbell/flag/global.go` and `cmd/tinkerbell/cmd.go`: the `--migration-allow-lossy` flag.

**Interfaces:**
- Consumes: Task 4 functions; Task 1 types.
- Produces:
  - `func (t Tinkerbell) MigrateShape(ctx context.Context) error`
  - `func bridgeCRD(strict *apiv1.CustomResourceDefinition) *apiv1.CustomResourceDefinition`: v1alpha2 `spec` and `status` become `{type: object, x-kubernetes-preserve-unknown-fields: true}`, and v1alpha1 is untouched.
  - `func ConfigOption WithLossyMigration()`

- [ ] **Step 1: Write the failing envtest tests.** Each installs the legacy CRDs from `testdata/legacy-crds`, creates the Task 1 fixtures, runs `NewTinkerbell(...).MigrateAndReady`, and asserts:
  - `TestMigrateShapeAllKinds`: every object carries `tinkerbell.org/api-shape: "2"` and decodes with the typed v1alpha2 client. Every CRD carries `tinkerbell.org/storage-schema: "2"` and is strict: a create with `spec.instance.userdata` is pruned. One backup Secret exists per object.
  - `TestMigrateRunningWorkflowContinues`: after migration, a `ReportActionStatus`-equivalent status update through `tink/server`'s handler (old task and action ULIDs) succeeds and advances the action.
  - `TestMigrateAndReadyBlocksOnUnmigrated`: a Hardware with a cross-namespace credentials ref makes `MigrateAndReady` return an error naming `ns/name` and `bmc.credentialsSecretRef.namespace`. The CRD stays the bridge. With `WithLossyMigration()` it succeeds and the object carries `tinkerbell.org/migration-dropped`.
  - `TestMigrateShapeIdempotent`: a second `MigrateAndReady` changes no `resourceVersion`.
  - `TestMigrateShapeRewritesTaskText`: a stored Task's action args using `.workflow.spec.globals.templateMap.x` now read `.workflow.spec.vars.x`.
- [ ] **Step 2:** Run `go test ./crd/ -run MigrateShape -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement the procedure, keeping the order from design.md:
  - back up;
  - apply the bridge CRDs;
  - migrate in pages of 250: Tasks, Policies, Hardware, Workflows, Jobs;
  - write each object with `Update`, then `UpdateStatus`, retrying on conflict;
  - apply strict CRDs only when nothing is blocked;
  - annotate the CRDs.
  Use only the dynamic client.
- [ ] **Step 4:** Run `go test ./crd/... -count=1`. Expected: PASS, including the existing `TestUpgradeFromV1Alpha1` and `TestRemoveDeprecated` re-fixtured.
- [ ] **Step 5:** Commit: `crd: move stored objects to upstream's v1alpha2 shape at startup`.

### Task 6: Backend (`pkg/backend/kube`, `file`, `noop`)

**Files:**
- Modify:
  - `pkg/backend/kube/{index.go,workflows.go,tasks.go,reference.go,render_store.go,render_v1alpha2.go,rendered.go,hardware.go,hardware_attributes.go,secondstar.go}`
  - `pkg/backend/file/hardware.go`
  - tests alongside

**Interfaces:**
- Produces, with existing method names kept:
  - index `WorkflowByAgentID`: first non-terminal `status.tasks[].agentID`, plus the Workflow-scoped `spec.agents[].id`;
  - index `HardwareByAgentID`: `spec.agent.id`;
  - `ResolveReferencesFor`: resolves in the source object's namespace and puts `reference.namespace` = the source namespace into the flag-rule Quamina event;
  - secondstar authorized keys: `bmc.serialConsole.authorizedKeys`, else `instance.sshKeys` (D2).

- [ ] **Step 1: Write the failing tests.**
  - `TestReferenceResolvesInSourceNamespace`: the flag rule `{"reference":{"namespace":["ns1"]}}` still matches a reference from an object in `ns1`.
  - `TestSecondstarKeysFallback`: serialConsole keys win, and `sshKeys` is used when serialConsole has none.
- [ ] **Step 2:** Run `go test ./pkg/backend/...`. Expected: FAIL.
- [ ] **Step 3:** Port to HW §4.1 and WF §3.1 (backend rows).
- [ ] **Step 4:** Run `go test ./pkg/backend/... && go vet ./pkg/backend/...`. Expected: PASS.
- [ ] **Step 5:** Commit: `backend: read upstream's v1alpha2 shape`.

### Task 7: Smee

**Files:**
- Modify: `smee/internal/dhcp/{conv.go,compat.go}`, `smee/internal/bootstrap/{config.go,handler.go}`, `smee/internal/ipxe/*`, `smee/internal/.../route_rpi.go`; tests alongside.

**Interfaces:**
- Consumes: Task 2 types; the Task 6 backend. The mapping is HW §4.1, smee row:
  - `platform.arch`;
  - top-level `osie`;
  - `*bool` disabled flags;
  - DHCPv6 renames;
  - `rpi.serialNumber`;
  - `IPConfig` with an int prefix;
  - per-interface VLAN;
  - lease default as upstream documents.

- [ ] **Step 1: Write the failing test.** `TestDHCPv4OfferFromUpstreamShape`: an offer built from `hardware-bmc.json` after `migrate.Hardware` has the same yiaddr, netmask, router, DNS, lease, VLAN option and bootfile as the offer the fork builds today. Capture today's offer as a golden file in this task's first step, from Task 1's fixture with the fork code at 5c9ee971.
- [ ] **Step 2:** Run `go test ./smee/...`. Expected: FAIL.
- [ ] **Step 3:** Port.
- [ ] **Step 4:** Run `go test ./smee/... && go vet ./smee/...`. Expected: PASS, with the golden file equal.
- [ ] **Step 5:** Commit: `smee: read upstream's v1alpha2 Hardware`.

### Task 8: Tootles and secondstar

**Files:**
- Modify: `tootles/internal/backend/backend.go`, `tootles/internal/.../networkconfig.go`, `tootles/internal/.../nocloud/*`, `tootles/tootles.go`; tests alongside.

- [ ] **Step 1: Write the failing test.** `TestNoCloudFromUpstreamShape`: for the Task 1 Hardware fixture, migrated, the `meta-data`, `user-data` and `network-config` match golden files captured from today's output. The network-config names the interface `eth<N>.<vlanID>`.
- [ ] **Step 2:** Run `go test ./tootles/...`. Expected: FAIL.
- [ ] **Step 3:** Port. `instance.userData` and `vendorData` are renamed; `public-keys` comes from `instance.sshKeys`.
- [ ] **Step 4:** Run `go test ./tootles/... && go vet ./tootles/...`. Expected: PASS.
- [ ] **Step 5:** Commit: `tootles: serve upstream's v1alpha2 Hardware`.

### Task 9: Rufio

**Files:**
- Modify: `rufio/internal/controller/{client.go,kube.go,operation.go,reboot.go,task.go,translate.go,hardware.go,health.go,inventory.go,job.go,machine.go,controller.go}`; tests alongside.

**Interfaces:**
- Consumes: Task 2 `bmc.Operation` and `Connection`; Task 3 `MachineConnectionToV1Alpha2InNamespace`.
- Produces:
  - `func newBMCClient(ctx, conn *bmc.Connection, creds, opts) (*bmclib.Client, error)`, which applies `providerSelection` (Prefer → `PreferProvider` order; Only → `bmclib.WithProviders`) and TLS (D1). Unset `tls` uses the `--rufio-verify-bmc-tls` flag. `caBundleConfigMapRef` is read from the connection's namespace and added to the pool.
  - Hardware conditions per D6.
  - `jobs.disabled` stops Rufio-created Jobs.
  - `virtualMediaDevice` chooses the device for ISO boot.

- [ ] **Step 1: Write the failing tests.**
  - `TestUnsetTLSFollowsVerifyFlag`: a self-signed httptest Redfish server; `tls` unset. With the flag off, it connects; with the flag on, it fails with x509; with `verificationDisabled: true`, it connects with either flag value.
  - `TestProviderSelectionOnly`: `Only[IPMITool]` registers only ipmitool, checked via bmclib `ProviderNames`.
  - `TestCABundleConfigMap`: the server verifies with the bundle and fails without it.
  - `TestHardwareConditionsVocabulary`: Contactable, PoweredOn and Healthy are written with the D6 reasons, and an absent health report leaves no Healthy condition.
  - `TestOperationVocabulary`: `Power: ForceRestart` and `BootDevice{name: PXE, override: Once, mode: UEFI}` reach the fake provider as bmclib's `reset`, `pxe`, `persistent=false` and `efi=true`.
- [ ] **Step 2:** Run `go test ./rufio/... -count=1`. Expected: FAIL.
- [ ] **Step 3:** Port per HW §2.4-2.6, §3.2-3.3 and §4.1 (rufio row). Take #1229's `client.go` change and `client_test.go` cases (upstream 51f7fe2c) for v1alpha1 Machines. On the v1alpha2 path, `providerOptions.providers` maps to `Only`.
- [ ] **Step 4:** Run `go test ./rufio/... -count=1 && go vet ./rufio/...`. Expected: PASS.
- [ ] **Step 5:** Commit: `rufio: run upstream's v1alpha2 BMC operations and connections`.

### Task 10: Tink engine and controller

**Files:**
- Modify:
  - `tink/internal/engine/engine.go`
  - `tink/controller/internal/workflow/{reconciler.go,render.go,pre.go,post.go,job.go,hardware.go,convert.go,template_validator.go}`
  - `tink/controller/internal/translate/{ruleset.go,translate.go,template.go}`
  - tests alongside
- Delete: `tink/controller/internal/workflow/rewrite.go` and `rewrite_test.go` (D15).

**Interfaces:**
- Produces, in package `engine` (pure):
  - `func Current(wf *v1alpha2.Workflow) (task, action int, ok bool)`: the first non-`Succeeded` task and action.
  - `func Advance(wf *v1alpha2.Workflow, now metav1.Time)`.
  - `func TaskBootOps(t v1alpha2.WorkflowTask, hw *v1alpha2.Hardware) (pre, post []bmc.Operation)`.
- Produces, in package `workflow`: render per D10, D11, D13 and D16; the `tinkerbell.org/disabled` annotation and `Disabled` condition; clocks from `status.startTime` and per-task boot start (WF §1, row 7).

- [ ] **Step 1: Write the failing tests.**
  - `TestCurrentDerivedFromStatus`, table-driven over a Workflow with 0, 1 and 2 finished tasks.
  - `TestTaskVarsOverlay` (D10): task 1's `vars.x` overrides the Workflow's `vars.x` only in task 1's render.
  - `TestRenderFailureRetryable` (D11): a missing reference sets `TemplateRenderedSuccess=False`; the task stays Pending; a second reconcile after the reference exists renders.
  - `TestRejectUnsupportedNamespaces` (D13): `namespaces.mount: host` → task Failed with reason `RenderFailed` and a message naming `namespaces.mount`.
  - `TestOnCheckInRendersAtCheckIn` (D16).
  - `TestDisabledAnnotationHoldsStart`.
  - `TestISOBootFallsBackToOSIEISOURL`.
  - Re-fixture `tink/internal/e2e/engine_test.go` with the new shapes.
- [ ] **Step 2:** Run `go test ./tink/controller/... ./tink/internal/... -count=1`. Expected: FAIL.
- [ ] **Step 3:** Port per WF §1, §2.1-2.2 and §3.1, and HW §2.6 (boot Job operations).
- [ ] **Step 4:** Run `go test ./tink/controller/... ./tink/internal/... -count=1 && go vet ./tink/...`. Expected: PASS.
- [ ] **Step 5:** Commit: `tink: run upstream's v1alpha2 Workflows`.

### Task 11: Tink server (gRPC and enrollment)

**Files:**
- Modify: `tink/server/internal/grpc/{grpc.go,enrollment.go,auto.go,discovery.go,hardware.go,attributes_inband.go}`; tests alongside.

**Interfaces:**
- Consumes: Task 10 `engine.Current`/`Advance`; Task 6 indexes.
- Produces:
  - `GetAction` and `ReportActionStatus` find the action by (workflow, task ULID, action ULID) in `status.tasks[].actions[]`. While the shape migration has not completed they return `codes.Unavailable`, with readiness read from the CRD annotation via the backend.
  - Enrollment selects per D12, writes `spec.agents=[{id, authentication:{enrollment:{}}}]` for Hardware-less Agents (D8), and sets the disabled annotation instead of a spec field.

- [ ] **Step 1: Write the failing tests.**
  - `TestReportByULIDsAfterMigration`: a status migrated by `migrate.Workflow` from `workflow-running.json` accepts the report for the fixture's current ULIDs
    (task `01JTASKULIDTASK00000000000`, action `01JTASKULIDACTION000000000`) through the `ReportActionStatus` handler, updates that action and advances
    the Workflow. Task 5 proved only that the migrated data and the strict CRD allow it, through the typed client.
  - `TestCheckInRendersOnCheckInTask`: an Agent checking in calls `engine.CheckIn(wf, now)`, which moves an OnCheckIn task
    from WaitingForAgent to Running so the controller renders it (Task 10: without the call it never renders).
  - Run and re-fixture `tink/internal/e2e/engine_test.go` (Task 10 re-fixtured it, both Templates in compat mode, but it
    imports `tink/server` and was never compiled).
  - `TestAwaitsAgentForHardwareTarget`: `workflowAwaitsAgent` finds a Workflow whose next task targets a Hardware by
    looking the agent's Hardware up (`HardwareByAgentID`) and then `ListWorkflows(ByHardware)`; `ByTaskAgentID` alone
    misses a Hardware-targeted task until the controller records `status.tasks[].agentID` (Task 6 ruling).
  - `TestEnrollmentPriority`: a Policy rule with priority 10 beats a RuleSet with more matched patterns; two RuleSets at priority 0 compare by matched count.
  - `TestEnrollHardwarelessAgent`.
  - `TestUnavailableBeforeShapeMigration`.
  - Keep `TestEnrollWorkflowRuleSetOrder` and `TestEnrollPolicyOrder` from merge 1.
- [ ] **Step 2:** Run `go test ./tink/server/... -count=1`. Expected: FAIL.
- [ ] **Step 3:** Port per WF §1 (rows 8 and 12) and §3.1.
- [ ] **Step 4:** Run `go test ./tink/server/... -count=1 && go vet ./tink/server/...`. Expected: PASS.
- [ ] **Step 5:** Commit: `tink-server: serve and enroll upstream's v1alpha2 Workflows`.

### Task 12: Web UI

**Files:**
- Modify: `ui/internal/http/{workflow_view.go,hardware_view.go,job_view.go,kube.go,policies.go,tasks.go,bmc.go}` and `ui/templates/{outofband.go,inband.go,types.go}`, plus their `.templ` sources. Regenerate with `go generate ./ui/...`.

- [ ] **Step 1: Write the failing tests.**
  - `TestWorkflowViewNamedTasks`: the rows show task names, states and the current action.
  - `TestEnableWorkflowPatchesAnnotation`: `EnableWorkflow` removes `tinkerbell.org/disabled`.
  - `TestJobViewOperationVocabulary`: shows `power ForceRestart`, `boot device PXE (Once, UEFI)` and `secure boot on`.
- [ ] **Step 2:** Run `go test ./ui/...`. Expected: FAIL.
- [ ] **Step 3:** Port.
- [ ] **Step 4:** Run `go test ./ui/... && go vet ./ui/...`. Expected: PASS.
- [ ] **Step 5:** Commit: `ui: show upstream's v1alpha2 objects`.

### Task 13: Whole-tree green, docs and chart

**Files:**
- Modify:
  - `docs/technical/v1alpha2/MIGRATION.md`: the upgrade procedure and behaviour changes from design.md and WF §5.4.
  - `docs/technical/v1alpha2/templating.md`: D10, `.metadata_url`.
  - `docs/technical/rufio/README.md`: D1, D6, providerSelection.
  - `helm/tinkerbell/values.yaml` and `templates/_config.tpl`: `migration.allowLossy`.
  - `helm/tinkerbell/tests/configmap_test.yaml`: an assertion for it.
  - `pkg/conversionwebhook` and `cmd/tinkerbell`: any remaining compile fixes.

- [ ] **Step 1:** Run `go build ./... && go vet ./...`. Expected: exit 0. Fix only compile glue here; behaviour belongs to Tasks 6-12.
- [ ] **Step 2:** Run `go test -count=1 ./...` (envtest assets set) and `(cd api && go test ./...)`. Expected: every package ok.
- [ ] **Step 3:** Run `golangci-lint run ./...` and `(cd api && golangci-lint run ./...)`. Expected: 0 issues.
- [ ] **Step 4:** Run `make helm-lint helm-template` and `helm unittest --strict helm/tinkerbell`. Expected: pass. Confirm `TestChartEnvRenames` passes.
- [ ] **Step 5:** Commit: `docs, chart: upgrade to upstream's v1alpha2 shape`.

### Task 14: kind end-to-end upgrade from the last fork release

Use the existing harness: env/kind recipe in the memory notes of the v1alpha2 migration, and `tink/internal/e2e`.

- [ ] **Step 1:** Create kind cluster `tink-e2e-797` with its own kubeconfig. Guard every command against other contexts. Install the latest fork release chart and image, with CAPT scaled to 0 (not installed).
- [ ] **Step 2:** Create the Task 1 fixture objects. Start one Workflow on a docker-run `tink-agent` and pause it mid-action: an action `sleep 120`.
- [ ] **Step 3:** Build the port branch image, load it into kind, and run `helm upgrade` with 1 replica. Expected:
  - the pod becomes ready;
  - every object has the shape annotation and the CRDs are strict;
  - the sleeping action's report is accepted and the Workflow finishes `Succeeded`;
  - the agent log shows no permanent error.
- [ ] **Step 4:** Create a v1alpha1 Machine and Hardware the way bmc-discovery-controller does (provider `gofish`, `insecureTLS: true`, `dhcp` with `iface_name`). Read them back as v1alpha1 and as v1alpha2. Expected: an exact v1alpha1 round trip, and v1alpha2 has `providerSelection{Prefer,[Redfish]}` and `tls.verificationDisabled: true`.
- [ ] **Step 5:** Run DHCP, iPXE script, NoCloud and UI smoke checks with the existing probe and `curl` recipe. Expected: the DHCP offer equals the pre-upgrade offer except for documented changes.
- [ ] **Step 6:** Write the results into `docs/superpowers/specs/2026-12-03-upstream-v1alpha2/e2e-results.md` and commit: `docs: record the v1alpha2 shape upgrade e2e`. Delete the kind cluster.

### Task 15: Record the result as merge 2

- [ ] **Step 1:** On `upstream-sync-2026-12`, run `git -c rerere.enabled=false merge -s ours --no-commit upstream/main`.
- [ ] **Step 2:** Replace the tree with the port branch tip, `git read-tree -m -u v1alpha2-upstream-port`, and stage it. Check `git diff --cached v1alpha2-upstream-port --quiet`; expected exit 0.
- [ ] **Step 3:** Commit `Merge upstream tinkerbell/tinkerbell main (v1alpha2 rework, #797)`. The message lists D1-D18, the ported upstream PRs (#797, #1239, #1229) and the verification results from Tasks 13-14, and names the port branch as the review record.
- [ ] **Step 4:** Run Task 13 Steps 1-4 again on the merge commit. Expected: identical results.

## Addendum, 2026-12-07 (decisions D19-D23)

Before Task 1, merge `feat/rufio-metal3-parity`, `fix/agent-action-retries` and `feat/workflow-fifo-per-hardware`
into `v1alpha2-migration`, then `v1alpha2-migration` into `upstream-sync-2026-12`, so the port starts from them. Merge
`upstream/main` at a6e26721, not 39b5624f (D23). Then the tasks gain:

- **Task 2:** the `// Fork:` deltas `IntelAMTOptions.PinnedCertSHA256` with its CEL rule (D20), the bmc condition type
  `Queued`, and the Workflow condition type `Queued` with reasons `WaitingForWorkflow` and `Started` (D21). No
  `bmcReset` (D19). `TestForkDeltasValidate` gains: a pin with `hostScheme: https` is accepted, a pin without it is
  rejected.
- **Task 4:** the migration carries `intelAMT.pinnedCertSHA256` unchanged.
- **Task 9:** Rufio keeps the per-BMC Job queue, the Secret watch, the stuck-Job timeout and the AMT pin on the new
  types.
- **Task 10:** the one-Workflow-per-Hardware rule on upstream's status (D22): keep its tests and change their fixtures
  to `status.startTime`, the `Succeeded` condition and the `tinkerbell.org/disabled` annotation.
- **Task 13:** add the outside consumers listed in the design (talosmeta, Terraform, the Task template, the
  runtime-extensions gate) to MIGRATION.md's upgrade procedure, as changes made in the same release.

## Execution notes

Tasks 1 and 2 ran on 2026-12-07: `52450460` (Task 1), `46f48b2d` (Task 2), `833c0091` (Fork marker). Rulings, each
with what it costs if wrong:

- The three parity branches were merged into `upstream-sync-2026-12` (90a899c7, 478a6e39, 8c090ce5), not into
  `v1alpha2-migration`, which another session has checked out. Cost: `v1alpha2-migration` lacks them until merged
  separately.
- Task 1 froze the types at 8c090ce5, not 5c9ee971, because the parity branches add `pinnedCertSHA256`, which live
  clusters may store before the migration. Colliding names in `legacy` carry a `BMC` or `Inv` prefix. The fixtures were
  generated while the old types existed, so there is no `-update` flag. Cost: regenerating them needs the old types.
- At Task 2, `api/conversion` and `crd/{states,deprecated}.go` do not build (they need Tasks 3 and 5). The `api` type
  packages build, test and lint clean; the `crd` tests passed through a `go test -overlay` that stubs those files.
  Cost: `go test ./crd/` runs without the overlay only after Tasks 3 and 5.
- `TestCRDsPassAPIServerValidation` iterates the merged CRDs as installed, not upstream's single-version views, which
  are not valid CRDs on their own in the fork. `TestCRDsInstallOnEnvtest` installs every CRD in envtest 1.37. Cost: the
  single-version views are no longer validated separately.
- `TestForkDeltasValidate` validates with defaulting, schema and CEL as the API server does on create, without one
  envtest per case.
- D7: the Hardware CRD came out at 258344 bytes untrimmed, already under 262144; the trim of the v1alpha1 view's
  descriptions was applied anyway (206592 bytes) because the margin is under 4 KB. Cost: `kubectl explain` on v1alpha1
  Hardware has no field descriptions; undo by removing `:descriptions` in `cmd/tinkerbell/main.go`.
- `FirmwareMode`, `State` and their tests left with the old types; Task 3 carries what conversion needs.
- #1229: only its v1alpha1 Machine `providers` hunks were taken; its `rufio/internal/controller/client.go` hunk belongs
  to Task 9. The fork's v1alpha1 Machine keeps `providerOptions.ipmi` where upstream has `ipmitool`; that difference
  predates this plan (present at d5469733) and is left as it is.

Task 3 ran on 2026-12-07: `a3fbd63b`. `go build ./pkg/conversionwebhook/` builds; `go build ./crd/` still fails on six
type errors in `crd/{states,deprecated}.go` (Task 5). Rulings:

- `RewriteWorkflowToTasks` takes a variadic `...RewriteOption`; `WithHardwareAgentID` passes the Hardware's
  `spec.agent.id` so a differing worker is detected (D9). Cost: callers that omit it get no warning when the worker
  differs.
- `MachineConnectionToV1Alpha2InNamespace` returns NotConvertible for a credentials or HMAC Secret in another namespace
  (D3), and for an unknown provider name, since dropping it would widen an `Only` selection. Cost: Task 5's Machine
  translation must handle the error; some valid-looking input becomes an error.
- `ipmi` maps to both `IPMITool` and `IPMI`, under `Prefer` and `Only` alike (HW §3.3 recommends both for `Prefer`).
  Cost: an `Only` selection allows one provider more than intended.
- A top-level connection port that fits no single provider is dropped from v1alpha2 (D17); the v1alpha1 Machine keeps
  it. Superseded 2026-12-08: the port is now always dropped (see the D17 resolution under Task 6).
- `spec.disabled` becomes the `tinkerbell.org/disabled` annotation; the annotation is hidden from the v1alpha1 view and
  the reason stays in the stash. Cost: if wrong, the annotation shows in the v1alpha1 view.
- `StateToV1Alpha1`/`StateToV1Alpha2`: Pending ⇄ "", Timeout → Failed. Cost: Timeout does not round-trip except via the
  stash.
- `HardwareFirmwareMode` returns UEFI when `platform.firmware` is unset (upstream: "Unset means UEFI"); before, an
  empty Hardware gave BIOS. It reads the v1alpha1 stash only when `spec.platform` is nil. Conversion writes
  `platform.firmware: BIOS` for a v1alpha1 Hardware with DHCP data and no `dhcp.uefi`, unless its arch is arm. Cost:
  Hardware created directly in v1alpha2 without `platform` now boots UEFI; consumers in `tink/controller/internal/workflow/pre.go`
  and `rufio/internal/controller/translate.go` see the new default when ported.
- A WorkflowRuleSet's namespace is ignored (deprecated, ignored by v1alpha1); an unknown rule-pattern path is
  NotConvertible.
- `ActionToV1Alpha2` returns `ActionStatus`. `normalizeHardwareV2` and `normalizeJobV2` are removed: no CRD defaults
  remain.
- Workflow `netbootEnabledTime`/`netbootDisabledTime` come from the AllowNetbootTrue/False condition time, else the
  epoch; `startTime` is `globalExecutionStop - globalTimeout`.
- Values with no valid v1alpha2 form stay only in the v1alpha1 stash (D3): interfaces without a valid MAC, IPs without
  a prefix, gateways outside their subnet, hostnames as nameservers or NTP servers, VLANs beyond the first or outside
  1–4094, relative or non-http(s) OSIE and ISO URLs, invalid iPXE scripts or URLs, RPI serials, a half-set TFTP/bootfile
  pair, cross-namespace references, unsupported arch values, BIOS on arm, boot options without `hardwareRef`, and the
  full v1alpha1 Workflow status (with a hash, so the v1alpha1 view returns exactly).

Task 4 ran on 2026-12-07: `c973bc14` (helpers exported from `api/conversion`: `ProviderNameToV1Alpha2`,
`ActionsToV1Alpha2Operations`, `AttributesPatternToV1Alpha2`, `StashHashes`, `MigrateStash`) and `2188aecf` (package
`crd/internal/migrate`, with two fixtures of its own: `workflow-running-two-tasks.json`, `workflow-compat-running.json`).
Rulings:

- `Workflow(in, opts ...Option)` with `WithHardwareAgents(map[hardwareName]agentID)`: a legacy Workflow does not carry
  its Hardware's agent, so D9 needs the map, which Task 5 passes. Cost: without it there is no D9 Lossy, and a task with
  both an agent and a Hardware targets the Hardware.
- `sshKeys`: copied to `bmc.serialConsole.authorizedKeys` only when `spec.bmc` exists; `instance.sshKeys` stays (D2).
- Workflow task names are `slug(taskRef.name)`, made unique with `-2`, …; status keeps those names. Compat Workflows
  (the `tinkerbell.org/v1alpha1-template` annotation and no `taskRef`) name the spec task `template` and keep the
  rendered names in status. Cost: names differ from the Task's `v1alpha1-template-task` annotation, which the pure
  function cannot read.
- A task with only an `agentID` targets that agent and gets an `enrollment: {}` entry in `spec.agents` (D8).
- Migrated Policy rules are named `<policy>-<r>-<p>`, with priority = the fork rule's pattern count (WF §2.4), so they
  outrank RuleSets (priority 0, D12), where the fork broke ties in the RuleSets' favour. Rules with another
  `config.namespace` or a cross-namespace Task are skipped (Lossy), as the fork skipped them. `referenceAccess` keeps
  only rules upstream can state exactly; the fork never enforced it.
- Netboot times come from the AllowNetbootTrue/False condition time, else the Workflow's start time, else the epoch
  (Task 3's conversion goes straight to the epoch; the two differ only when no condition time exists). `startTime` is
  `globalExecutionStop - globalTimeout`, else `status.metadata.workflow.startTime`, else the first action's start, else
  the creation time of a started Workflow.
- The `conversion.tinkerbell.org/v1alpha2` annotation is dropped from migrated objects. Job `completedOperations` is
  recounted in the new operation numbering. Task and Policy have no stash.
- `MigrateStash` turns a hash that matched the old spec into the hash of the migrated spec and clears a stale one.
  Not checked against a live cluster: a stored Workflow status hash that doesn't match is cleared, and conversion then
  maps field by field.
- The `api/conversion` helpers were written before their tests (the `migrate` package's tests were TDD). Mutation
  checks: dropping the stash rehash, the D9 check, the D12 namespace check, the D17 port report, the Succeeded
  condition, the start time, a template path rule, or the finished-Job test each fails a named test.

Task 5 ran on 2026-12-07/08: `ca3c30c2` (`MigrateShape`, bridge, backups), `766f624d` (`--migration-allow-lossy`), and
`4c1eedf0` (review fix, below). `go test ./crd/...` passes in envtest 1.37; `cmd/tinkerbell` does not compile until the
consumer packages are ported (smee, tink engine, tootles, UI, rufio, `pkg/backend/kube`), so the flag wiring is only
gofmt-checked. Rulings:

- Each object with a status gets three writes: `Update` with `tinkerbell.org/api-shape: 2-pending`, `UpdateStatus`, then
  a metadata-only `Update` setting `2`, because `UpdateStatus` ignores metadata; with two writes a crash between them
  would leave an object marked done with its old status. A rerun redoes a `2-pending` object from its backup, whose
  metadata wins except `resourceVersion`. Cost: a label or finalizer added in that window is lost (controllers are down).
- Backups: Secret `tinkerbell-migration-backup-<uid>` in the object's namespace, label `tinkerbell.org/migration-backup=2`;
  key `object.json`, gzipped as `object.json.gz` above 900 KiB. An object that still does not fit stops the migration
  before any write, and `--migration-allow-lossy` does not override that. A not-yet-migrated object's backup is
  refreshed on every run. Nothing deletes backups; MIGRATION.md (Task 13) must say when to.
- Order inside `MigrateShape`: back up, apply the bridge, wait until the API server serves it (dry-run probe), convert
  everything without writing, write, check every object is annotated, apply strict. A blocked object stops the run
  before any write. Conflicts: re-read and reconvert, up to 5 times.
- `Migrate()` applies the bridge for the five kinds while their CRD lacks `tinkerbell.org/storage-schema: "2"`, and the
  strict CRD plus the annotation on a fresh install. Cost: a CRD someone else installed without the annotation is
  treated as legacy.
- `MigrateStorage`'s rewrite marks an object of the five kinds `api-shape: "2"` when the CRD still lists v1alpha1 in
  `storedVersions` and the object carries this release's v1alpha1 stash (`schema: "2"`, always written by the webhook).
  The agent's version marked every object; review fix `4c1eedf0` (`TestStampShapeOnlyMarksObjectsTheWebhookConverted`,
  RED→GREEN) leaves objects already stored in the earlier v1alpha2 shape to `MigrateShape`, which matters only after
  an interrupted storage migration (possible since fork v0.27.0, where `MigrateStorage` arrived with v1alpha2 storage).
- Legacy CRDs in `crd/testdata/legacy-crds` come from 8c090ce5, not 5c9ee971 (Task 1's freeze). The Task 1 fixtures
  break the legacy CRDs' own validation (e.g. lowercase `bootMode`), so tests store them through a bridge and then
  restore the strict legacy schema; two fixtures are lossy as stored and are made lossless where a test needs it.
- The blocker error names the Lossy path `spec.bmc.connection.credentialsRef`, and its reason names
  `credentialsSecretRef`; the plan's wording differs only there.
- `TestMigrateRunningWorkflowContinues` updates the action with the typed client; the handler-level check is Task 11's
  `TestReportByULIDsAfterMigration`. Tests added: `TestMigrateShapeResumesInterrupted`, `TestEncodeBackup`.
- `.golangci.yml`: the dynamic-client depguard exception covers `crd/*.go`, not only `crd/crd.go`.
- No chart change (`migration.allowLossy` is Task 13's).
- Limit: objects that clients write in the new shape during the bridge window carry no annotation; the pre-strict check
  refuses to apply strict CRDs and lists them, and a rerun would try to decode them as the old shape. MIGRATION.md
  (Task 13) must require every writer (CAPT included) to be scaled to zero during the upgrade.
- Mutation checks: applying strict CRDs while blocked, skipping the backup, reading the current object instead of the
  backup for a pending one, and ignoring the CRD annotation on a rerun each fail a named test.

Task 6 ran on 2026-12-08: `55f6c3da`. `go test ./pkg/backend/...` (envtest 1.37), `go vet` and lint are clean; nothing
outside `pkg/backend` changed. Indexes now: `MACAddrIndex` = keys of `spec.networkInterfaces` (lowercased);
`IPAddrIndex` = `ipam.ipv4.address`/`ipam.ipv6.address`; `HardwareAgentIDIndex` = `spec.agent.id`; `LookupIDIndex` =
`spec.instance.lookupID`; `WorkflowAgentIDIndex` = the `agentID` of the first `status.tasks[]` not Succeeded/Failed plus
every `spec.agents[].id`; `WorkflowTaskAgentIDIndex` = `spec.tasks[].target.agentID` plus every `status.tasks[].agentID`;
`WorkflowHardwareIndex` = `<namespace>/<spec.tasks[].target.hardwareRef.name>`. Constant names kept, string values
changed (nothing outside `pkg/backend` used them). Rulings:

- References are read in the source object's namespace; the flag-rule event's `reference.namespace` is that namespace
  (unexported `eventReference`). A cluster-scoped referent can no longer be resolved (upstream's `Reference` has no
  namespace; none was documented). `TestResolveReferencesClusterScoped` now expects an error;
  `TestResolveReferencesRejectsOutOfScopeNamespace`, `TestRenderStoreCrossNamespaceReference` and
  `TestRenderStoreTrackSkipsOutOfScopeReferences` changed meaning accordingly.
- "First non-terminal" = first task in status order not Succeeded or Failed; if it has no `agentID` yet only
  `spec.agents[].id` is indexed. Cost: an agent queued behind another task is found by `ByTaskAgentID`, not `ByAgentID`.
- `ByTaskAgentID` cannot see a Hardware-targeted task until the controller records `status.tasks[].agentID` (index
  functions cannot read the Hardware); Task 11 gets `TestAwaitsAgentForHardwareTarget` for it.
- Credentials: `credentialsSecretRef` in the Hardware's namespace, keys default to `username`/`password`;
  `ReadAuthSecret(ctx, name, namespace)` unchanged. `BMCConnection` treats `spec.bmc.host != ""` as "has a connection"
  and returns upstream's `bmc.Connection`; IPMI port and cipher suite come from `providerOptions.ipmiTool`.
- SecondStar follows the conversion for a v1alpha1 Machine named by `bmcRef`. With D17 as amended (below), the IPMI
  port comes only from the IPMI provider options, default 623, as before the plan (`TestFilterBMCMachineFromMachine`).
- The one-Workflow-per-Hardware rule is not in `pkg/backend` (only `WorkflowHardwareIndex` and `ListWorkflows(ByHardware)`,
  ported and tested). It lives in `tink/controller/internal/workflow/queue.go` (Task 10) and `tink/server/internal/grpc`
  `workflowHoldsHardware`/`workflowAwaitsAgent` (Task 11), which still read `Status.Metadata` and `Spec.Disabled`.
- Consumers adapt to: `ResolveReferencesFor(ctx, src, refs)` reads in `src`'s namespace; `ApplyHardwareInBandAttributes`
  takes `*v1alpha2.Attributes`; `BMCMachine.SSHPublicKeys` = `serialConsole.authorizedKeys`, else `instance.sshKeys`.
- Mutation checks: an empty event namespace, no `sshKeys` fallback, and no "first non-terminal" check each fail a test.

**D17, raised and resolved 2026-12-08.** D17 calls the top-level `connection.port` "never read by Rufio" (Rufio and
SecondStar read only provider ports before this plan), yet moves it into the one named provider's port field, which is
read. A v1alpha1 Machine's top-level port defaults to 623, so a Redfish-only or AMT-only Machine without an explicit
port would be dialled on 623 after the port. The fleet is not affected (the AMT NUC repeats 16993 in two providers;
Redfish nodes set no top-level port). Alternative: drop the top-level port from v1alpha2 (kept in the v1alpha1 stash),
which changes no runtime behaviour. The user chose to drop it. `d12a1540` removes `applyTopLevelPort` (Task 3) and the
migration's port report (Task 4), and returns SecondStar's IPMI port to 623; the Task 5 envtest workaround that
deleted the fixture's port is gone. RED→GREEN: `TestMachineConnectionTopLevelPort`, `TestHardware`,
`TestFilterBMCMachineFromMachine`. Task 9 (Rufio) reads only provider ports. A Hardware migrated from the inline
connection keeps no copy of the dropped port (nothing read it).

Task 7 ran on 2026-12-08: `c142786c`. `go test ./smee/... ./crd/internal/...` (1661 tests), `go vet` and lint are clean.
The golden offer was captured at 8c090ce5 (Task 1's freeze, not 5c9ee971) in a temporary worktree, since removed:
`smee/internal/dhcp/handler/reservation/testdata/hardware-bmc.golden.json` (DHCPv4 offers for UEFI PXE, BIOS PXE, iPXE
and UEFI HTTP clients, DHCPv4/v6 data, netboot data, `hardware.Info`, the `auto.ipxe` script). The ported Smee matches it
on every field. Rulings:

- `smee/...` cannot import `crd/internal/migrate` (internal-package rule), so the golden test reads
  `hardware-bmc.upstream.json`; `crd/internal/migrate/smee_fixture_test.go` keeps it equal to
  `migrate.Hardware(hardware-bmc.json)` (`UPDATE_SMEE_FIXTURE=1` rewrites it).
- Behaviour outside the fixture: an unset DHCPv4 lease is now 604800 s (upstream's documented default), not 86400 (the
  fleet sets 86400 explicitly). Hostname and VLAN are per interface (`ipam.hostname`, `ipam.vlanID`); DHCPv6 data gets
  them only with `ipam.ipv6`. Name server and NTP lists are single-family: DHCPv4 option 42 no longer carries IPv6 NTP
  servers; `Addressing()` (the ISO IPAM argument) merges both families, so the ISO output is unchanged.
- Smee never read firmware (the boot file follows the client's option 93): `TestSmeeIgnoresPlatformFirmware` pins that
  BIOS, UEFI and unset serve identical data, so Task 3's UEFI default changes nothing here.
- v1alpha1-created Hardware: `v1alpha1Compat` reads three values the conversion keeps only in the stash: an IPv6
  address without a prefix (also matched by `ConvertByIP`), a half-set TFTP/bootfile pair, and DHCPv6 search domains
  (the IPv4 list when the IPv6 one is empty).
- Re-fixtured tests whose meaning changed: lease expectations (7 days), one hostname/VLAN per interface in the
  dual-stack case, RPI serials as 8-character lowercase hex (upstream's pattern), the two "unusable hardware" DHCPv6
  tests restore a bad iPXE URL through `paritytest.RestoreIPXEURLs`, `mode_test.go` reads `spec.osie.files`.
- Mutation checks: ignoring the per-interface VLAN and an off-by-one prefix each fail the golden test.
- MIGRATION.md still says `instance.osie` (Task 13).

Task 8 ran on 2026-12-08: `0386e977`. `go test ./tootles/... ./crd/internal/...` (197 tests), `go vet` and lint are
clean. Golden output captured at 8c090ce5 through the real handlers: every EC2 route under `/2009-04-04` (by source IP
and by `/tootles/instanceID/<id>`), `/metadata`, and NoCloud `meta-data`, `user-data`, `vendor-data`, `network-config`
(by IP and lookup ID), for `hardware-bmc` and three variants (`tootles-multi` with three interfaces, VLAN 100, IPv4+IPv6,
classless routes, two SSH keys, vendordata; `tootles-native`; `tootles-explicit`). Old-shape variants live in
`crd/internal/migrate/testdata`, migrated copies in `tootles/testdata` (kept equal by
`crd/internal/migrate/tootles_fixture_test.go`). User-data, vendor-data and network-config are byte-identical. Rulings:

- The only difference: a request from the IPv6 address of an interface whose IPv4 and IPv6 hostnames differed now gets
  the interface's one hostname (`ipam.hostname`, the IPv4 one after migration) in EC2 `hostname`/`local-hostname` and
  NoCloud `local-hostname`. Recorded in `mandatedDifferences`, which checks the golden still holds the old text. The
  fleet uses one name per node.
- Meaning changed: `TestNoCloudMetaDataFallbacks` and `TestEC2InstanceV1Alpha2` hostname cases follow the per-interface
  hostname; `TestNoCloudNetworkConfig` "VLAN of a dual stack interface"; `TestNoCloudNetworkConfigErrors` lost "several
  VLANs" (no longer expressible) and its reserved-VLAN error names `ipam.vlanID`. A prefix of 0 is rejected, as an
  unset prefix was.
- Nothing secondstar-related was left outside `pkg/backend` (Task 6) except `cmd/tinkerbell` flags (Task 13).
- Mutation checks: dropping the VLAN suffix and reading user-data from `vendorData` each fail the golden test.

Task 9 ran on 2026-12-08: `47d79d37`, plus review fixes `c93952d1` and `338ec3f5` (below). `go test ./rufio/...` (340
tests, envtest), `go vet` and lint are clean. The fork's Rufio behaviour survives with its tests: Secret watch
(`secrets.go`), per-BMC Job queue with `Queued` (`job.go` `queueBehind`/`jobAhead`), `failIfStuck`, Healthy Unknown when
unreachable, AMT `pinnedCertSHA256` (`pinAMT`), the `bmc.tinkerbell.org/reboot` annotation, `--rufio-verify-bmc-tls` and
`--rufio-bmc-ca-file`. #1229: a Machine's `providerOptions.providers` → `providerSelection: Only` → bmclib
`WithProviders` (`TestMachineProvidersLimitTheClient`). Hardware conditions (metav1, `observedGeneration` set):
Contactable True/Reachable, False/Unreachable, Unknown/Unknown (credentials unresolved); PoweredOn True/On, False/Off,
Unknown/Unknown; Healthy True/ComponentsHealthy, False/ComponentWarning, False/ComponentCritical (worst component),
absent when nothing reports health. Job conditions stay `bmc.Condition` (Completed, Failed, Running, Queued). Rulings:

- Healthy when the BMC is unreachable and a Healthy condition existed: Unknown, reason `Unknown`, message
  `BMCUnreachable: <cause>` (D6 names no reason for it); otherwise removed. Cost: a consumer matching the reason string
  does not see `BMCUnreachable`.
- A `caBundleConfigMapRef` with `verificationDisabled` unset implies verification, even with the flag off; the bundle is
  added to the flag pool (system CAs plus `--rufio-bmc-ca-file`), as the plan says (the type doc says "instead").
- The AMT pin applies whatever `tls` says (owner question 8 of the Metal3 discovery stays open).
- Unset boot-device mode uses the Hardware's `platform.firmware`, else UEFI (API doc).
- `virtualMediaDevice` applies narrowly: a `bootDevice CDROM` after an `Inserted` virtualMedia boots that device.
- Removing a translated connection sets `spec.bmc = nil` (a host is required), which drops `jobs`, `serialConsole` and
  `virtualMediaDevice` on that Hardware.
- Deprecated Machines and Tasks naming a Secret in another namespace fail at conversion (D3); a v1alpha1 Task power
  "status" action produces no operation. Re-fixtured tests changed meaning accordingly (Secrets in the object's
  namespace; boot-mode tests read `spec.platform.firmware`; Job message text "bootDevice PXE";
  `TestAttributesFromDevice_outOfRangeZeroed` uses `1<<31` for int32 counts).
- Review fix `c93952d1` (`api/conversion`): a v1alpha1 boot device with `efiBoot: false` converts to mode `BIOS`, not an
  unset mode. Pre-port Rufio passed `efiBoot` to bmclib as it was, so false meant BIOS; unset now means UEFI for a Job
  without Hardware. Also covers unfinished Jobs the storage migration rewrites. `TestBootDeviceModeFollowsEFIBoot`
  RED→GREEN; all 2838 tests of the ported packages pass.
- Review fix `338ec3f5`: `spec.bmc.jobs.disabled` stops every bmc Job on that Hardware, as upstream documents it ("Job.bmc
  execution on the BMC is disabled"), not only Rufio's reboot Jobs. A Job that has not started fails (`Failed=True`,
  terminal error, Warning event `JobsDisabled`, no BMC contact); a running Job stops before its next operation; it frees
  the per-BMC queue; Machine-targeted Jobs are unaffected. Seven tests, RED→GREEN, mutation checked. The Hardware is read
  once per reconcile, so a flip mid-reconcile takes effect at the next one.
- `cmd/tinkerbell/flag/rufio.go`'s `--rufio-verify-bmc-tls` help still says `insecureTLS` (Task 13).

Task 10 ran on 2026-12-08: `6e2a7b93`. `go test` over every ported root package (3093 tests, envtest), `go vet` and lint
of `tink/controller`, `tink/internal/engine` and `crd/internal` are clean. Only `tink/server` (Task 11) and
`ui/templates` (Task 12) still fail to build; `tink/internal/e2e` imports `tink/server`, so its re-fixture is
uncompiled. The implementer wrote code before the new tests (RED is the uncompilable parent), so the mutation checks
carry the weight: started peers not blocking, BIOS ignored, boot mode unset, task vars not overlaid, `namespaces.mount`
allowed, render failure terminal, the disabled hold off, and `Advance` on the wrong action each fail named tests.
`TestMigratedRunningWorkflowAdvances` reads `tink/controller/internal/workflow/testdata/workflow-running-two-tasks.upstream.json`,
kept equal to `migrate.Workflow` by `crd/internal/migrate/tink_fixture_test.go`.

Conditions: `Succeeded` Unknown/Pending (queued or disabled), Unknown/Running, True/Succeeded, False with `TimedOut`,
`BootFailed`, `RenderFailed` or `ActionFailed`; `TemplateRenderedSuccess` True/`Complete` or False/`RenderFailed`
(retryable: tasks stay Pending, requeue after 10 s); `Queued` True/`WaitingForWorkflow` then False/`Started`; `Disabled`
True/`Disabled` (message = annotation value) then False/`Enabled`. Task states Pending, Preparing, WaitingForAgent,
Running, Finishing, Succeeded, Failed (`NothingToRun` for a task with nothing to run). Boot Jobs (controller-owned by the
Workflow, `tink-controller-auto-created` label): netboot = Off, bootDevice PXE (mode), On; isoboot = Off, virtualMedia
Ejected, Inserted (`isoBoot.url`, else `osie.isoURL`), bootDevice CDROM (mode), On, then an eject Job; customboot =
`preOperations`/`postOperations`, an unset mode filled from the Hardware. The mode is always `UEFI` or `BIOS`. Rulings:

- The `tinkerbell.org/disabled` annotation holds a Workflow only with a non-empty value (WF §2: "reason must be non-empty
  to read as set"). Deferred minor: the conversion's v1alpha1 view (`disabledFromAnnotation`) and the migration's
  `Disabled` condition read mere presence, so a hand-set empty value shows as disabled there but holds nothing.
- The global timeout runs from `status.startTime` (the first boot operation or Agent pickup; API docs, WF §1 row 7), not
  from the first action; boot time now counts against it. 0/unset means no deadline (a compat `global_timeout: 0` used to
  time out at once). While a Workflow cannot render, its clock runs from creation (D11). A compat Template's
  `global_timeout` is kept in the annotation `tinkerbell.org/v1alpha1-global-timeout` (the spec is immutable); the
  v1alpha1 view's `GlobalTimeout` comes from `spec.timeoutSeconds`.
- A D13 rejection fails the task terminally (`RenderFailed`). A `taskRef` rendering zero actions succeeds as
  `NothingToRun` and skips its boot. Hardware `spec.workflows.disabled` is not enforced (the fork never did).
- Removed: `rewrite.go` (D15), `TestUpdateAgentIDIfNeeded` (no Workflow-level agent; each task has its own `agentID`).
  Meaning changed: `TestReconcileWithMultipleTasksAndAgents`, `TestReconcile` (compat render table; `TestTimedOutWorkflow`
  split out), `TestReconcileFailedWorkflowWinsStalePatch`, `TestGlobalTimeoutFirstActionSkipped`, `TestDisabledNative`,
  `TestEFIBoot` (mode on the Job), `TestPrepareWorkflow`/`TestPostActions` (native Workflow; a customboot without
  preparing operations no longer sticks), `TestHandleJobFailsWhenJobCannotBeRead` (condition asserted by
  `TestBootFailureFailsTheTask`), `TestReconcileMetadataURL`, `TestYAMLToStatus`, `TestStoredPolicySpec`.
- For Task 11: call `engine.CheckIn(wf, now)` on Agent check-in (added to Task 11's tests); engine exports are now
  `Current`, `Advance(wf, now)`, `Start`, `CheckIn`, `Prepared`, `Complete`, `Fail`, `FailTask`, `TaskBootOps`, `Started`,
  `Finished`, `Succeeded`, `Disabled`, `Compat`, `SpecIndex`, `BootHolder`, `BootOnly`, `ISOURL`, `BootMode` (removed:
  `TaskIndex`, `NextTask`, `TaskDone`, old `Advance`); `HardwareRef` returns a name-only `*SimpleReference`;
  `workflowHoldsHardware`/`workflowAwaitsAgent` must read `status.startTime`, the `Succeeded` condition and the disabled
  annotation; the controller fills `status.tasks[].agentID` for Hardware-targeted tasks.
- Not covered: no dedicated test for timeout 0 = no deadline; the queue when `TemplateRenderedSuccess` flips back to True
  while a peer has started.

Task 11 ran on 2026-12-08: `728ec77f`. `go test` over every ported package (3578 tests, envtest; `tink/internal/e2e`
included, 7 of 7 runs), `go vet` and lint are clean; `go build ./...` now fails only in `ui/templates` (Task 12), which
blocks `cmd`. Test-first: the new tests failed on behaviour against `Unimplemented` stubs before the port. Mutation checks:
`holdsHardware` always false, started peers not holding, priority ignored, no `engine.CheckIn`, no schema gate, and no
Hardware branch in `workflowAwaitsAgent` each fail named tests (`TestEnrollmentPriority` was strengthened when the first
mutation run showed the Policy winning on its name). Enrollment: the best RuleSet (most matched patterns, then
namespace/name) and the best Policy rule (priority, then namespace/Policy/rule) are compared by priority, then
namespace and name (D12). A Policy Workflow gets one task per config task, targeting `hardwareRef{name}`; without
Hardware, `spec.agents=[{id, authentication:{enrollment:{}}}]` and `agentID` targets (D8); `disabled: true` sets a
non-empty `tinkerbell.org/disabled`. RuleSets still go through `conversion.WorkflowToV1Alpha2`. Rulings:

- `StorageSchemaCurrent(ctx)` added to the kube backend and `grpc.Backend`: reads the Workflow, Hardware and Policy CRDs
  as `PartialObjectMetadata` through the API reader (missing CRD = not current), cached once true. Cost: one CRD `get`
  per poll until the migration completes (the chart already grants it).
- A RuleSet and a Policy rule of equal priority are ordered by namespace and name, not matched count (D12 limits matched
  count to RuleSets). `TestEnrollBestMatch` "more patterns" case now expects the priority-0 Policy ("p" < "rs"); its
  `config.namespace` case is gone; `TestEnrollPolicyOrder` "more patterns win" became "higher priority wins".
- Serving an Action runs `engine.Start` and writes the Workflow on every serve, re-serves included (the write fences a
  stale cache with `Aborted`; `TestServeWritesTheWorkflow`). Cost: one status write per served poll. The v1alpha1 view
  shows RUNNING right after `GetAction`, SUCCESS (not POST) after the last Action without post-boot operations, and the
  next task PENDING with its first Action current; `TestStaleReports`, `TestAgentProtocolV1Alpha1View`, `TestGetAction`
  ("nil currentState" now serves the next Action) and `TestReportActionStatus` (fixtures Running; a report for a task not
  Running is acknowledged without a write) changed accordingly.
- `workflowAwaitsAgent` also searches the agent's Hardware's Workflows (`HardwareByAgentID` then `ByHardware`); a started
  or unstarted peer with an agent task for it blocks, a disabled or unrenderable one does not. `enrollIdle` looks the
  Hardware up first and lists `ByHardware` once.
- A PENDING report records only the message. Attribute counts above `MaxInt32` become 0. `actionRetries` takes `*int32`;
  nil or ≤ 0 sends nothing. `timeoutSeconds` 0/unset = no deadline (`TestGetActionNoTimeout`, new).
- `AUTO_ENROLLMENT.md` still describes the old Policy shape (Task 13).

Task 12 ran on 2026-12-08: `eb12b84b`. The whole root module builds, vets and lints clean (`cmd/tinkerbell` compiles);
`go test ./...` passes (4691 tests, envtest) and `api/` passes (154). Templ: `go tool templ generate` (v0.3.1100, pinned
in go.mod) run as `cd ui/templates && go generate ./...`, then `golangci-lint fmt ./ui/templates/` (from the root the
`FileName` strings change; without fmt the imports regroup). Test-first against stubbed views; mutation checks on the
current task, the annotation patch, the empty reason, the boot mode and power vocabulary, and Queued. Rulings:

- `tink/internal/engine` is Go-internal to `tink/`, so the UI keeps its own `currentTaskAction` (same rule as
  `engine.Current`) and uses `pkg/constant.DisabledAnnotation`. Cost: the copies can drift.
- No Disable route or button (the UI never had one); `KubeClient.DisableWorkflow(ctx, ns, name, reason)` exists and
  rejects an empty reason. `EnableWorkflow` removes `tinkerbell.org/disabled` with a merge patch.
- Workflow state is derived from conditions (Queued, Pending, Running, Succeeded, Failed); a timeout shows Failed with
  `TimedOut` in Result. A Job with `Queued=True` shows status Queued.
- The `TaskRef` template type gained `Task` (the Workflow task's name); Policy rules show name, priority and one
  attributes pattern; OOB attribute counts are `int32`.
- Meaning changed: `TestWorkflowRowV1Alpha1Parity`, `TestWorkflowDetailV1Alpha1Parity` (`Vars`, not `Template Map`),
  `TestWorkflowRewrittenOntoTasks`, the Job operation-text tests, the Hardware v1alpha1 parity fixtures (netmask
  needed), the enable tests (annotation), `TestHandlePolicyDetail`.
- `ui/README.md` and `docs/` not checked for the old UI (Task 13).

Task 13 ran on 2026-12-08: `3e0a8f94` (flag help: `tls.verificationDisabled`; `--migration-allow-lossy` does not override
an oversize backup) and `eb87922d` (docs, chart). Build, vet, `go test ./...` (root, envtest) and `api/`, lint (0 issues,
both modules), `make helm-lint helm-template helm-test` (`helm unittest --strict`, 12 tests in 3 suites) and
`TestChartEnvRenames` pass. MIGRATION.md is rewritten around the upgrade from v0.28.x (procedure: read the changes and
back up; scale every writer to zero, CAPT and the BMC discovery controller included, suspend GitOps syncs and Terraform,
leave the Agents; upgrade with one replica and `maxSurge: 0`; wait for ready; check `storage-schema: 2`/`api-shape: 2`
and count `migration-dropped`; restart the writers at the matching release, CAPT last; one server-side-apply sync and
one Terraform apply to clear field-manager conflicts with `tinkerbell-storage-migration`; delete the backups by label
when no rollback is wanted). Also changed: templating.md (D10, path table), rufio/README.md and BMC_TLS.md, FORK_EXTENSIONS.md,
AUTO_ENROLLMENT.md, AUTO_DISCOVERY.md, PORTS_AND_ENDPOINTS.md, HARDWARE_INVENTORY.md, SECONDSTAR.md, ui/README.md and the
chart README. v1alpha1-scoped and dated docs were left alone. Rulings:

- `migration.allowLossy` is `deployment.envs.globals.migrationAllowLossy` (every global renders into the configmap,
  beside `enableCRDMigrations`), env `TINKERBELL_MIGRATION_ALLOW_LOSSY`.
- Backups need Secret writes in object namespaces, which no role granted; the main role gained `secrets: create, get,
  update`, gated on `enableCRDMigrations` (default true), with `tests/rbac_test.yaml`. With the default ClusterRole this is
  a cluster-wide Secret write grant that stays after the migration (read was already cluster-wide via `rbac.secrets`).
  Raised with the user 2026-12-08.
- The rollback procedure is written from what the backups hold and is marked as not exercised against a live cluster.
- The outside consumers are documented as same-release changes in other repositories, not changed here.
- Superseded 2026-12-08 (user): the backups moved. Every backup Secret is written in Tinkerbell's own (release) namespace, and the
  chart grants `secrets: create, get, update` there only, in a namespaced Role; no cluster-wide Secret write remains.

## After this plan (not part of it)

- **CAPT port** (D14), in its own plan. Inputs: HW §4.2 and WF §3.2. It needs this plan's api module, tagged `api/v0.29.0` once the user decides to release.
- **Release** (`v0.29.0`, `api/v0.29.0`, chart). Only on the user's go-ahead. The upgrade procedure is in MIGRATION.md.

Task 14 ran on 2026-12-08 on kind (`tink-e2e-797`, deleted afterwards): v0.28.8 chart and image, then the port image
built from dcd70cb7 with the worktree chart. Results in `e2e-results.md` (94107468). Rulings:

- The image was built with `go build` and the repo Dockerfile instead of goreleaser (no UPX, version `(devel)`).
  Cost: the release build path was not exercised; CI builds it on tag.
- The Task 1 fixtures were adapted to what the v0.28.8 API server accepts; the numeric-state Workflow could only be
  created without its status and stays covered by unit tests only. Two fixtures blocked the migration as documented
  and were fixed in place, so `migrationAllowLossy` was not exercised on kind. Cost: the lossy path is covered by
  envtest only.
- A Workflow running across the upgrade gets its task `startTime` from its first report after the upgrade, because
  v0.28.8 stores no start time for a running action or task. Deferred as minor (cosmetic; a task `timeoutSeconds`
  counts from that report; the Workflow timeout keeps its start). Cost if wrong: an in-flight task with its own
  timeout and a dead Agent waits for the Workflow timeout instead.
- bmc-discovery-controller writes `bmcRef.apiGroup: bmc.tinkerbell.org/v1alpha1`, which Rufio's Machine translation
  ignores (same at v0.28.8). Left to the discovery controller; not part of this plan.

### Final review, 2026-12-08

One fresh reviewer (Opus) read 8c090ce5..ce48a7a8 in five passes: "With fixes", no Critical finding, seven
Important ones. All seven, plus one Minor re-graded to Important and two documentation errors, were fixed in one
pass, each test first (RED seen, then GREEN):

| Finding | Fix | Test |
| --- | --- | --- |
| I1 With migrations off the Tink server never served an Agent (gate on a CRD annotation nothing set; CRDs unreadable with namespaced RBAC) | c216e00c: the gate applies only when this process runs the migrations | `TestNoSchemaGateWithoutMigrations` |
| I2 Objects written in upstream's shape during the migration were stripped without a report on the next start | c56af29e: strict legacy spec → legacy; else strict upstream spec → only stamped `api-shape: "2"`; else legacy as before | `TestMigrateShapeKeepsUpstreamShapedHardware`, `...Workflow`, `TestIsUpstreamShaped` |
| I3 The 150 s startup probe killed the migration from about 3,000 objects | 471aaac2: startup probe 360 x 5 s | chart `probes_test.yaml` |
| I4 Outside a pod (embedded image) the migration had no backup namespace and failed | 0a675077: `--migration-backup-namespace`, default pod namespace, else `default` | `TestMigrationBackupNamespace` |
| I5 The migration froze `sshKeys` into `serialConsole.authorizedKeys`, so removing a key did not revoke console access | 38c9430b: no copy (D2 amended); smee/tootles fixtures regenerated | `TestHardware` (assertion changed) |
| I6 `Hardware.spec.workflows.disabled` was accepted and ignored | 78813e91: not-started Workflows referencing it are held (Disabled condition), Hardware watch + 30 s requeue | `TestDisabledHardwareHoldsStart`, `TestMissingHardwareDoesNotHold`, `TestHardwareWorkflows` |
| I7 Rufio and the backend cached every backup Secret | c829ef5e: `crd.SkipBackupSecrets` label selector on both caches | `TestCacheOptionsSkipMigrationBackups`, `TestClusterCacheSkipsMigrationBackups` |
| Minor → Important: Hardware text that is not a Go template (cloud-init Jinja) blocked the migration | c033a9a1: passes unchanged, no Lossy report (instance text and OSIE files) | `TestHardwareInstanceTextThatIsNotAGoTemplate` |
| Minor → Important (docs): rollback left `storage-schema` on the CRDs; Policy priority change understated | MIGRATION.md | n/a |

Rulings, each with what it costs if wrong:

- I1: with migrations off the server trusts the operator's CRDs. Cost: a namespaced install upgraded without
  moving its objects reads old-shape objects instead of answering Unavailable (MIGRATION.md says to move them first).
- I2: an object whose spec fits both shapes is migrated as legacy; one that fits only upstream's is stamped, not
  converted. Cost: a legacy object whose stale fields all happen to be upstream fields would be stamped unconverted.
  A legacy Workflow whose Hardware was written in upstream's shape during the window is reported by the D9 check
  (`hardwareAgents` reads the legacy agent field), which blocks loudly; left as is.
- I3: a longer startup budget, not an early `/healthcheck`. Cost: a start that hangs is restarted after 30 minutes.
- I4: outside a pod the backups default to `default`. Cost: a workstation run against a real cluster writes them there.
- I6: only Workflows that have not started are held, as with the annotation. Cost: a running Workflow keeps using a
  Hardware disabled mid-run.
- I7: `pkg/backend/kube` imports package `crd` for the shared selector. Cost: a layering wart, no cycle.
- Declined to judge, ruled: one Tinkerbell instance per cluster (CRDs are cluster-scoped; a second instance's objects
  are migrated by the first); CRD validation ratcheting relied on for migrated objects that the strict schema would
  reject; smee, tootles and UI rely on the 8c090ce5 goldens and the e2e; `ipmi` under `Only` allows both IPMI
  providers (Task 3 ruling); cluster-scoped references are a documented change; removing a translated Machine drops
  `spec.bmc` (upstream requires a host); API server load not measured (100 QPS, pages of 250); goreleaser exercised
  by CI on tag; the outside consumers are other repositories.

Deferred minors:

- A finished boot Job deleted by the migration before the old controller recorded it fails its Workflow (`BootFailed`).
- One dry-run probes the bridge; a lagging API server in an HA control plane could prune the first writes.
- Migrated Policy rule names (`<policy>-<rule>-<pattern>`) are not sanitized to the rule name pattern and length.
- A started legacy Workflow with no action yet gets `startTime` = creation and may time out at its first reconcile.
- `caBundleConfigMapRef` adds to the system roots where upstream replaces them (documented).
- From Task 14: a Workflow running across the upgrade gets its task `startTime` from its first report after it.
- From Tasks 3-12: an empty `tinkerbell.org/disabled` reads as disabled in the v1alpha1 view and the migration only;
  `currentTaskAction` duplicates `engine.Current`; no Disable route in the UI; netboot-time fallback differs between
  conversion and migration; no test for timeout 0; queue edge when `TemplateRenderedSuccess` flips back to True.
