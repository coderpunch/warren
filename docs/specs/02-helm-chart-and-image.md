# Specification 02: Helm chart and release of the container image

Status: approved. The owner approved the start of the work on 2026-12-04, with the recommended option of each open item. Part A of section 12 is implemented. Part B is written: the workflow `.github/workflows/release.yml`, the section "Releases" of `CONTRIBUTING.md` (section 11), and the values of the first release in `install.md`, section 2. Its condition in section 12, a green run of `e2e.yml`, is not true yet. Part B is complete after the first green run of `e2e.yml` and the first release (acceptance items 1, 3, 9, 10, and 15 of section 10). The image digest and the chart digest come from that release.

## 1. Purpose

Warren has no published image and no chart. The only manifests are in `test/cluster/manifests.yaml`, and they are for a test.
This work lets an administrator install a release of warren with one command.
The administrator needs no GitHub account and no credential to get the image and the chart (section 6.3).

## 2. Scope

In scope:

- A Helm chart in the repository.
- A release workflow that publishes the container image and the chart.
- A version flag in the binary.
- An installation document.
- The change of the cluster checks in `test/cluster` from `manifests.yaml` to the chart (section 7.3).

Not in scope:

- A subchart of the Open WebUI chart (`feature-parity.md`, section 5: "Won't do").
- More than one replica.
- An operator or a custom resource.

Helm version:

- The chart needs Helm 4.0 or later. All tests use Helm 4 (section 7.1).
- The commands of the documents are commands of Helm 4. The project does not test Helm 3.

Trust model:

- This work moves no trust boundary of `CONTRIBUTING.md`, section 7.
- It adds parts that an administrator must trust for the image and the chart: the release workflow, the GitHub registry, and the signature service.
- The implementation records these parts in `threat-model.md` (section 8.2).

## 3. Names

Do not use "Open WebUI" or "Terminals" in the name of the chart or the image (`CONTRIBUTING.md`, section 2).
This specification also uses no such word in the name of an object that the chart makes.
A value of the chart can have such a word when it describes compatibility, for example `openWebUI.podSelector`.

| Item | Name |
|---|---|
| Chart | `warren` |
| Chart directory | `deploy/helm/warren` |
| Image | `ghcr.io/coderpunch/warren` |
| Chart reference, for `helm install` and `helm pull` | `oci://ghcr.io/coderpunch/charts/warren` |
| Push target of the chart, for `helm push` | `oci://ghcr.io/coderpunch/charts` |

The push target does not have the name of the chart. Helm adds the name and the version of the chart to the target.
A push to the chart reference makes the wrong name `charts/warren/warren`.
Source: `https://helm.sh/docs/topics/registries/`, the part "The push subcommand", read on 2026-12-04.

## 4. Chart

### 4.1 Objects

| Object | Name | Namespace | Notes |
|---|---|---|---|
| ServiceAccount | `<release>` | Release | `automountServiceAccountToken: true`. Warren needs the token. |
| Role and RoleBinding | `<release>` | Sandbox | The permissions of `policies.md`, section 12, and `isolation.md`, section 9. Section 4.9 gives one more rule, which has a condition. |
| Role and RoleBinding | `<release>-self` | Release | `get` on `pods`, so that warren can examine its own pod (`isolation.md`, section 5). `get` on `namespaces` with the release namespace as the only item of `resourceNames`, so that warren can read the labels of its own namespace (O28 of specification 07). |
| Namespace | The value `sandboxNamespace.name` | None | Optional. Refer to section 4.3. |
| ConfigMap | `<release>-policies` | Release | The policy file. The chart makes it only when `existingPolicyConfigMap` is empty. Refer to section 4.4. |
| Deployment | `<release>` | Release | Refer to section 4.6. |
| Service | `<release>` | Release | Type `ClusterIP`. It has only the port for Open WebUI traffic (8080). |
| NetworkPolicy | `<release>` | Release | Refer to section 4.7. |
| Service for the metrics | `<release>-metrics` | Release | Optional. The default is "off". Refer to section 4.7. |
| ServiceMonitor | `<release>-metrics` | Release | Optional. The default is "off". Refer to section 4.7. |

Rules for the names:

- `<release>` is the name of the Helm release. The chart has no value that changes a name.
- With the release name `warren`, the names are `warren`, `warren-self`, `warren-policies`, and `warren-metrics`.
- The documents and the tests use the release name `warren` in the namespace `warren-system`. Render case RT15 is the exception (section 7.2).
- Each object of the chart has the two labels of the warren pod (section 4.6).
- The templates write each name, each namespace, and the label `app.kubernetes.io/instance` as a quoted text. Helm accepts a release name such as `1234`, and YAML reads `1234`, `true`, and `null` with no quotes as a number, a boolean, and null. Case RT15 of section 7.2 tests this rule.
- The chart makes no Secret, no ClusterRole, and no ClusterRoleBinding. The Secret of the connection key is not an object of the chart (section 4.5).

The permissions in the Role `<release>` must be the same as the list `requiredPermissions` in `internal/kube/network.go`, with one part that has a condition.
The function `permissions(templates)` adds that part to the list: the rule for `configmaps` (`templatePermission`, specification 06, section 7.1). The Role has that rule in the rows of the table of section 4.9 that say "Present".
Warren stops at its start if a permission is absent. Thus the cluster checks of section 7 prove that no permission is absent.
The cluster checks do not prove that the Role has no other permission: warren asks only for the permissions of the list (`MissingPermissions`).
A render test proves it (section 7.2, case RT10). The test compares the Role with the list itself:

- Add the function `RequiredPermissions(templates bool) []rbacv1.PolicyRule` to `internal/kube/network.go`. It makes one rule for each item of `permissions(templates)`: the API group, the resource, and the verbs.
- Case RT10 makes the set of the items (API group, resource, verb) of the rendered Role and the same set of `kube.RequiredPermissions(false)`. The two sets must be equal.
- Thus the test fails for an absent permission, for one more permission, and for a `*`.
- The test also fails when a rule of the Role has the field `resourceNames` or `nonResourceURLs`.
- Case RT12 uses the function with the two values of the parameter.

### 4.2 Values

| Value | Type | Default | Function |
|---|---|---|---|
| `image.repository` | Text | `ghcr.io/coderpunch/warren` | The repository of the warren image. |
| `image.tag`, `image.digest` | Text | Empty, empty | Refer to "Image reference" below the tables. |
| `imagePullSecrets` | List of objects with the key `name` | `[]` | For the warren pod. |
| `sandboxNamespace.name` | Text | `warren-sandboxes` | The flag `--sandbox-namespace`. |
| `sandboxNamespace.create` | Boolean | `true` | Refer to section 4.3. |
| `sandboxImage` | Text | Empty | The flag `--sandbox-image`. Empty means the default of the binary. |
| `policies` | Object | One policy: `personal`, scope `user` | The complete content of the policy file, as a YAML object. The schema does not examine its keys. Refer to section 4.4. |
| `existingPolicyConfigMap` | Text | Empty | Use a ConfigMap that the chart does not make. The key is `policies.yaml`. Refer to section 4.4. |
| `connectionKey.existingSecret.name`, `.key` | Text | Empty, `key` | The Secret with the connection key. The name is necessary. Refer to section 4.5. |
| `tls.existingSecret` | Text | Empty | A Secret of the type `kubernetes.io/tls`. The chart sets the two TLS flags. |
| `openWebUI.namespaceSelector`, `openWebUI.podSelector` | Label selector | `{}` | The pods that can connect to warren. Refer to section 4.7. |
| `networkPolicy.enabled` | Boolean | `true` | Refer to section 4.7. |
| `limits.idleTimeout`, `.startTimeout`, `.volumeDeleteDelay` | Time or `null` | `null` | Each value sets one flag. `null` means the default of the binary. |
| `limits.maxSandboxesPerUser`, `.maxSandboxes`, `.maxVolumesPerUser`, `.maxVolumes` | Count or `null` | `null` | Each value sets one flag. `null` means the default of the binary. |
| `network.egressBlockedCIDRs`, `.dnsCIDRs`, `.acceptedNetworkPolicies` | List of text or `null` | `null` | The flags of `isolation.md`, section 6. |
| `network.dnsPorts` | List of whole numbers or `null` | `null` | The flag `--dns-ports`. |
| `network.dnsNamespace` | Text or `null` | `null` | The flag `--dns-namespace`. |
| `network.dnsPodLabels` | Map of text to text, or `null` | `null` | The flag `--dns-pod-labels`. |
| `logLevel` | `debug`, `info`, `warn`, or `error` | `info` | |
| `extraArgs` | List of text | `[]` | For a flag that has no value in the chart. Refer to section 4.6 for the priority. |
| `extraEnv` | List of `EnvVar` objects of Kubernetes | `[]` | For a flag that has no value in the chart. Refer to section 4.6 for the names that are not permitted. |
| `extraVolumes`, `extraVolumeMounts` | Lists of `Volume` and `VolumeMount` objects of Kubernetes | `[]`, `[]` | For a flag that needs a file, for example `--openapi-file`. The chart adds the items to the pod and to the warren container. |
| `resources` | `ResourceRequirements` object of Kubernetes | Requests: `100m`, `128Mi`. Limit: `512Mi` memory. | For the warren pod. |
| `nodeSelector`, `tolerations`, `affinity`, `priorityClassName`, `podAnnotations` | As the fields of a pod with the same names | Empty | For the warren pod. |
| `metrics.service.enabled`, `metrics.serviceMonitor.enabled` | Boolean | `false`, `false` | Refer to section 4.7. |
| `metrics.allowFrom` | List of `NetworkPolicyPeer` objects of Kubernetes | `[]` | Refer to section 4.7. |
| `templates.rbac` | Boolean or `null` | `null` | The work of specification 06 adds this value. Refer to section 4.9. |

The chart does not have values for `--allow-other-pods`, `--skip-network-policy-test`, and `--allow-set-cookie`.
The documents do not recommend these flags. An administrator who needs one uses `extraArgs`.

The chart has a file `values.schema.json`. Helm refuses a value with a wrong type or an unknown name.
Helm examines the schema in `helm install`, `helm upgrade`, `helm lint`, and `helm template`.

- Each object of the schema has `additionalProperties: false`. Without this key, a JSON schema accepts an unknown name.
- These parts are exceptions. The schema gives only their type and accepts all content: `policies`, `resources`, `nodeSelector`, `affinity`, and `podAnnotations`.
- The schema also accepts all content in each item of `tolerations`, `extraEnv`, `extraVolumes`, `extraVolumeMounts`, and `metrics.allowFrom`.
- The top level also permits the key `global`. Helm gives this key to each chart that is a part of a different chart.
- The Helm flag `--skip-schema-validation` turns the schema off. Thus no fail condition of this specification is a rule of the schema. Each one is a `fail` call in the templates.
- With that flag, Helm examines no type. Warren then refuses a wrong time or a wrong count at its start.

Source: `https://helm.sh/docs/topics/charts/`, the part "Schema Files", read on 2026-12-04.

The schema has the types of the table. These rules apply:

| Type | Rule in the schema | What the chart writes |
|---|---|---|
| Time | A text in the form of a Go duration with the units `ms`, `s`, `m`, and `h`, for example `90s` or `1h30m`. The text `0` and the number `0` are also valid. The pattern is `^(0\|([0-9]+(\.[0-9]+)?(ms\|s\|m\|h))+)$`. | The text, with no change. |
| Count | A whole number from 0 to 2147483647. | The number in decimal form, with no exponent. For a whole number, the template uses `int64` before `quote`. The template writes each other value as text, with no change. |
| List of text, list of whole numbers | Each item has the type of the list. A whole number of `network.dnsPorts` is not more than 2147483647. | The items with commas between them, in the sequence of the list. Each whole number has the form of a count. |
| Map of text to text | Each value is a text. | `key=value` items with commas between them, in the sequence of the keys. |
| Label selector | An object with only the keys `matchLabels` and `matchExpressions`, as the `LabelSelector` object of Kubernetes. | Refer to section 4.7. |

- The unit `d` of the policy file (`policies.md`, section 4) is not valid for a time of the chart. The binary reads these values with `time.ParseDuration`, which does not have that unit.
- A number that is not `0` is not valid for a time. The binary refuses a time with no unit.
- `null` and `0` are different. With `null`, the chart does not write the variable, and the binary uses its default.
- The value `0` is a value: the chart writes the variable with the value `0`. For the binary, `0` means "never" (`limits.idleTimeout`), "no limit" (the four counts), or "no delay" (`limits.volumeDeleteDelay`).
- The schema refuses `0` for `limits.startTimeout`. It also refuses each other time of 0, for example `0s`, `0ms`, and `0m0s`. The binary refuses a start time that is not more than 0.
- Sprig `int64` changes a wrong count to a number with no error: a text gives `0`, a boolean gives `0` or `1`, and a fraction loses its decimal part. For a count, `0` means "no limit". Thus the template uses `int64` only for a whole number. With `--skip-schema-validation`, the chart writes a wrong count as text, and the binary refuses it at its start.
- The template examines a `limits.*` value with `kindIs "invalid"`. It does not use `if`, `with`, `default`, or `required` on the value, because Helm sees `0` as empty in these functions.
- For a `network.*` value, `null` and an empty list or map have the same result: the chart does not write the variable.
- `limits: null`, `network: null`, and `metrics: null` in a values file remove the map. The templates then use the defaults. The templates use `default dict` on these maps. A map is not a boolean and not a `limits.*` value.
- The templates do not use the function `default` on a boolean value. The file `values.yaml` gives each default.

Specification 04 adds the value `limits.maxLifetime`. It is a time, and the rules of this section apply to it.

The chart examines all its fail conditions in one named template, which the Deployment template includes.
The sequence is: section 4.3, section 4.5, section 4.6 (the names in `extraEnv`), section 4.7 (N1 to N3), section 4.9.
Thus each render with the same values fails with the same message.
Each message names the value to change.

Image reference. The chart writes the image of the warren container with the first rule of this table that applies:

| No. | Condition | Image reference |
|---|---|---|
| 1 | `image.digest` is not empty. | `<image.repository>@<image.digest>`. The chart does not write the tag. |
| 2 | `image.tag` is not empty. | `<image.repository>:<image.tag>` |
| 3 | The chart has the digest of its release. | `<image.repository>@<digest of the release>` |
| 4 | No other rule applies. | `<image.repository>:<appVersion>` |

- The digest of the release is not a value. It is the annotation `warren.coderpunch.io/image-digest` in the file `Chart.yaml`. The templates read it from `.Chart.Annotations`.
- In the repository, the annotation has an empty text. The release workflow writes the digest into the package of the chart (section 6.1).
- Thus an administrator who sets only `image.tag` gets that tag. A default digest does not replace it.
- An administrator who sets only `image.repository` gets the digest of the release from that repository. This is correct for a copy of the image in a different registry.
- The schema accepts for `image.digest` only the empty text, or `sha256:` and 64 hexadecimal characters.
- In the repository, `Chart.yaml` has `version: 0.0.0-dev` and `appVersion: 0.0.0-dev`. No image has this tag. An installation from the repository sets `image.repository` and `image.tag`, as the tests do.

### 4.3 Sandbox namespace

When `sandboxNamespace.create` is true, the chart makes the namespace with these properties:

- The labels `pod-security.kubernetes.io/enforce: restricted` and `pod-security.kubernetes.io/enforce-version: latest`.
- The annotation `helm.sh/resource-policy: keep`. Helm then does not delete the namespace when a person removes the release. The namespace has the volumes of the users.

The chart fails when the sandbox namespace is the release namespace. Warren does not start in that condition (`isolation.md`, section 5).

After `helm uninstall`, these objects stay:

- The namespace. It keeps the ownership data of the release: the annotations `meta.helm.sh/release-name` and `meta.helm.sh/release-namespace`, and the label `app.kubernetes.io/managed-by`.
- The objects that warren made in the namespace: the sandbox pods, their Secrets, their network policies, the volumes, and the ConfigMaps of the user templates (specification 06, section 7.1). Helm does not own them.
- The sandbox pods continue to operate. No warren stops them: they have no idle stop and no maximum lifetime.
- The network policy of each pod stays. Thus the isolation of the pods stays.

The chart deletes none of these objects. The removal procedure of the installation document has these steps (section 8.1):

1. Run `helm uninstall`.
2. Stop the sandboxes: `kubectl -n <sandbox namespace> delete pod -l app.kubernetes.io/managed-by=warren`. Files that are not on a volume go away. The same command with the label `warren.coderpunch.io/canary=true` deletes a pod of the network test that stayed. Warren tries to delete this pod at a stop. The pod can stay when the stop comes during the create request, when `helm uninstall` removes the Role before the delete request, or when the process stops with no warning.
3. Delete the ConfigMaps of the user templates, if the namespace does not stay for a later installation: `kubectl -n <sandbox namespace> delete configmap -l warren.coderpunch.io/kind=template`.
4. Keep the namespace for a later installation, or delete it. A delete of the namespace deletes all volumes of the users.

- The file `NOTES.txt` gives the command of step 2 (section 4.8).
- A later installation of warren deletes the Secrets and the network policies of pods that are gone (the reaper).
- Open item O12 applies.

A subsequent installation finds the namespace. Helm refuses to install a chart when an object exists that the release does not own.
The table gives the results:

| Condition | Result |
|---|---|
| `sandboxNamespace.create` is true. The release name and the release namespace are those of the removed release. | Helm accepts the namespace and manages it again. |
| `sandboxNamespace.create` is true. The release name or the release namespace is different. | Helm refuses the installation. |
| `sandboxNamespace.create` is true. A different tool made the namespace. | Helm refuses the installation. |
| `sandboxNamespace.create` is false. | The chart does not make and does not change the namespace. The installation is successful. |

- The check `chart` proves the first two rows on a cluster (section 7.4).
- For the two conditions that Helm refuses, the administrator sets `sandboxNamespace.create` to `false`. The Helm flag `--take-ownership` is a second method.
- With `sandboxNamespace.create: false`, the administrator gives the two labels of this section to the namespace (`isolation.md`, section 2).
- When `sandboxNamespace.create` changes from true to false in a `helm upgrade`, Helm keeps the namespace and does not manage it after that.
- Do not change `sandboxNamespace.name` of a release that has volumes. Helm keeps the old namespace with all volumes, and warren then uses a new, empty namespace.
- After such a change, the users do not find their files, and the sandboxes of the old namespace operate with no warren. The chart cannot find this change, because it does not read the cluster.
- The annotation `helm.sh/resource-policy` is an instruction for Helm only. A tool that applies the output of `helm template` and removes objects by its own rules possibly does not obey it.
- With such a tool, the administrator sets `sandboxNamespace.create` to `false` and makes the namespace before the installation.

Sources, read on 2026-12-04: `https://helm.sh/docs/howto/charts_tips_and_tricks/` (the kept object), `https://helm.sh/docs/topics/advanced/` (the ownership check), and `https://helm.sh/docs/helm/helm_install/` (the flag `--take-ownership`).

### 4.4 Policy file

- The value `policies` has the complete content of the policy file, with its top-level keys: `defaults`, `policies`, and the keys that other specifications add.
- Thus the list of the policies is the value `policies.policies`. The default of the chart is this text:

```yaml
policies:
  policies:
    - id: personal
      name: Personal sandbox
      scope: user
```

- The chart writes `policies` to the key `policies.yaml` of a ConfigMap, with the function `toYaml`.
- When `existingPolicyConfigMap` is not empty, it has priority. The chart then makes no ConfigMap and does not use the value `policies`. The pod reads the named ConfigMap. The chart cannot fail for this pair, because `policies` has a default.
- The pod has no checksum annotation for this ConfigMap. Warren reads a changed file with no restart (`policies.md`, section 11). A restart closes all open terminals.
- One key of the file is an exception: the switch of the user templates of specification 06. A change of that switch starts warren again. Refer to section 4.9.
- Helm cannot examine the file. The installation document tells the administrator to read the log of warren after a change.

Helm reads the value `policies` and writes it again. Thus the file that warren reads is not the text that the administrator wrote:

- A line number in an error of warren is a line of the key `policies.yaml` of the ConfigMap. It is not a line of the values file.
- Helm writes the keys of each object in the sequence of the alphabet.
- Helm reads anchors and aliases before warren gets the file. Helm can also accept a key that occurs two times.
- Thus warren cannot refuse these items, although `policies.md`, section 3, does not permit them in a file.
- A text value stays a text, and a number stays a number. Case RT13 of section 7.2 proves this.
- Helm reads a name such as `Y`, `N`, `YES`, `NO`, `ON`, or `OFF` with no quotation marks as true or false, and writes the name `"true"` or `"false"`. Warren cannot find this change. Two such names can also become one name, and one item then replaces the other. Thus the chart fails when a map whose names the administrator selects has one of these two names. These maps are `env`, `nodeSelector`, and `podLabels` in `defaults`, in a policy, in `templates.base`, and in a network profile, and the map `templates.networkProfiles`. The message tells the administrator to put the name in quotation marks or to use `existingPolicyConfigMap`. Case RT13 proves this also.
- An administrator who needs the strict rules of `policies.md`, section 3, for the text that the administrator writes uses `existingPolicyConfigMap`.

A file that is not valid, and a file that is not complete:

- `helm upgrade` is successful also when the new policy file is not valid. Warren writes an error to its log and continues with the previous policies (`watchPolicies`).
- The file that is not valid stays in the ConfigMap. Warren does not start again with that file (`run`). The next start of the pod then fails, for example after work on the node.
- Thus the installation document tells the administrator to read the log after each change, and to correct the file before the next start of the pod.
- The installation document tells the administrator to give the complete values file with each `helm upgrade`.
- If a command gives only a part of the values, Helm can use the default of each other value. The default `policies` then replaces the policy file.
- Warren then stops the sandboxes of each policy that is not in the default file, in approximately 30 seconds (`policies.md`, section 11). Files that are not on a volume go away.
- The chart has no check of the policy file before a change. Open item O14 applies.

### 4.5 Connection key

- The connection key is in a Secret that the administrator makes in the release namespace. The chart makes no Secret for the key, and it has no value for the text of the key.
- The cause: a key in a value is also in the values file of the administrator and in the release data of Helm, for each revision. The trust model permits the key only for Open WebUI and for warren (`CONTRIBUTING.md`, section 7).
- The chart fails with a clear message when `connectionKey.existingSecret.name` is empty. The message gives the command below.
- The entry `connectionKey.existingSecret.key` of the Secret is the key file of warren. Each line of the file is one key (`internal/auth/auth.go`, `ReadKeyFile`).
- The chart cannot read the Secret. Warren examines the key file at its start: each key has a minimum of 32 characters, and only visible ASCII characters. A line that starts with `#` is not a key.
- With a key file that is not valid, or with a Secret that is absent, the new warren pod does not become ready. In an upgrade, the old pod continues to serve, because `maxUnavailable` is 0.
- The chart makes no random key. A key from the Helm function `lookup` changes with `helm template` and with tools that use it. A changed key breaks the connection to Open WebUI.
- The pod has no checksum annotation for the Secret. Warren reads a changed key file with no restart.
- The owner did not decide that the chart has no value for the key. Open item O11 applies.

The installation document gives the command that makes a key:

```bash
kubectl -n warren-system create secret generic warren-key --from-literal=key="$(openssl rand -hex 32)"
```

### 4.6 Deployment

| Setting | Value | Cause |
|---|---|---|
| `replicas` | 1. The chart has no value for it. | Warren operates with one active replica (`feature-parity.md`, section 16). |
| `strategy` | `RollingUpdate`, `maxSurge: 1`, `maxUnavailable: 0` | The old pod serves until the new pod is ready. Two warren processes operate for a short time. Refer to "Two processes" below the table. |
| `progressDeadlineSeconds` | 600 | After this time, Kubernetes reports a rollout that does not complete. Kubernetes does not go back by itself. |
| `terminationGracePeriodSeconds` | 60 | Refer to "Stop of the pod" below the table. |
| Pod labels | `app.kubernetes.io/name: warren`, `app.kubernetes.io/instance: <release>` | |
| Variable `WARREN_POD_LABELS` | The two pod labels | This is the variable of the flag `--warren-pod-labels`. The network policy of a sandbox selects the warren pods with them. |
| Variable `WARREN_POD_NAME` | From the field `metadata.name` | `isolation.md`, section 5. |
| Variable `WARREN_SANDBOX_NAMESPACE` | The value `sandboxNamespace.name` | |
| Variable `WARREN_API_KEY_FILE` | `/etc/warren/key/<connectionKey.existingSecret.key>` | The key file in the volume of the key Secret. |
| Variable `WARREN_POLICY_FILE` | `/etc/warren/policies/policies.yaml` | The policy file in the volume of the policy ConfigMap. |
| Variables `WARREN_TLS_CERT_FILE` and `WARREN_TLS_KEY_FILE` | `/etc/warren/tls/tls.crt` and `/etc/warren/tls/tls.key` | Only when `tls.existingSecret` is not empty. |
| `imagePullPolicy` | Not set | The default of Kubernetes applies. For a digest, and for a tag that is not `latest`, the default is `IfNotPresent`. |
| Startup probe | `GET /healthz` on port 9090. `periodSeconds: 2`, `timeoutSeconds: 2`, `failureThreshold: 60`. | Warren opens port 9090 only after its checks at the start. These checks can take 30 seconds (`kubeBackend`). The probe gives 120 seconds. The other probes start after this probe is successful. |
| Readiness probe | `GET /readyz` on port 9090. `periodSeconds: 5`, `timeoutSeconds: 2`, `failureThreshold: 2`. | A new pod that is not ready does not replace the old pod. Refer to "Readiness" below the table. |
| Liveness probe | `GET /healthz` on port 9090. `periodSeconds: 10`, `timeoutSeconds: 2`, `failureThreshold: 3`. | The address does not depend on the readiness. Thus Kubernetes does not start a warren again that is not ready. |
| Security context | Not root (user 65532), no privilege escalation, all capabilities dropped, read-only root file system, seccomp profile `RuntimeDefault` | The image has no shell and writes no files. |
| Volumes | The key Secret at `/etc/warren/key`, the policy ConfigMap at `/etc/warren/policies`, and the TLS Secret at `/etc/warren/tls`, all read-only | Refer to "Volumes" below the table. |

Variables and arguments:

- The chart sets each of its values with a `WARREN_` variable, and not with an argument. The names of the variables are in `cmd/warren/main.go`, `parseFlags`.
- The items of `extraArgs` are the arguments of the container. An argument has priority over a variable, because the variable is only the default of its flag (`envDefault`).
- Thus an item of `extraArgs` replaces a value of the chart for the same flag.
- The chart fails with a clear message when an item of `extraEnv` has the name of a variable that the chart writes in the same render. One name must not occur two times in the list of a container.
- The flag `--version` has no variable (section 5).

Volumes:

- The chart mounts each of the three volumes as a directory. The paths are in the table.
- The chart does not use `subPath`. Kubernetes does not change a file of a `subPath` mount when the ConfigMap or the Secret changes. Warren then gets no new policy file and no new key.
- Sources, read on 2026-12-04: `https://kubernetes.io/docs/concepts/configuration/configmap/` and `https://kubernetes.io/docs/concepts/configuration/secret/`.
- The mount of the key Secret has the complete Secret. The chart does not select one entry with `items`.
- The flag `--openapi-file` needs a file that is not in these volumes. The administrator gives it with `extraVolumes`, `extraVolumeMounts`, and `extraArgs`.

Readiness:

- The chart does not define "ready". The address `/readyz` gives the result that `isolation.md`, sections 4 and 5, define.
- Specification 07, section 5.2.6, is the one definition of "ready" and of the body of `/readyz` for more than one runtime class. This specification and specification 06 refer to it.
- With that definition, warren is ready when two conditions are true. The first condition has the conditions of this time that come before the test of the network plugin. After the work of specification 06, it also has the condition for the cache of the user templates (specification 06, section 7.6).
- The second condition: one runtime class or more has the proof of the network isolation.
- Thus a new pod can replace the old pod before each class has its proof. A request for a class with no proof gets the status 503 or the close code 1013 until the test of that class has a result.
- The chart has no setting for this. Open item O10 applies.

Two processes. In a rollout, the old process and the new process operate at the same time, until the new pod is ready and the old pod stops.
The document `isolation.md`, section 4, covers only the test pods of two processes. These are the other effects:

| No. | Effect | Result |
|---|---|---|
| T1 | The new process runs its reaper before it is ready (`Manager.Run`), and then each 30 seconds. | The new process stops sandboxes and repairs network policies while the old process serves. |
| T2 | The leases are in the memory of one process. The new process knows the use of a sandbox only from the activity annotation, which the old process writes a maximum of one time each minute (`persistInterval`). | The new process can stop a sandbox that is in use, but only when the two processes operate together for longer than the idle time. With an idle time of less than approximately 90 seconds, this can occur at each moment. With each longer idle time, it can occur when a user comes back in the last 2 minutes before the end of the idle time: the old process writes the annotation up to 30 seconds after the return, and the new process can examine the sandbox before that. With the default idle time of 30 minutes, this needs a rollout that does not complete (T5). |
| T3 | Each process makes the network policies of the sandboxes from its own flags. | If an upgrade changes a `network.*` value, the two processes write the policies in turn, each 30 seconds, until the old pod stops. The policies of the new values stay. |
| T4 | A stop that the new process decides cannot close a connection of the old process directly. | The notice of specification 04, section 3.7. Refer to the list below. |
| T5 | If the new pod does not become ready, the two processes operate with no time limit. | The effects T1 to T4 continue until a person corrects the release or goes back. |
| T6 | The new process does its own tests of the network plugin. It does not have the results of the old process. | While a network policy of a different owner permits warren to connect to the test pod, the new process gets no proof. T5 then applies. Refer to specification 07, section 5.2.9. |

- The time of the two processes is the start of the new pod, the test of the network plugin, and the stop of the old pod. It is some minutes at most when the new pod becomes ready.
- At the end of a rollout, the old pod closes all its WebSockets with the code 1012 ("Stop of the pod"). The clients connect again to the new pod.
- From the stop signal, the reaper of the old process does nothing (`Drain`, specification 05, section 4.3.5). The old process does not read the policy file after the signal, and it does not know the leases of the new process. If its reaper continued, it could stop a sandbox that the new process serves.
- The installation document tells the administrator to run `helm upgrade` with `--wait` and `--timeout`. Helm then reports a rollout that does not complete.
- The option `--rollback-on-failure` of Helm goes back to the previous revision in that condition. The installation document names it.
- The strategy `Recreate` has no time with two processes. But each upgrade then has a time with no warren, and a new pod that cannot start leaves the cluster with no warren and no reaper.
- The owner did not decide the strategy. Open item O13 applies.

The notice in a rollout (effect T4):

- In a rollout, the new process can decide a stop of a sandbox while the old process has the WebSockets of that sandbox.
- Specification 04, section 3.7.5, gives the notice for this condition. The process that decides the stop writes the reason in the annotation `warren.coderpunch.io/stop-reason` on the pod before the delete. The idle stop writes no annotation.
- Each process closes its own connections when its pod cache shows the annotation or the deletion time. It gives no new lease on a pod that has the annotation.
- A limit stays. The process that decides the stop does not wait for the connections of the other process. Thus a client of the other process can get the close code of the sandbox, or the code 1011, in place of the code 1012 (specification 04, section 3.7.5).
- The Role needs no new permission for this. The permission `patch` for `pods` is in the list of this time.
- Open item O7 applies.

Stop of the pod. After the stop signal, the time of warren has these parts (`cmd/warren/main.go`, `run`):

| Part | Start | Maximum time |
|---|---|---|
| Shutdown delay. Warren continues to serve, and `/readyz` gives the status 503. | The signal | 5 seconds (`--shutdown-delay`) |
| Close of the WebSockets with the code 1012, and the wait for open requests. | The end of the shutdown delay | 15 seconds |
| The wait for the audit records of the requests that warren cut, because they did not end in the 15 seconds. | The end of the 15 seconds | 2 seconds |
| The wait for the scheduled resets in progress (specification 05, section 4.3.5). From the signal, the reset workers take no new item. In the same time, the test of the network plugin stops and deletes its pod and its network policy. | The signal | 45 seconds |

- The parts use the same time. Thus warren stops 45 seconds after the signal, or before.
- The value 60 keeps 15 seconds for a slow node. After the grace period, Kubernetes stops the process with no warning.
- A process that stops with no warning during a reset gives the result of `policies.md`, section 10: the result of a delete. Specification 05 states this in its requirements.
- The rule for the value is: the longest maximum time of the table, measured from the signal, plus 15 seconds. Specification 05 uses the maximum of 45 seconds for its wait.
- The chart has no value for `--shutdown-delay`. An administrator can set the flag with `extraArgs`.
- A shutdown delay of more than 28 seconds does not agree with the grace period. The close of the connections then ends later than 45 seconds after the signal, and Kubernetes can stop the process first.
- The installation document gives this limit.
- Open item O8 applies.

### 4.7 Network policy of warren

Warren trusts each client that has the connection key (`threat-model.md`, section 3, assumption 1). Thus the chart limits the connections to warren.
This NetworkPolicy is protection 4 of `protocol.md`, section 9.5. The chart is the only part of warren that makes it.

When `networkPolicy.enabled` is true, the chart makes one NetworkPolicy that selects the warren pod:

- Ingress to port 8080: only from the pods of `openWebUI.podSelector` in the namespaces of `openWebUI.namespaceSelector`.
- Ingress to port 9090: only from the sources of `metrics.allowFrom`. The probes of the kubelet come from the node, and the usual network plugins permit them.
- The policy has `policyTypes: [Ingress]` only, and it has no `egress` field. It does not limit the connections that warren starts.
- The cause: a standard NetworkPolicy cannot name the Kubernetes API in a way that is correct on each cluster.
- A policy with `Egress` in `policyTypes` and no egress rule stops all connections of warren. Warren then cannot get to the Kubernetes API and is never ready.
- The policy does not stop a connection from the node of the warren pod. For a pod with `hostNetwork`, the result depends on the network plugin.
- Source: `https://kubernetes.io/docs/concepts/services-networking/network-policies/`, read on 2026-12-04.

Kubernetes gives a wide meaning to an empty field of a NetworkPolicy:

- A rule with an empty or absent `from` list permits all sources.
- A `namespaceSelector` that is present and has no entry selects all namespaces.
- A `podSelector` that is present and has no entry selects all pods of the selected namespaces.
- A peer with no `namespaceSelector` selects only pods in the namespace of the policy.

Thus the chart writes the policy with these exact rules.

A selector "has an entry" when its `matchLabels` object has one key or more, or its `matchExpressions` list has one item or more.
The selectors `{}`, `{matchLabels: {}}`, and `{matchExpressions: []}` have no entry.

| Part of the NetworkPolicy | Content |
|---|---|
| `spec.podSelector` | `matchLabels` with the two pod labels of section 4.6 |
| `spec.policyTypes` | `[Ingress]` |
| Rule for port 8080 | Always present. `ports`: TCP 8080. `from`: one peer. The peer has `namespaceSelector` = `openWebUI.namespaceSelector` and `podSelector` = `openWebUI.podSelector`. |
| Rule for port 9090 | Present only when `metrics.allowFrom` has one item or more. `ports`: TCP 9090. `from`: the items of `metrics.allowFrom`, with no change. |

- The chart never writes a rule with an empty or absent `from` list.
- The chart never writes a selector that has no entry.
- With the default `metrics.allowFrom: []`, the policy has no rule for port 9090. No pod can then connect to that port. The probes of the kubelet continue to operate.
- The command `kubectl port-forward` also continues to operate, because its connection does not come from a different pod. The installation document uses it to read `/readyz`.
- With an empty `metrics.allowFrom`, a Prometheus pod cannot read the metrics. The installation document says so.

The chart fails with a clear message in each of these conditions, when `networkPolicy.enabled` is true:

| No. | Condition | Cause |
|---|---|---|
| N1 | `openWebUI.namespaceSelector` has no entry, or `openWebUI.podSelector` has no entry. This includes the condition where the two selectors have no entry. | The rule must name the namespace and the pods. The message names the two values and the value `networkPolicy.enabled`. |
| N2 | An item of `metrics.allowFrom` has none of the keys `podSelector`, `namespaceSelector`, and `ipBlock`. | An empty peer has no defined meaning. |
| N3 | An item of `metrics.allowFrom` has a `podSelector` or a `namespaceSelector` that has no entry. | Such a selector selects all pods or all namespaces. |

- If Open WebUI is in the release namespace, the administrator gives that namespace in `openWebUI.namespaceSelector`, with the label `kubernetes.io/metadata.name`. Kubernetes sets this label on each namespace.
- To permit all pods of a namespace for port 9090, an item of `metrics.allowFrom` has only a `namespaceSelector` with an entry.
- Condition N1 needs the two selectors. The owner did not decide if one selector is sufficient. Open item O6 applies.

When `networkPolicy.enabled` is false, the chart makes no NetworkPolicy and examines none of the conditions N1 to N3.
The file `NOTES.txt` then gives a warning: each pod of the cluster can connect to warren.

The metrics objects:

- The chart makes the Service `<release>-metrics` when `metrics.service.enabled` or `metrics.serviceMonitor.enabled` is true. Its type is `ClusterIP`. It has one port: 9090, with the name `metrics`.
- The chart makes the ServiceMonitor `<release>-metrics` (`monitoring.coreos.com/v1`) when `metrics.serviceMonitor.enabled` is true. It selects the metrics Service. Its one endpoint has the port `metrics` and the path `/metrics`.
- The cluster must have the ServiceMonitor resource of the Prometheus operator. The chart does not install it.

### 4.8 Notes after the installation

The file `NOTES.txt` tells the administrator:

1. The URL of warren for the connection in Open WebUI. Refer to "The URL" below the list.
2. That the connection needs the key of the Secret and the authentication type `bearer`.
3. The commands that show the readiness of warren and its cause. Refer to "The readiness commands" below the list.
4. The warning of section 4.7, when `networkPolicy.enabled` is false.
5. That Open WebUI must know that the connection is an orchestrator. Refer to "The type of the connection" below the list.
6. The image reference of the warren container (section 4.2, "Image reference").
7. The command that stops the sandboxes after a removal of the release (section 4.3).

The URL:

- The URL is `http://<release>.<release namespace>.svc:8080`.
- When `tls.existingSecret` is not empty, the URL starts with `https`.

The readiness commands:

```bash
kubectl -n <release namespace> port-forward deploy/<release> 9090:9090
curl -i http://127.0.0.1:9090/readyz
```

- The file gives the two commands with the names of the release. The reply has the status 200, or the status 503 with the cause. With the status 200, each line after `ok` is for a runtime class with no proof, or for a class whose last test had no result (`isolation.md`, section 4.4).
- These commands operate also with the network policy of section 4.7, because the connection does not come from a different pod.
- A command in the container is not possible: the image has no shell. The Service has no port 9090.
- The file also gives the command for the log: `kubectl -n <release namespace> logs deploy/<release>`.

The type of the connection:

- Open WebUI uses the template terminals of warren only when the connection has `server_type: orchestrator` (`protocol.md`, sections 3 and 3.2).
- The "verify" operation of the administrator settings finds the type and keeps it (`protocol.md`, section 3.1).
- Thus the file tells the administrator to open the connection in the administrator settings of Open WebUI, and to save it one time.
- For a connection from the environment variable of Open WebUI, the file tells the administrator to set `"server_type": "orchestrator"` in the JSON of the connection.
- Without this step, the connection is a plain connection, and warren does not accept a plain connection (`protocol.md`, section 9.5, decision 1).
- Source for the save step: `https://docs.openwebui.com/features/open-terminal/terminals/`, read on 2026-12-04. The page says to open the connection in "Settings > Integrations" and to save it one time, "so Open WebUI detects it as an orchestrator".
- The implementation records this fact in `protocol.md`, section 3.1 (section 8.2).

### 4.9 Permission and restart for user templates

Specification 06 adds templates that a user makes. This section is the design of the chart part of that work.
The work of specification 06 adds the value, the Role rule, the annotation, and the tests of this section to the chart.

The design of specification 06 that this section uses:

- The key `templates.enabled` of the policy file turns the function on.
- With the function on, warren needs the permission for `configmaps` in the sandbox namespace (specification 06, section 7.1). Warren stops at its start if the permission is absent.
- Warren reads `templates.enabled` only at its start. A different value in a file that warren reads again gives a log record with the level error (specification 06, section 4.1). The function does not change until warren starts again.

The chart cannot read a ConfigMap that it does not make. Thus the chart has the value `templates.rbac`.

"The switch in the values" is the value `policies.templates.enabled`. It is false when the key is absent.
The switch in the values is true only when `policies.templates` is a map and its key `enabled` has the boolean value `true`. Each other value gives false. Warren refuses a policy file whose `templates.enabled` is not a boolean.

| Policy file | `templates.rbac` | Role rule for `configmaps` | Pod annotation |
|---|---|---|---|
| The chart makes the ConfigMap. The switch in the values is true. | `null` or `true` | Present | `"true"` |
| The chart makes the ConfigMap. The switch in the values is true. | `false` | The chart fails with a clear message. | None |
| The chart makes the ConfigMap. The switch in the values is false. | `null` or `false` | Absent | `"false"` |
| The chart makes the ConfigMap. The switch in the values is false. | `true` | Present | `"false"` |
| `existingPolicyConfigMap` is not empty. | `true` | Present | `"true"` |
| `existingPolicyConfigMap` is not empty. | `null` or `false` | Absent | `"false"` |

- The rule is in the Role `<release>` of the sandbox namespace: the resource `configmaps` of the core API group, with the verbs `get`, `list`, `watch`, `create`, `update`, and `delete`.
- The annotation is `warren.coderpunch.io/user-templates` in the pod template of the Deployment.
- If `podAnnotations` has the key `warren.coderpunch.io/user-templates`, the value of the chart replaces it. The other keys of `podAnnotations` stay.
- When the value of the annotation changes, Kubernetes makes a new warren pod. The new process reads the switch at its start, and the Role has the rule before the pod starts.
- This restart closes the open terminals one time, with the close code 1012. The clients connect again. No other change of the policy file starts warren again (section 4.4).
- With `existingPolicyConfigMap`, the administrator changes `templates.rbac` and the file in the same step. If only the file changes, warren writes that error record. The administrator then uses `kubectl rollout restart`.
- If the file has the function on and the Role has no rule, the new pod stops at its start. The old pod continues to serve, because `maxUnavailable` is 0. The message of the new pod names the absent permission.
- Open item O9 applies.

## 5. Version of the binary

- Add the variable `version` to the package `main`. The build sets it with `-ldflags "-X main.version=<version>"`. The default is `dev`.
- Add the flag `--version`. It prints the version and stops with the status 0.
- Add the metric `warren_build_info{version}` with the value 1.
- Write the version in the log record `listen`.
- The `Dockerfile` gets the build argument `VERSION`.

The text `<version>` is defined in section 6. For the tag `v1.2.3`, it is `1.2.3`.

The flag `--version` (`cmd/warren/main.go`):

- `parseFlags` defines the boolean flag `version`. The flag has no `WARREN_` variable.
- `parseFlags` examines the flag immediately after `fs.Parse`. This is before the check of `fs.NArg` and before the checks of the necessary flags.
- If the flag is set, `parseFlags` returns the new error value `errVersion`.
- For `errVersion`, `run` calls the new function `printVersion(w io.Writer)` with the standard output, and returns no error. Thus the status is 0.
- `printVersion` writes the text of `version` and one line feed. It writes no other text.
- Thus `warren --version` needs no other flag and no file.
- `parseFlags` reads some `WARREN_` variables before the parse. A variable with a wrong value gives its error first, as it does for `--help` at this time.

The metric and the log record:

- `metrics.New` gets the parameter `version string`. Its only caller is `run`.
- `New` makes the gauge `warren_build_info` with the label `version` and sets it to 1.
- The log record `listen` of `run` gets the field `version`.

The `Dockerfile`:

- The build stage gets the lines `ARG VERSION=dev`, `ARG TARGETOS`, and `ARG TARGETARCH`.
- The build stage starts with `FROM --platform=$BUILDPLATFORM`. The build command has `GOOS=$TARGETOS GOARCH=$TARGETARCH` and `-ldflags="-s -w -X main.version=${VERSION}"`.
- Thus the Go compiler operates on the platform of the runner and makes the binary for the platform of the image. `CGO_ENABLED=0` stays. The build needs no emulator.
- The second stage has no `RUN` line. Thus it also needs no emulator.
- Each of the two base images in the `Dockerfile` has a digest. Each digest must be the digest of an image index that has `linux/amd64` and `linux/arm64`.
- The implementer examines the two digests with `docker buildx imagetools inspect`. If a digest is the digest of one platform, the implementer puts the digest of the index in its place.

The tests of this section are in section 7.1. The documents are in section 8.

## 6. Release workflow

File: `.github/workflows/release.yml`. It starts on a tag of the form `v*.*.*`.

The version:

- `<version>` is the name of the tag with no `v`. The tag `v1.2.3` gives the version `1.2.3`.
- These four items have the text of `<version>`: the tag of the image, the `version` of the chart, the `appVersion` of the chart, and `main.version` of the binary.
- The filter `v*.*.*` of GitHub also accepts names that are not a version, for example `v1.2.3-rc.1` and `v1.2.x`. Thus the job `conditions` examines the name.
- A correct tag agrees with the pattern `^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`.
- A tag with a pre-release part or a build part is not a release. The job `conditions` fails for it, and the workflow publishes nothing.
- A script of the workflow gets the name of the tag only from an environment variable. No `run` text has an expression with the name of the tag.
- The release changes no file in Git. The workflow writes the version and the digest only into its work directory and into the packages.

### 6.1 Steps and jobs

| Step | Detail |
|---|---|
| Checks | The jobs of `ci.yml` and of `e2e.yml` (specification 01) run for the commit of the tag. The release continues only when all of them are successful. Refer to section 6.2. |
| Image | Build for `linux/amd64` and `linux/arm64` with the build argument `VERSION=<version>`. Push `ghcr.io/coderpunch/warren:<version>`. Do not push the tag `latest`. The image digest is the digest of the image index. |
| Attestation | Make a build provenance attestation for the image digest. Refer to "Attestations" below the tables. |
| Signature | Sign the image digest with cosign. The signature uses the identity of the workflow, thus the project keeps no key. |
| SBOM | Make an SBOM of the image, and an attestation of the SBOM for the image digest. Refer to "Attestations" below the tables. |
| Chart | Write the image digest into the annotation `warren.coderpunch.io/image-digest` of `Chart.yaml` (section 4.2). Run `helm package deploy/helm/warren --version <version> --app-version <version>`. Run `helm push warren-<version>.tgz oci://ghcr.io/coderpunch/charts`. Sign the digest of the chart with cosign. The output of the job is the digest that `helm push` prints. |
| Public check | Get the image and the chart with no credential. Examine the two signatures with the commands of the installation document. Start the image of each platform. Refer to section 6.3. |
| Installation | Install the chart from the registry on a new cluster. Refer to section 6.3. |
| GitHub release | Make a release. Its text has the image digest, the chart reference with the version, the digest of the chart, and the commands of section 8.1 with the values of this release. |

The workflow has these jobs. A job starts only after each job in its "Needs" column was successful.

| Job | Needs | Permissions | Steps of the table above |
|---|---|---|---|
| `conditions` | None | `contents: read` | It fails when the tag does not agree with the pattern of this section. It fails when the repository is private (`github.event.repository.private`). It fails when the commit of the tag is not in the history of the default branch. |
| `ci` | `conditions` | `contents: read` | Checks: `uses: ./.github/workflows/ci.yml` |
| `e2e` | `conditions` | `contents: read` | Checks: `uses: ./.github/workflows/e2e.yml` |
| `image` | `ci`, `e2e` | `contents: read`, `packages: write`, `id-token: write`, `attestations: write` | Image, Attestation, Signature. Its output is the image digest. |
| `sbom` | `image` | `contents: read`, `packages: read` | SBOM: it makes the SBOM file and keeps it as an artifact of the workflow run. |
| `sbom-attest` | `sbom` | `contents: read`, `packages: write`, `id-token: write`, `attestations: write` | SBOM: it makes the attestation from the file. |
| `chart` | `image` | `contents: read`, `packages: write`, `id-token: write` | Chart |
| `public` | `chart`, `sbom-attest` | None | Public check. The job runs one time on `ubuntu-latest` and one time on `ubuntu-24.04-arm`. |
| `install` | `public` | None | Installation |
| `release` | `install` | `contents: write` | GitHub release |

The check of the default branch in the job `conditions`:

- The job gets the complete history (`fetch-depth: 0`) and runs `git merge-base --is-ancestor "$GITHUB_SHA" origin/<default branch>`.
- The check stops a tag that a person puts on a commit of a different branch by mistake.
- The check is in the workflow file of the commit of the tag, because GitHub uses that file for a tag. Thus it does not stop a person who changes `release.yml` on a branch.
- Condition P5 of section 6.3 is the protection for that case. Open item O16 applies.

Attestations:

- The job `image` uses the attest action of GitHub (`actions/attest`) for the build provenance. The inputs are `subject-name: ghcr.io/coderpunch/warren` with no tag, `subject-digest`, and `push-to-registry: true`.
- The job `sbom` makes the file `sbom.spdx.json` for `ghcr.io/coderpunch/warren@<digest>`. The format is SPDX JSON.
- The digest is the digest of the image index. Syft reads one platform of the index. The job sets that platform with the variable `SYFT_PLATFORM: linux/amd64`. Thus the SBOM is the SBOM of the `linux/amd64` image, and the attestation for the index digest contains that SBOM. The two platforms have the same Go modules and the same version of the base image.
- The program is Syft, through the action `anchore/sbom-action` with a full commit ID. The documentation of GitHub names this action for an SBOM attestation.
- This program is the one new program of the release that is not from GitHub, Docker, Helm, or Sigstore. Thus its job has no write permission and no `id-token` permission.
- The job `sbom-attest` gets the file from the artifacts of the run. It uses the attest action with `sbom-path`, the same `subject-name` and `subject-digest`, and `push-to-registry: true`.
- Storage: the two attestations are in the attestation store of GitHub for the repository, and in the registry with the image. The release has no SBOM file of its own.
- Source: `https://docs.github.com/en/actions/how-tos/secure-your-work/use-artifact-attestations/use-artifact-attestations`, read on 2026-12-04.

Signatures:

- The job `image` signs `ghcr.io/coderpunch/warren@<image digest>`. The job `chart` signs `ghcr.io/coderpunch/charts/warren@<chart digest>`.
- The decision of 2026-11-28 is the signature of the image. The signature of the chart is not decided. Open item O15 applies.
- The identity and the issuer of the two signatures are in the rules below. Section 8 gives the commands that examine them.

The build of the image:

- The job `image` uses Docker Buildx, because one push of two platforms needs it. The `Dockerfile` of section 5 needs no emulator.
- The job `image` does not use a build cache from a different workflow run.

Rules:

- The workflow has `permissions: {}` at the top. Each job has only the permissions of the table. All other permissions are off.
- Each action has a full commit ID, as in `ci.yml`.
- Each program that a step gets from the network has an exact version: Helm, cosign, and Syft. An action with a full commit ID installs it, or the step examines the SHA-256 checksum of the file.
- The workflow has only the trigger `push` for tags. It does not run for a pull request. It never uses the code of a fork.
- All jobs but `ci` and `e2e` are jobs of `release.yml` itself. They are not in a called workflow.
- Thus the identity in the certificate of each signature and of each attestation is `https://github.com/coderpunch/warren/.github/workflows/release.yml@refs/tags/v<version>`.
- The identity has the name of the tag. Thus it is different for each release. The issuer is `https://token.actions.githubusercontent.com`.
- The workflow never puts a different content in place of a version. The job `image` fails when the registry has the tag `<version>` of the image. The job `chart` fails when the registry has the version `<version>` of the chart.
- The job `image` builds the image one time. All subsequent jobs use the digest from the output of that job.
- If the job `image` or the job `chart` fails after its push, a second run of that job fails, because the version exists. A person then makes a tag with a new version (section 6.4).
- The workflow pushes no package before the jobs `ci` and `e2e` are successful.

### 6.2 Checks before a release

The owner decided on 2026-11-28: the end-to-end test runs each night and on a manual start, and not for each pull request. A release needs a green run of the end-to-end test for the same commit.
The mechanism: `release.yml` calls the two check workflows as reusable workflows.

- `ci.yml` gets the trigger `workflow_call`, with no inputs. Its other triggers do not change. A tag does not start `ci.yml` at this time, thus the call is necessary.
- `e2e.yml` of specification 01 has three triggers: `schedule` (each night), `workflow_dispatch` (manual start), and `workflow_call`.
- No trigger of `e2e.yml` has an input that removes a check or a case. A run always does all cluster checks and all cases.
- A called workflow runs with the commit of the caller. For `release.yml`, that is the commit of the tag. Thus the run is a run for the same commit.
- A called workflow cannot get more permissions than the job that calls it. `ci.yml` and `e2e.yml` need only `contents: read`.
- A `SKIP` line in the output does not fail `e2e.yml`. Specification 01 names the cases that can print `SKIP`. Thus a run with a `SKIP` line counts as a green run.
- The nightly run and the manual start of `e2e.yml` stay. They find a problem before a person makes a tag. They are not a condition of `release.yml`.
- The cluster checks and the end-to-end test take approximately one hour. A release thus takes that time. The job of `e2e.yml` has a time limit. Specification 01, section 7, gives the value.
- A subsequent specification that adds a cluster check or a case adds its time to the run. Specification 01, section 7, has the rule for the time limit.

Why the nightly run is not the condition: a scheduled run tests only the last commit of the default branch at that time. A tag on a different commit has no nightly run.

The owner did not decide the mechanism. Open item O5 applies.

### 6.3 Conditions before the first release

The GitHub registry has rules that the workflow cannot change. A person makes sure that these conditions are true:

| No. | Condition | Cause |
|---|---|---|
| P1 | The repository is public. | On the plans GitHub Free, Pro, and Team, an artifact attestation is possible only for a public repository. The signature goes into the public log of Sigstore with the name of the repository and of the workflow. The job `conditions` examines this. |
| P2 | The organisation `coderpunch` permits its members to make public packages. | An organisation setting can prevent a public package. |
| P3 | Before the first release, no person pushes a package with the name `warren` or `charts/warren` by hand. | The token of a workflow cannot push to a package that is not connected to the repository of the workflow. |
| P4 | After the first push, an owner of the organisation makes the two packages public, and makes sure that each package is connected to the repository. | The documentation of GitHub does not agree on the visibility of a package that a workflow makes. One page says that a new package is private. One page says that it gets the visibility of the repository. A public package cannot become private again. |
| P5 | A tag ruleset of the repository permits only the maintainers to make a tag `v*`. It permits no person to change or to delete such a tag. | For a tag, GitHub uses the workflow file of the commit of the tag. Thus a person who can make a tag can release a commit with a changed `release.yml`. Only a setting of the repository limits these persons. Open item O16 applies. |

The workflow does not assume a visibility. The job `public` examines it for each release:

- The job has no permission and does no registry login. It uses an empty configuration directory for Docker and for Helm.
- It gets the manifest of `ghcr.io/coderpunch/warren@<digest>` with `docker buildx imagetools inspect`. The manifest must be an index with `linux/amd64` and `linux/arm64`.
- It runs `helm show chart oci://ghcr.io/coderpunch/charts/warren --version <version>`. The output must have the `version` and the `appVersion` of the release, and the annotation with the image digest.
- It runs the two commands of `docs/install.md` that examine the signature of the image and the signature of the chart (section 8.1).
- It runs `docker run --rm ghcr.io/coderpunch/warren@<digest> --version`. The output must be `<version>`.
- The job runs on a runner of each of the two platforms. Thus the last step starts the binary of each platform with no emulator.
- If one step fails, the job fails. Its message tells an owner of the organisation to do the steps of P4, and then to use "Re-run failed jobs".

The job `install` installs the packages of the release, as an administrator does:

- The job has no permission. It makes the cluster with `test/cluster/setup.sh`.
- It makes the namespace `warren-system` and the key Secret with the command of section 4.5.
- It runs `helm install warren oci://ghcr.io/coderpunch/charts/warren --version <version> --namespace warren-system --wait --timeout 5m`.
- The command sets only `connectionKey.existingSecret.name` and the two `openWebUI` selectors. All other values have the default of the chart.
- The job fails when the warren pod is not ready in 5 minutes, or when the image of the pod is not `ghcr.io/coderpunch/warren@<digest>`.
- This is the only test that installs the package of the chart with the digest of the release. The cluster checks use the chart of the repository and a local image.
- The job `release` needs the job `install`. Thus a GitHub release exists only for an image and a chart that each person can get and install.

### 6.4 Release procedure

The implementation puts this procedure in `CONTRIBUTING.md`, in a new section "Releases".

1. Select a commit on `main` that has a green run of `ci.yml`.
2. Optional: start `e2e.yml` by hand for `main` and wait for the result. A failure at this step costs less time than a release that fails.
3. Push the tag `v<version>` for that commit. The version has three numbers and no other part, for example `v1.2.3`.
4. `release.yml` runs `ci.yml` and `e2e.yml` for the commit of the tag. Wait for the result.
5. If the job `ci` or `e2e` fails, the workflow publishes nothing. If the cause is not in the code, use "Re-run failed jobs". If the cause is in the code, correct it on `main` and make a tag with a new version. Do not move a tag.
6. For the first release, the job `public` fails until the packages are public. Do the steps of P4, then use "Re-run failed jobs".
7. Read the GitHub release. Make sure that it has the image digest and the chart reference.
8. If the job `image` or `chart` fails after its push, do not use that version again. Do the same if the job `install` fails because of the content of a package.
9. In the conditions of step 8, correct the cause and make a tag with a new version. A version with no GitHub release is not a release.
10. For a failure of a different job whose cause is not in the packages, use "Re-run failed jobs".

## 7. Tests

### 7.1 List of the tests

| Test | Where | What it shows |
|---|---|---|
| `helm lint` with the file `test/chart/values/minimal.yaml` | `ci.yml`, job `chart` | The chart has no syntax error. |
| `helm template` with the minimum values and with two files that together set each value, then a schema check of the result | `ci.yml`, job `chart`. Section 7.2, cases RT2 and RT3. | Each object is a valid Kubernetes object. |
| Render tests | `ci.yml`, job `chart`. Section 7.2. | The chart fails for each condition of sections 4.3, 4.4, 4.5, 4.6, 4.7, and 4.9. The default values alone fail. The objects have the content of section 4. |
| Cluster checks | `test/cluster/run.sh`. Section 7.3. | The script installs warren with the chart and the file `test/cluster/values.yaml`. The file `manifests.yaml` goes away. All checks pass. |
| Network policy check | `test/cluster/chart.py`. Section 7.4. | With the network policy of warren, only the selected pods can connect to the ports 8080 and 9090. The probes of the kubelet pass. |
| Upgrade check | `test/cluster/chart.py`. Section 7.4. | A `helm upgrade` with a new policy keeps an open terminal open, and the new policy is in the template list. |
| Rollout check | `test/cluster/chart.py`. Section 7.4. | A `helm upgrade` that changes the pod template makes a new warren pod. The open terminal gets the close code 1012. No sandbox stops. |
| Removal check | `test/cluster/chart.py`. Section 7.4. | `helm uninstall` keeps the sandbox namespace, its volumes, and its pods. A new installation with the same release name is successful. Helm refuses a different release name. |
| `TestVersionFlag` | `cmd/warren/main_test.go` | `parseFlags` with only `--version` returns `errVersion`. It needs no other flag. `printVersion` writes the text of `version` and one line feed. |
| `TestBuildInfo` | `internal/metrics/metrics_test.go` (new) | After `New("1.2.3")`, the output of `Handler` has the line `warren_build_info{version="1.2.3"} 1`. |
| Version of the image | `ci.yml`, job `image` | The job builds the image with `--build-arg VERSION=ci-test`. The command `docker run --rm warren:ci --version` prints `ci-test`. The start with `--help` stays. |
| Build for arm64 | `ci.yml`, job `image` | The job also runs `docker buildx build --platform linux/arm64 .` with no push. Thus a pull request finds a build error for the second platform. |
| Version in the cluster | `test/cluster/chart.py`. Section 7.4, step 2. | The metric `warren_build_info` and the field `version` of the log record `listen` have the version of the build. |
| Start of each platform | `release.yml`, job `public`. Section 6.3. | The image of each platform starts and prints the version of the release. |
| Installation of the package | `release.yml`, job `install`. Section 6.3. | The chart from the registry, with the image digest of the release, gives a warren that is ready. |

Add `deploy/` to `.dockerignore`. The image does not need the chart.

All tests use Helm with the major version 4. Each workflow that uses Helm installs one exact version.
The variable `HELM_VERSION` at the top of the workflow file gives it. Renovate proposes a new version (`renovate.json`).
The workflow does not use the Helm program of the runner image. It examines the SHA-256 checksum of the Helm file, or an action with a full commit ID installs Helm.
The file `Chart.yaml` has `apiVersion: v2`.

### 7.2 Render tests

The render tests are a Go test: `test/chart/chart_test.go`.

- The file has the build constraint `//go:build chart`. The command is `go test -tags chart ./test/chart/`.
- Without the tag, `go test ./...` does not compile the file. Thus the usual tests need no Helm (`CONTRIBUTING.md`, section 5).
- The job `chart` of `ci.yml` also runs `go vet` and Staticcheck with `-tags chart` for this package.
- Each case runs `helm template warren deploy/helm/warren --namespace warren-system` with values files and `--set` options. Case RT15 is the exception: it uses a different release name and namespace. Each case reads the exit status, the error text, and the objects.
- The test fails when the program `helm` is absent. It does not skip.

The schema check:

- The test decodes each object of the output into the Go type of `k8s.io/api` for its kind, with the strict decoder of the Kubernetes API (`serializer.EnableStrict` of `k8s.io/apimachinery`).
- A field that the type does not have, or a value with a wrong type, fails the test. A number with no quotes, where Kubernetes needs a text, is such a value.
- The permitted kinds are ServiceAccount, Role, RoleBinding, Namespace, ConfigMap, Deployment, Service, NetworkPolicy, and ServiceMonitor. A different kind fails the test.
- Thus a Secret, a ClusterRole, or a ClusterRoleBinding in the output fails the test (section 4.1).
- The ServiceMonitor is a custom resource, and the module has no type for it. The test examines its name, its namespace, and its labels as those of each other object. It reads the other part as a map and examines the `apiVersion`, the selector, the port name, and the path of section 4.7.
- This check needs no download and no new module. The module `sigs.k8s.io/yaml` is already in `go.sum`. It moves to the direct requirements of `go.mod`.
- The check uses the API types of the `k8s.io/api` version in `go.mod`. The cluster checks give the objects to a real API server, which examines the values.

The values files are in `test/chart/values/`:

| File | Content |
|---|---|
| `minimal.yaml` | `connectionKey.existingSecret.name: warren-key`, and the two `openWebUI` selectors, each with one label. All other values have their defaults. |
| `full-a.yaml` | The content of `minimal.yaml`. Also: `image.repository`, `image.tag`, `imagePullSecrets`, `sandboxImage`, `policies` with two policies, `connectionKey.existingSecret.key`, `tls.existingSecret`, each `limits.*` value, each `network.*` value, `logLevel`, `extraArgs`, `extraEnv`, `extraVolumes`, `extraVolumeMounts`, `resources`, `nodeSelector`, `tolerations`, `affinity`, `priorityClassName`, `podAnnotations`, the two `metrics` switches, and `metrics.allowFrom` with two items. |
| `full-b.yaml` | The content of `minimal.yaml`. Also the other member of each pair: `image.digest`, `existingPolicyConfigMap`. Also: a different `sandboxNamespace.name`, `sandboxNamespace.create: false`, and `networkPolicy.enabled: false`. |

One file cannot set each value, because some values are pairs: `image.tag` and `image.digest`, `policies` and `existingPolicyConfigMap`.
The `extraVolumes` item of `full-a.yaml` is a ConfigMap volume for the flag `--openapi-file`, with its mount and its item in `extraArgs`.

| Case | Input | Expected result |
|---|---|---|
| RT1 | No values file. Then only a key Secret name. | The two renders fail. The first error text is the message of section 4.5. The second is the message of condition N1 of section 4.7. This is the decision of open item O3. |
| RT2 | `minimal.yaml` | Success. The objects are one ServiceAccount, two Roles, two RoleBindings, one Namespace, one ConfigMap, one Deployment, one Service, and one NetworkPolicy. No Secret. The names are the names of section 4.1. The schema check passes. |
| RT3 | `full-a.yaml`. Then `full-b.yaml`. | Success. The schema check passes. The test reads the file `values.yaml` of the chart: each value name of that file is in one of the two files. |
| RT4 | One render for each fail condition: the sandbox namespace is the release namespace (4.3). No name of the key Secret (4.5). An item of `extraEnv` with the name `WARREN_LOG_LEVEL` (4.6). Conditions N1 to N3 (4.7). | Each render fails with the message of its condition. For N1, there is one render for each of these: no selector, only the pod selector, only the namespace selector, `{matchLabels: {}}`, and `{matchExpressions: []}`. For N2 and N3: the items `{}` and `{podSelector: {}}`. Each render fails with the same message also with the Helm flag `--skip-schema-validation`. |
| RT5 | `minimal.yaml`. Then with two items in `metrics.allowFrom`. Then with `networkPolicy.enabled: false`. | First: the NetworkPolicy has exactly one ingress rule. The rule has the port 8080 and one peer with the two selectors of the values. No rule has the port 9090. Second: a second rule has the port 9090 and the two items. In the two renders, no rule has an empty or absent `from`, the field `policyTypes` is exactly `[Ingress]`, and the field `egress` is absent. Third: no NetworkPolicy. |
| RT6 | Each of `limits.maxSandboxesPerUser: 0`, `limits.maxVolumesPerUser: 0`, `limits.volumeDeleteDelay: 0`, `limits.idleTimeout: 0`, and `limits.idleTimeout: "0"`. Then no `limits` value. Then `limits.maxVolumes: 1000000`. Then, with `--skip-schema-validation`, the counts `abc`, `2.5`, and `true`, and the port `53.5`. Then each of `limits: null`, `network: null`, and `metrics: null`. | Each variable is present with the value `"0"`. With no value, no `limits` variable is present. The variable of `1000000` has the value `"1000000"`. Each wrong count or port is present as text with no change. Each null map gives the output of `minimal.yaml`, with no `limits` variable, no `network` variable, and no metrics object. |
| RT7 | `limits.idleTimeout: 7d`. Then `limits.idleTimeout: 90`. Then `limits.startTimeout: 0`, `0s`, `0ms`, `0.0h`, and `0m0s`. Then the count and the DNS port 2147483648. Then a value name that the chart does not have. | Helm refuses each render with an error of the schema. |
| RT8 | A list for `network.egressBlockedCIDRs` and `network.dnsPorts`, and a map with two keys for `network.dnsPodLabels`. Then empty lists. | The variables have the items with commas. The labels are in the sequence of the keys. With empty lists, the variables are absent. |
| RT9 | `existingPolicyConfigMap` together with `policies`. Then the four rules of "Image reference" (section 4.2): `image.digest` together with `image.tag`; only `image.tag`; no image value; no image value and an empty annotation. For the first three renders, the test uses a copy of the chart with a digest in the annotation of `Chart.yaml`. | No ConfigMap. The volume of the pod names the given ConfigMap. The four image references are: the digest of the value and no tag; the tag of the value and no digest; the digest of the annotation; the tag `0.0.0-dev`. A render with `image.digest: abc` fails with an error of the schema. |
| RT10 | `minimal.yaml`. Then `full-a.yaml`. | The Role `warren` has exactly the permissions of `kube.RequiredPermissions(false)` (section 4.1). The Role `warren-self` has only `get` on `pods`, and `get` on `namespaces` for the name of the release namespace. The Deployment has the settings of the table of section 4.6: the strategy, the two times, the three probes with their numbers, the security context, the variables, and the mount paths. No mount has `subPath`. With `full-a.yaml`, the pod has the volume and the mount of `extraVolumes`, and the TLS variables. |
| RT11 | Two renders with different `policies`. | The pod template is the same in the two renders. This shows that no checksum annotation exists (section 4.4). |
| RT12 | The six rows of the table of section 4.9. The work of specification 06 adds this case. | The Role rule, the annotation, and the failure are as the table says. A change of the switch changes the pod template. A change of a different key of `policies` does not. A key `warren.coderpunch.io/user-templates` in `podAnnotations` does not change the annotation, and the other keys of `podAnnotations` stay. |
| RT13 | `policies` with the keys `defaults` and `policies`, two policies, the text value `"007"` in a variable of `env`, and the number `1000000` for `runAsUser`. Then names such as `N`, `Y`, `on`, and `off` in the maps of section 4.4, with and without quotation marks. | The test reads the key `policies.yaml` of the ConfigMap as YAML. The result is equal to the value. The text stays a text. The number has no exponent. `policy.Parse` accepts the content of the key. Helm fails for the names with no quotation marks, and the names in quotation marks stay. |
| RT14 | `extraArgs` with `--log-level=debug` and the value `logLevel: info`. | The container has the argument, and the variable `WARREN_LOG_LEVEL` has the value `info`. The chart does not remove the variable (section 4.6). |
| RT15 | The release name `1234` in the namespace `5678`, with the text values `sandboxNamespace.name: "null"`, `connectionKey.existingSecret.name: "0x10"`, `tls.existingSecret: "123"`, `existingPolicyConfigMap: "true"`, `priorityClassName: "1e3"`, `sandboxImage: "0x20"`, `network.dnsNamespace: "1e4"`, and `network.acceptedNetworkPolicies: ["456"]`, with `network.dnsPorts: [5353]`, and with the two `metrics` switches. Then again with only `minimal.yaml`, for the ConfigMap of the policy file. This case does not use the release name `warren`. | The schema check passes. Each name, each namespace, the label `app.kubernetes.io/instance`, and the variables have the text of the values. The Role and the RoleBinding of the sandbox namespace are in the namespace `null`, not in the release namespace (section 4.1). |

### 7.3 Cluster checks with the chart

The three check programs call warren from the host. They do not use Open WebUI. This section gives the layout that lets them run with the chart.

Files in `test/cluster/`:

| File | Content |
|---|---|
| `values.yaml` | The base values for all checks. Refer to the text below. |
| `policies.yaml` | The policy file of the checks. It has the text of the key `policies.yaml` of `manifests.yaml` with no change of a character. The checks find parts of this text. `lifecycle.py` needs exactly five policies. |
| `nodeport.yaml` | A Service `warren-test` of the type `NodePort` in the namespace `warren-system`. It selects the two pod labels of section 4.6. The port 8080 has the node port 30080. The port 9090 has the node port 30090. It is not a part of the chart. |
| `key.yaml` | The Secret `warren-key` in the namespace `warren-system`. It has the entry `key` with the key of `manifests.yaml`. The check programs have the same key in the constant `KEY`. It is not a part of the chart. |
| `values-chart.yaml` | More values for the check `chart` (section 7.4). |
| `chart.py` | The check `chart` (section 7.4). |
| `manifests.yaml` | Deleted. |

The base values:

```yaml
image: {repository: warren, tag: dev}
sandboxNamespace: {name: warren-sandboxes, create: true}
existingPolicyConfigMap: warren-test-policies
connectionKey: {existingSecret: {name: warren-key}}
networkPolicy: {enabled: false}
limits: {idleTimeout: 90s, maxSandboxesPerUser: 4, maxVolumesPerUser: 2, volumeDeleteDelay: 45s}
logLevel: debug
```

Why these values:

- The release name is `warren` and the release namespace is `warren-system`. Thus the names `deploy/warren`, `svc/warren`, and the Secret `warren-key` are the names of this time.
- `networkPolicy.enabled` is false for the checks `isolation`, `storage`, and `lifecycle`. These checks connect from the host through a node port. No selector of the chart can name the host. The check `chart` and the end-to-end test of specification 01 test the network policy of warren.
- The chart Service has only the port 8080 and the type `ClusterIP`. The chart has no value for a node port, because only this test needs one. Thus `run.sh` applies `nodeport.yaml`.
- The policy file is in a ConfigMap that `run.sh` makes (`warren-test-policies`). The checks `storage` and `isolation` change this ConfigMap with `kubectl patch`. Helm does not own it, thus Helm and the checks do not write the same object. The check `chart` tests the value `policies`.
- The values have the flag values of `manifests.yaml`: the times, the limits, and the log level.
- The image is the local build `warren:dev` that `run.sh` puts into the node. With `image.tag` and no `image.digest`, the chart writes that tag (section 4.2, "Image reference").
- The key Secret is the Secret of `key.yaml`. The chart makes no Secret (section 4.5).

The requirements change: `run.sh` needs Helm on the host. The `kubectl` commands stay in the node container, as at this time.

- `run.sh` writes a kubeconfig file for Helm into a temporary directory and sets `KUBECONFIG` for Helm and for `chart.py`.
- The file is the output of `kind get kubeconfig --name warren-dev --internal`, with the address of the node in place of the name of the node. The address is the address that the checks get from `docker inspect`.

For each check, `run.sh` does these steps. They replace the function `deploy` and the `sed` command:

1. Delete all pods and all volumes, and the ConfigMaps with the label `warren.coderpunch.io/kind=template`, in the namespace `warren-sandboxes`. Specification 06, section 8, added the ConfigMaps. Specification 07, section 6.2.5 (row C11), adds the delete of the ResourceQuota `warren-check-quota`. Its section 6.5 adds the correction after a check `faults` that stopped too early.
2. Make the namespace `warren-system` if it is absent.
3. Make the ConfigMap `warren-test-policies` from the file `policies.yaml`, with `kubectl apply`. Apply `key.yaml`. Specification 07, section 6.2.1, adds lines to a copy of the file when its variables have a value.
4. Run `helm upgrade --install warren ../../deploy/helm/warren --namespace warren-system -f values.yaml`, with the values of the check from the table below. Specification 07, section 6.2.1, adds a values file of the run with the lists of the network values.
5. Apply `nodeport.yaml`.
6. Start warren again with `kubectl rollout restart`, and wait for `kubectl rollout status`, as at this time.

| Check | More values |
|---|---|
| `lifecycle` | `--set limits.maxSandboxesPerUser=2` |
| `storage` | None |
| `isolation` | `--set limits.maxSandboxesPerUser=10`, and `network.egressBlockedCIDRs` with `203.0.113.20/32` in the values file of the run (specification 07, section 6.2.1). The address is the address of the constant `KIND_PUBLIC_BLOCKED` of `test/cluster/common.py`, with the prefix /32. |
| `chart` | `-f values-chart.yaml` |
| `lifetime` | None (specification 04) |
| `templates` | `--set templates.rbac=true` (specification 06, section 10.1) |
| `runtimeclass` | None (specification 07, section 6.4) |
| `faults` | `--set limits.idleTimeout=10m` (specification 07, section 6.5) |
| `kata` | None (specification 07, section 6.2.5) |

`run.sh` with no argument does the checks in the sequence `isolation`, `storage`, `lifecycle`, `lifetime`, `templates`, `chart`, `runtimeclass`, `faults`. Specifications 04, 06, and 07 added `lifetime`, `templates`, `runtimeclass`, and `faults`. Specification 07, section 6.2, adds a second mode for a cluster that exists. This section describes the kind mode.

Changes of the check programs:

| File and lines of this time | Change |
|---|---|
| `run.sh`, lines 3-5, 15, 28-36, and 51-56 | The steps above. The header comment names Helm and kind as necessary programs. The name `chart` is a valid check and is in the default list. |
| `isolation.py`, lines 95-145 | The program does not read `manifests.yaml`. It reads `policies.yaml`, puts its six policies before the marker `  - id: tuned` with the indentation of that file, and applies the result as the ConfigMap `warren-test-policies`. It then starts warren again, as at this time. The text edits of `--warren-pod-labels`, `--egress-blocked-cidrs`, and `--max-sandboxes-per-user` go away. The chart sets the pod labels, and `run.sh` sets the two other values. The policy `database` keeps its address from the run time. |
| `isolation.py`, line 202 | The pod `rogue` gets the two pod labels of section 4.6 in place of `app: warren`. |
| `isolation.py`, lines 277-281, and `storage.py`, lines 234-241 | The name of the ConfigMap is `warren-test-policies`. The text that the programs find does not change. |
| `storage.py`, lines 231 and 247 | The label selector is `app.kubernetes.io/name=warren`. The check "warren did not start again" also fails when the selector finds no pod. |
| `lifecycle.py` | No change. |
| `README.md` of `test/cluster` | Section 1: the check `chart`. Section 2: Helm 4. Section 4: the steps above. Section 6: the values files in place of `manifests.yaml`. |

The connection key of the checks is in `key.yaml`. The file `values.yaml` has only the name of the Secret.

Rule for a check of a different specification that needs one more policy:

- The file `policies.yaml` keeps exactly its five policies. `lifecycle.py` counts them, and `storage.py` and `isolation.py` find parts of the text.
- A check that needs one more policy adds it to the ConfigMap `warren-test-policies` while it runs, with `kubectl patch`, as `isolation.py` does. Or it uses a values file of its own, as the check `chart` does.
- Such a check uses a policy ID and a user that the other checks do not use.
- Each new check gets a program `<name>.py`, and an entry in the `case` list and in the default list of `run.sh`. Exception: the check `kata` (specification 07, section 6.2.1) is only in the `case` list. It is not in the default list of the kind mode, because it needs Kata.
- It also gets a row in section 1 of `test/cluster/README.md`.

### 7.4 The check `chart`

The program `test/cluster/chart.py` tests the parts of the chart that the other checks of section 7.3 do not use: the value `policies`, the network policy of warren, `helm upgrade`, and `helm uninstall`.
It prints `PASS` and `FAIL` lines as the other checks do. It runs Helm on the host with the kubeconfig file of `run.sh`.

The file `values-chart.yaml` sets `existingPolicyConfigMap` to the empty text. It sets `policies` to one policy: `personal`, scope `user`, with persistent storage.
Thus the chart makes the ConfigMap `warren-policies`.

The test pods use the Open Terminal image that `run.sh` puts into the cluster. The image has Python. A test pod connects with a small Python program, as the function `probe` of `isolation.py` does.

| Step | Action | Expected result |
|---|---|---|
| 1 | `run.sh` installed warren with `values.yaml` and `values-chart.yaml`. Make the namespace `wclient` with the pods `client` (label `app: client`), `scraper` (label `app: scraper`), and `other` (label `app: other`). Make the namespace `wother` with one pod that has the label `app: client`. | Warren is ready. The four pods operate. |
| 2 | Control, with no network policy. Each pod sends the template list call with the connection key to the Service `warren`, port 8080. Each pod sends `GET /metrics` to the address of the warren pod, port 9090. The program gets the version of the build with `docker run --rm warren:dev --version`. | Each call gets the status 200. This shows that a later failure comes from the network policy. The reply of `/metrics` has the line `warren_build_info` with the version of the build and the value 1. The log of warren has the record `listen` with the same text in the field `version`. |
| 3 | From the host, start a sandbox of `alice` and open a terminal WebSocket, as `lifecycle.py` does. Write a file. Record the UID of the sandbox pod. | The terminal is open. A volume of `alice` exists. |
| 4 | Run `helm upgrade` with a second policy `added` in `policies`. | The name of the warren pod does not change. The terminal of step 3 stays open: a command gets its output. In a maximum of 4 minutes, the template list has the policy `added`. |
| 5 | Run `helm upgrade --wait` with one new annotation in `podAnnotations`. Then open a new terminal WebSocket of `alice`, and keep it open until step 8a. | A new warren pod replaces the old pod: the name of the warren pod changes, and the rollout completes. The WebSocket of step 3 gets the close code 1012. The new WebSocket opens, and the file of step 3 exists. The sandbox pod of `alice` has the UID of step 3. Thus the rollout stopped no sandbox. |
| 6 | Run `helm upgrade` with `networkPolicy.enabled=true`. The `openWebUI` selectors name the namespace `wclient` (label `kubernetes.io/metadata.name`) and the label `app: client`. `metrics.allowFrom` has one peer: the namespace `wclient` and the label `app: scraper`. | The name of the warren pod does not change. The NetworkPolicy `warren` exists. |
| 7 | Each pod of step 1 connects to the ports 8080 and 9090 again. The program tries for a maximum of 60 seconds, because a network plugin can apply a policy with a delay. | `client` in `wclient`: 8080 gets the status 200, and 9090 gets no connection. `scraper`: 9090 gets the status 200, and 8080 gets no connection. `other`: no connection to the two ports. The pod in `wother`: no connection to port 8080. |
| 8 | Wait 60 seconds. | The warren pod is ready, and its restart count is 0. The probes of the kubelet pass with the policy. |
| 8a | Run `helm upgrade --wait` with `policies.templates.enabled: true`, and with no value of step 6. The program tries the status call for a maximum of 60 seconds: a network plugin can remove a policy with a delay, and the old warren pod can get requests for a short time after the rollout. Then open a new terminal WebSocket of `alice`, and keep it open until step 9. | A new warren pod replaces the old pod, and the rollout completes. The NetworkPolicy `warren` is gone. The pod annotation `warren.coderpunch.io/user-templates` is `"true"`. The Role `warren` of the sandbox namespace has the rule for `configmaps` with the six verbs of section 4.9. The status call gives a JSON number in `max_cpu`, and `network_profiles` is `internet` and `none`. The template list has `personal` and `added`. The WebSocket of step 5 gets the close code 1012. The new WebSocket opens, and the file of step 3 exists. The sandbox pod of `alice` has the UID of step 3. No warren pod restarted. |
| 9 | Run `helm uninstall warren`. Record the UID of the namespace `warren-sandboxes`. | The namespace `warren-sandboxes` exists. The volume of `alice` exists. The Role `warren` in that namespace is gone. The sandbox pod of `alice` exists and has the UID of step 3: the removal stops no sandbox (section 4.3). |
| 10 | Run `helm upgrade --install` with the same release name and the values of step 1. | The installation is successful. Helm takes the kept namespace back: the namespace has the UID of step 9 and the annotation `meta.helm.sh/release-name: warren`. Warren becomes ready. The volume of `alice` exists. |
| 11 | Run `helm uninstall warren` again. Then run the command of step 2 of the removal procedure (section 4.3). | The namespace `warren-sandboxes` has no pod with the label `app.kubernetes.io/managed-by=warren`. The volume of `alice` exists. |
| 12 | Run `helm install warren2` in the namespace `warren-system`, with the values of step 1. Then run `helm uninstall warren2 --ignore-not-found`. | The installation fails, because the kept namespace has a different owner. The program does not examine the error text. The Deployment `warren2` does not exist. |
| 13 | Delete the namespaces `wclient` and `wother`. | The two namespaces are gone. |

The values of each Helm command:

- Each `helm upgrade` of steps 4 to 6 gives the files `values.yaml` and `values-chart.yaml`, and all values of the steps before it.
- The command of step 8a gives the two files, the values of steps 4 and 5, and the value `policies.templates.enabled: true`. It does not give the values of step 6: the program connects from the host in step 8a, and the network policy of step 6 refuses the connections from the host.
- Thus step 5 keeps the policy `added`. Step 6 keeps that policy and the annotation of step 5.
- The cause: Helm uses the default of the chart for each value that a command does not give (section 4.4).
- Without the name of the key Secret, the command of step 4 fails with the message of section 4.5.
- Without the annotation of step 5, step 6 changes the pod template, and the name of the warren pod changes.
- The commands of steps 10 and 12 give only the two files.

The network policy check is steps 2, 6, 7, and 8. The upgrade check is steps 3 and 4. The rollout check is step 5. The switch check is step 8a. The removal check is steps 9 to 12.
After the check `chart`, the cluster has no release of warren. The next check installs warren again (section 7.3).
Step 8a is the step of specification 06 (section 4.9). Its number keeps the numbers of the other steps. The new WebSocket of step 8a keeps the sandbox in use until step 9, because the idle time of `values.yaml` is 90 seconds.

## 8. Documentation

### 8.1 The installation document

New document `docs/install.md`. It refers to the checklist of `threat-model.md`, section 6. It has these parts:

| Part | Content |
|---|---|
| Requirements | Helm 4.0 or later, and the exact Helm version of the tests (section 2). A cluster with a network plugin that applies NetworkPolicy: without it, warren does not become ready (`isolation.md`, section 4). The image and the chart need no credential. |
| Signatures | The commands below. The values of each release are in the text of its GitHub release. |
| Installation | The key Secret (section 4.5), the two `openWebUI` selectors (section 4.7), and the `helm install` command with the chart reference of section 3. The readiness commands of section 4.8. |
| Connection in Open WebUI | The URL, the key, the authentication type `bearer`, and the step that gives the connection the type `orchestrator` (section 4.8). |
| Upgrade | `helm upgrade` with the complete values file and with `--wait` and `--timeout`. The option `--rollback-on-failure`. The effects of two processes in a rollout (section 4.6, T1 to T6). The log of warren after each change of the policy file (section 4.4). |
| Return to a previous version | Refer to "Return to a previous version" below the table. |
| Removal | The four steps of section 4.3, the objects that stay, and the results of a subsequent installation. |
| Reference | The flag `--version`, and the metric `warren_build_info` (section 5). |

The commands that examine the signatures. The document gives them in this form, and it names the cosign version that the release workflow uses:

```bash
cosign verify ghcr.io/coderpunch/warren@sha256:<image digest> \
  --certificate-identity https://github.com/coderpunch/warren/.github/workflows/release.yml@refs/tags/v<version> \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

```bash
cosign verify ghcr.io/coderpunch/charts/warren@sha256:<chart digest> \
  --certificate-identity https://github.com/coderpunch/warren/.github/workflows/release.yml@refs/tags/v<version> \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

- The identity has the tag of the release. Thus the text is different for each release.
- The issuer is the issuer of the tokens of GitHub Actions. It is not `https://github.com/login/oauth`, which is the issuer for a person.
- For a check that accepts each release, the document gives the option `--certificate-identity-regexp` in place of `--certificate-identity`.
- Its pattern is `^https://github\.com/coderpunch/warren/\.github/workflows/release\.yml@refs/tags/v[0-9]+\.[0-9]+\.[0-9]+$`. The pattern accepts no branch.
- The job `public` runs the two commands for each release (section 6.3). Thus a wrong command fails the release.
- The document also gives the command for the attestations: `gh attestation verify oci://ghcr.io/coderpunch/warren@sha256:<image digest> -R coderpunch/warren`.
- For the SBOM attestation, the command gets the option `--predicate-type` with the SPDX type that the SBOM file has.
- The command for the chart depends on open item O15.
- Sources, read on 2026-12-04: `https://docs.sigstore.dev/cosign/verifying/verify/`, and the GitHub page of section 6.1.

The document also gives these rules of the chart:

- The two `openWebUI` selectors are necessary, with an example for Open WebUI in a different namespace and in the release namespace (section 4.7).
- Port 9090 is closed for pods unless `metrics.allowFrom` has an item. The command with `kubectl port-forward` reads `/readyz`.
- `null` and `0` are different for the `limits` values, and a time has no unit `d` (section 4.2).
- With `existingPolicyConfigMap`, the administrator sets `templates.rbac` (section 4.9).
- The value `policies` is the complete policy file. Helm writes it again, with the results of section 4.4.
- A policy file that is not valid stops warren at the next start of the pod (section 4.4).
- The rule for `image.tag` and `image.digest` (section 4.2, "Image reference").
- The priority of `extraArgs`, and the names that `extraEnv` must not have (section 4.6).
- A shutdown delay of more than 28 seconds is not permitted with the chart (section 4.6).
- Do not change `sandboxNamespace.name` of a release that has volumes (section 4.3).
- The annotation that keeps the sandbox namespace is an instruction for Helm only (section 4.3).
- The network policy of warren does not stop a connection from the node of the warren pod (section 4.7).

Return to a previous version:

- `helm rollback` puts the objects of the previous revision back: the image, and the policy file if the chart makes it.
- A version of warren refuses a policy key that it does not know (`policies.md`, section 3). It does not start with such a file.
- With `existingPolicyConfigMap`, Helm does not change the policy file. The administrator removes the keys of the newer version from the file before the rollback.
- If the administrator does not remove them, the pod of the older version does not start. The pod of the newer version continues to serve, because `maxUnavailable` is 0.
- Some subsequent specifications add a policy key or a kind of object in the sandbox namespace. The work of each of them adds its result of a rollback to this part.
- The owner did not decide that the document has this part. Open item O17 applies.

### 8.2 Other documents

| Document | Change |
|---|---|
| `README.md` | Add the installation document to the table. Remove "the Helm chart" from the list of work that is not complete. |
| `policies.md`, section 12, and `isolation.md`, section 9 | Say that the chart makes the Role. |
| `policies.md`, section 13 | A row for the metric `warren_build_info{version}`. |
| `isolation.md`, section 6 | The sentence "Each flag has an environment variable" gets the exception `--version`. |
| `feature-parity.md`, section 5 | The row about the subchart stays "Won't do". Remove the words "Not in the code at this time" from its note. Put a reference to `install.md` in place of the reference to this specification. |
| `feature-parity.md`, section 14, first row | Remove the sentence "Warren makes no NetworkPolicy for the warren pod, and no file of the repository has one." Remove the words "Not in the code at this time:" before "the Helm chart makes that policy". The text then says: "The Helm chart makes a NetworkPolicy for the warren pod." It keeps the part about the default and the value `networkPolicy.enabled`. Put a reference to `install.md` in place of the reference to this specification. Do not change the text about the test for each runtime class (specification 07). |
| `protocol.md`, section 9.5, protection 4 | Remove the sentence "Warren does not make this policy, and no file of the repository has it." Remove the words "Not in the code at this time:" before "the Helm chart makes it". The text then says: "The Helm chart makes it." Put a reference to `install.md` in place of the reference to this specification. |
| `protocol.md`, section 3.1 | Record the fact of section 4.8 about the save step, with the address of the page and the date of the read. |
| `threat-model.md`, section 6 | Say which items of the checklist the chart does: items 1, 2, 5, and 6, and the network part of item 4. TLS is on only with `tls.existingSecret`. |
| `threat-model.md`, sections 3 and 4.1 | The network policy of warren does not stop a connection from the node of the warren pod (section 4.7). The release workflow, the GitHub registry, and Sigstore are parts that an administrator trusts for the image and the chart. |
| `CONTRIBUTING.md`, section 5 | The command of the render tests (section 7.2), and that it needs Helm 4. The sentence about the CI names the chart checks. The instruction for a new directory at the top level names `.dockerignore`. |
| `CONTRIBUTING.md`, new section "Releases" | The procedure of section 6.4. |
| `test/cluster/README.md` | The changes of section 7.3. |

## 9. Open items

| No. | Item |
|---|---|
| O1 | Decided on 2026-11-28: the GitHub registry for the image and for the chart, with the names of section 3. |
| O2 | Decided on 2026-11-28: each release signs the image with cosign and the identity of the workflow, from the first release (section 6). |
| O3 | Decided on 2026-11-28: the chart refuses an installation with no network policy selectors (section 4.7). An administrator who needs no rule sets `networkPolicy.enabled` to `false`. |
| O4 | Not decided: the sequence of specifications 01 and 02. This is the same decision as open item O5 of specification 01 and open item O1 of `docs/specs/README.md`, section 5. Option (a): the end-to-end test installs warren with the chart and a values file in `test/e2e`. The chart part of this specification then comes before specification 01, and the release workflow comes after it. Consequence: all tests use the installation method of an administrator. The index of `docs/specs/README.md`, section 1, has this sequence. Option (b): specification 01 comes first and has permanent manifests of its own. Consequence: the end-to-end test does not test the chart, and the repository keeps two sets of manifests for warren. Recommendation: option (a), because the release then tests the objects that an administrator installs. The text of sections 7 and 12 uses option (a) until the owner decides. |
| O5 | Not decided: the mechanism of the release condition (decision of 2026-11-28: a green end-to-end run for the same commit). This is the same decision as open item O6 of specification 01. Option 1: `release.yml` calls `ci.yml` and `e2e.yml` for the commit of the tag. Consequence: each release takes approximately one hour more, and no release is possible with no green run. Option 2: `release.yml` asks the GitHub API for a successful run of `e2e.yml` (nightly or manual) with the commit of the tag. Consequence: the release is fast, but it needs the permission `actions: read`, and a person must start `e2e.yml` by hand before most tags. Recommendation: option 1, because it needs no manual step and a person cannot forget it. The text of section 6 uses option 1 until the owner decides. |
| O6 | Not decided: the result when only one of the two `openWebUI` selectors has an entry. Option (a): accept it. Only a pod selector means pods in the release namespace. Only a namespace selector means all pods of those namespaces. Consequence: the configuration is short. But a namespace selector alone permits each pod in the namespace of Open WebUI. Option (b): the chart fails unless the two selectors have an entry. Consequence: the rule always names the namespace and the pods. An installation with Open WebUI in the release namespace must give the namespace label. Option (c): the chart fails only when the pod selector has no entry. Consequence: an administrator cannot permit all pods of a namespace. Recommendation: option (b), because it permits the smallest set of pods and has no meaning that an administrator must know. The text of section 4.7 uses option (b) until the owner decides. |
| O7 | Not decided: the notice to open connections when two warren processes operate in a rollout (specification 04, section 3.7.5). This is the same decision as open item O4 of specification 04. Option (a): only the process that decides a stop gives the notice. Consequence: no more work. But in a rollout, a client can get the close code 1011 for a stop that warren decided. Options (b) and (c) together: the process that decides writes the reason in an annotation on the pod. Each process closes its own connections when it sees the annotation or the deletion time of the pod. Consequence: each stop that is not an idle stop has one more write. A client of a different process also gets the notice with the cause. A limit stays. The process that decides does not wait for the leases of a different process. If the sandbox closes or breaks a connection before the pod cache of the holder shows the stop, that client gets the code of the sandbox or the code 1011 (specification 04, section 3.7.5). Recommendation: options (b) and (c) together, because the decision of 2026-11-29 is a notice before every stop. The chart is the same in all options. The text of section 4.6 uses options (b) and (c) until the owner decides. |
| O8 | Not decided: a scheduled reset in progress when warren stops (specification 05, section 4.3.5). This is the same decision as open item O5 of specification 05. Option 1: warren waits for the resets in progress, a maximum of 45 seconds. The grace period of the pod is 60 seconds. Consequence: a stop of warren can take 25 seconds more. A reset in progress completes. Option 2: no wait. Specification 05 states that such a reset has the result of a delete (`policies.md`, section 10). Consequence: the grace period stays 30 seconds. A rollout during a reset can remove a maximum of 4 sandboxes from the instance list. Option 3: the two together. Consequence: the loss is possible only for a process that stops with no warning. The requirement text is true. Recommendation: option 3, because it keeps the records of the users in the usual stop and states the true result for the other stop. The text of section 4.6 uses option 3 until the owner decides. |
| O9 | Decided on 2026-12-04 (the recommended option): a change of the switch `templates.enabled` in a policy file that warren reads again (specification 06, section 4.1). This is the same decision as open item O8 of specification 06. Option (a): warren reads the switch only at its start. The chart starts warren again when the switch changes (section 4.9). Consequence: a change of the switch closes the open terminals one time. The permission check at the start stays the only check. Option (b): warren always makes the template store and examines the permission at each read of the file. Consequence: the chart needs no restart and no annotation. But warren needs rules for a permission that is absent while it operates. Recommendation: option (a), because the function and the Role change together and a wrong Role cannot replace a warren that operates. The text of sections 4.4 and 4.9 uses option (a). |
| O10 | Decided on 2026-12-04 (the recommended option): when warren is ready with more than one runtime class (specification 07, section 5.2.6). This is the same decision as open item O14 of specification 07 and open item O14 of specification 06. Option 1: ready when one class or more has the proof. Consequence: policies of the other classes continue when the Kata nodes do not operate. After a rollout, requests for a class with no proof get the status 503 or the code 1013. This condition stops when the test of that class ends. Option 2: ready only after each class had its first test. Consequence: no such time occurs after a rollout. But one class whose test is not possible delays each rollout, also for the other classes. Recommendation: option 1, because a fault of one runtime must not stop the sandboxes of a different runtime. The text of section 4.6 uses option 1. |
| O11 | Not decided: a value of the chart for the text of the connection key (`connectionKey.value`). Option (a): the chart has no such value, and the administrator always makes the key Secret. Consequence: the key is never in a values file or in the release data of Helm. The installation has one more command. The cluster checks make the Secret with `key.yaml`. Option (b): the chart keeps the value and makes the Secret `<release>-key` from it. Consequence: an installation needs one command. But the key is also in the values file and in each revision of the release data. The chart then needs three rules. It fails when the value and `connectionKey.existingSecret.name` are set together. The schema accepts only one line of 32 or more visible ASCII characters with no `#` at the start. The document `install.md` says where Helm keeps the value. Recommendation: option (a), because the trust model permits the key only for Open WebUI and for warren. A value that is only for a test is also against the rule of 2026-11-29. The text of sections 4.1, 4.2, 4.5, 7.2, and 7.3 uses option (a) until the owner decides. |
| O12 | Not decided: the sandboxes that operate when a person removes the release. Option (a): the chart deletes nothing. The installation document and `NOTES.txt` give the command that stops the sandboxes. Consequence: no object with user data goes away without a command of the administrator. If the administrator does not run the command, the sandboxes operate with no idle stop until a person deletes them. Option (b): a hook of the chart deletes the sandbox pods before the removal. Consequence: no sandbox operates with no warren. But the hook needs a Job with an image and a permission to delete pods. A hook that fails stops the removal. A tool that uses `helm template` runs no hook. Recommendation: option (a), because the chart then needs no new part with a permission in the sandbox namespace. A removal before a new installation also loses no file that is not on a volume. The text of sections 4.3, 4.8, 7.4, and 8.1 uses option (a) until the owner decides. |
| O13 | Not decided: the strategy of the Deployment. Option (a): `RollingUpdate` with `maxSurge: 1` and `maxUnavailable: 0`. Consequence: the old pod serves until the new pod is ready. A new pod that cannot start stops nothing. Two processes operate for a short time, with the effects T1 to T5 of section 4.6. Option (b): `Recreate`. Consequence: two processes never operate together. The notice of open item O7 needs no second process. But each upgrade has a time with no warren. A new pod that cannot start leaves the cluster with no warren and no reaper until a person corrects it. Recommendation: option (a), because a new version with a fault must not stop a warren that operates. The sandboxes also need the reaper for their idle stop and their network policies. The text of section 4.6 uses option (a) until the owner decides. |
| O14 | Not decided: a check of the policy file before `helm upgrade` changes the ConfigMap. Option (a): no check in the chart. The installation document tells the administrator to read the log of warren after each change (section 4.4). Consequence: the chart gets no new part. A file that is not valid has no effect on a warren that operates. It stops warren at the next start of the pod, if the administrator does not read the log. Option (b): warren gets a flag that only examines a policy file. The chart gets a hook Job that runs it before an upgrade. Consequence: Helm refuses an upgrade with a file that is not valid. But the Job is a new part. It does not examine a file of `existingPolicyConfigMap`. A tool that uses `helm template` runs no hook. Recommendation: option (a), because the check of option (b) does not cover each installation method, and the log check of option (a) does. The text of section 4.4 uses option (a) until the owner decides. |
| O15 | Not decided: a signature for the chart. The decision of 2026-11-28 names the signature of the image. Option (a): only the image has a signature. Consequence: an administrator cannot examine the chart. The chart gives the image digest and the Role of warren. Option (b): the release also signs the digest of the chart with cosign and the identity of the workflow. The installation document gives the command. Consequence: the job `chart` gets the permission `id-token: write`. An administrator can examine the two packages. Recommendation: option (b), because the administrator installs the chart, and a changed chart can name a different image and more permissions. The text of sections 6.1, 6.3, and 8.1 uses option (b) until the owner decides. |
| O16 | Not decided: which commits and which persons can make a release. Option (a): the job `conditions` fails when the commit of the tag is not in the history of the default branch. A tag ruleset of the repository limits the tags `v*` (condition P5). Consequence: a person makes the ruleset one time. A tag on a different branch makes no release. Option (b): no check and no ruleset. Consequence: each person with write permission can release each commit, also a commit with a changed `release.yml`. Option (c): option (a) with one more rule. The jobs with a write permission also need the approval of a second person (a deployment environment of GitHub). Consequence: each release waits for a second person. A project with one maintainer cannot use it. Recommendation: option (a), because it stops a release of a commit that is not on the default branch and needs no second person. The text of sections 6.1 and 6.3 uses option (a) until the owner decides. |
| O17 | Not decided: a part of the installation document about the return to a previous version. Option (a): the document has the part, with the rules of section 8.1. Each subsequent specification adds its results. Consequence: the project must keep more text correct. An administrator knows the results before a rollback. Option (b): the document has no such part. It says that the project supports only an upgrade to a newer version. Consequence: the document has less text. An administrator who goes back gets results that no document gives, for example a warren that does not start with the policy file. Recommendation: option (a), because a rollback is the usual answer to an upgrade with a fault. Its results for the policy file are also not clear from the commands. The text of section 8.1 uses option (a) until the owner decides. |

The status of this document records the approval of 2026-12-04: the work uses the recommended option of each open item of this table. Rows O9 and O10 have the form "Decided on 2026-12-04", because open items O8 and O14 of specification 06 and open item O14 of specification 07 are the same decisions. The other rows keep their text of 2026-12-04.

## 10. Acceptance

1. On a new cluster of `test/cluster/setup.sh` (kind with Calico), `helm install` of the chart from the registry gives a warren pod that is ready in 5 minutes. The command gives only a key Secret and the two Open WebUI selectors. The job `install` of `release.yml` shows this for each release.
2. All cluster checks pass with the chart, on the cluster of `test/cluster/setup.sh`. This includes the check `chart` of section 7.4.
3. A tag makes an image for two architectures, a chart, and a release. The commands of the installation document accept the signature of the image and the signature of the chart. The image of each architecture starts.
4. `helm uninstall` keeps the sandbox namespace, its volumes, and its pods. The command of the removal procedure stops the pods. A new installation with the same release name is successful.
5. `warren --version` with no other flag prints the version and ends with the status 0. For the tag `v1.2.3`, the text is `1.2.3`.
6. `helm template` with only the default values fails with the message of section 4.5. With only the name of a key Secret, it fails with the message of condition N1 of section 4.7 (case RT1).
7. With the network policy of warren, a pod that the `openWebUI` selectors do not name cannot connect to port 8080. A pod that no item of `metrics.allowFrom` names cannot connect to port 9090 (section 7.4, step 7). A pod that the selectors name can connect to port 8080. With the default `metrics.allowFrom`, the policy has no rule for port 9090 (case RT5).
8. The value `limits.maxSandboxesPerUser: 0` gives the variable `WARREN_MAX_SANDBOXES_PER_USER` with the value `0`.
9. A release publishes nothing unless `ci.yml` and `e2e.yml` were successful for the commit of the tag.
10. A computer with no GitHub account and no credential can get the image and the chart of a release.
11. A `helm upgrade` that changes the pod template makes a new warren pod and stops no sandbox. The open terminals get the close code 1012.
12. With only `image.tag` set, the image reference of the pod has that tag and no digest.
13. The Role of the chart in the sandbox namespace has exactly the permissions of `kube.RequiredPermissions(templates)`. The value of `templates` is `true` only in the rows of the table of section 4.9 that have the Role rule for `configmaps`. The chart makes no Secret and no ClusterRole.
14. The row about the subchart in `feature-parity.md`, section 5, does not have the words "Not in the code at this time". The first row of `feature-parity.md`, section 14, and protection 4 of `protocol.md`, section 9.5, also do not have these words for the network policy of warren.
15. A tag that is not `v` and three numbers, for example `v1.2.3-rc.1`, publishes nothing.

Items 1, 3, 9, 10, and 15 are for part B of section 12. They need a real tag. All other items are for part A.

## 11. Changes

| File | Change |
|---|---|
| `deploy/helm/warren/` | The chart of section 4: `Chart.yaml`, `values.yaml`, `values.schema.json`, the templates, and `NOTES.txt`. |
| `cmd/warren/main.go` | The variable `version`, the flag `--version`, the value `errVersion`, the function `printVersion`, and the version in the log record `listen` (section 5). |
| `cmd/warren/main_test.go` | The test `TestVersionFlag` (section 7.1). |
| `internal/metrics/metrics.go` | The parameter `version` of `New`, and the metric `warren_build_info` (section 5). |
| `internal/metrics/metrics_test.go` | New. The test `TestBuildInfo` (section 7.1). |
| `internal/kube/network.go` | The function `RequiredPermissions` (section 4.1). |
| `Dockerfile` | The build arguments `VERSION`, `TARGETOS`, and `TARGETARCH`, and the build stage on the platform of the runner (section 5). |
| `.dockerignore` | The line `deploy/` (section 7.1). |
| `.github/workflows/ci.yml` | The trigger `workflow_call` with no inputs (section 6.2). The job `chart`: Helm, `helm lint`, and the render tests (sections 7.1 and 7.2). The job `image`: the build argument, the start with `--version`, and the build for `linux/arm64` (section 7.1). |
| `.github/workflows/release.yml` | New. Section 6. |
| `.github/workflows/e2e.yml` (specification 01) | The trigger `workflow_call`, no inputs that remove a case, and Helm (section 6.2). Specification 01 owns this file. |
| `test/chart/chart_test.go`, `test/chart/values/` | New. The render tests and their values files (section 7.2). |
| `go.mod` | `sigs.k8s.io/yaml` becomes a direct requirement (section 7.2). No new module. |
| `test/cluster/values.yaml`, `policies.yaml`, `nodeport.yaml`, `key.yaml`, `values-chart.yaml`, `chart.py` | New. Sections 7.3 and 7.4. |
| `test/cluster/manifests.yaml` | Deleted (section 7.3). |
| `test/cluster/run.sh`, `isolation.py`, `storage.py`, `README.md` | The changes of the table in section 7.3. |
| `renovate.json` | A rule for `HELM_VERSION` in the workflow files (section 7.1). The Open Terminal rule also reads `test/cluster/chart.py`, which names the image as `isolation.py` does. |
| `docs/install.md` | New. Section 8.1. |
| `README.md`, `docs/policies.md`, `docs/isolation.md`, `docs/feature-parity.md`, `docs/protocol.md`, `docs/threat-model.md`, `CONTRIBUTING.md` | The changes of section 8.2. |

The work of other specifications changes the chart after this work:

| Specification | Change of the chart | Design |
|---|---|---|
| 04 | The value `limits.maxLifetime`. One more input in case RT6. | Section 4.2 |
| 05 | No value. The reset wait is a part of the grace period. | Section 4.6 |
| 06 | The value `templates.rbac`, the Role rule, the pod annotation, the parameter `templates bool` of `RequiredPermissions`, case RT12, and one step of the check `chart`. | Sections 4.1, 4.9, 7.2, and 7.4 |
| 07 | No value. The definition of "ready" changes in warren, not in the chart. | Section 4.6 |

## 12. Sequence of the work

This work has two parts, with specification 01 between them.

| Part | Content | Condition |
|---|---|---|
| A | Sections 3, 4, 5, 7, and 8: the chart, the version of the binary, the render tests, the cluster checks with the chart, and the documents. The trigger `workflow_call`, the job `chart`, and the changes of the job `image` of `ci.yml`. | None |
| B | Section 6: the workflow `release.yml` with all its jobs, and the section "Releases" of `CONTRIBUTING.md`. The values of the first release in `docs/install.md`. | Specification 01 is complete: `e2e.yml` exists, and a run of it is green. |

Specification 01 uses these results of part A:

- The end-to-end test installs warren with the chart, with the release name `warren` in the namespace `warren-system`. It has a values file of its own in `test/e2e`.
- That values file gives the `openWebUI` selectors of the Open WebUI pod of the test, and keeps `networkPolicy.enabled` true. Thus the end-to-end test is the test of the network policy with a real Open WebUI.
- That values file uses `connectionKey.existingSecret`, with a Secret that the test owns. A test case of specification 01 replaces the key in that Secret.
- The end-to-end test writes its own key into the Secret `warren-key`. The cluster checks apply `key.yaml` again at each check (section 7.3).
- The end-to-end test has a policy file of its own. The file `test/cluster/policies.yaml` is only for the cluster checks, and it must keep exactly five policies.
- `test/e2e/run.sh` removes all sandboxes before it installs warren, as `test/cluster/run.sh` does.

Thus specification 01 depends on part A, and part B depends on specification 01. The file numbers of the specifications do not change.
The owner did not decide this sequence. Open item O4 applies.
