# Upstream PR #797 vs the fork's v1alpha2: Workflow, Task, Policy

> Archived 2026-12-03 from the analysis session. Paths under the session scratchpad (`S`, `.../scratchpad/`) now live in `evidence/` next to this file: `cases/`, `envtest-probe/`, `harness-hwbmc/`, `crd/` and the `*.txt`/`*.log` results. Go sources there carry a `.go.txt` suffix so the module build ignores them. Large binaries and exported type trees were not kept; regenerate them with `git show`. Decisions on the open questions are recorded in `design.md`.

Scope: `v1alpha2-migration` (d5469733, "fork") against `upstream/main` (39b5624f, "upstream"), types in
`api/v1alpha2/tinkerbell/{workflow,workflowstatus,task,policy,tinkerbell,attributes}.go`, docs
`API_STYLE_GUIDE.md`, `technical/v1alpha2/{workflow,task,policy}.yaml`, `templating.md`, fork `MIGRATION.md`.
Read-only analysis. Scratch worktrees (`wt-up`, `wt-fk` under the scratchpad) were used for envtest and are
removed at the end. The envtest harness and its raw output are kept outside the repo:
`.../scratchpad/envtest-probe-src/*.go` and `.../scratchpad/envtest-probe.log`.

Facts that frame everything:

- Upstream has NO runtime for the new shape. Outside `api/` and `crd/crd_test.go`, nothing in upstream/main
  imports `api/v1alpha2`. Upstream deleted `api/conversion` (and `api/v1alpha2/.../inventory`). So there is no
  upstream behaviour to merge; the fork's runtime, conversion and translators must be re-ported onto the new
  types, and every behavioural choice below is ours to make.
- The fork's v1alpha2 Workflow/Task/Policy types are the pre-#797 upstream types plus few deltas (Policy
  `config.namespace`, Action `command` pattern `^\S+$`, status `metadata.message`, `State` by name with numeric
  decode). `git diff 3f475e4a v1alpha2-migration -- <the four files>`: +69 / -6 lines.
- The fork's runtime is built around `status.metadata.{workflow,task,action}` "current" pointers and
  `status.renderedTasks[]` (ULID task/action IDs). Upstream status has NO current pointer; it records every
  Workflow Task and Action by name with a string state.

---------------------------------------------------------------------------------------------------------

## 1. Feature table

"Better" is a judgement for the merged result; "combine" says what to do.

| # | Capability | Fork shape | Upstream shape | Verdict / how to combine |
|---|---|---|---|---|
| 1 | Workflow tasks | `spec.tasks[]` positional, no name. Each: `agentID`, `taskRef{name,namespace}`, `hardware{hardwareRef{name,namespace}, bootOptions}`, `extra`, `timeoutSeconds`. AgentID AND hardwareRef may both be set (v1alpha1 worker + Hardware). Unbounded list. | `spec.tasks[]` is a map-list keyed by required `name` (DNS label, <=63, <=32 items). Each has `target` with exactly one of `hardwareRef{name}` (Agent = the Hardware's `spec.agentID`) or `agentID` (must name a `spec.agents[]` Workflow-scoped Agent with a WireGuard public key). `taskRef{name}` optional if `boot` is set. `boot` needs `hardwareRef`. `renderPolicy` OnCreate (default) / OnCheckIn. | Upstream is better (names make status addressable, XOR target removes a class of ambiguity, OnCheckIn is new). Adopt. LOSSES: (a) fork per-task "agent override + Hardware" is unrepresentable: ok iff `Hardware.spec.agentID == agentID`, else the task cannot be migrated/translated (CAPT uses lookupID, see 5.2). (b) hardware-less tasks (administrative Agents, auto-enrollment of an Agent with no Hardware) need `spec.agents` + a WireGuard key which nothing in the fork can supply. Proposal P1 below. (c) cross-namespace Task and Hardware refs (the fork allows Task refs across namespaces; Hardware already restricted to the Workflow's namespace). |
| 2 | Boot | `hardware.bootOptions{toggleNetboot bool, isoURL, bootMode netboot/isoboot/customboot, customboot{preOperations,postOperations []bmc.Operations}}` | `boot{method Netboot/ISOBoot/CustomBoot, netbootPolicy Unchanged/EnabledDuringTask, isoBoot{url}, customBoot{preOperations,postOperations []bmc.Operation}}`, MinProperties=1, CEL: isoBoot only with ISOBoot, customBoot iff CustomBoot. ISOBoot without url falls back to Hardware `osie.isoURL`. | Upstream is better (enum policy instead of bool, no iso url required, per-method sub-objects). Adopt as is. Behaviour to keep from the fork: ISOBoot with empty URL currently FAILS ("iso url must be a valid url"); upstream says fall back to `osie.isoURL`, adopt upstream. Operation vocabulary changes (`power On/Off/GracefulShutdown/ForceRestart/PowerCycle`, `bootDevice{name,override,mode}`, `virtualMedia{kind,state,url}`, `networkBootConfig{pxe,http}`, `secureBoot`) - shared with the BMC Job port, see 4.3. |
| 3 | env / vars / volumes | Workflow `globals{env,templateMap,volumes}`, `vars` (Workflow level only); task `extra{env,templateMap,volumes}`; Task `env,vars,references,volumes`. Precedence Task < globals < extra < Action (fork merges env at TASK level, Action env applied on top when served). | `TaskInputs{env,vars,volumes}` inlined at Workflow and Workflow Task level; Task keeps `env,vars,references,volumes`. Status actions carry env and volumes already merged (Task, Workflow, Workflow Task). | Upstream is better (one concept, no `templateMap`/`vars` duplication, `.workflow.spec.vars.k`). Precedence is identical. Combine: (a) merge into each ActionStatus when rendering, keeping Action env on top; (b) OPEN: task-level `vars`. Upstream documents only `.workflow.spec.vars`; a Workflow Task's `vars` is not addressable by name from a Task template. Recommend rendering `.workflow` for task i with `spec.vars` = Workflow vars overlaid by task i's vars (same rule as env) and documenting it. (c) `templateMap` -> `vars` collision with existing `vars` (CAPT writes both): see 4.1. |
| 4 | Workflow status | `metadata.{workflow,task,action}{id,name,agentID,hardware,state,startTime,endTime,executionDuration,message}`, `renderedTasks[]{name,env,volumes,taskMetadata,actions[]{Action,actionMetadata}}`, `bootOptions{allowNetboot{toggledTrue,toggledFalse},jobs}`, `globalTimeout`, `globalExecutionStop`, `conditions[]{type,status,reason,message,time}` (atomic). States Preparing/Pending/Running/Post/Success/Failed/Timeout stored by name, numeric (v0.27) still decoded. Printcolumns from `status.metadata.*`. | `startTime`, `conditions []metav1.Condition` (map by type; `Succeeded` Unknown/True/False, `Disabled`), `tasks[]` map by name: `{name,id,state Pending/Preparing/WaitingForAgent/Running/Finishing/Succeeded/Failed,reason,message,agentID,startTime,endTime,boot{netbootEnabledTime,netbootDisabledTime,jobs},actions[]{Action inline,id,state Pending/Running/Succeeded/Failed,reason,message,startTime,endTime}}`. No current pointer, no Timeout state (Failed + reason TimedOut). | Upstream is better for consumers (per-task and per-action visibility, standard conditions, no pointer to keep consistent). Cost: the engine must DERIVE "current task/action" (first non-Succeeded). Keep from the fork: nothing structural. Keep as extra condition type `TemplateRenderedSuccess` (the Conditions list is open) because CAPT reads it and the fork treats render errors as retryable (upstream models RenderFailed as a terminal Task failure). Numeric/legacy state decoding (`crd/states.go`, `State.UnmarshalJSON`) is migration-only code after this change. |
| 5 | Immutability, disabled | Spec is mutable. `spec.disabled *bool` holds a not-yet-started Workflow (ignored once started, per v1alpha2-edit-reflash-semantics). Controller rewrites the spec of v1alpha1-created Workflows onto Tasks before start (`rewriteToTasks` -> `client.Update`). UI `EnableWorkflow` sets `spec.disabled=false`. | Root CEL on `spec`: `self == oldSelf && task names unchanged` ("A Workflow runs once"). `tinkerbell.org/disabled` annotation (value = reason) holds it; `Disabled` condition. | Adopt both (upstream is better: matches the render-once reality, GitOps-friendly). CONSEQUENCES verified in envtest: any spec Update is rejected (I1, I4), so (a) the post-create `rewriteToTasks` Update must go (or the CEL needs a fork delta, 7.6), (b) UI toggle becomes an annotation patch, (c) tink-server enrollment sets the annotation at creation, (d) v1alpha1 clients can no longer edit spec fields (document in MIGRATION.md). |
| 6 | Action fields | `name`(no validation) `if image command(^\S+$) args env volumes namespaces{network,pid} retries int timeoutSeconds *int64 background bool`. Retries carried to the agent (proto `retries=13`, `actionRetries`, agent retry loop). `command` may be a PATH-resolved name (fork delta; needed by v1alpha1 Templates). | `name` MinLength 1 and unique (`+listMapKey=name`), `command` absolute path `^(/[^/ ]*)+$`, `retries *int32`, `timeoutSeconds *int64 >=1`, `background *bool`, NEW `privilegedModeDisabled *bool`, `namespaces{network,pid,mount,ipc}`. | Mixed. Take upstream types (pointers, uniqueness, new fields). Keep two fork deltas: command pattern `^\S+$` (v1alpha1 Template translation needs `sh`, envtest T2: upstream rejects it) and retry semantics (fork: N and 1 both mean one run, upstream text "zero means no retries"; the agent sends N attempts, keep). Fork runtime does NOT support the new fields: `proto.Namespaces` has only network/pid, no privileged flag (docker/containerd always privileged, k8s runtime never). Either extend the proto + runtimes, or reject Tasks that set `mount`/`ipc`/`privilegedModeDisabled` at render (RenderFailed) rather than silently ignore. Do not drop the fields: they are API. |
| 7 | Timeouts | `spec.timeoutSeconds` (0 = none), task `timeoutSeconds`, action `timeoutSeconds`. Workflow stop = `globalExecutionStop` computed from first action start; task clock starts at first action start. | Same names, `Minimum=1`. Workflow clock starts when it first acts (boot ops or agent pickup) = `status.startTime`; Workflow Task clock starts at its boot ops and INCLUDES post boot ops and retries. | Adopt upstream definitions; the engine's clocks move earlier (boot ops count). `0` is invalid upstream (W12/T8): every writer must omit instead of writing 0. |
| 8 | Policy: workflow auto-creation | `spec.rules.workflowAutoCreation[]{rules []AgentAttributes (typed Quamina pattern structs, OR), config{namespace(deprecated),addAttributes,disabled,globals,references,timeoutSeconds,tasks[]{extra,timeoutSeconds,taskRef}}}`. Winner = most matching patterns across RuleSets and Policies; ties alphabetical. Event = JSON of `pkg/data.AgentAttributes` (`networkInterfaces[].mac`). | `spec.workflowAutoCreation.rules[]{name,priority int32,attributesPattern (free object),config{addAttributes,disabled,env,vars,volumes,references,timeoutSeconds,tasks[]{name,env,vars,volumes,timeoutSeconds,taskRef}}}`. Winner = highest priority, ties namespace/Policy/rule name. Pattern addresses the `Attributes` record (`networkInterfaces.ports.mac`), lists written as objects. | Upstream is better (named rules, explicit priority, deterministic, free-form pattern is future-proof). Keep from the fork: (a) evaluation for v1alpha1 WorkflowRuleSets must stay on the legacy `pkg/data` shape and on "most patterns matched wins" (v1alpha1 contract, documented in AUTO_ENROLLMENT.md); (b) the fork already has `inBandAttributesFromAgent` which produces exactly upstream's `Attributes` shape, so build the Policy event from it. Combine selection: candidates = Policy rules (key: priority desc, then ns, policy, rule) and RuleSets (priority 0, key: patterns matched desc, ns, name); compare priority first, then for equal priority RuleSet-vs-Policy order by matched count only between RuleSets. State this in docs. Path rewrite table for stored patterns in 4.4. |
| 9 | Policy: reference access | `spec.rules.referenceAccess{hardware,task,workflow}{allow,deny []AccessRule{source{name,namespace,labels},reference{name,namespace,group,version,resource}}}`. NOT enforced anywhere (only the UI renders it). Actual enforcement = backend flags `--...reference-allow/deny-list-rules` (Quamina on `{source{name,namespace},reference{...}}`, implicit deny-all, allow overrides deny). | `spec.referenceAccess.rules[]{name,effect Allow/Deny,source{kind Hardware/Task/Workflow,match{namePattern,labelSelector}},reference{group,version,resource,match{...}}}`; deny wins, default deny, evaluated across Policies in the source's namespace; errors withhold the reference. | Upstream is better and strictly more precise, but also unimplemented there ("Future consumers"). The migration only has to carry stored data (4.4). Implementing enforcement is a separate feature: keep the flag rules as the default, add Policy rules on top following upstream's stated algorithm. Keep the flag evaluation event stable: `reference.namespace` must stay in the Quamina event (set to the source namespace) or operator patterns that mention it silently stop matching. |
| 10 | References | `Reference{group,name,namespace,resource,version}` in Hardware, Workflow, Task, Policy config; `SimpleReference{name,namespace}` with CEL "both or neither". Cross-namespace and cluster-scoped reads allowed (subject to flag rules / `Watches`). CAPT renders `namespace` and requires it to equal the machine namespace. | `Reference` has NO namespace: resolved in the namespace of the declaring object; `resource` DNS-label pattern, `version` pinned required. `SimpleReference{name}` only. | Upstream is better (closes the confused-deputy hole in guide rule 6). Behaviour change for anything referencing another namespace or a cluster-scoped kind: unrepresentable, must be detected at migration (4.5) and refused/annotated, never silently re-pointed. |
| 11 | Templating | v1alpha1 compat rendering (`.Hardware`, `.hardwareMap` keys, `.metadata_url`, `.references`), native render of Hardware -> Workflow -> Task. `.metadata_url` in Task data. Render all tasks at first reconcile. `.workflow.spec.globals.templateMap.k`, `.workflow.spec.tasks[i].agentID`. Translator (`ConvertTemplate`) rewrites v1alpha1 Template text onto these paths. | Same engine, same order. `.workflow.spec.vars.k`. `renderPolicy: OnCheckIn` re-renders Hardware, Workflow, Task when the Agent checks in. No `.metadata_url`, no compat mode, no Template at all. | Combine: upstream paths and render order; keep `.metadata_url` (a template datum, not an API field: no schema change; document it in the fork's templating.md as a fork addition); keep compat mode as fork-only runtime (needs the Template CRD, v1alpha1 data) but express its Workflow in upstream shape (4.1, 4.6). Implement `OnCheckIn` lazily: status tasks exist at create with `state Pending` and no actions; actions appear at check-in. Static templated strings in Task text must be rewritten at migration (4.2). |
| 12 | Auto-enrollment of Agent without Hardware | `policyWorkflow`/`ruleSetWorkflow`: task `agentID` only, no hardwareRef. | Only `target.agentID` + `spec.agents` + WireGuard. | Gap. Proposal P1. |
| 13 | CEL budget | no CEL on Workflow/Task/Policy except SimpleReference | Workflow spec (2 root rules), WorkflowTask (2), WorkflowTaskTarget (1), Boot (2), Operation XOR, url, secureBoot rules | Fine: all three CRDs install on apiserver 1.37 and max-size objects pass (6). |

### Fork-only capabilities upstream lacks, and how to add them in upstream's shape

Following API_STYLE_GUIDE (camelCase JSON, int32/int64, `+optional/+required` everywhere, `+listType` on every
list, optional structs are pointers, no namespaces in refs, bools default false and named `...Enabled`/`...Disabled`,
`*bool` with omitempty).

- P1. Auto-enrolled / administrative Agents with no Hardware and no key. Upstream: `WorkflowAgentAuthentication.wireguard`
  is `+required`. Proposal: make `Wireguard` an optional pointer and add a second member, exactly one required by
  CEL (`has(self.wireguard) != has(self.enrollment)`). `Enrollment *WorkflowAgentEnrollment` is "the Agent identified itself with `id` to the Tink server; no key" and is the only
  form a Policy may write. Policy's `policyWorkflow` writes `spec.agents=[{id, authentication:{enrollment:{}}}]` plus
  `target.agentID` for Hardware-less Agents; with Hardware it keeps `target.hardwareRef`. Alternative with no API
  change: enrolment only for Agents that have a Hardware (document the loss). Do not weaken `wireguard`.
- P2. Per-task Agent override on a Hardware target. Not recommended. Require `Hardware.spec.agentID` to be the Agent
  (CAPT can patch it, see 5.2). If ever needed: `target.hardwareRef` plus a separate optional `target.agentIDOverride`
  would have to relax the XOR rule, which upstream chose deliberately.
- P3. Non-absolute `command`. Keep the fork's `+kubebuilder:validation:Pattern=`^\S+$``. It also applies to
  `status.tasks[].actions[].command` (same Go type); envtest S7 shows a pattern violation in a rendered action blocks
  the whole status write.
- P4. `condition TemplateRenderedSuccess`. Add as an extra `metav1.Condition` type; no schema change.
- P5. `metadata_url`. Template data only; no change.
- P6. `Policy config.namespace`. Drop; its documented behaviour (rule skipped when it names another namespace) maps to "drop that rule at migration, record why".
- P7. Compat-mode marker. Keep annotation `tinkerbell.org/v1alpha1-template`; spec shape in 4.1.
- P8. Action retries on the wire. Keep proto field 13; unchanged by the type change.

---------------------------------------------------------------------------------------------------------

## 2. Field mapping fork-v1alpha2 -> upstream-v1alpha2

Legend: = identical, ~ transform, LOSSY / AMBIG flagged. "mig" is stored-object migration (section 7);
"conv" is the v1alpha1<->v1alpha2 conversion and translators.

### 2.1 Workflow spec

| fork path | upstream path | rule | lossy / ambiguous |
|---|---|---|---|
| `metadata.annotations[tinkerbell.org/v1alpha1-template]` | same | keep (compat marker) | |
| `spec.disabled` | `metadata.annotations["tinkerbell.org/disabled"]` | true AND Workflow not started (`status.metadata.workflow.state==0`): annotation value `"migrated from spec.disabled"` (reason must be non-empty to read as set). false/nil: absent. true but started: drop (fork ignores it once started). v1alpha1 conv: v1 `disabled=true` <-> annotation present; v1 explicit `false` kept in the stash. | started+disabled drop is a deliberate no-op |
| `spec.globals.env` | `spec.env` | = | |
| `spec.globals.volumes` | `spec.volumes` | = | |
| `spec.globals.templateMap` | `spec.vars` | merge into `vars` | AMBIG: `vars` already exists in the fork. CAPT writes both (templateMap = `device_1` + machine variables; vars = user `spec.vars`). On key collision the templateMap value wins (system-defined), count collisions, record an event/annotation. Task text reading `.workflow.spec.globals.templateMap.K` must be rewritten (2.3). |
| `spec.references[k].{group,name,resource,version}` | same | = | |
| `spec.references[k].namespace` | (none) | drop when empty or == `metadata.namespace` | LOSSY: namespace != object namespace, or cluster-scoped kinds: cannot migrate; the reference is kept out and the Workflow flagged (7.4) |
| `spec.timeoutSeconds` | `spec.timeoutSeconds` | 0/nil -> omit | if nil but `status.globalTimeout>0` (Template `global_timeout`), set it from status so the deadline survives |
| `spec.vars` | `spec.vars` | = (merged, see templateMap) | |
| (none) | `spec.agents[]` | none for migrated objects | Hardware-less tasks: LOSSY (P1) |
| `spec.tasks[i]` position | `spec.tasks[i].name` | native: `slug(annotation tinkerbell.org/v1alpha1-template-task of the Task, else Task name)`; compat: `"template"`; make DNS-label, <=63, unique (suffix `-2`...); keep original names in annotation `tinkerbell.org/v1alpha1-task-names` (JSON list) because status/UI/v1alpha1 views used them | AMBIG: names are not stable across versions; the annotation is the only record |
| `spec.tasks[i].agentID` | `spec.tasks[i].target.hardwareRef` when `Hardware.spec.agentID == agentID`; else `spec.agents`+`target.agentID` | native with Hardware: assert equality (read Hardware); also write `vars[<workerKey>]=agentID` when it came from a hardwareMap key | LOSSY/NOT MIGRATABLE when they differ (CAPT lookupID case, 5.2), or when there is no Hardware |
| `spec.tasks[i].hardware.hardwareRef.name` | `target.hardwareRef.name` | = | namespace must equal Workflow ns (already enforced by the engine) |
| `spec.tasks[i].hardware.hardwareRef.namespace` | (none) | drop | LOSSY if != Workflow ns (cannot occur for working Workflows) |
| `spec.tasks[i].hardware.bootOptions` | `spec.tasks[i].boot` | 2.1.1 | |
| `spec.tasks[i].extra.env` | `spec.tasks[i].env` | = | |
| `spec.tasks[i].extra.templateMap` | `spec.tasks[i].vars` | = | AMBIG: not addressable from Task templates upstream (see feature table row 3) |
| `spec.tasks[i].extra.volumes` | `spec.tasks[i].volumes` | = | |
| `spec.tasks[i].timeoutSeconds` | same | 0 -> omit | clock now includes boot ops |
| `spec.tasks[i].taskRef.name` | `spec.tasks[i].taskRef.name` | = | |
| `spec.tasks[i].taskRef.namespace` | (none) | drop if empty/== ns | LOSSY: cross-namespace Task: not migratable (CAPT `TaskRef.Namespace`) |
| (none) | `spec.tasks[i].renderPolicy` | write `OnCreate` explicitly | the CRD default is applied on READ (observed), so a Go-built object hashes differently from the stored one unless it sets it (stash hash, 2.6) |

Compat (v1alpha1-created, `engine.Compat`) Workflows: today one task `{hardware{hardwareRef,bootOptions}}`, no
taskRef. Upstream requires `taskRef` or `boot` (envtest W4 rejects hardware-only). Mapping: `tasks=[{name:"template",
target.hardwareRef, renderPolicy:OnCreate, boot: <mapped>}]`; when there are no boot options write the no-op marker
`boot:{netbootPolicy:Unchanged}` (accepted, envtest W5) and treat "boot with only netbootPolicy Unchanged" as "no
bootOptions" in v2->v1. With no hardwareRef the compat Workflow has `tasks` empty (empty spec accepted, W13).

#### 2.1.1 BootOptions -> Boot

| fork | upstream | note |
|---|---|---|
| `toggleNetboot: true` | `netbootPolicy: EnabledDuringTask` | `false` -> omit (Unchanged) |
| `bootMode: netboot / isoboot / customboot` | `method: Netboot / ISOBoot / CustomBoot` | v1alpha1 mode `iso` already folded to `isoboot` by conversion |
| `isoURL` | `isoBoot.url` | only with ISOBoot; ISOURL without isoboot is ignored by the fork -> drop. Empty URL with ISOBoot: fork failed at run time, upstream falls back to `osie.isoURL` (behaviour change, call out) |
| `customboot.preOperations` / `postOperations` | `customBoot.preOperations` / `postOperations` | op mapping 2.1.2 |
| all empty | omit `boot` | `Boot` has MinProperties=1 |

#### 2.1.2 bmc.Operations -> bmc.Operation (shared with the Job port; owner: BMC agent)

`powerAction on/off/soft/cycle/reset` -> `power On/Off/GracefulShutdown/PowerCycle/ForceRestart`; `status` has no
equivalent (LOSSY, drop with warning). `bootDevice{name pxe|disk|bios|cdrom|safe, persistent, efiBoot}` ->
`bootDevice{name PXE|Disk|BIOS|CDROM|Safe, override Persistent|Once, mode UEFI|BIOS}` (`efiBoot:false` -> `BIOS` is
faithful, but the fork engine itself derives it from the Hardware; AMBIG, prefer omit unless the user wrote it).
`virtualMediaAction{mediaURL,kind}` -> `virtualMedia{kind, state: Ejected if mediaURL=="" else Inserted, url}`.
`networkBootConfig{httpBootEnabled,pxeBootEnabled,httpBootURL,httpBootTLSMode string}` ->
`networkBootConfig{http{enabled,url,tlsMode None|OneWay}, pxe{enabled}}` (unknown tlsMode strings LOSSY).
One upstream Operation sets exactly one of power/bootDevice/virtualMedia/networkBootConfig/secureBoot (CEL): split a fork
Operations that sets several fields into several, in Rufio's apply order (the fork's `api/conversion/job.go` already
does this). `timeoutSeconds int64` -> `*int64` (0 -> nil). Operations are capped at 32 per list. A templated
`virtualMedia.url` that is not a URI after the template is rejected (envtest `ops5`), but `https://x/{{ .y }}.iso` passes.

### 2.2 Workflow status

Fork state -> upstream, per task j with current index c (`engine.TaskIndex(status.metadata.task.id)`, else first not
done). Task `Metadata.State` wins when it is Success/Failed/Timeout/Running.

| fork | upstream | rule |
|---|---|---|
| `metadata.workflow.state` 0 | `conditions[Succeeded]=Unknown reason Pending` (+ `Disabled=True` when the annotation is set and nothing started); `tasks` as rendered, all `Pending`; no `startTime` | |
| Preparing | task c `Preparing`; Succeeded Unknown/Running | |
| Pending | task c `WaitingForAgent`; Succeeded Unknown/Pending (or Running once started) | Pending in the fork also covers "between tasks": earlier tasks Succeeded, c WaitingForAgent |
| Running | task c `Running`; its current action Running/Pending | |
| Post | task c `Finishing`; actions all Succeeded | |
| Success | all tasks Succeeded; Succeeded=True reason Succeeded | |
| Failed | task c `Failed`; reason `ActionFailed` if an action Failed, `BootFailed` if a BootJob* condition is False or no action failed after pre-boot, else `ActionFailed`; Succeeded=False same reason | AMBIG: the fork does not record why. Use the failing action, then conditions, then message |
| Timeout | task c `Failed` reason `TimedOut` (action too when the action timed out); Succeeded=False reason TimedOut | upstream has no Timeout state |
| `metadata.workflow.message`, `.task.message` | task c `message`, Succeeded condition `message` | |
| `metadata.workflow.agentID`, `metadata.task.agentID` | `tasks[c].agentID` | the index `.status.metadata.task.agentID` becomes "agentID of the first non-terminal task" |
| `metadata.task.id`, `.action.id`, `.name`, `.state`, `.hardware` | derived (no pointer) | in-flight: the action with `metadata.action.id` is the first non-Succeeded action; keep its `state` (Pending = served, not yet reported; Running) |
| `renderedTasks[j].name` | `tasks[j].name` | MUST equal `spec.tasks[j].name` for native Workflows (2.1); for compat the template task names, sanitized only if a status name collides (status name has no pattern, envtest S8) |
| `renderedTasks[j].taskMetadata.id` | `tasks[j].id` | KEEP the ULID: the agent reports `task_id`/`action_id` back |
| `renderedTasks[j].taskMetadata.agentID` | `tasks[j].agentID` | |
| `renderedTasks[j].taskMetadata.state/startTime/endTime/message` | `tasks[j].state/startTime/endTime/message` | state per table above |
| `renderedTasks[j].taskMetadata.hardware`, `executionDuration` | (none) | derivable from spec / times |
| `renderedTasks[j].env`, `.volumes` | merged into each `actions[k].env/volumes` | env: task env then action env on top; volumes: task then action |
| `renderedTasks[j].actions[k].{name,image,command,args,volumes,namespaces,background,if}` | `tasks[j].actions[k].{...}` | = ; `retries int` -> `*int32` (>0 only); `timeoutSeconds` only if >0; `background` -> `*bool` only if true |
| `actions[k].actionMetadata.id` | `actions[k].id` | KEEP (see above) |
| `actions[k].actionMetadata.state` | `actions[k].state` | Pending/Running as is, Success->Succeeded, Failed->Failed, Timeout->Failed reason TimedOut |
| `actions[k].actionMetadata.startTime/endTime/message` | `startTime/endTime/message` | `executionDuration` dropped |
| `bootOptions.allowNetboot.toggledTrue/False` | `tasks[i].boot.netbootEnabledTime/netbootDisabledTime` | bool -> time: take the `time` of conditions `AllowNetbootTrue/False`; none -> migration time. AMBIG |
| `bootOptions.jobs[name]{uid,complete,existingJobDeleted}` | `tasks[i].boot.jobs[name]` | KEEP the key = the bmc Job object name (`netboot-<wf>[-<i>]`, `iso-mount-...`, `customboot-preparing-...`); assign to task i by the numeric suffix (none = 0). Compat: all to the first task |
| `globalTimeout` | `spec.timeoutSeconds` (if unset) | see spec |
| `globalExecutionStop` | `startTime = stop - globalTimeout` (else the first action `startTime`) | the deadline stays identical |
| `conditions[]{type,status,reason,message,time}` | `conditions[]` metav1.Condition: `lastTransitionTime=time` (else now), `reason` non-empty CamelCase (empty -> `Unknown`), plus derived `Succeeded`/`Disabled` | drop `BootJob*`, `AllowNetbootTrue/False`; keep `TemplateRenderedSuccess` (P4) |

Writes also need: no `Timeout`/`Post`/`Preparing` strings in task state (enum, S5), no duplicate action names inside a task (S6), at most 32 tasks, every rendered Action valid against the Action schema (S7).

### 2.3 Task

| fork | upstream | rule |
|---|---|---|
| `spec.actions[].name` | same | add: MinLength 1 and UNIQUE per Task. Existing Tasks with duplicates/empty names cannot be written: translate with suffixes `-2`, record; ConvertTemplate must reject duplicates (NotConvertible) instead of emitting them |
| `actions[].retries int` | `*int32` | 0 -> nil |
| `actions[].background bool` | `*bool` | false -> nil (style guide 9) |
| `actions[].timeoutSeconds` | same | 0 never written (min 1) |
| `actions[].command` | same | pattern: keep fork `^\S+$` (P3) |
| `actions[].namespaces{network,pid}` | + `mount`, `ipc` | additive; runtime support missing (row 6) |
| (none) | `actions[].privilegedModeDisabled` | additive |
| `spec.references[k].namespace` | (none) | drop; same rule as Workflow references (silently pruned by the API server, envtest T7: data loss if not detected first) |
| `spec.env/vars/volumes` | same | |
| TEXT inside any string field (`if`, `command`, `args`, `env`, `image`, `volumes`) | rewritten paths | `.workflow.spec.globals.templateMap.K` -> `.workflow.spec.vars.K`; `.workflow.spec.globals.env.K` -> `.workflow.spec.env.K`; `.workflow.spec.globals.volumes` -> `.workflow.spec.volumes`; `index .workflow.spec.tasks N` + `.agentID` (generated by ConvertTemplate from worker keys) -> `.workflow.spec.vars.<key>`; `.workflow.spec.tasks[N].extra.X` -> `.workflow.spec.tasks[N].X`; `.workflow.spec.tasks[N].hardware.hardwareRef` -> `...target.hardwareRef`; `.workflow.spec.tasks[N].extra.templateMap` -> `...tasks[N].vars`. Use the parse-tree rewriter already in `api/conversion/template.go` (`rewriteField`), not regexes. Hardware paths (`.hardware.spec.arch` etc.) are the Hardware port's job and must run in the same pass |

### 2.4 Policy

Fork `spec.rules.*` is NOT preserved by the API server: upstream has no `spec.rules`, so a fork-shaped Policy is pruned to `{}` on read and on write (envtest P1). Policies must be migrated before the schema swap.

| fork | upstream | rule / loss |
|---|---|---|
| `spec.rules.workflowAutoCreation[r]` (one rule, patterns OR) | `spec.workflowAutoCreation.rules[]`: ONE upstream rule per fork pattern | name `<policy>-<r>-<p>` (DNS label), same `config` copied; priority: set to the number of patterns of the fork rule (approximates "most patterns matched wins"; LOSSY: the fork counts matched patterns, not total) |
| `rules[p]` (typed `AgentAttributes`) | `attributesPattern` | path rewrite below; value shapes unchanged (Quamina) |
| `config.namespace` | (none) | if set and != Policy ns the fork SKIPPED the rule: do not migrate that rule, annotate; else drop |
| `config.addAttributes` | same | |
| `config.disabled` | same (`*bool`) | runtime: create the Workflow with the disabled annotation |
| `config.globals.env/volumes/templateMap` | `config.env/volumes/vars` | as 2.1 |
| `config.references` | `config.references` | namespace dropped (same rules) |
| `config.timeoutSeconds` | same | 0 -> omit |
| `config.tasks[i]` positional | `config.tasks[i].name` required | name `slug(taskRef.name)` unique, else `task-<i>` |
| `tasks[i].extra.{env,templateMap,volumes}` | `tasks[i].{env,vars,volumes}` | |
| `tasks[i].taskRef.{name,namespace}` | `tasks[i].taskRef.name` (required, no namespace) | namespace != Policy ns: LOSSY, not migratable (rule skipped + annotated) |
| (none) | `tasks[i].timeoutSeconds` min 1 | |
| `spec.rules.referenceAccess.{hardware,task,workflow}.{allow,deny}[]` | `spec.referenceAccess.rules[]{name,effect,source{kind,match},reference{group,version,resource,match}}` | one rule per (kind, effect, entry, resource, version, group): source `name` FieldPattern -> `source.match.namePattern`; `labels` FieldPattern LOSSY (Quamina pattern on labels -> LabelSelector only if each alternative is a literal `k=v`; else drop + annotate); `namespace` patterns dropped (implicit "same namespace"; LOSSY); reference `group/version/resource` FieldPattern are multi-valued/wildcard upstream exact strings: expand literals, wildcards LOSSY; reference `name` -> `reference.match.namePattern`; empty `match` is invalid (MinProperties 1): use `labelSelector:{}` only if the fork rule meant "any" (explicitly) else skip. Since the fork never enforced them, losing precision here is low risk; do not invent enforcement |

Stored `rules` path rewrite (fork typed `AgentAttributes` = `pkg/data` shape -> upstream `Attributes`, per the fork's
own `inBandAttributesFromAgent`): `cpu.totalCores|totalThreads` =; `cpu.processors.*` -> `cpu.sockets.*` with
`processors.id` -> `sockets.slot` and the value turned into a STRING (id 0 -> "0"; numeric and string do not match in
Quamina); `memory.*` =; `blockDevices.*` = (name, controllerType, driveType, sizeBytes, physicalBlockSizeBytes, vendor,
model, wwn, serialNumber, path); `networkInterfaces.name` = but `networkInterfaces.{mac,speedMbps,enabledCapabilities,lldpNeighbors}`
-> `networkInterfaces.ports.{...}`; `pciDevices.product` -> `.model` (vendor/class/driver =); `gpuDevices.product` -> `.model`;
`chassis.serial` -> `chassis.serialNumber`; `bios.version` -> `bios.firmwareVersion`; `baseboard.product` -> `.model`,
`baseboard.version` -> `.firmwareVersion`; `product.*`, `chassis.vendor`, `bios.vendor|releaseDate`, `baseboard.vendor|serialNumber` =.
Upstream's example `networkInterfaces.ports.mac` only matches an event built in the new shape, so the runtime must build
the Policy event from `inBandAttributesFromAgent`, while WorkflowRuleSets keep the legacy event.

### 2.5 Shared types

| fork | upstream | rule |
|---|---|---|
| `Reference.namespace` | (removed) | see 2.1/2.3/2.4 |
| `SimpleReference.namespace` + CEL | (removed) | |
| `FieldPattern`, `PatternValue` | same | |
| `AgentAttributes` + `CPU, Memory, Block, Network, PCI, GPU, Chassis, BIOS, Baseboard, Product, Processor, LLDPNeighbor` pattern structs | removed (upstream `attributes.go` is now the Hardware inventory `Attributes` data) | Policy uses free `AttributesPattern`; if the fork keeps its typed structs they must move out of the `tinkerbell` package (name clash: `CPU`, `Memory`, `BIOS`, ... now exist upstream as DATA types) |
| `State`, `ConditionType`, `BootMode`, `WorkflowCondition`, `Metadata`, `TaskWithMetadata`, `ActionWithMetadata`, `BootOptionsStatus`, `AllowNetbootStatus`, `WorkflowMetadata`, `Extra`, `WorkflowHardware`, `BootOptions`, `Customboot`, `Rules`, `ReferenceRules`, `RuleLists`, `AccessRule`, `SourcePattern`, `ReferencePattern` | gone | keep as unexported legacy copies for the migrator only (7.2); `JobStatus` is kept upstream |

### 2.6 v1alpha1 <-> v1alpha2 conversion and translators (api/conversion)

Hub stays v1alpha2. Change list, function by function:

- `WorkflowToV1Alpha2` (`workflowSpecToV2`, `bootOptionsToV2`): spec as 2.1 compat mapping: `templateRef` -> annotation; `hardwareMap` -> `vars`; `disabled` -> annotation (value `"v1alpha1 spec.disabled"`); `hardwareRef` + `bootOptions` -> `tasks[0]{name:"template", target.hardwareRef{name}, renderPolicy:OnCreate, boot}`; marker `boot:{netbootPolicy:Unchanged}` when no boot options. Keep `AnnotationTemplate`. The stash `SpecHash` is `hashOf(dst.Spec)`: the new spec JSON differs from every stored one, and the API server adds `renderPolicy` default on read. Every builder must set `renderPolicy: OnCreate` explicitly, and migration must recompute the hash (7.3), or v1alpha1 reads of migrated objects fall into the "changed" path and lose exact round trip.
- `WorkflowToV1Alpha1` (`workflowSpecToV1`, `bootOptionsToV1`, `restoreWorkflowV1`): `vars` -> `hardwareMap`; `tasks[0].target.hardwareRef` -> `hardwareRef`; `boot` -> `bootOptions` (Unchanged-only boot = none); annotation -> `templateRef`; `tinkerbell.org/disabled` -> `disabled=true`. `restoreWorkflowV2`/`restoreWorkflowV1` field lists change accordingly (`References/TimeoutSeconds/Vars/Globals.Env/Volumes` become `References/TimeoutSeconds/Env/Volumes/Vars` ...).
- `workflowStatusToV2`: implement 2.2 from the v1alpha1 status (`state`, `currentState`, `tasks[]` with actions, `conditions`, `templateRendering`, `bootOptions`) with the same derivation, ULIDs from `tasks[].id`/`actions[].id`; `ActionToV1Alpha2` returns an `ActionStatus`.
- `workflowStatusToV1`: invert: `state` from the `Succeeded` condition + first non-terminal task (Preparing/Finishing -> PREPARING/POST, WaitingForAgent -> PENDING, Running -> RUNNING, Failed+TimedOut -> TIMEOUT); `currentState` from the first non-Succeeded task/action; v1 `Task.Environment` cannot be recovered (env is merged into actions): put it in each v1 action's `environment` (LOSSY, v1 clients do not drive execution); `templateRendering` from `TemplateRenderedSuccess`.
- `ConvertTemplate`: emit upstream TaskSpec; `hardwareMap` keys -> `.workflow.spec.vars.<key>` (was `.workflow.spec.globals.templateMap.<key>`); worker keys -> `.workflow.spec.vars.<key>` (drop the `index .workflow.spec.tasks i .agentID` rewrite: `target.agentID` is a different concept now); NotConvertible additions: duplicate/empty action names, non-DNS-label task names after sanitizing collide, more than 32 tasks, `mount/ipc` n/a; keep `metadata_url`. `TemplateTaskNames`, `TemplateTasks` unchanged (Task objects keep their names and annotations).
- `RewriteWorkflowToTasks`: becomes a creation-time-only helper (CAPT already calls it before `Create`; the controller must not call it post-create). New inputs: the Hardware `spec.agentID` (add a param or a lookup func) so it can refuse when `worker != Hardware.spec.agentID` or no Hardware (-> NotConvertible, runs in compat mode). Builds `WorkflowTask{name: slug(templateTask), target.hardwareRef, renderPolicy OnCreate, taskRef{name}, boot (only on the template with a single task, existing rule), vars via Workflow spec.vars}`; `spec.timeoutSeconds` from `global_timeout`.
- `WorkflowRuleSetToPolicy`: emit `workflowAutoCreation.rules[]` per rule pattern (`name = <rs>-<i>`), `attributesPattern` = the v1alpha1 pattern string parsed as JSON and PATH-REWRITTEN with 2.4 (v1alpha1 patterns are written against the legacy shape and the Policy event is in the new shape), `config.vars` from `template.kvs`, `config.tasks[].name`; requirement "every task's worker is the enrolling Agent" stays.
- `stash.go`: `stash[v1alpha2.WorkflowSpec,...]` payloads inside `conversion.tinkerbell.org/v1alpha2` annotations on v1alpha1-stored objects embed the OLD v2 spec JSON; none are stored (v1alpha2 is storage) except Workflows created through v1alpha1 mid-flight, which carry `conversion.tinkerbell.org/v1alpha1` with `SpecHash` of the old v2 spec: rehash (7.3).
- `pkg/conversionwebhook/handler.go`: wiring unchanged.

---------------------------------------------------------------------------------------------------------

## 3. Consumer impact

Port size S (<1 day), M (1-3 days), L (>3 days), rough.

### 3.1 Fork packages

| package / file | changed fields it uses | size |
|---|---|---|
| `tink/controller/internal/workflow` (`reconciler.go`, `render.go`, `pre.go`, `post.go`, `job.go`, `hardware.go`, `convert.go`, `rewrite.go`, `template_validator.go`) | `Spec.Disabled`, `Spec.Globals`, `Spec.Tasks[].{AgentID,Extra,Hardware.{HardwareRef,BootOptions},TaskRef.Namespace}`, `Status.Metadata.{Workflow,Task,Action}`, `Status.RenderedTasks[].{Metadata,Env,Volumes,Actions}`, `Status.BootOptions.{AllowNetboot,Jobs}`, `Status.GlobalTimeout/GlobalExecutionStop`, `Status.SetCondition*`, `WorkflowCondition`, condition types `BootJob*`, `AllowNetbootTrue/False`, `TemplateRenderedSuccess`, `bmc.Operations`, `State*`, `Reference.Namespace` cast in `renderCompat` (`v1alpha2.Reference(rf)` will not compile: field sets differ). `rewriteToTasks` does `client.Update` of spec (blocked by immutability). State machine: derive current task/action, per-task boot (Preparing/Finishing), timeouts from `startTime`, conditions via `meta.SetStatusCondition`. | L |
| `tink/internal/engine/engine.go` | `Compat` (TaskRef), `Boot/BootBefore/BootAfter` (`Hardware.BootOptions`), `HardwareRef`, `TaskDone`, `NextTask`, `TaskIndex`, `Advance` (`Status.Metadata.Task`, `RenderedTasks[].Metadata`) | M-L (rewrite on derived status; pure functions, easy to test) |
| `tink/server/internal/grpc` `grpc.go` (GetAction/ReportActionStatus), `enrollment.go`, `auto.go`, `discovery.go`, `hardware.go` | `Status.RenderedTasks`, `Status.Metadata.*` current-state writes in GetAction, `resolveAction` (current pointer), `isAgentTerminalWorkflowState`, `workflowAwaitsAgent` (`ByTaskAgentID`), enrollment: `Rules.WorkflowAutoCreation[].{Rules,Config.{Namespace,Disabled,Globals,References,Tasks}}`, `policyWorkflow` (AgentID + Hardware), `ruleSetWorkflow`, `matchEvent` | L (grpc.go), M (enrollment: per-rule priority selection, event shape, annotation for disabled, P1) |
| `tink/controller/internal/translate` (`ruleset.go`, `translate.go`, `template.go`) | `Policy.Spec.Rules.WorkflowAutoCreation`, `storedPolicySpec` (compares as the API server stores it), Task create/compare | M |
| `pkg/backend/kube` `index.go`, `workflows.go`, `tasks.go`, `reference.go` | index `.status.metadata.task.agentID` -> first non-terminal `status.tasks[].agentID`; index `.spec.tasks.agentID` -> hardwareRef names resolved via Hardware `spec.agentID` (spec no longer holds agent IDs for Hardware targets); `ReadTask` cross-namespace comment/logic; `ResolveReferencesFor` reads `rf.Namespace` and `b.Watches(rf.Namespace)` (use the source namespace) | M |
| `pkg/backend/kube` `render_store.go`, `render_v1alpha2.go`, `rendered.go`, `hardware.go`, `secondstar.go`, `file/hardware.go` | Hardware side only (Reference shared type) | S (Hardware port covers it) |
| `ui/internal/http` `workflow_view.go`, `kube.go`, `policies.go`, `tasks.go`, `hardware_view.go` | `Spec.Disabled` read and `EnableWorkflow` (becomes annotation patch), `Spec.Globals`, `Spec.Tasks`, `describeBootOptions`, `Status.Metadata.*` rows, conditions, `Spec.Rules.*` display, Reference rows | M |
| `crd/states.go` | `v1alpha2.State` numeric decode | S (keep for the bridge run, then delete) |
| `crd/deprecated.go` | `compat()` (TaskRef), `templateBlockers`: `wf.Status.Metadata.Workflow.State != 0 || len(RenderedTasks)>0` -> "not started" = `status.startTime == nil` | S |
| `crd/crd.go` | new step in `MigrateAndReady` (7.2) | M-L (new migrator, gate, tests) |
| `api/conversion` (`workflow.go`, `template.go`, `translate.go`, `stash.go`, tests) | everything in 2.6 | L |
| `pkg/conversionwebhook/handler.go` | none (signatures kept) | S |
| `tink/agent`, `pkg/proto`, `smee`, `tootles`, `rufio` | none for Workflow/Task/Policy; `mount`/`ipc`/`privilegedModeDisabled` need proto+runtimes only if supported | S (decide row 6) |
| `tink/internal/e2e/engine_test.go`, `*_test.go` across the above | fixtures use old shape | L (mechanical, large) |

### 3.2 CAPT (`~/src/tinkerbell-community/cluster-api-provider-tinkerbell`, origin/main 37e1da8)

What it constructs and reads:

- Constructs `tinkv2.Workflow` (`controller/machine/tasks.go` `taskWorkflow`): `Spec.Globals.TemplateMap` (`device_1` = `hardwareLookupID(hw)` + machine variables), `Spec.References`, `Spec.Vars`, and per task `AgentID` (= lookupID), `TaskRef{Name,Namespace}`, `Hardware{HardwareRef{Name,Namespace}, BootOptions}`. Name = TinkerbellMachine name, created once, deleted with the machine, never updated.
- Constructs `tinkv2.Task` (inline Tasks, `inlineTask`: `Spec = *TaskInline.DeepCopy()`), reads Tasks for `taskRef` (cross-namespace via its own `TaskRef.Namespace`).
- Reads: `Status.Metadata.Workflow.State` (Failed/Timeout/Preparing..Post/Success), `Status.Conditions` `TemplateRenderedSuccess` (`notRenderedMessage`), `Spec.Tasks[0].Hardware.BootOptions` (`defaultBootOptions`, `templatedBootOptions`).
- Uses `conversion.ConvertTemplate`, `conversion.RewriteWorkflowToTasks`, `conversion.TemplateTasks`, `conversion.WorkflowToV1Alpha2` (compat path: builds a v1alpha1 Workflow and converts it), `conversion.HardwareToV1Alpha1/HardwareBMCRef`, `conversion.AnnotationV1Alpha1`, `NotConvertibleError`. All of `api/conversion` therefore must stay in the fork `api` module (upstream deleted it).
- API embeds Tinkerbell types in its OWN CRD: `TinkerbellMachine.spec.tasks[].taskInline *tinkv2.TaskSpec` and `spec.tasks[].bootOptions *tinkv2.BootOptions` (and the cluster's `tasks`). `WorkflowReference` and `TaskRef` are CAPT's own structs and keep `namespace`.

What CAPT must change:

1. `taskWorkflow`: write `spec.vars` = machine variables + `device_1` + user `spec.vars` (collision rule from 2.1: system keys win, warn), `spec.references` (no namespace), `tasks[i]{name: slug(machine task name), target.hardwareRef{name}, taskRef{name}, renderPolicy OnCreate, boot}` from the entry's `bootOptions`. `AgentID` disappears: the Agent is `Hardware.spec.agentID`. CAPT's `hardwareLookupID` is `lookupID` first, then `agentID`. Hardware with `instance.lookupID != spec.agentID` (or empty `agentID`) cannot run: CAPT must require `spec.agentID == lookupID`, patch it (it already patches Hardware annotations), or fail with a clear event. Needs a decision.
2. `TaskRef.Namespace` (CAPT API) can only equal the Workflow's namespace now; reject others with a clear error, keep the field (API stays), default to the Tinkerbell namespace as today.
3. Status reading: replace the state switch by the `Succeeded` condition (True success; False reason `TimedOut` timeout, other failed; Unknown/absent in progress); `notRenderedMessage` reads the retained `TemplateRenderedSuccess` condition (P4) or a Task `RenderFailed`.
4. `references.go`/`pkg/workflowref`: `Render` returns a `tinkv2.Reference` without `Namespace`; CAPT still validates "namespace resolves to the machine namespace" on its own type.
5. Compat path (`v1alpha1Workflow` -> `conversion.WorkflowToV1Alpha2`) keeps working through the ported converter; `nativeWorkflow` uses the ported `RewriteWorkflowToTasks` (new Hardware-agent argument).
6. Docs: QUICK-START tells users to read `{{ .workflow.spec.globals.templateMap.device_1 }}` and `<variable>` in their own Tasks. Those must become `{{ .workflow.spec.vars.device_1 }}`. USER Tasks that CAPT does not own (`taskRef`) also contain these paths and will fail to render after the Tinkerbell upgrade unless rewritten by the Tinkerbell Task migration (2.3). Inline Tasks live in TinkerbellMachine objects (CAPT API): CAPT needs its own migration of stored `taskInline` text (same rewriter).

Is the CAPT API affected? YES, through the embedded types, unless decoupled:

- `spec.tasks[].bootOptions` is `*tinkv2.BootOptions`: regenerating CAPT's CRD against the upstream types changes the field to `boot`-shaped data (`bootMode`/`toggleNetboot`/`isoURL`/`customboot` vanish). Stored TinkerbellMachines (CAPT `v1beta2` is the storage/hub version) would be pruned on read. Recommended: do not follow the Tinkerbell type; give CAPT its own `BootOptions`/`MachineTaskSpec` types in `api/v1beta2` (a byte-identical copy of today's fork types) and convert to `Boot`/`TaskSpec` in the controller. Then `TinkerbellMachine spec.tasks[].bootOptions`, `references` and `vars` are unchanged for users.
- `spec.tasks[].taskInline *tinkv2.TaskSpec`: upstream TaskSpec is stricter (unique non-empty action names, command pattern, `timeoutSeconds>=1`, retries `*int32`); even with the fork's relaxed command pattern, stored machines with duplicate action names would fail on the next spec write. A CAPT-owned copy avoids that and CAPT validates/normalizes before creating the Task.
- If CAPT instead embeds upstream types, it needs a new API version (v1beta3) or a conversion, i.e. a CAPT breaking change.
- Version skew: CAPT is also used against an external Tinkerbell. A CAPT built for the new shape creates Workflows an old Tinkerbell prunes and rejects (required `name`/`target` missing is not the problem there; the old CRD simply loses `target`/`name`): publish a compatibility matrix and either lockstep release or detect the served shape (CRD schema has `spec.tasks[].target`) for one transitional CAPT release. Size: M (CAPT code) + M (CAPT API decoupling, CRD regen, docs) + S (docs).

---------------------------------------------------------------------------------------------------------

## 4. Validation risks (envtest evidence)

Method: kube-apiserver 1.37.0 + etcd from `~/.local/share/kubebuilder-envtest/k8s/1.37.0-linux-amd64`, run via
`controller-runtime` envtest in a scratch worktree of upstream/main. CRDs: upstream's committed
`crd/bases/v1alpha2/tinkerbell.org_{workflows,tasks,policies}.yaml` (controller-gen v0.23.0 output; I confirmed
controller-gen v0.21.0 differs only in `namePattern` `minItems`/`listType`). Raw output:
`.../scratchpad/envtest-probe.log`; every row below is a result I saw, not an inference.

| id | action against the upstream CRD | result | consequence for the fork |
|---|---|---|---|
| W1 | create a fork-native Workflow (CAPT task path) | rejected: `spec.tasks[0].name` and `target` required; `globals`, `hardware`, `agentID`, `references.*.namespace` pruned (warnings only) | every writer must be ported (CAPT, enrollment, translators) |
| W2 | create a compat Workflow as the conversion emits it | rejected the same way | converter must emit `name`/`target` |
| W4/W5 | task with neither taskRef nor boot / with only `boot:{netbootPolicy:Unchanged}` | W4 rejected ("at least one of taskRef or boot"); W5 accepted | compat/Hardware-only tasks need the Unchanged marker |
| W6 | `target.agentID` with no `spec.agents` (Policy enrollment of Hardware-less Agent) | rejected by CEL | P1 |
| W7/W8 | Workflow-scoped agent with key / `boot` on an agentID target | accepted / rejected (boot needs hardwareRef) | |
| W9-W11 | duplicate task names; name `Install OS`; target with both agentID and hardwareRef | all rejected (listType map duplicate; DNS-label pattern; XOR + agents CEL) | template task names must be slugged; fork per-task shape is invalid |
| W12 | `timeoutSeconds: 0` | rejected (>=1) | omit instead of 0 |
| W13 | `spec: {}` | accepted | compat Workflow with no hardware ok |
| W14 | 33 tasks | rejected (MaxItems 32) | >32-task Templates are not convertible; status `tasks` also capped at 32 |
| S1/S2/S4 | status condition without `lastTransitionTime` (the fork's `time` is pruned) / empty reason | rejected, and the WHOLE status write fails | conditions must be real `metav1.Condition` |
| S3 | upstream-shaped status | accepted | |
| S5 | task state `Timeout` | rejected (enum: Pending, Preparing, WaitingForAgent, Running, Finishing, Succeeded, Failed) | map Timeout -> Failed+TimedOut |
| S6 | duplicate action names in status | rejected | uniqueness must hold in the RENDERED task (an `if`-skipped duplicate is fine) |
| S7 | status action with `command: sh` | rejected: Action pattern is enforced inside `status.tasks[].actions[]` | keep the relaxed pattern (P3); validate rendered Actions before writing status, else one bad rendered value wedges every status update of that Workflow |
| S8 | status task named `Install OS` not in spec | accepted | compat status names are free |
| I1/I4 | change `spec.timeoutSeconds` / `spec.vars` | rejected by the immutability CEL | no spec Updates, ever (rewriteToTasks, UI toggle) |
| I2/I3 | add/remove `tinkerbell.org/disabled` | accepted | |
| T1 | upstream Task incl. mount/ipc/privilegedModeDisabled | accepted | |
| T2-T4 | `command: sh`; `/bin/{{ .x }}` ; `{{.x}}` | all rejected by `^(/[^/ ]*)+$` | pattern delta mandatory for translated Templates; templates containing spaces are rejected under either pattern |
| T5/T6/T8 | duplicate / empty action names; `timeoutSeconds: 0` | rejected | |
| T7 | Task reference with `namespace` | accepted but namespace silently pruned | a cross-namespace Task reference changes meaning silently: detect before migrating |
| T9/T10 | empty actions list; action name with space | accepted | |
| P1 | fork-shaped Policy (`spec.rules...`) | accepted, stored as `spec: {}` (pruned) | silent total data loss for every fork Policy if the schema is swapped without migrating |
| P2-P8 | upstream Policy with fork-style pattern paths accepted (free object); non-object pattern rejected; empty pattern accepted; empty `match` rejected (MinProperties); `config.namespace` pruned; rule name `Rule_1` rejected | | free-form pattern: runtime must validate with Quamina at admission-equivalent time (the CRD never will) |
| ops | 32 tasks x (32 pre + 32 post) operations; isoBoot url `https://x/{{ .hardware.spec.agentID }}.iso`; virtualMedia url fully templated | accepted; accepted; rejected (format uri) | |
| size | Workflow with 25000 vars (~780 KB) x 32 tasks: create, metadata patch, status update with 32 tasks x 100 actions | all accepted | CEL cost: no static-budget failure at CRD install, no runtime-cost failure at these sizes |

Migration-specific results (the dangerous ones), install the FORK CRDs, create in-flight fork objects, then replace
the CRD spec in place with upstream's (same version name `v1alpha2`):

| step | result |
|---|---|
| read stored objects | the API server prunes on read: Workflow spec becomes `{tasks:[{renderPolicy:OnCreate,taskRef:{name}}], timeoutSeconds}`, status keeps only `conditions` (without `time`); `renderPolicy` default appears; Policy reads as `{}`; the Task keeps `command: sh` |
| status update on the legacy-shaped stored Workflow | REJECTED: spec CEL errors `no such key: name` / `no such key: target` (runtime error, not ratcheted) |
| metadata-only patch (annotation) | REJECTED: `spec.tasks[0].name` and `target` Required |
| rewrite spec to the new shape | REJECTED: immutability CEL |
| delete | works |
| Policy and Task | writable (no immutability): rewrite to the new shape works; a Task stored with `command: sh` still accepts metadata patches (ratcheting) |

So after a naive swap every in-flight and stored Workflow is permanently wedged (cannot be reconciled, patched, or
repaired, only deleted) and every Policy has lost its rules in the API's view. This is the central migration risk.

Other validation notes:

- Defaulting: `renderPolicy` has the only default; it is applied when reading, so Go-built objects hash differently
  from stored ones (stash hash) unless set explicitly.
- Unknown-field handling: the CRD prunes with a warning, not an error. Clients on controller-runtime log warnings
  and carry on, which hides shape mismatches (CAPT against a newer/older Tinkerbell).
- CEL runtime errors are not ratcheted: any stored object missing a key a root rule dereferences blocks all writes,
  including finalizer removal.
- `Policy.attributesPattern` is `PreserveUnknownFields`: Quamina validity is not checked by the API server.

---------------------------------------------------------------------------------------------------------

## 5. Recommendation: moving live objects to the upstream shape under the same version name

Because the API server prunes on read, rejects every write of a legacy-shaped Workflow (4), and Policies lose
`spec.rules` in the API's view, the data MUST be rewritten while a schema that still accepts both shapes is installed.
I verified this "bridge" approach in envtest (`bridge_test.go`).

### 5.1 Expand / migrate / contract

1. Phase A - bridge CRDs (new Go types are upstream's; the bridge schema is generated from them):
   - same structure as upstream's CRD, but: no `required`, no `x-kubernetes-validations`, `x-kubernetes-preserve-unknown-fields: true` on spec/status objects (NOT on `metadata`), and every `x-kubernetes-list-type: map` turned into `atomic` (list-map keys must be required, which legacy items lack; envtest rejected the first attempt for exactly this). Legacy fields (`globals`, `hardware`, `agentID`, `metadata`, `renderedTasks`, ...) therefore survive reads and writes.
   - Policy and Task need only a schema that keeps unknown fields (their legacy and new shapes do not conflict structurally; Policy `spec.rules` and `spec.workflowAutoCreation` can coexist).
2. Phase B - migrate every Workflow, Task and Policy in a new `crd` step (next to `NameWorkflowStates`, using the same dynamic-client, retry-on-conflict, `FieldManager: tinkerbell-storage-migration` pattern), idempotent, per object:
   - decode the legacy JSON into unexported legacy copies of the fork types (their `State.UnmarshalJSON` also decodes v0.27 numeric states, so `NameWorkflowStates` is not a prerequisite),
   - compute the upstream object with the pure functions of section 2 (put them in `api/conversion`, they are also the v1alpha1 converters),
   - `Update` (spec + metadata) then `UpdateStatus` (status). Replace whole spec/status so no legacy key survives. Mark done with annotation `tinkerbell.org/api-shape: "2"` (metadata is outside every CEL rule). Objects that cannot be migrated (7.4) get the annotation `tinkerbell.org/migration-blocked: <reason>`, a Warning event, and are left in the legacy shape.
3. Phase C - contract: apply the strict upstream CRDs (immutability, required, listType map) only when a full list of the three kinds shows every object annotated and nothing blocked. If anything is blocked: stay on the bridge CRD, keep the controllers and the Tink server serving only migrated objects, log it loudly, readiness stays false until fixed or deleted (same posture as `RemoveDeprecated`'s "keeping deprecated CRD").

Single release or two? One release that does A, B, C in order inside `MigrateAndReady` is enough and avoids shipping a
long-lived bridge (the apply-then-migrate order already exists: CRDs are applied, `Ready`, `MigrateStorage`,
`NameWorkflowStates`). Make A idempotent and skip it when the strict CRD is already in place with no legacy objects.
Prefer two releases (N: A+B and the new runtime tolerating both; N+1: C) if you want rollback: in N, write the new
fields and KEEP the legacy fields (expand), so N-1 can still run; N+1 contracts and drops them. If the deployment
accepts "no rollback after upgrade" (the fork already says so for v0.26 in MIGRATION.md), the single release is simpler.

### 5.2 Components and ordering at startup

- The pod's readiness stays false until C is done (as for the v1alpha1->v1alpha2 storage move; chart `maxSurge: 0`, `maxUnavailable: 1` already ensures old and new do not run together; leader election covers the rest). Run B before the Tink controller and the Tink server start serving.
- Order of kinds: Tasks first (so Workflow migration can validate taskRefs and so translated Task text is final), Policies, then Workflows.
- Task text rewrite (2.3) runs on every Task, on Workflow spec strings, on Policy `config` strings, AND on CAPT `taskInline` text (separate CAPT migration). Without it, user Tasks reading `.workflow.spec.globals.templateMap.*` fail to render (silently the next Workflow).
- Also run the Hardware port's template-path rewrite in the same pass if Task text mentions `.hardware.spec.arch` etc.

### 5.3 In-flight Workflows (running on an agent during the upgrade)

A Workflow can be Preparing (BMC boot job running), Pending (waiting for the agent), Running (action executing on the agent), Post, or between tasks.

- The migration must preserve IDs and positions, nothing else matters to the agent:
  - `tasks[j].id` = the ULID of `renderedTasks[j].taskMetadata.id`; `actions[k].id` = `actionMetadata.id`; `tasks[j].agentID` as is; the agent reports `workflow_id=ns/name`, `task_id`, `action_id`, `agent_id` and the server finds the action by those IDs (`ReportActionStatus`), so an action that was running keeps being matched.
  - Derive state by the table in 2.2. The current action is the one named by `status.metadata.action.id` (state Pending = served, not yet reported; Running = executing); earlier actions Succeeded; later Pending.
  - Keep `startTime` so the Workflow deadline is unchanged (`globalExecutionStop - globalTimeout`), and copy `globalTimeout` into `spec.timeoutSeconds` if unset.
  - Keep bmc Job names as `tasks[i].boot.jobs` keys, so already-created Jobs (owned by the Workflow) are adopted, not recreated; `netbootEnabledTime` from the condition time so "netboot is on for the Task" is not repeated or forgotten (`toggledTrue` must still turn off after success).
  - Compat Workflows (`engine.Compat`): status tasks are the Template's tasks; boot status goes on the first task; spec per 2.1.
- While the pod is not ready, the agent's `ReportActionStatus` is retried with exponential backoff by the agent (`tink/agent/agent.go`), and a running container keeps running; reports arrive after migration with the same IDs. The server must answer an unknown/unready condition with a transient code (Unavailable/Aborted), not NotFound/FailedPrecondition "permanent" ones, during the window. The pod being unready (no endpoints) gives connection errors, which are retried.
- Workflows the migration cannot express stay in the legacy shape, and must not be left to the strict CRD: choose per object: (a) finish them first (wait for terminal state; the gate holds the contract phase), or (b) for Pending/never-started ones, delete and re-create from the creator (CAPT recreates by machine name; ownerReferences GC), never for Running ones. Document this as the operator action; `crd.MigrateAndReady` logs the blockers like `RemoveDeprecated`.
- Terminal Workflows (Success/Failed/Timeout): migrate status faithfully (all tasks Succeeded / the failing task Failed) or, if only history, it is acceptable to migrate with state derived from `metadata.workflow.state` and no per-action detail beyond what exists.
- Disabled/never-started Workflows: spec annotation as 2.1; they have no status tasks yet, set none.
- Workflows created through v1alpha1 mid-flight: recompute the `conversion.tinkerbell.org/v1alpha1` stash hash to the new `hashOf(spec)` so v1alpha1 reads stay exact.
- Cannot migrate (record + leave): hardware-less or agent-override tasks that need `spec.agents`, cross-namespace Task refs or references, >32 tasks, duplicate names that cannot be slugged, Task with duplicate action names and no suffix rule.

### 5.4 Behavior changes to document (MIGRATION.md)

v1alpha1 clients cannot edit Workflow spec (immutable); `disabled` is an annotation; Workflow Task boot clocks; Task env/vars paths; references without namespace; ISOBoot URL default; render failures (decide: keep retry via `TemplateRenderedSuccess` + non-terminal); `renderPolicy: OnCheckIn` support; command pattern delta; fork deltas list (P3-P8).

### 5.5 Test plan

1. Unit: every function in 2.6 with fixtures captured from a live cluster (the fork's own JSON), round trips v1alpha1 -> v2 -> v1alpha1 exact, hash stability with the `renderPolicy` default.
2. envtest (extend the harness I wrote): fork CRDs -> create each state (0, Preparing, Pending, Running mid-action, Post, Success, Failed, Timeout, disabled, compat, numeric states) -> bridge -> migrate -> strict CRD -> assert status update, annotation patch, immutability, deletion, and engine continuing from the migrated status (feed the next `ReportActionStatus`).
3. e2e (`tink/internal/e2e`): in-flight Workflow across the migration with a fake agent re-sending reports.
4. CAPT: kind + Tinkerbell old/new matrix, creating machines before/after.

### 5.6 Alternative to a bridge for `rewriteToTasks` (immutability conflict)

The controller rewrites v1alpha1-created Workflows onto Tasks by updating the spec before start. Options: (a) drop it for
controller-side Workflows (they keep running in compat mode, which only needs the Template CRD for not-started ones; CAPT
already rewrites before create) - recommended, least deviation; (b) a fork CEL delta replacing the root rule with one
allowed only before start (`oldSelf` status has no `startTime`) and only for compat-shaped specs (no `taskRef`) - a
deviation from upstream's "runs once" contract; (c) delete and re-create (new UID). The `crd.templateBlockers` text
"a Workflow that has not started runs a Template in compatibility mode" then applies to all v1alpha1-created Workflows
instead of only unrewritten ones: the Template CRD cannot be removed while any such Workflow has not started.

---------------------------------------------------------------------------------------------------------

## 6. Decisions needed

1. Hardware-less Agents: P1 (add `enrollment` authentication) or drop the capability.
2. CAPT `lookupID != spec.agentID`: patch Hardware, require equality, or keep a per-task override upstream does not allow.
3. Task-level `vars` visibility to Task templates (feature table row 3).
4. Render failure semantics: retryable (fork) vs terminal Task failure (upstream docs); condition `TemplateRenderedSuccess` kept either way.
5. Pattern event shape for Policies (new `Attributes` shape recommended, RuleSets stay legacy) and the RuleSet/Policy selection rule.
6. One release (A+B+C) or two (expand, then contract); whether rollback matters.
7. Support `mount`/`ipc`/`privilegedModeDisabled` in the agent or reject at render.
8. CAPT: decoupled own types (recommended) vs new API version.

## 7. Cleanup

Scratch worktrees `wt-up` and `wt-fk` were added with `git worktree add` in the scratchpad and are removed with
`git worktree remove --force` (see the final message). Nothing under `~/src` was modified.
