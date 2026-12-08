# Auto Enrollment in Tinkerbell

This document explains how Tinkerbell's auto enrollment feature works, how to enable it, how to configure a Policy (v1alpha2) or a WorkflowRuleSet (v1alpha1), and how to discover Agent attributes.

## Overview

Auto enrollment automatically creates a Workflow for Tink Agents without having the need for a pre-existing Hardware object. This is accomplished by matching Agent attributes against the rules of a Policy or a WorkflowRuleSet. This allows for dynamic creation of Workflows based on Agent characteristics, such as its serial number, MAC address, and other hardware details.

## How Auto Enrollment works

When an Agent connects to the Tink Server:

1. The Agent sends its attributes (serial numbers, MAC addresses, etc.) to the Tink server.
1. Check if there is a Hardware object with the `spec.agent.id` that matches the Agent ID.
1. If no workflow exists for the Agent, and auto enrollment is enabled and no Hardware object exists or `Hardware.spec.auto.enrollmentEnabled=true`, Tink server:
   1. Iterates through the Policies' `workflowAutoCreation` rules and the WorkflowRuleSets and checks for a rule that matches the Agent's attributes. If a Hardware object exists, only Policies and WorkflowRuleSets in its namespace are considered; with auto discovery, that is the auto discovery namespace.
   1. Creates a Workflow for the Agent based on the matched rule. See [Choosing between matching rules](#choosing-between-matching-rules) for which one is used when several match.
1. The Tink Controller reconciles the new Workflow, and the Agent receives the first Workflow Action on its next poll.
1. The Agent executes the Workflow Actions.

> [!NOTE]  
> As Auto Enrollment requires the Tink Agent to connect to the Tink Server and the expectation is that no Hardware object exists, it is generally required that the `--dhcp-mode-v4` CLI flag or the `TINKERBELL_DHCP_MODE_V4` environment variable be set to `auto-proxy`.
> `auto-proxy` mode will get a Machine into the OSIE (CaptainOS or HookOS) and running the Tink Agent without needing a pre-existing Hardware object. See the [DHCP Boot Modes documentation](./DHCP_BOOT_MODES.md) for more details on the `auto-proxy` mode.

> [!Note]
> To create a Workflow object in Kubernetes using the Agent ID, we must follow the Kubernetes naming conventions. This means that the Workflow object name might be modified to fit the requirements, such as replacing invalid characters or truncating the name if it exceeds the maximum length. If the Agent ID is a MAC address, colon characters (`:`) will be replaced with dashes (`-`) to ensure the name is valid.

## How to enable Auto Enrollment

There is a CLI flag and an environment variable.

- **CLI flag**: `--tink-server-auto-enrollment-enabled=true`
- **Environment variable**: `TINKERBELL_TINK_SERVER_AUTO_ENROLLMENT_ENABLED=true`

In the Helm chart, use the following configuration in the `values.yaml` file:

```yaml
deployment:
  envs:
    tinkServer:
      autoEnrollmentEnabled: true
```

or set the Helm value from the CLI:

```bash
--set "deployment.envs.tinkServer.autoEnrollmentEnabled=true"
```

## How to configure a Policy

A `v1alpha2` Policy holds named `workflowAutoCreation` rules. Each rule has one `attributesPattern`, a `priority`, and the `config` of the Workflow it creates. Policies are namespaced, and the Workflow is created in the Policy's namespace.

```yaml
apiVersion: tinkerbell.org/v1alpha2
kind: Policy
metadata:
  name: policy1
  namespace: tink-system
spec:
  workflowAutoCreation:
    rules:
      - name: any-agent
        priority: 10
        attributesPattern:
          networkInterfaces:
            ports:
              mac: [{ wildcard: "*" }]
        config:
          addAttributes: true
          disabled: false
          vars:
            additional_value: im a value
          tasks:
            - name: example
              taskRef:
                name: sleep
```

- **name**: the rule's name, unique in the Policy. It breaks ties.
- **priority**: the higher number wins. Unset is 0, the priority of every WorkflowRuleSet.
- **attributesPattern**: one [Quamina pattern](https://github.com/timbray/quamina/blob/main/PATTERNS.md), an object, not a list. It is matched against the Agent's attributes in the shape of `Hardware.status.attributes.inBand` (`networkInterfaces[].ports[].mac`, `chassis`, `cpu`, ...), not against the shape WorkflowRuleSets match (`networkInterfaces[].mac`). To match several patterns, write several rules.
- **config**: the Workflow to create. `addAttributes` adds the Agent's attributes as the annotation `tinkerbell.org/agent-attributes`. `disabled: true` creates the Workflow with the `tinkerbell.org/disabled` annotation. `env`, `vars`, `volumes`, `references` and `timeoutSeconds` are the Workflow's. Each entry of `tasks` becomes a Workflow Task with its own `env`, `vars`, `volumes`, `timeoutSeconds` and a `taskRef`. A rule without tasks is skipped.

The Workflow's tasks run on the enrolling Agent:

- If the Agent has a Hardware (`spec.agent.id`), each task targets it with `target.hardwareRef`.
- If it has none (Hardware-less Agents), the Workflow lists the Agent in `spec.agents` with `authentication: {enrollment: {}}`, which means the Agent identified itself with its ID when it enrolled, and each task targets it with `target.agentID`. Only a Policy can write the `enrollment` form.

## How to configure a WorkflowRuleSet

WorkflowRuleSets are the `v1alpha1` form, still served. A WorkflowRuleSet whose Template translates to Tasks is translated to a Policy (see the [v1alpha2 migration](v1alpha2/MIGRATION.md)). Here is an example WorkflowRuleSet.

```yaml
apiVersion: tinkerbell.org/v1alpha1
kind: WorkflowRuleSet
metadata:
  name: ruleset1
  namespace: tink-system
spec:
  rules:
  - '{"networkInterfaces": {"mac": [{"wildcard": "*"}]}}'
  workflow:
    addAttributes: true
    disabled: false
    template:
      agentValue: worker_id
      kvs:
        additional_value: im a value
      ref: sleep
```

### WorkflowRuleSet fields

- **rules [array]**: Rules is a list of Quamina patterns used to match against the attributes of an Agent. See [https://github.com/timbray/quamina/blob/main/PATTERNS.md](https://github.com/timbray/quamina/blob/main/PATTERNS.md) for more information on the required format. All rules are combined using the `OR` operator. If any rule matches, the corresponding Workflow will be created.
- **workflow [object]**: Workflow holds the data used to configure the created Workflow.
  - **addAttributes [boolean]**: This indicates if the Agent attributes should be added as an Annotation in the created Workflow.
  - **disabled [boolean]**: Disabled indicates whether the Workflow will be enabled or not when created.
  - **namespace [string]**: Deprecated. Workflows are always created in the WorkflowRuleSet's namespace. If set, it must be that namespace; a WorkflowRuleSet naming any other namespace is skipped, and Tink Server logs `skipping WorkflowRuleSet whose spec.workflow.namespace is not its own namespace`.
  - **template [object]**: Data related to the configuration of the Template used in the created Workflow.
    - **agentValue [string]**: A value used in the referenced Template for the `Task[].worker` value. For example: "`device_id`" or "`worker_id`".
    - **kvs [map]**: Key-value pairs usable in the referenced Template.
    - **ref [string]**: The name of a Template object used in the created Workflow.

### Choosing between matching rules

Tink Server evaluates every Policy rule and every WorkflowRuleSet that matches the Agent and uses one:

1. The highest `priority` wins. A WorkflowRuleSet has priority 0.
1. Among equal priorities, the first namespace, then the first name (for a Policy rule: the Policy's name, then the rule's name) wins.
1. Among WorkflowRuleSets only, the one with the most rules (patterns) that match the Agent's attributes is used before the order by name. A Policy rule has one pattern, so this does not apply to it.

This makes a catch-all rule possible. For example, give a rule that matches the MAC addresses of a set of servers a higher `priority` than a catch-all rule that matches any MAC address: the first is used for those servers and the catch-all for every other Agent.

Rules migrated from a v1alpha1 WorkflowRuleSet get the priority of the number of patterns they had, so they outrank WorkflowRuleSets that were not migrated, as they did when they won by matching more patterns. A WorkflowRuleSet that the Tink Controller has translated to a Policy is evaluated as that Policy, not twice.

## How to discover Agent attributes

When starting out, it is recommended to create a Policy rule or a WorkflowRuleSet that matches all Agents and disables running of a Workflow. This will create a disabled Workflow for each Agent that connects to Tink server. The Workflow will contain the Agent's attributes as an Annotation (`tinkerbell.org/agent-attributes`), which can be inspected to determine the Agent's characteristics for use in creating more specific rules. Attributes can be inspected using the following command:

```bash
kubectl get wf -n <namespace> enrollment-<agent id> -o jsonpath='{.metadata.annotations.tinkerbell\.org/agent-attributes}' | jq
```

Once familiar with the attributes, you can create more specific rules to match your environment. The annotation holds the Agent's attributes in the shape WorkflowRuleSets match. Policy rules match the Agent's attributes in upstream's shape, the one of `Hardware.status.attributes.inBand`; see [How to configure a Policy](#how-to-configure-a-policy).

> [!NOTE]  
> A disabled Workflow can be enabled using the following command:  
> `kubectl annotate wf -n <namespace> enrollment-<agent id> tinkerbell.org/disabled-`
>
> A Workflow is disabled while it has the annotation `tinkerbell.org/disabled` with a non-empty value, the reason. A Workflow's spec cannot be edited.

### Example of Agent attributes

The following is an example of the attributes data structure and data types of an Agent. See also the [Go struct definition](/pkg/data/attributes.go).

```json
{
  "cpu": {
    "totalCores": 4,
    "totalThreads": 8,
    "processors": [
      {
        "id": 0,
        "cores": 4,
        "threads": 8,
        "vendor": "GenuineIntel",
        "model": "11th Gen Intel(R) Core(TM) i5-1145G7E @ 2.60GHz",
        "capabilities": [
          "fpu",
        ]
      }
    ]
  },
  "memory": {
    "total": "32GB",
    "usable": "31GB"
  },
  "blockDevices": [
    {
      "name": "nvme0n1",
      "controllerType": "NVMe",
      "driveType": "SSD",
      "size": "239GB",
      "physicalBlockSize": "512B",
      "vendor": "unknown",
      "model": "KINGSTON ABCDEF-01"
    }
  ],
  "networkInterfaces": [
    {
      "name": "docker0",
      "mac": "",
      "speed": "10000Mb/s",
      "enabledCapabilities": [
        "tx-checksumming",
      ]
    },
    {
      "name": "eno1",
      "mac": "de:ad:be:ef:00:00",
      "speed": "1000Mb/s",
      "enabledCapabilities": [
        "auto-negotiation",
      ]
    }
  ],
  "pciDevices": [
    {
      "vendor": "Intel Corporation",
      "product": "11th Gen Core Processor Host Bridge/DRAM Registers",
      "class": "Bridge"
    },
    {
      "vendor": "Intel Corporation",
      "product": "11th Gen Core Processor PCIe Controller",
      "class": "Bridge",
      "driver": "pcieport"
    }
  ],
  "gpu": [
    {
      "vendor": "NVIDIA Corporation",
      "product": "GP107 [GeForce GTX 1050 Ti]",
      "class": "Display controller",
      "driver": "GP107"
    }
  ],
  "chassis": {
    "serial": "To Be Filled By O.E.M.",
    "vendor": "To Be Filled By O.E.M."
  },
  "bios": {
    "vendor": "American Megatrends International, LLC.",
    "version": "11.2233",
    "releaseDate": "12/13/2021"
  },
  "baseboard": {
    "vendor": "example vendor",
    "product": "ABC-DEF",
    "version": "",
    "serialNumber": "xxxxxxx"
  },
  "product": {
    "name": "abcd123",
    "vendor": "example vendor",
    "serialNumber": "xxxxxxx"
  }
}
```

## Workflow Creation

An Agent is not enrolled while a Workflow that has not finished, and is not disabled, references
its Hardware or has a task for the Agent. The server logs `skipping auto enrollment` and returns
without creating one. Workflows are run one at a time per Hardware (a started Workflow always holds its Hardware; unstarted ones queue by age), see the
[v1alpha2 migration notes](v1alpha2/MIGRATION.md#workflow-engine-notes).

When a matching rule is found, a Workflow is created with the following:

1. The name is prefixed by `enrollment-`.
1. The namespace is the namespace of the Policy or WorkflowRuleSet.
1. The owner reference is set to the matching Policy or WorkflowRuleSet.
1. If enabled adds Agent attributes as an annotation.

Given this example WorkflowRuleSet:

```yaml
apiVersion: tinkerbell.org/v1alpha1
kind: WorkflowRuleSet
metadata:
  name: ruleset1
  namespace: tink-system
spec:
  rules:
  - '{"networkInterfaces": {"mac": [{"wildcard": "*"}]}}'
  workflow:
    addAttributes: true
    disabled: false
    template:
      agentValue: worker_id
      kvs:
        additional_value: im a value
      ref: example
```

The following Workflow will be created for any Agent (as a v1alpha1 client reads it; it runs the Template `example`, or its Tasks when the Template translates):

```yaml
apiVersion: tinkerbell.org/v1alpha1
kind: Workflow
metadata:
  name: enrollment-hello123456
  namespace: tink-system
  ownerReferences:
  - apiVersion: tinkerbell.org/v1alpha1
    kind: WorkflowRuleSet
    name: ruleset1
    uid: a8a6e8a7-6a8c-4fee-bcba-2318e4b7ae5b
  resourceVersion: "374571"
  uid: f81d3e11-d9c7-46bd-aa0b-fbfa16c90ca4
spec:
  disabled: false
  hardwareMap:
    additional_value: im a value
    worker_id: hello123456
  templateRef: example
```

## Troubleshooting

Common issues:

1. **No matching rule found**
   - Verify the agent attributes match at least one rule (a Policy pattern uses the `status.attributes.inBand` shape)
   - Check rules syntax for errors
   - Check that `spec.workflow.namespace` is empty or the WorkflowRuleSet's own namespace
   - If the Agent has a Hardware object, check that the Policy or WorkflowRuleSet is in the Hardware's namespace
   - Enable debug logging on the server

2. **Workflow creation fails**
   - Check permissions for creating workflows in the target namespace
   - Verify the template referenced in the rule set exists

3. **Workflow not running**
   - Check that the workflow controller is running
   - Verify the workflow is not disabled
   - Check the template is valid
   - Check the Workflow has no `tinkerbell.org/disabled` annotation

Useful commands:

```bash
# List WorkflowRuleSets
kubectl get workflowrulesets

# List Policies
kubectl get policies.tinkerbell.org

# Describe a WorkflowRuleSet
kubectl describe workflowruleset <name>

# Check server logs
kubectl logs -l app=tinkerbell
```
