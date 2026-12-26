# Installation with the Helm chart

This document tells an administrator how to install warren with its Helm chart, how to connect Open WebUI, and how to upgrade and remove warren.
The chart is in the directory `deploy/helm/warren` of the repository. The design is in `specs/02-helm-chart-and-image.md`.
After the installation, do the checklist of [threat-model.md](threat-model.md), section 6. Section 5.10 of this document tells which items the chart does.

Status: the project has published no release at this time. The registry has no image and no chart of warren.
Until the first release, install the chart from the repository with an image that you build (section 3.5).
The release workflow is `.github/workflows/release.yml` (`specs/02-helm-chart-and-image.md`, section 6). A push of a release tag starts it.

The examples use the release name `warren` in the namespace `warren-system`. The chart gives its objects the name of the release.

## 1. Requirements

- Helm 4.0 or later. The tests of the project use Helm 4.3.2 (the variable `HELM_VERSION` of `.github/workflows/ci.yml`). The project does not test Helm 3.
- `kubectl`, and `openssl` for the connection key.
- A cluster with a network plugin that applies NetworkPolicy objects. Without such a plugin, warren does not become ready ([isolation.md](isolation.md), section 4).
- A namespace for warren and a different namespace for the sandboxes. Warren does not start when the two namespaces are the same ([isolation.md](isolation.md), section 5).

The image and the chart of a release need no GitHub account and no credential. The release workflow examines this for each release, before it makes the GitHub release.

To examine the signatures and the attestations of a release (section 2), you also need:

- cosign. The release workflow uses cosign 3.1.5 (the variable `COSIGN_VERSION` of `.github/workflows/release.yml`).
- The GitHub CLI `gh`, for the attestations.

## 2. Signatures

Each release signs the image and the chart with cosign and the identity of the release workflow. The project keeps no signature key.
The text of each GitHub release gives the image digest, the chart digest, the version, and these commands with the values of that release.
These commands examine the two signatures. Put the values of the release in place of the words in angle brackets:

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
- To accept each release, use the option `--certificate-identity-regexp` in place of `--certificate-identity`, with this pattern. The pattern accepts no branch:

```text
^https://github\.com/coderpunch/warren/\.github/workflows/release\.yml@refs/tags/v[0-9]+\.[0-9]+\.[0-9]+$
```

This command examines the build provenance attestation of the image:

```bash
gh attestation verify oci://ghcr.io/coderpunch/warren@sha256:<image digest> -R coderpunch/warren
```

This command examines the SBOM attestation of the image. The SBOM is SPDX 2.3:

```bash
gh attestation verify oci://ghcr.io/coderpunch/warren@sha256:<image digest> -R coderpunch/warren --predicate-type https://spdx.dev/Document/v2.3
```

The values of the release workflow, before the first release:

| Item | Value |
|---|---|
| cosign | 3.1.5 (`COSIGN_VERSION` in `.github/workflows/release.yml`) |
| SBOM | SPDX 2.3, from Syft 1.57.2 (`SYFT_VERSION`). The predicate type is `https://spdx.dev/Document/v2.3`. |
| Helm of the tests and of the release | 4.3.2 (`HELM_VERSION`) |
| Image platforms | `linux/amd64` and `linux/arm64` |
| Image digest, chart digest | No value before the first release. The text of each GitHub release gives them. |

- The image digest is the digest of the image index. The chart of a release gives the same digest (section 5.4).
- The SBOM attestation and the build provenance attestation are in the attestation store of GitHub and in the registry with the image. The release has no SBOM file of its own.
- The SBOM is the SBOM of the `linux/amd64` image. Its attestation is for the digest of the image index. The two platforms have the same Go modules and the same version of the base image.

Sources, read on 2026-12-04: `https://docs.sigstore.dev/cosign/verifying/verify/` and `https://docs.github.com/en/actions/how-tos/secure-your-work/use-artifact-attestations/use-artifact-attestations`.

## 3. Installation

### 3.1 Namespace and connection key

Make the namespace of warren, and the Secret with the connection key:

```bash
kubectl create namespace warren-system
```

```bash
kubectl -n warren-system create secret generic warren-key --from-literal=key="$(openssl rand -hex 32)"
```

- The chart makes no Secret for the key, and it has no value for the text of the key. Thus the key is not in a values file and not in the release data of Helm.
- The value `connectionKey.existingSecret.name` is necessary. Without it, Helm stops with a message that gives the command above.
- The entry `key` of the Secret is the key file of warren. Each line of the file is one key. A key has a minimum of 32 characters, and only visible ASCII characters. A line that starts with `#` is not a key.
- The chart cannot read the Secret. With a key file that is not valid, or with no Secret, the warren pod does not become ready.
- Warren reads a changed key file with no restart. To replace the key, add the new key as a second line, change the key in Open WebUI, and then remove the old line.

### 3.2 The values file

Write a file `values.yaml`. This example is for Open WebUI in the namespace `open-webui`, with the pod label `app.kubernetes.io/name: open-webui`:

```yaml
connectionKey:
  existingSecret:
    name: warren-key
openWebUI:
  namespaceSelector:
    matchLabels:
      kubernetes.io/metadata.name: open-webui
  podSelector:
    matchLabels:
      app.kubernetes.io/name: open-webui
policies:
  policies:
    - id: personal
      name: Personal sandbox
      scope: user
```

If Open WebUI is in the namespace of warren, give that namespace in `openWebUI.namespaceSelector`. Kubernetes sets the label `kubernetes.io/metadata.name` on each namespace:

```yaml
openWebUI:
  namespaceSelector:
    matchLabels:
      kubernetes.io/metadata.name: warren-system
  podSelector:
    matchLabels:
      app.kubernetes.io/name: open-webui
```

Use the labels of your Open WebUI pod. The command `kubectl -n <namespace> get pods --show-labels` shows them.
The value `policies` is the complete policy file ([policies.md](policies.md)). Section 5.3 gives the rules.
Section 9 lists all values.

### 3.3 Install the chart of a release

```bash
helm install warren oci://ghcr.io/coderpunch/charts/warren --version <version> --namespace warren-system -f values.yaml --wait --timeout 5m
```

No release exists at this time. Until the first release, use section 3.5.
Give the version of the release with `--version`. The chart of a release gives the image digest of that release (section 5.4).

### 3.4 Readiness

These commands show if warren is ready, and the cause if it is not ready:

```bash
kubectl -n warren-system port-forward deploy/warren 9090:9090
```

```bash
curl -i http://127.0.0.1:9090/readyz
```

- The reply has the status 200, or the status 503 with the cause ([isolation.md](isolation.md), sections 4 and 5).
- With the status 200, the body has the line `ok`. Each line after it is for a runtime class with no proof, or for a class whose last test had no result ([isolation.md](isolation.md), section 4.4). Correct the cause before the next new start of warren. The line `the test of the network policies is not complete` with no cause stays only until the end of the first test of the class.
- The commands operate also with the network policy of warren, because the connection does not come from a different pod.
- A command in the container is not possible, because the image has no shell.

Runtime class: warren does the test of the network plugin one time for each runtime class in use, for example a Kata class (`runtimeClassName`, [policies.md](policies.md), section 4). A sandbox starts only when the class of its policy has the proof. Warren is ready when one class or more has the proof. The body of `/readyz` then has the line `ok`. It also has one line for each class that has no proof, or whose last test had no result. The line of a named class has the name of the class. The line of the class of pods with no runtime class has no name. Thus the status 200 does not show that each class operates. For an alert, use the two metrics of [isolation.md](isolation.md), section 4.4. `warren_network_test_proven` has the value 0 for a class with no proof. `warren_network_test_last_result_timestamp_seconds` is older than 2 hours for a class whose tests have no result. The runtime class is a key of the policy file. The chart needs no other value for it, and its Role needs no rule for it. Refer to [isolation.md](isolation.md), sections 2.3 and 4.

Network policies of a platform: some platforms put a network policy into each namespace. If such a policy permits warren to connect to the pod of the test, the test has no result. After the installation, warren then does not become ready. The body of `/readyz` has the name of the policy. Exclude the pod of the test from each such policy ([isolation.md](isolation.md), section 3.6).

This command shows the log of warren:

```bash
kubectl -n warren-system logs deploy/warren
```

The file `NOTES.txt` of the chart gives these commands after each `helm install` and `helm upgrade`.

### 3.5 Installation from the repository

Until the first release, build the image and put it into a registry that the cluster can use.
The examples use the name `registry.example/warren`. Use the name of your registry:

```bash
docker build --build-arg VERSION=<version> -t registry.example/warren:<version> .
```

```bash
docker push registry.example/warren:<version>
```

Then install the chart from the directory of the repository:

```bash
helm install warren deploy/helm/warren --namespace warren-system -f values.yaml \
  --set image.repository=registry.example/warren --set image.tag=<version> --wait --timeout 5m
```

The file `Chart.yaml` of the repository has the version `0.0.0-dev`. No image has this tag. Thus always set `image.repository` and `image.tag` for the chart of the repository.

## 4. Connection in Open WebUI

Add a terminal server connection in the administrator settings of Open WebUI ("Settings > Integrations"):

| Field | Value |
|---|---|
| URL | `http://warren.warren-system.svc:8080`. With `tls.existingSecret`, the URL starts with `https`. |
| Authentication type | `bearer` |
| Key | The text of the entry `key` of the Secret `warren-key` |

Open WebUI must know that the connection is an orchestrator ([protocol.md](protocol.md), sections 3.1 and 3.2):

- Open the connection in the administrator settings, and save it one time. The "verify" operation then finds the type `orchestrator` and keeps it.
- For a connection from the environment variable of Open WebUI, set `"server_type": "orchestrator"` in the JSON of the connection.
- Without this step, the connection is a plain connection. Warren does not accept a plain connection ([protocol.md](protocol.md), section 9.5, decision 1).

This command shows the key:

```bash
kubectl -n warren-system get secret warren-key -o jsonpath='{.data.key}' | base64 -d
```

## 5. Rules of the chart

### 5.1 Network policy of warren

Warren trusts each client that has the connection key. Thus the chart limits the connections to warren with a NetworkPolicy.
When `networkPolicy.enabled` is `true` (the default), the policy has these rules:

- Port 8080: only the pods of `openWebUI.podSelector` in the namespaces of `openWebUI.namespaceSelector` can connect.
- Port 9090: only the sources of `metrics.allowFrom` can connect. With no item, no pod can connect to port 9090.
- The policy does not limit the connections that warren starts.

Rules for the values:

- The two `openWebUI` selectors are necessary when `networkPolicy.enabled` is `true`. Each selector must have one label or one expression or more. Helm stops with a message if a selector has no entry.
- A selector with no entry selects all pods or all namespaces. Thus the chart does not accept `{}`, `{matchLabels: {}}`, or `{matchExpressions: []}`.
- Each item of `metrics.allowFrom` must have a `podSelector`, a `namespaceSelector`, or an `ipBlock`. A selector of an item must have an entry.
- To permit all pods of a namespace for port 9090, give an item with only a `namespaceSelector`.
- With an empty `metrics.allowFrom`, a Prometheus pod cannot read the metrics.
- The probes of the kubelet and the command `kubectl port-forward` operate with the policy.

Limits:

- The policy does not stop a connection from the node of the warren pod. For a pod with `hostNetwork`, the result depends on the network plugin.
- With `networkPolicy.enabled: false`, the chart makes no network policy. Each pod of the cluster can then connect to warren. Make a different policy in its place.

### 5.2 Limits

Each `limits` value sets one flag of warren:

- `null` is the default. With `null`, the chart does not write the variable, and warren uses the default of the binary.
- `0` is a value, and it is different from `null`. For `idleTimeout`, `0` means "never". For `maxLifetime`, `0` means "no maximum lifetime". For the four counts, `0` means "no limit". For `volumeDeleteDelay`, `0` means "no delay".
- A time is a Go duration with the units `ms`, `s`, `m`, and `h`, for example `90s` or `1h30m`. The unit `d` of the policy file is not valid here.
- A number that is not `0` is not a valid time. Helm refuses a time with no unit.
- `startTimeout` must be more than 0. Helm refuses `0`, `0s`, and each other time of 0 for this value.
- `maxLifetime` is the age at which warren stops the pod of a sandbox, also during use ([policies.md](policies.md), section 4.2). The default of the binary is `0`. The minimum is `1m`. Helm accepts a smaller time, but warren then does not start. A policy can set its own value with the key `maxLifetime`.
- A count is a whole number from 0 to 2147483647.

For a `network` value, `null`, an empty list, and an empty map have the same result: warren uses the default of the binary.

### 5.3 Policy file

The value `policies` is the complete policy file, with its top-level keys `defaults` and `policies`. Thus the list of the policies is the value `policies.policies`.
The chart writes it to the key `policies.yaml` of the ConfigMap `<release>-policies`.

Helm reads the value and writes it again. Thus the file that warren reads is not the text that you wrote:

- A line number in an error of warren is a line of the key `policies.yaml` of the ConfigMap. It is not a line of your values file.
- Helm writes the keys of each object in the sequence of the alphabet.
- Helm reads anchors and aliases before warren gets the file. Helm can also accept a key that occurs two times. Warren then cannot refuse these items, although [policies.md](policies.md), section 3, does not permit them.
- Helm reads a name such as `Y`, `N`, `YES`, `NO`, `ON`, or `OFF` with no quotation marks as true or false. For such a name in an `env`, `nodeSelector`, `podLabels`, or `networkProfiles` map, Helm stops with a message. Put the name in quotation marks, for example `"N": "8"`.

For the strict rules of [policies.md](policies.md), section 3, put the policy file in a ConfigMap of your own, with the key `policies.yaml`. Give its name in `existingPolicyConfigMap`.
The chart then makes no ConfigMap and does not use the value `policies`.

Warren reads a changed policy file with no restart ([policies.md](policies.md), section 11):

- Helm cannot examine the file. After each change, read the log of warren.
- `helm upgrade` is successful also when the new file is not valid. Warren writes an error to its log and continues with the previous policies.
- The file that is not valid stays in the ConfigMap. The next start of the pod then fails, for example after work on the node. Correct the file before the next start.

User templates ([templates.md](templates.md)): the policy key `templates.enabled: true` turns them on. Warren reads that switch only at its start, and it needs a permission for the ConfigMaps of the sandbox namespace:

- With the value `policies`, the chart reads the switch. It adds the permission for `configmaps` to the Role of the sandbox namespace, and the pod annotation `warren.coderpunch.io/user-templates` gets the value of the switch. Thus `helm upgrade` with a changed switch makes a new warren pod (section 6.1).
- With `existingPolicyConfigMap`, the chart cannot read the file. Set the value `templates.rbac: true` when the file has `templates.enabled: true`. The pod annotation then follows `templates.rbac`.
- With `existingPolicyConfigMap`, a change of the switch in your ConfigMap alone does not make a new pod. Start warren again after the change: `kubectl -n warren-system rollout restart deploy/warren`.
- With the value `policies` and `templates.enabled: true` in it, `templates.rbac: false` is an error: Helm stops with a message and changes nothing.
- With `existingPolicyConfigMap`, `templates.rbac: false` gives no permission. Warren then does not start when the file turns the function on.

### 5.4 Image reference

The chart writes the image of the warren container with the first rule of this table that applies:

| No. | Condition | Image reference |
|---|---|---|
| 1 | `image.digest` is not empty. | `<image.repository>@<image.digest>`. The chart does not write the tag. |
| 2 | `image.tag` is not empty. | `<image.repository>:<image.tag>` |
| 3 | The chart has the image digest of its release. | `<image.repository>@<digest of the release>` |
| 4 | No other rule applies. | `<image.repository>:<appVersion>` |

- The digest of the release is the annotation `warren.coderpunch.io/image-digest` of the file `Chart.yaml`. It is not a value. In the repository, it is empty.
- If you set only `image.tag`, you get that tag. The digest of the release does not replace it.
- If you set only `image.repository`, you get the digest of the release from that repository. Use this for a copy of the image in a different registry.
- `image.digest` is empty, or `sha256:` and 64 hexadecimal characters.
- The file `NOTES.txt` gives the image reference after each installation.

### 5.5 More flags

The chart sets each of its values with a `WARREN_` variable. It does not have values for all flags of warren.
For a different flag, use `extraArgs`, for example `--openapi-file=/etc/openapi/openapi.json`:

- An argument has priority over a variable, because the variable is only the default of its flag. Thus an item of `extraArgs` replaces a value of the chart for the same flag.
- The chart has no values for `--allow-other-pods`, `--skip-network-policy-test`, and `--allow-set-cookie`. The project does not recommend these flags.
- For a flag that needs a file, give the file with `extraVolumes` and `extraVolumeMounts`, and the flag with `extraArgs`.

An item of `extraEnv` must not have the name of a variable that the chart writes. Helm stops with a message for such an item. The chart writes these variables:

- Always: `WARREN_POD_LABELS`, `WARREN_POD_NAME`, `WARREN_SANDBOX_NAMESPACE`, `WARREN_API_KEY_FILE`, `WARREN_POLICY_FILE`, and `WARREN_LOG_LEVEL`.
- With `tls.existingSecret`: `WARREN_TLS_CERT_FILE` and `WARREN_TLS_KEY_FILE`.
- With `sandboxImage`: `WARREN_SANDBOX_IMAGE`.
- For each `limits` value that is not `null`, and each `network` value that is not empty: the variable of its flag.

### 5.6 Stop of the pod

The grace period of the warren pod is 60 seconds. After the stop signal, warren serves for the shutdown delay (5 seconds).
Then it closes its WebSockets with the code 1012, and waits a maximum of 15 seconds for open requests. It then closes the connections of the requests that stay, and waits a maximum of 2 seconds for their audit records.
In the same time, warren stops the scheduled resets that did not delete a volume, and waits a maximum of 45 seconds for each scheduled reset that deleted a volume ([policies.md](policies.md), section 4.3.5). Thus warren stops a maximum of 45 seconds after the signal.
A test of the network plugin that is in progress stops at the signal. In the same 45 seconds, warren deletes the pod and the network policy of the test.
After the grace period, Kubernetes stops the process with no warning.

The chart has no value for `--shutdown-delay`. Do not set a shutdown delay of more than 28 seconds with `extraArgs`.
With a longer delay, the close of the connections can end after the grace period.

### 5.7 Sandbox namespace

- With `sandboxNamespace.create: true` (the default), the chart makes the namespace `sandboxNamespace.name`. It gives the namespace the labels `pod-security.kubernetes.io/enforce: restricted` and `pod-security.kubernetes.io/enforce-version: latest`.
- Helm keeps the namespace after `helm uninstall`, because it has the volumes of the users. The annotation `helm.sh/resource-policy: keep` gives this instruction.
- This annotation is an instruction for Helm only. A tool that applies the output of `helm template` and removes objects by its own rules possibly does not obey it. With such a tool, set `sandboxNamespace.create` to `false`, and make the namespace before the installation.
- With `sandboxNamespace.create: false`, the chart does not make and does not change the namespace. Give the namespace the two labels above ([isolation.md](isolation.md), section 2).
- The sandbox namespace must not be the namespace of the release. Helm stops with a message in that condition.
- Do not change `sandboxNamespace.name` of a release that has volumes. Helm keeps the old namespace with all volumes, and warren then uses a new, empty namespace. The users do not find their files, and the sandboxes of the old namespace operate with no warren.

### 5.8 TLS

Warren serves HTTPS on port 8080 only when `tls.existingSecret` has the name of a Secret of the type `kubernetes.io/tls`.
Without it, the connection key goes through the cluster network as clear text.

### 5.9 Metrics

- `metrics.service.enabled: true` makes the Service `<release>-metrics` with the port 9090 (name `metrics`).
- `metrics.serviceMonitor.enabled: true` makes that Service and a ServiceMonitor of the Prometheus operator. The ServiceMonitor reads `/metrics` on the port `metrics`. The cluster must have the ServiceMonitor resource. The chart does not install it.
- Give the Prometheus pods in `metrics.allowFrom` (section 5.1).

### 5.10 The checklist of the threat model

The chart does these items of [threat-model.md](threat-model.md), section 6:

| Item | What the chart does |
|---|---|
| 1 | Warren and the sandboxes are in two namespaces. The chart refuses one namespace for the two. |
| 2 | With `sandboxNamespace.create: true`, the sandbox namespace has the label of the "restricted" profile. |
| 4 | The network policy of warren (section 5.1). TLS is on only with `tls.existingSecret` (section 5.8). |
| 5 | The key is in a Secret. The chart has no value for it. |
| 6 | The Role of the chart has only the permissions of [isolation.md](isolation.md), section 9, and [policies.md](policies.md), section 12. The chart makes no ClusterRole. |
| 12 | A part of the item: the Role has the permission for `configmaps` only when `templates.rbac` is true, or when the value `policies` turns the user templates on (section 5.3). |

Do the other items yourself.

## 6. Upgrade

Give the complete values file with each `helm upgrade`, and use `--wait` and `--timeout`:

```bash
helm upgrade warren oci://ghcr.io/coderpunch/charts/warren --version <version> --namespace warren-system -f values.yaml --wait --timeout 10m
```

- If a command gives only a part of the values, Helm can use the default of each other value. The default `policies` then replaces your policy file.
- Warren then stops the sandboxes of each policy that is not in the default file, in approximately 30 seconds. Files that are not on a volume go away.
- With `--wait`, Helm reports a rollout that does not complete in the time of `--timeout`.
- The option `--rollback-on-failure` puts the previous revision back in that condition.
- After each change of the policy file, read the log of warren (section 5.3).
- Before each upgrade, read `/readyz` (section 3.4). A line after `ok` shows a test of the network plugin that has no result or no proof. If the cause stays, the new pod possibly does not become ready (section 6.1, T5).
- `/readyz` shows the last test, which can be one hour old. Thus also examine each network policy that came or changed after that test: `kubectl -n <sandbox namespace> get networkpolicy` ([isolation.md](isolation.md), sections 3.6 and 4.4).
- A change of the policy key `templates.enabled` applies only after a new start of warren (section 5.3).

For the chart of the repository, use the directory `deploy/helm/warren` and the image values of section 3.5 in place of the chart reference.

A change of the policy file or of the key Secret does not start warren again. Open terminals stay open.
A change of a value that the pod template uses, for example a `limits` value, starts a rollout (section 6.1).

### 6.1 Rollout

A change of the pod template makes a new warren pod. The old pod serves until the new pod is ready (`maxUnavailable: 0`).
At the end of the rollout, the old pod closes its WebSockets with the code 1012. The clients connect again to the new pod. The rollout stops no sandbox.
After the stop signal, the old process stops no sandbox and deletes no volume because of a time limit or the policy file. Only the new process does this work.

In a rollout, the old process and the new process operate at the same time. This continues until the new pod is ready and the old pod stops. This has these effects:

| No. | Effect | Result |
|---|---|---|
| T1 | The new process runs its reaper before it is ready, and then each 30 seconds. | The new process stops sandboxes and repairs network policies while the old process serves. |
| T2 | The new process knows the use of a sandbox only from the activity annotation. The old process writes it a maximum of one time each minute. | The new process can stop a sandbox that is in use, but only when the two processes operate together for longer than the idle time. With an idle time of less than approximately 90 seconds, this can occur at each moment. With each longer idle time, it can occur when a user comes back in the last 2 minutes before the end of the idle time: the old process writes the annotation up to 30 seconds after the return, and the new process can examine the sandbox before that. With the default idle time of 30 minutes, this needs a rollout that does not complete (T5). |
| T3 | Each process makes the network policies of the sandboxes from its own flags. | If an upgrade changes a `network` value, the two processes write the policies in turn, each 30 seconds, until the old pod stops. The policies of the new values stay. |
| T4 | A stop that the new process decides cannot close a connection of the old process directly. | A client of the old process gets the close code of the sandbox, or the code 1011. |
| T5 | If the new pod does not become ready, the two processes operate with no time limit. | The effects T1 to T4 continue until you correct the release or go back. |
| T6 | The new process does its own tests of the network plugin. It does not have the results of the old process. | While a network policy of a different owner permits warren to connect to the test pod, the new process gets no proof. T5 then applies. Correct that network policy ([isolation.md](isolation.md), section 3.6). The new process then gets the proof at its next test. |

The time of the two processes has three parts: the start of the new pod, the test of the network plugin, and the stop of the old pod. It is some minutes at most when the new pod becomes ready.

## 7. Return to a previous version

`helm rollback` puts the objects of the previous revision back: the image, and the policy file if the chart makes it.

```bash
helm rollback warren <revision> --namespace warren-system --wait --timeout 10m
```

- A version of warren refuses a policy key that it does not know ([policies.md](policies.md), section 3). It does not start with such a file.
- With `existingPolicyConfigMap`, Helm does not change the policy file. Remove the keys of the newer version from the file before the rollback.
- If you do not remove them, the pod of the older version does not start. The pod of the newer version continues to serve, because `maxUnavailable` is 0.
- A version of warren before the maximum lifetime refuses the policy key `maxLifetime`, in a policy and in `defaults`. Remove the key from the policy file before the rollback. With the value `policies` of the chart, the rollback puts the previous file back.
- A version of warren before the user templates refuses the policy key `templates`. It also does not read the ConfigMaps of the user templates: it stops their sandboxes with the reason `no_policy` and keeps their volumes and their ConfigMaps. Remove the key `templates` from the policy file before the rollback. With the value `policies` of the chart, the rollback puts the previous file back. After a new upgrade with the function on, the user templates are there again ([templates.md](templates.md), section 8.1). The retention time of their volumes then also counts that period, because the older version writes the annotation `warren.coderpunch.io/unused-since`. After the delete delay, warren deletes the volumes that are past the retention time ([policies.md](policies.md), section 7.1).
- A version of warren before the scheduled reset refuses the policy key `reset`, in a policy and in `defaults`. Remove the key from the policy file before the rollback. With the value `policies` of the chart, the rollback puts the previous file back. The older version does not use the annotation `warren.coderpunch.io/reset-schedule` of the volumes and the pods, and does not remove it. After a new upgrade with the same schedule, warren finds these marks. It then does the resets of the times of the schedule that were in that period, after the delete delay ([policies.md](policies.md), section 4.3.3).

The command `helm history warren --namespace warren-system` shows the revisions.

## 8. Removal

Do these steps:

1. Remove the release:

   ```bash
   helm uninstall warren --namespace warren-system
   ```

2. Stop the sandboxes. Files that are not on a volume go away:

   ```bash
   kubectl -n warren-sandboxes delete pod -l app.kubernetes.io/managed-by=warren
   kubectl -n warren-sandboxes delete pod -l warren.coderpunch.io/canary=true
   ```

   The second command deletes a pod of the test of the network plugin. Such a pod can stay when warren stopped during the test, also after a usual stop.

3. Delete the ConfigMaps of the user templates, if you do not keep the sandbox namespace for a later installation. A delete of the ConfigMaps removes the user templates:

   ```bash
   kubectl -n warren-sandboxes delete configmap -l warren.coderpunch.io/kind=template
   ```

4. Keep the sandbox namespace for a later installation, or delete it. A delete of the namespace deletes all volumes of the users.

After step 1, these objects stay:

- The sandbox namespace. It keeps the ownership data of the release: the annotations `meta.helm.sh/release-name` and `meta.helm.sh/release-namespace`, and the label `app.kubernetes.io/managed-by`.
- The objects that warren made in the namespace: the sandbox pods, their Secrets, their network policies, the volumes, and the ConfigMaps of the user templates. Helm does not own them.
- The sandbox pods continue to operate. No warren stops them: they have no idle stop.
- The network policy of each pod stays. Thus the isolation of the pods stays.
- The Secret of the connection key, and a ConfigMap of `existingPolicyConfigMap`. The chart did not make them.

A later installation of warren deletes the Secrets and the network policies of pods that are gone.

A subsequent installation finds the sandbox namespace. Helm refuses to install a chart when an object exists that the release does not own:

| Condition | Result |
|---|---|
| `sandboxNamespace.create` is true. The release name and the release namespace are those of the removed release. | Helm accepts the namespace and manages it again. |
| `sandboxNamespace.create` is true. The release name or the release namespace is different. | Helm refuses the installation. |
| `sandboxNamespace.create` is true. A different tool made the namespace. | Helm refuses the installation. |
| `sandboxNamespace.create` is false. | The chart does not make and does not change the namespace. The installation is successful. |

For the two conditions that Helm refuses, set `sandboxNamespace.create` to `false`. The Helm option `--take-ownership` is a second method.

## 9. Reference

### 9.1 Values

The file `values.schema.json` of the chart gives the types. Helm refuses a value with a wrong type or an unknown name.

| Value | Default | Function |
|---|---|---|
| `image.repository` | `ghcr.io/coderpunch/warren` | The repository of the warren image. |
| `image.tag`, `image.digest` | Empty | Section 5.4. |
| `imagePullSecrets` | `[]` | Secrets that the warren pod uses to get its image, as a list of objects with the key `name`. |
| `sandboxNamespace.name` | `warren-sandboxes` | The flag `--sandbox-namespace`. Section 5.7. |
| `sandboxNamespace.create` | `true` | Section 5.7. |
| `sandboxImage` | Empty | The flag `--sandbox-image`. Empty means the default of the binary. |
| `policies` | One policy: `personal`, scope `user` | The complete policy file. Section 5.3. |
| `existingPolicyConfigMap` | Empty | A ConfigMap with the policy file in the key `policies.yaml`. Section 5.3. |
| `templates.rbac` | `null` | The permission for the ConfigMaps of the user templates in the Role of the sandbox namespace. `null`: the chart gives it when it makes the policy ConfigMap and the value `policies` has `templates.enabled: true`. Set `true` with `existingPolicyConfigMap` when the file turns the user templates on. Section 5.3. |
| `connectionKey.existingSecret.name` | Empty | The Secret with the connection key. Necessary. Section 3.1. |
| `connectionKey.existingSecret.key` | `key` | The entry of the Secret with the key file. |
| `tls.existingSecret` | Empty | A Secret of the type `kubernetes.io/tls`. Section 5.8. |
| `openWebUI.namespaceSelector`, `openWebUI.podSelector` | `{}` | The pods that can connect to port 8080. Section 5.1. |
| `networkPolicy.enabled` | `true` | The network policy of warren. Section 5.1. |
| `limits.idleTimeout`, `limits.maxLifetime`, `limits.startTimeout`, `limits.volumeDeleteDelay` | `null` | The flags `--idle-timeout`, `--max-lifetime`, `--start-timeout`, and `--volume-delete-delay`. Section 5.2. |
| `limits.maxSandboxesPerUser`, `limits.maxSandboxes`, `limits.maxVolumesPerUser`, `limits.maxVolumes` | `null` | The flags `--max-sandboxes-per-user`, `--max-sandboxes`, `--max-volumes-per-user`, and `--max-volumes`. Section 5.2. |
| `network.egressBlockedCIDRs`, `network.dnsCIDRs`, `network.acceptedNetworkPolicies` | `null` | Lists of text for the flags `--egress-blocked-cidrs`, `--dns-cidrs`, and `--accepted-network-policies` ([isolation.md](isolation.md), section 6). An accepted network policy must not permit warren to connect to the pod of the test of the network plugin ([isolation.md](isolation.md), section 3.6). |
| `network.dnsPorts` | `null` | A list of port numbers for the flag `--dns-ports`. |
| `network.dnsNamespace` | `null` | The flag `--dns-namespace`. |
| `network.dnsPodLabels` | `null` | A map of label names to label values for the flag `--dns-pod-labels`. |
| `logLevel` | `info` | `debug`, `info`, `warn`, or `error`. |
| `extraArgs` | `[]` | Arguments of the warren container. Section 5.5. |
| `extraEnv` | `[]` | More variables of the warren container. Section 5.5. |
| `extraVolumes`, `extraVolumeMounts` | `[]` | More volumes of the warren pod, and their mounts in the warren container. Section 5.5. |
| `resources` | Requests: `100m` CPU, `128Mi` memory. Limit: `512Mi` memory. | The resources of the warren container. |
| `nodeSelector`, `tolerations`, `affinity`, `priorityClassName`, `podAnnotations` | Empty | The fields of the warren pod with the same names. The chart also sets the pod annotation `warren.coderpunch.io/user-templates` (section 5.3). |
| `metrics.service.enabled`, `metrics.serviceMonitor.enabled` | `false` | Section 5.9. |
| `metrics.allowFrom` | `[]` | The sources that can connect to port 9090, as `NetworkPolicyPeer` objects. Section 5.1. |

### 9.2 Objects of the chart

| Object | Name | Namespace |
|---|---|---|
| ServiceAccount | `<release>` | Release |
| Role and RoleBinding | `<release>` | Sandbox. The permissions of [policies.md](policies.md), section 12, and [isolation.md](isolation.md), section 9. |
| Role and RoleBinding | `<release>-self` | Release. `get` on `pods`, and `get` on the Namespace object of the release namespace, so that warren can examine its own pod and the labels of its own namespace. |
| Namespace | `sandboxNamespace.name` | Only with `sandboxNamespace.create: true`. |
| ConfigMap | `<release>-policies` | Release. Only when `existingPolicyConfigMap` is empty. |
| Deployment | `<release>` | Release. One replica. |
| Service | `<release>` | Release. Type `ClusterIP`, port 8080. |
| NetworkPolicy | `<release>` | Release. Only with `networkPolicy.enabled: true`. |
| Service and ServiceMonitor | `<release>-metrics` | Release. Section 5.9. |

The chart makes no Secret, no ClusterRole, and no ClusterRoleBinding.

### 9.3 Version

The command `warren --version` prints the version of the build and stops with the status 0. It needs no other flag and no file. The flag has no environment variable.
The image has no shell. Thus use the image directly:

```bash
docker run --rm <image> --version
```

Warren also gives the version in these places:

- The metric `warren_build_info{version}`, with the value 1 ([policies.md](policies.md), section 13).
- The field `version` of the log record `listen`.

A build from the repository with no build argument `VERSION` has the version `dev`.
