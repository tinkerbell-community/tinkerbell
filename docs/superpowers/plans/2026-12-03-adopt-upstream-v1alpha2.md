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
    - port 623 with only an IPMI provider → `providerOptions.ipmiTool.port: 623` (D17);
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
  - `TestReportByULIDsAfterMigration`: a status migrated by `migrate.Workflow` from `workflow-running.json` accepts the report for the fixture's current ULIDs.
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

## After this plan (not part of it)

- **CAPT port** (D14), in its own plan. Inputs: HW §4.2 and WF §3.2. It needs this plan's api module, tagged `api/v0.29.0` once the user decides to release.
- **Release** (`v0.29.0`, `api/v0.29.0`, chart). Only on the user's go-ahead. The upgrade procedure is in MIGRATION.md.
