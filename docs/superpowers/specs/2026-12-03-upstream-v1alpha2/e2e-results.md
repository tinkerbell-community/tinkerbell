# v1alpha2 shape upgrade: kind end-to-end results (Task 14)

Date: 2026-12-08. Port branch `v1alpha2-upstream-port` at `dcd70cb7` (worktree, no uncommitted changes).

## Setup

| Item | Value |
| --- | --- |
| Cluster | kind `tink-e2e-797` (kind v0.33.0, Kubernetes v1.37.0, one node `172.19.0.7`), own kubeconfig; every command guarded on context `kind-tink-e2e-797` |
| Before | chart `oci://ghcr.io/tinkerbell-community/charts/tinkerbell` **`v0.28.8`** (digest `sha256:c304dc68...6d42`; the chart tag has the `v`, `--version 0.28.8` is "not found"), image `ghcr.io/tinkerbell-community/tinkerbell:v0.28.8` (`sha256:2995c6c3...fb73`), agent `tink-agent:v0.28.8` (`sha256:14c7e49f...3435`) |
| After | chart from the worktree `helm/tinkerbell`, image `tinkerbell:e2e-797` (`sha256:535faf31...8f00a`, linux/amd64) |
| Release namespace | `tinkerbell-system`; the objects are in `tinkerbell` (so backups in another namespace than their objects are exercised) |
| Values | `publicIP 172.19.0.7`, `trustedProxies 10.244.0.0/16`, Service `NodePort` (`externalTrafficPolicy: Cluster`, no `lbClass`), `enableCRDMigrations: true` (default), 1 replica, CAPT not installed |

Deviations from the plan, harness only:

- The image was not built with goreleaser. `go build` (`CGO_ENABLED=0`, go1.26.8, `./cmd/tinkerbell`, no UPX) plus the repo's `Dockerfile.tinkerbell` in a context under the scratchpad, with a placeholder `THIRD_PARTY_LICENSES`. `kind load docker-image` into `tink-e2e-797` only. Version string is `(devel)`.
- The v0.28.8 image was not `kind load`ed (multi-arch digest error); the node pulled it from ghcr.
- Fixtures are the Task 1 JSON files adapted to what the v0.28.8 API server accepts (it validates, the files are stored shapes): `taskRef`/`hardwareRef` got `namespace`; `bootMode: UEFI`; `preferredOrder: [gofish, IntelAMT]`; `pinnedCertSHA256` removed (v0.28.8 has no such field); the in-flight Job keeps `hardwareRef` and loses `connection` (mutually exclusive). `workflow-numeric-state` can only be created with an empty status (the v0.28.8 CRD rejects the numeric `state: 5`), so it is covered by the unit tests, not here.
- Extra fixtures: Hardware `node-2` (no explicit lease), `node-3` (dual stack, IPv4 hostname `v4name`, IPv6 hostname `v6name`), Workflows `e2e-sleep` (finished before the upgrade) and `e2e-sleep2` (the one that spans the upgrade), Task `sleeper` (busybox, `sh -c "sleep 120; echo done"`) on a docker-run `tink-agent` (`-id 02:e2:79:70:00:01 -transport grpc -runtime docker -grpc-server 172.19.0.7:<NodePort>`).

## Results

| # | Expected | Result | Evidence |
| --- | --- | --- | --- |
| 1 | The pod becomes Ready; migration log lines | PASS, after two start-up failures that are the documented blockers (see 1a) | Fixed pod `tinkerbell-cc766b7c-r2lz6`: started 15:52:08, `0/1` at 15:52:12, `1/1` at 15:52:17 (about 10 s). Log: `migrated stored objects to upstream's v1alpha2 shape` for `tasks` (2), `policies` (1), `hardware` (3), `workflows` (4), `jobs` (1), then `CRD migrations completed` 1.0 s after the first line |
| 1a | (not in plan) a blocked migration changes nothing | PASS | First pod after `helm upgrade` (15:48:18) crash-looped with `stored objects cannot be migrated ... Hardware tinkerbell/node-3: ...ipam.ipv6.hostname: upstream keeps one host name for both families; "v6name" is left out` and `Workflow tinkerbell/compat: spec.tasks[0].target: the task has neither an agentID nor a Hardware`. Both are listed under "What blocks the migration" in MIGRATION.md. While it was blocked: no CRD had `storage-schema`, no object had `api-shape` (`blocked-state.txt`), the 12 backups already existed. I set `node-3`'s IPv6 hostname to `v4name`, deleted `compat`, deleted the pod (to skip the crash-loop back-off), and it migrated |
| 2 | Every object has `tinkerbell.org/api-shape: "2"`; every CRD has `storage-schema: "2"`; `storedVersions: ["v1alpha2"]`; strict CRDs | PASS | 5 CRDs (hardware, workflows, tasks, policies, jobs.bmc) `SCHEMA=2 STORED=[v1alpha2]`; 10 objects (3 Hardware, 4 Workflow, 2 Task, 1 Policy) `SHAPE=2`; `x-kubernetes-preserve-unknown-fields` absent at the `spec` and `status` roots of every version; `migration-dropped` count 0; conversion `Webhook` -> `tinkerbell-system/tinkerbell-conversion-webhook:443`. The Job fixture (already Failed) was deleted, as MIGRATION.md says for finished Jobs |
| 3 | Backup Secrets `tinkerbell-migration-backup-<uid>` in the release namespace with the documented labels and annotations | PASS | 12 Secrets in `tinkerbell-system` (3 Hardware, 5 Workflow, 2 Task, 1 Policy, 1 Job), 0 in `tinkerbell`. For `e2e-sleep2`: labels `migration-backup=2`, `-kind=Workflow`, `-group=tinkerbell.org`, `-source-namespace=tinkerbell`; annotations `-of: "workflows.tinkerbell.org tinkerbell/e2e-sleep2"`, `-source-{api-version,kind,name,namespace,uid}`; key `object.json` holds the old shape (`status.metadata.workflow.state: Running`, no `api-shape`) |
| 4 | The sleeping action's report is accepted after the upgrade; the Workflow finishes `Succeeded` | PASS | `e2e-sleep2` started 15:48:05, upgrade 15:48:18, action finished in Docker 15:50:08, report retried until `reported action status ... "state":"success"` at 15:53:27; `kubectl get workflows`: `e2e-sleep2 Succeeded`, action `state: Succeeded`, `message: action completed`, original `startTime` kept |
| 5 | Agent log: no permanent error | PASS | 20 `error reporting action, retrying` lines, all `Unavailable ... dial tcp 172.19.0.7:32374: connect: connection refused` from 15:50:08 to 15:53:05 (the new pod crash-looped on the blockers above, 15:48-15:52, then the back-off delay `retryIn` 21 s); one `error reading/retrieving action ... code = Aborted desc = ... the object has been modified; please apply your changes to the latest version` at 15:53:27, retried in 97 ms and followed by no further error; no `level>0` lines; the agent never exited |
| 6 | v1alpha1 round trip (Machine, Hardware as `mapping.go` builds them) | PASS with one cosmetic difference | See "v1alpha1 compatibility" |
| 7 | v1alpha2 has `providerSelection{Prefer,[Redfish]}` and `tls.verificationDisabled: true` | PASS, but only with `bmcRef.apiGroup: bmc.tinkerbell.org` (see finding F2) | `hardware.spec.bmc`: `providerSelection: {policy: Prefer, providers: [Redfish]}`, `tls: {verificationDisabled: true}`, `credentialsSecretRef: {name: bmc-disc-auth}`, `providerOptions.redfish: {port: 443, useBasicAuth: true}` |
| 8 | DHCP offer equals the pre-upgrade offer except documented changes | PASS | See "Smoke checks" |
| 9 | iPXE script, NoCloud, UI equal except documented changes | PASS, with two differences explained below | See "Smoke checks" |

## v1alpha1 compatibility

Created through `kubectl apply` as `DesiredMachine` and `DesiredHardware` build them (`bmc.tinkerbell.org/v1alpha1` Machine with `insecureTLS: true`, `providerOptions.preferredOrder: [gofish]`, `redfish {port 443, useBasicAuth}`, `authSecretRef`; `tinkerbell.org/v1alpha1` Hardware with `agentID`, `bmcRef`, `metadata`, `interfaces[0].dhcp {mac, hostname, iface_name: eth0}`, `disks`).

- Machine read back as `machines.v1alpha1.bmc.tinkerbell.org`: spec identical to the input (Rufio added `status.conditions Contactable=False`, `powerState: unknown`, because `10.0.80.9` is unreachable).
- Hardware read back as `hardware.v1alpha1.tinkerbell.org`: spec identical except `auto.enrollmentEnabled: false` comes back as `auto: {}`. The v1alpha1 Go type declares the field `omitempty` (`api/v1alpha1/tinkerbell/hardware.go:936`), so a Go client sees the same struct.
- `iface_name: eth0` is kept in the v1alpha1 view and the `conversion.tinkerbell.org/v1alpha1` stash; the v1alpha2 Hardware has `networkInterfaces.<mac>.ipam.hostname`, `netboot.disabled: true`, `platform.firmware: BIOS`, `storageDevices[0].name: /dev/sda`, `agent.id`, `instance.lookupID`.
- `bmc.tinkerbell.org` Machine has no v1alpha2: its connection is translated into `Hardware.spec.bmc` by Rufio's machine-translation controller (`rufio/internal/controller/translate.go`). The "v1alpha2 Machine" of the plan is that `spec.bmc`.

## Smoke checks (before = v0.28.8, after = port)

Probe: `/tmp/.../e2e-797/probe` (Go, `insomniacslk/dhcp`), run in a busybox pod; DISCOVER as a relay (`giaddr` = pod IP, `chaddr` = fixture MAC, arch 7) sent to the Smee pod IP on :67 and the reply read on :67. HTTP checks with `wget` from the same pod against the Service `tinkerbell.tinkerbell-system:7080`, client IP given with `X-Forwarded-For` (trusted proxy `10.244.0.0/16`).

DHCP, offers for `00:11:22:33:44:55` (node-1), `02:aa:00:00:00:02` (node-2), `02:aa:00:00:00:03` (node-3), unknown MAC: byte-identical except the replying pod IP (`10.244.0.2` -> `10.244.0.8`). Node-1 offer: `yiaddr 10.0.1.20`, `file ipxe.efi`, options 1, 3, 6, 7, 12 (`node-1`), 28, 43, 51 (86400), 53, 54. The unknown MAC gets no reply before and after.

Why the documented lease-time change did not show on node-2: the v0.28.8 CRD defaulted `dhcp.ipv4.leaseTimeSeconds` to 86400, so the stored object already says 86400 and the migration keeps it (`node-2` after: `leaseTimeSeconds: 86400`). A Hardware created after the upgrade with `dhcp.ipv4: {}` (`node-4`) gets option 51 = `00093a80` = 604800, the documented new default. Option 42 does not appear before or after (no NTP servers in the fixtures).

HTTP, status code and body, before vs after:

| Check | Result |
| --- | --- |
| iPXE script `/ipxe/script/<mac>/auto.ipxe` (node-1, node-2) | identical |
| UI `/` | identical: `302 -> /login`, then `200` |
| `/healthcheck` | differs only in `git_rev` (`v0.28.8` -> `(devel)`) and uptime |
| NoCloud `meta-data` (node-1, node-2, node-3 over IPv4), `user-data`, `vendor-data`, EC2 `user-data`, `/metadata`, `/nocloud/node-1/meta-data` (404 both) | identical |
| NoCloud `network-config` | before: `200` with an empty body; after: a derived netplan v2 document (`eth0` match by MAC, VLAN 100 for node-1, `10.0.2.30/24` for node-2, ...). Not caused by the shape migration: v0.28.8 predates the derived network-config of the NoCloud work already on this branch |
| node-3 from its IPv6 address: NoCloud `local-hostname`, EC2 `hostname`, `local-hostname` | before `v6name`, after `v4name`. This is the documented Task 8 change (one hostname per interface), but it is not an independent observation: I had to set the IPv6 hostname to `v4name` to get past the migration blocker, so `v6name` could not survive (finding F3) |

## Findings and surprises

- **F1, expected blockers hit by my fixtures.** Two fixtures (a dual-stack Hardware with different hostnames per family, and a Workflow whose task has neither `agentID` nor Hardware) blocked the migration, exactly as "What blocks the migration" says. The error text lists object, path and reason, and nothing was written. Time lost: about 3.5 minutes of crash-loop back-off, which I cut by deleting the pod. MIGRATION.md does not say that `kubectl delete pod` skips the back-off after fixing the objects.
- **F2, discovery controller `bmcRef.apiGroup` is never translated (pre-existing, not a regression).** `DesiredHardware` sets `bmcRef.apiGroup` to `bmc.tinkerbell.org/v1alpha1` (a group with a version). `MachineTranslationReconciler` (`rufio/internal/controller/translate.go:46`, the same code at v0.28.8) ignores a `bmcRef` whose `apiGroup` is not empty or `bmc.tinkerbell.org`, so `Hardware disc-1` got no `spec.bmc` after 60 s and more, while `disc-2` with `apiGroup: bmc.tinkerbell.org` was translated within 8 s. The Machine itself is fine and reconciled. Either the discovery controller should write the plain group or Rufio should accept the versioned form.
- **F3, a dual-stack Hardware with two hostnames cannot be migrated without `migrationAllowLossy`**, so the Task 8 "IPv6 hostname change" is only visible there. Not exercised with the flag.
- **F4, 6 `failed to convert` debug lines (`level 8`) in the migration window**, in the first start-up of every attempt: `json: cannot unmarshal string into Go struct field IPConfig.spec.networkInterfaces.ipam.ipv4.prefix of type int32`. Cause (reviewed after the run): the fork's old `v1alpha2` shape stores `prefix` as a string (`crd/internal/legacy/tinkerbell.go:249`), upstream's type has `int32` (`api/v1alpha2/tinkerbell/hardware.go:527`). All six fall in the 0.6 s between `conversion webhook serving` and the rewrite, while Hardware is still stored in the old shape, so a `v1alpha1` read of it cannot be converted; none occur after the rewrite. The reader was not identified. No code change: the webhook converts only upstream's shape by design; MIGRATION.md step 4 now says objects not yet moved cannot be read as `v1alpha1`.
- **F5, task start time of a Workflow running across the upgrade.** `status.tasks[0].startTime` and `endTime` of `e2e-sleep2` both read 15:53:27 (the report time), while the action has the true 15:48:06 and 15:50:08. Cause (reviewed after the run, from its backup Secret): v0.28.8 stores no start time for a running action or task (`renderedTasks[].taskMetadata` and `actionMetadata` carry only id, name, state, message), so the migration has none to carry, and the first report after the upgrade sets the task's start to now (`engine.CheckIn`). Effect: cosmetic, plus a task `timeoutSeconds` of a task running across the upgrade counts from its first report after the upgrade; the Workflow's own timeout is unaffected (its start is kept). Deferred as minor. The fixture Workflow `node-1-install` (started 2025-12-06, timeout 3600 s) moved to `TimedOut` at 15:52:27 as soon as its controller ran, as expected, since the migration keeps the Workflow's start time.
- Fixture `v027` (empty spec, no tasks) now shows `Pending` / `TemplateRenderedSuccess=False: workflow tinkerbell/v027 has no tasks`; that is a property of the fixture.
- Rufio logs `GetPowerStateFailed` for `node-1` (`10.0.80.1` unreachable); expected.

## Commands (condensed)

```sh
KC=$S/kubeconfig   # every call: kubectl --kubeconfig $KC, after checking current-context == kind-tink-e2e-797
kind create cluster --name tink-e2e-797 --kubeconfig $KC
helm install tinkerbell oci://ghcr.io/tinkerbell-community/charts/tinkerbell --version v0.28.8 -n tinkerbell-system \
  --create-namespace -f values.yaml --set deployment.imageTag=v0.28.8 --set deployment.agentImageTag=v0.28.8 --wait
kubectl create -f <fixture>.json; kubectl patch <res> --subresource=status --type=merge --patch-file <fixture>.status.json
docker run -d --name tink-e2e-797-agent --network kind -v /var/run/docker.sock:/var/run/docker.sock \
  ghcr.io/tinkerbell-community/tink-agent:v0.28.8 -id 02:e2:79:70:00:01 -transport grpc -runtime docker \
  -grpc-server 172.19.0.7:32374 -attribute-detection=false
go build -o img/linux/amd64/tinkerbell ./cmd/tinkerbell && docker build -t tinkerbell:e2e-797 img/
kind load docker-image tinkerbell:e2e-797 --name tink-e2e-797
helm upgrade tinkerbell <worktree>/helm/tinkerbell -n tinkerbell-system -f values.yaml \
  --set deployment.image=tinkerbell --set deployment.imageTag=e2e-797 --set deployment.agentImageTag=v0.28.8
kubectl -n tinkerbell-system get secret -l tinkerbell.org/migration-backup=2
```

Scratch files (kubeconfig, probe source, fixtures, pre/post captures, logs): `/tmp/claude-1000/-home-appkins-src-sidero-community-cluster-api-bootstrap-provider-talos/dd1fdd4a-ea3d-4bd7-97b4-ef7929803f42/scratchpad/e2e-797/`.
