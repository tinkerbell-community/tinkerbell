# Rufio

## Who is Rufio?

Besides being the leader of the Lost Boys after Peter Pan left Neverland, Rufio is a kubernetes controller for managing baseboard management controllers (BMC) in a Tinkerbell context. Rufio can also execute jobs to perform a set of one-off management actions to bring a machine (physical hardware) to a desired state.

## Architecture

![architecture](puml/architecture.png)
Rufio controller consists of three main API types, [Machine](https://github.com/tinkerbell/rufio/blob/main/api/v1alpha1/machine.go), [Job](https://github.com/tinkerbell/rufio/blob/main/api/v1alpha1/job.go) and [Task](https://github.com/tinkerbell/rufio/blob/main/api/v1alpha1/task.go). An operator or an automated client like [CAPT](https://github.com/tinkerbell/cluster-api-provider-tinkerbell) can interact with Rufio using these APIs to manage the state of their physical machines.

### Machine API

The Machine type contains the information required for communicating with the BMC of the physical hardware.

```yaml
apiVersion: bmc.tinkerbell.org/v1alpha1
kind: Machine
metadata:
  name: machine-sample
spec:
  connection:
    host: 0.0.0.0
    port: 623
    authSecretRef:
      name: bm-auth
      namespace: sample
    insecureTLS: false
```

The `connection` object contains the required fields for establishing a BMC connection. Fields `host`, `port` represent the BMC IP for the physical machine and `insecureTLS` says whether to skip verifying the BMC's TLS certificate (see [Verifying BMC certificates](#verifying-bmc-certificates)). Field `authSecretRef` is a `SecretReference` which points to a kubernetes secret that contains the username/password for authenticating BMC API calls. If `authSecretRef.namespace` is empty, the secret is looked up in the namespace of the Machine. The same goes for the Secret references of the `rpc` provider's `hmac.secrets`. `v1alpha2` has no such field: a reference there is in the namespace of the object that holds it, so a Machine whose Secret is in another namespace cannot be translated into `Hardware.spec.bmc` (see [bmc connection](../v1alpha2/MIGRATION.md#bmc-connection)). The Machine's `port` is not translated; the providers' own ports are.

#### Verifying BMC certificates

When `insecureTLS` is `false`, the providers that verify (below) check the BMC's TLS certificate and refuse the connection, before sending any credentials, if the certificate is not valid. A certificate is valid when it chains to a CA the Tinkerbell container trusts and names the `host` in a Subject Alternative Name. A certificate that only sets the Common Name is refused.

Rufio trusts the system CAs of its container. To trust a BMC's CA that is not among them, add it to the container's trust store, for example by mounting it with the chart's `deployment.volumes` and `deployment.volumeMounts`. On Linux, Go reads the trust store from the paths in the `SSL_CERT_FILE` and `SSL_CERT_DIR` environment variables when they are set (see [crypto/x509](https://pkg.go.dev/crypto/x509#SystemCertPool)). `SSL_CERT_FILE` replaces the default CA bundle rather than adding to it.

The providers built on bmclib's shared HTTP client verify the certificate: `gofish`, `dell`, `lenovo`, `compal`, `openbmc`, `asrockrack`, Home Assistant and the RPC provider. The `supermicro` and `IntelAMT` providers do not verify it yet, whatever `insecureTLS` says. `ipmi` and `ipmitool` do not use TLS.

Rufio opens every provider it may use at the same time, not one after another. So if a Machine or Task leaves `providerOptions.providers` empty, `supermicro` and IPMI also connect and send the credentials, whether or not `gofish` accepts the certificate. To rely on verification, list only providers that verify in `providerOptions.providers`, for example `[gofish]`.

Set `insecureTLS: true` for a BMC whose certificate can't be verified, such as a self-signed certificate.

### Machine controller

When a Machine object is created on the cluster, the machine controller is responsible for updating the current state of the physical machine. It performs API calls to the BMC of the physical machine and updates the `status` of the Machine object.

### Job API

The Job type is used to define a set of one-off operations/actions to be performed on a physical machine. These actions are performed utilizing BMC API calls.

```yaml
apiVersion: bmc.tinkerbell.org/v1alpha1
kind: Job
metadata:
  name: job-sample
spec:
  machineRef:
    name: machine-sample
    namespace: sample
  tasks:
    - powerAction: "off"
    - oneTimeBootDeviceAction:
        device:
          - "pxe"
        efiBoot: false
    - powerAction: "on"
```

The `machineRef` points to the Machine object on the cluster, for which the job is executed. The `tasks` list is a set of ordered actions to be performed on the machine.
> Note: A single task can only perform one type of action. For example either PowerAction or OneTimeBootDeviceAction.

### Job Controller

Jobs are stored as `bmc.tinkerbell.org/v1alpha2`, where `tasks` are `operations` (see [Moving from v1alpha1 to v1alpha2](../v1alpha2/MIGRATION.md)); `v1alpha1` Jobs, like the one above, are the same objects. The job controller runs the operations of a Job against its BMC in order, one at a time, over one BMC connection where it can. A power action that turns the machine on or off is done once the BMC reports that power state; the controller checks again every few seconds until then. Each operation may take up to its `timeoutSeconds` (default 10 minutes). The first operation that fails fails the Job.

Jobs of one BMC run one at a time, so that a reboot request and a power Job never interleave. A Job names its BMC through the Hardware its `hardwareRef` names, the host of its own `connection`, or the Machine of a `v1alpha1` Job; once its connection resolves, the Jobs that reach the same BMC host are Jobs of the same BMC however they name it: in the namespace of the connection, Jobs with a connection of their own to that host, and Jobs of a Hardware or of a Machine with that BMC host. A Job that started is never overtaken; of those that did not, the oldest (creation time, then name) goes first. The others wait, with the condition `Queued` True and a message naming the Job they wait for, and check again every few seconds; `Queued` becomes False when they start.

A Job that started but cannot resolve its BMC connection or credentials (a missing Secret, a Hardware without a BMC) keeps retrying; once it has done so for as long as the timeout of the operation it is at, it fails, so that it does not hold up the Jobs queued behind it.

The status records the progress: `completedOperations` counts the operations that are done, and the conditions are `Running`, then `Completed` or `Failed`, as for `v1alpha1` Jobs. The job controller does not create Task objects.

An operation can also manage UEFI Secure Boot (`secureBoot`): enable or disable it, allow custom keys, reset the key databases or one of them, or import a certificate into one. One `secureBoot` operation does one of these; use one operation each to run several, in the order they are listed. The certificate of an import is read from a key of a ConfigMap in the namespace of the Job (`certificatePEMConfigMapRef`) and checked to be a PEM-encoded certificate before anything is sent to the BMC: the controller checks every import of the operations still to run before it connects, and retries instead of failing the Job when a reference cannot be read. Rufio reads ConfigMaps straight from the API server, so it needs `get` on the referenced ConfigMap only. See [boot modes](../BOOT_MODES.md) for examples.

A power action is done once the BMC reports the power state it asked for. A state in transition, such as Redfish's `PoweringOn` and `PoweringOff`, is not that state: the controller keeps checking.

Rufio watches the Secrets that BMC connections refer to (the `credentialsSecretRef` and the RPC provider's HMAC secret references). When the data of such a Secret changes, or the Secret is created, the Hardware (and, while they are served, the `v1alpha1` Machines) that refer to it are reconciled at once, so the new credentials are used without waiting for the next poll, and so are unfinished Jobs with their own `connection`. Rufio needs `get`, `list` and `watch` on Secrets for this; the Helm chart grants them with `rbac.secrets.enabled`.

The BMC connection of a Job is, in order: its `connection`; the `spec.bmc` of the Hardware its `hardwareRef` names; for Jobs created through `v1alpha1`, the connection of the Machine their `machineRef` names.

### Hardware BMC

A `v1alpha2` Hardware can hold its BMC connection itself, in `spec.bmc`. Rufio polls such a BMC like the machine controller polls a Machine, and records the state in the Hardware's `status.conditions` (see [Conditions](#conditions)). It also collects its [out-of-band inventory](../HARDWARE_INVENTORY.md#out-of-band-collection).

```yaml
apiVersion: tinkerbell.org/v1alpha2
kind: Hardware
metadata:
  name: node-01
  namespace: tinkerbell
spec:
  bmc:
    host: 10.0.80.1
    credentialsSecretRef:
      name: node-01-bmc        # a Secret in the Hardware's namespace; keys username and password
    tls:
      verificationDisabled: true
    providerSelection:
      policy: Prefer
      providers: [Redfish]
    providerOptions:
      redfish:
        port: 443
```

The connection fields are those of a Machine's `connection` (see [bmc connection](../v1alpha2/MIGRATION.md#bmc-connection)), except that the Secret must be in the Hardware's namespace and there is no top-level `port`: each provider has its own (`redfish.port`, `ipmiTool.port`, `intelAMT.port`).

#### Conditions

Rufio sets `metav1` conditions with `observedGeneration`:

| Condition     | Status and reason                                                                                          |
| ------------- | ---------------------------------------------------------------------------------------------------------- |
| `Contactable` | `True` / `Reachable`; `False` / `Unreachable`; `Unknown` / `Unknown` when the connection or its credentials cannot be resolved |
| `PoweredOn`   | `True` / `On`; `False` / `Off`; `Unknown` / `Unknown` when the BMC cannot say                              |
| `Healthy`     | `True` / `ComponentsHealthy`; `False` / `ComponentWarning` or `ComponentCritical` (the worst component), see [Health](#health); absent when the BMC reports no component health |

When the BMC is unreachable and a `Healthy` condition exists, it becomes `Unknown` (reason `Unknown`) with a message that starts with `BMCUnreachable:` and gives the cause; otherwise it is removed. Job conditions are `Running`, `Completed`, `Failed` and `Queued`.

#### TLS

`spec.bmc.tls` says how the BMC's certificate is verified:

- `tls` unset follows Rufio's `--rufio-verify-bmc-tls` flag (off by default), so a BMC with a self-signed certificate keeps working. This differs from upstream, where unset verifies.
- `tls.verificationDisabled: true` never verifies, whatever the flag says.
- `tls.verificationDisabled: false` always verifies, against the system CAs and the `--rufio-bmc-ca-file` CAs.
- `tls.caBundleConfigMapRef` (name and key of a ConfigMap in the Hardware's namespace that holds PEM CA certificates) implies verification, unless `verificationDisabled` says otherwise, even with the flag off. The bundle is added to the CAs above; it does not replace them. Setting it together with `verificationDisabled: true` is rejected.

See [BMC TLS](BMC_TLS.md).

#### Provider selection

`spec.bmc.providerSelection` chooses which bmclib providers are tried: `policy: Prefer` tries `providers` first, in order, then every other provider in bmclib's order; `policy: Only` tries only `providers`, in order. Names are `ASRockRack`, `Compal`, `Dell`, `HomeAssistant`, `IntelAMT`, `IPMI`, `IPMITool`, `Lenovo`, `OpenBMC`, `Redfish`, `RPC` and `Supermicro` (`Redfish` is bmclib's `gofish`). Unset means every provider. `RPC` and `HomeAssistant` are registered only when their `providerOptions` are set, and then alone. With certificate verification on, providers that cannot verify one (IPMI, and Intel AMT) are used only when the selection names them, or, for AMT, when it pins the certificate.

#### Intel AMT certificate pin

`providerOptions.intelAMT.pinnedCertSHA256` (a fork extension, D20) is the SHA-256 fingerprint of the AMT device's DER certificate, as hex with or without colons. AMT devices present self-signed certificates, so a pin is the only way to authenticate one: the connection fails unless the device presents that certificate. It requires `hostScheme: https` (the API rejects it otherwise), and it is enforced whatever `tls` says, even with `verificationDisabled: true`. With verification on, a pin also keeps Intel AMT in use when the selection does not name it.

```sh
openssl s_client -connect <host>:16993 </dev/null | openssl x509 -noout -fingerprint -sha256
```

#### Disabling Jobs

`spec.bmc.jobs.disabled: true` stops every bmc Job that targets the Hardware: a Job that has not started fails (`Failed=True`, terminal, a Warning event `JobsDisabled`, no contact with the BMC), a running one stops before its next operation, and both leave the queue. Jobs that run against a Machine's connection are not affected. Rufio reads the Hardware once per reconcile, so a change applies at the next one.

A Hardware created through `v1alpha1` whose `bmcRef` names a Machine gets that Machine's connection as `spec.bmc`, with the annotation `bmc.tinkerbell.org/machine: <namespace>/<name>`. While the annotation is there, the connection follows the Machine, and the Hardware conditions show the Machine's state: the machine controller keeps polling the Machine, and the BMC is not polled a second time. A connection without the annotation is never changed; remove the annotation to manage the connection on the Hardware.

#### Health

When the out-of-band inventory holds the health the BMC reports for components (Redfish `Status.Health`), the Hardware also gets a `Healthy` condition: `True` (`ComponentsHealthy`) when every component that reports a health reports `OK`, `False` (`ComponentWarning` or `ComponentCritical`, by the worst component) when any does not, with the components named in the message, for example `psus[1] (PWS-1K): Critical`. A BMC that reports no component health gives no condition. The condition follows the stored inventory, so it changes on the poll after a new collection.

#### Reboot requests

Annotate a Hardware to reboot it through its BMC:

```sh
kubectl annotate hardware <name> bmc.tinkerbell.org/reboot=hard   # power off, then on; also the default for an empty value
kubectl annotate hardware <name> bmc.tinkerbell.org/reboot=soft   # an orderly shutdown, then on
```

Rufio runs the reboot as a Job named `<hardware>-reboot-<time>` that references the Hardware and is deleted with it, so the Job is the record of it. It swaps the request for an internal `bmc.tinkerbell.org/reboot-job` marker naming the Job before creating it, so a request reboots the machine exactly once, even when creating the Job fails and is retried. A value that is neither, or a Hardware without a BMC connection, gets a Warning event and nothing else.

#### Certificate verification

Rufio verifies a BMC's certificate when its `spec.bmc.tls` says so, and otherwise only when it is started with `--rufio-verify-bmc-tls`; see [TLS](#tls) and [BMC TLS](BMC_TLS.md).

### Task API

The task type represents a single one-off action performed against a BMC of a physical machine.

```yaml
apiVersion: bmc.tinkerbell.org/v1alpha1
kind: Task
metadata:
  name: task-sample
spec:
  connection:
    host: 0.0.0.0
    port: 623
    authSecretRef:
      name: bm-auth
      namespace: sample
    insecureTLS: false
  task:
    powerAction: "on"
```

If a secret reference in the `connection` of a Task has no namespace, the secret is looked up in the namespace of the Task. A Job does not create Tasks; one that runs against a Machine's connection looks up the references of that connection that have no namespace in the Machine's namespace.

### Task controller

`v1alpha2` has no Task: a Task runs as a `v1alpha2` Job. When a new Task is created, the Task controller translates it into a Job of the same name and namespace, with the Task's connection and the operations of its action, which the Task controls. The Task gets the annotation `bmc.tinkerbell.org/job` naming the Job, and follows the Job's status: its `startTime`, then `Completed` with the Job's `completionTime`, or `Failed` with the Job's message. The Job waits for the other Jobs of its BMC and stops when a Hardware of that BMC sets `spec.bmc.jobs.disabled` (see the Job controller above). Deleting the Task deletes the Job. A translated Task whose Job is deleted before it finishes fails.

A Task runs its action itself, as before, when it was created by a `v1alpha1` Job of an older Rufio (the Job controller continues from it), when it started doing so before this version, when it does not translate (a `powerAction` of `status`, a connection without a host, or a Secret in another namespace), or when a Job of its name that it does not control exists. The controller then executes the action, checks the state of the physical machine until the action is done, and marks the `status` as `Completed` or `Failed`.

### Provider Options

Options per provider can be defined in the `spec.connection.providerOptions` field of a `Machine` or `Task` object.

> Note: when the `rpc` provider options are specified:  
    1. the `authSecretRef` is not required, otherwise it is required.  
    2. under the hood, no other providers will be tried/used.

`Machine` CR example:

> Note: `redfish.disableEtagMatch: true` stops the Redfish provider from sending a resource's ETag in an `If-Match` header on PATCH and POST requests, for BMCs that reject their own ETag with `412 Precondition Failed`. It is available in `v1alpha1` and `v1alpha2` connections alike.

> Note: The provider options below are not comprehensive. See the [spec](/api/v1alpha1/) for all available options.

```yaml
apiVersion: bmc.tinkerbell.org/v1alpha1
kind: Machine
metadata:
  name: machine-sample-with-opts
spec:
  connection:
    host: 127.0.0.1
    insecureTLS: true
    authSecretRef:
      name: sample-machine-auth
      namespace: rufio-system
    providerOptions:
      redfish:
        port: 443
      ipmi:
        cipherSuite: 3
        port: 623
      intelAMT:
        port: 16992
      rpc:
        consumerURL: "https://example.com/rpc"
        hmac:
          secrets:
            sha256:
              - name: secret1
                namespace: default
              - name: secret2
                namespace: default
            sha512:
              - name: secret1
                namespace: default
              - name: secret2
                namespace: default
```

`Task` CR example with all providers defined in the options section:

```yaml
apiVersion: bmc.tinkerbell.org/v1alpha1
kind: Task
metadata:
  name: task-sample
spec:
  connection:
    host: 127.0.0.1
    insecureTLS: true
    authSecretRef:
      name: sample-machine-auth
      namespace: rufio-system
    providerOptions:
      redfish:
        port: 443
      ipmi:
        cipherSuite: 3
        port: 623
      intelAMT:
        port: 16992
      rpc:
        consumerURL: "https://example.com/rpc"
        hmac:
          secrets:
            sha256:
              - name: secret1
                namespace: default
              - name: secret2
                namespace: default
            sha512:
              - name: secret1
                namespace: default
              - name: secret2
                namespace: default
  task:
    powerAction: "off"
```

### Secrets

There are two options for secrets.

Option 1: A standard username/password. This is defined in a secret with `data.username` and `data.password`.

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: sample-machine-auth
type: Opaque
data: # admin/t0p-Secret; echo -n 'admin' | base64; echo -n 't0p-Secret' | base64
  username: YWRtaW4=
  password: dDBwLVNlY3JldA==
```

Option 2: When using the RPC provider, define a secret with `data.secret`.

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: secret1
type: Opaque
data: # echo -n 'superSecret1' | base64;
  secret: c3VwZXJTZWNyZXQx
```
