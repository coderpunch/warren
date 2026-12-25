# End-to-end test with Open WebUI

This test sends each request through a real Open WebUI to warren. It uses the kind cluster of `test/cluster/`, installs warren with the Helm chart of `deploy/helm/warren`, and starts Open WebUI and a simulated model server in the cluster.
The design is in [docs/specs/01-end-to-end-test.md](../../docs/specs/01-end-to-end-test.md). The text below calls it "the specification".

Status: no run of this test exists yet (2026-12-05). The scripts and the workflow are complete, but no person and no workflow ran them.
Thus the results with the word "Record" have no fixed value (section 5), and [docs/protocol.md](../../docs/protocol.md) has only the predictions of the source code of Open WebUI for them.

## 1. What the test covers

| Cases | Subject | Path of `protocol.md`, section 4 |
|---|---|---|
| E1 to E8 | The connection, the terminal list, the access grants of a terminal, the limits, the change and delete calls for a file policy, and the network policy of warren | F |
| E80 to E86 | A user template: the make, change, and delete calls through Open WebUI, a share, a restart, and the close of an open terminal at the delete | F, A, and B |
| E10 to E19, E70 | The HTTP proxy: the scopes, the separation of two users, the user list of a policy, the port proxy, and a manager who opens the instance of a user | A |
| E20 to E27 | The WebSockets: a terminal session, the `events` WebSocket, the browser view, and the close codes after a restart of warren | B |
| E30 to E32 | Tool calls of the Open WebUI backend, and a file of a chat | C and D |
| E40 | An agent session with the simulated agent `agent.py` | G |
| E50 to E55 | The instance list, the instance status, and the instance operations | F |
| E60 to E62 | The idle time, a change of the connection key, and the maximum lifetime with the notice before a stop | |

Section 5 of the specification has each case. Section 5.8 gives their sequence.
Case E62 is a part of the acceptance of specification 04, and not of specification 01.
Cases E80 to E86 are in [docs/specs/06-writable-templates.md](../../docs/specs/06-writable-templates.md), section 10.2. They are a part of the acceptance of specification 06. With them, the policy file of the test turns the user templates on, and case E9 of the specification is not in the program.

The program prints these lines:

| Line | Meaning |
|---|---|
| `PASS <case>` | The case passed. |
| `FAIL <case>: <causes>` | The case failed. A case that cannot start because an earlier case failed also prints `FAIL`, with that cause. |
| `SKIP <case> <part>: <cause>` | Only for a condition that the row of the case names. At this time no case prints `SKIP` (specification, section 10, item 9). |
| `RECORD <name> = <value> (prediction: <value>)` | The value of a result with the word "Record" (section 5). |
| `INFO <text>` | More data. |

The last line gives the list of the cases that failed.

## 2. Requirements

- Docker
- kind 0.33 or later
- Helm 4.0 or later. The workflow uses the version of the variable `HELM_VERSION` in `.github/workflows/e2e.yml`.
- `openssl`
- Python 3.11 or later, with the package of `requirements.txt`:

  ```bash
  pip install --require-hashes -r test/e2e/requirements.txt
  ```

- A network connection to `ghcr.io` and to `docker.io`, and the connections that `test/cluster/setup.sh` needs. The node pulls the Open WebUI image and the Python image itself.
- Your computer must connect to the address of the node container. The test program sends its requests to `http://<address of the node>:30300`.

## 3. Make the cluster

```bash
test/cluster/setup.sh
```

This is the cluster of the cluster checks. Refer to [test/cluster/README.md](../cluster/README.md), section 3.

## 4. Do the test

```bash
test/e2e/run.sh
```

The script does the steps of section 4.7 of the specification:

1. It stops if Helm is absent or older than version 4.0. It writes a kubeconfig file for Helm with the address of the node.
2. It builds the image `warren:dev`, and copies it and the Open Terminal image into the node. It pulls the Open Terminal image with its digest (the variable `TERMINAL_PINNED`), and gives it the tag of the default of `--sandbox-image`.
3. It removes the state of an earlier run: the release `warren`, the pods, the volumes, and the ConfigMaps of the user templates of the namespace `warren-sandboxes`, and the namespace `openwebui`. It also removes the Service `warren-test` and the ConfigMap `warren-test-policies` of the cluster checks.
4. It writes a new connection key into the Secret `warren-key` of the namespace `warren-system`.
5. It makes the namespace `openwebui`, the Secret `e2e-connections` with the value of `TERMINAL_SERVER_CONNECTIONS`, and the ConfigMap `e2e-model` from `model.py`.
6. It applies `manifests.yaml`, and waits until Open WebUI and the model server are ready.
7. It runs `openwebui.py accounts`. This command makes the accounts `admin`, `alice`, and `bob`, and prints their user IDs.
8. It writes the ConfigMap `warren-e2e-policies` from `policies.yaml`, with the user ID of `alice` in the place of `E2E_ALICE_ID`.
9. It installs the release `warren` with the chart and `values.yaml`, and waits until warren is ready.
10. It runs `openwebui.py cases`, and writes the output to `e2e.out` in this directory.
11. It ends with the status 0 only when the output has no `FAIL` line and the program ends with the status 0.

To use a warren image that Docker already has, give its name. The script then does not build an image:

```bash
WARREN_IMAGE=warren:local test/e2e/run.sh
```

If Python is in a virtual environment, give its path:

```bash
PYTHON=/path/to/venv/bin/python test/e2e/run.sh
```

The script makes a new connection key and new passwords for each run. They are only in the two Secrets and in the environment of the test program. The repository has no fixed key for this test.

No run exists, thus the time of a run is not known. The longest waits are in E60 (a maximum of 150 seconds), in E61 (two waits of a maximum of 200 seconds each), in E62 (a maximum of 240 seconds), and in E86 (a maximum of 60 seconds for the delete call and 240 seconds for the ConfigMap).

After the run, these files are in this directory:

| File | Content |
|---|---|
| `e2e.out` | The output of `openwebui.py cases` |
| `warren-before-restart.log` | The log of the warren pod before case E24 starts warren again |

Git ignores the two files.

## 5. Results with the word "Record"

Some results are facts that the documents do not give for Open WebUI 0.13.4 (specification, section 5, "Rule for a result that has the word Record").

- The table `PREDICTED` at the top of `openwebui.py` has the predictions of the documents. A `RECORD` line shows the prediction, but the prediction is not a pass condition.
- The table `EXPECTED` has the fixed values. At this time each value is `None`: the program prints the value and does not compare it.
- After the first complete run, write each value into `docs/protocol.md`, into the row of the case in the specification, and into `EXPECTED`. Do this before `e2e.yml` goes to the default branch.
- From that time, a different value makes the case fail. Thus a nightly run finds a change of Open WebUI.

## 6. The stop condition

Section 3.2, rule 4, of the specification has a stop condition. It is true when Open WebUI refuses a share of E4, when a terminal list of E8 does not have each terminal, or when Open WebUI refuses the request of `alice` in E10 because of her access.
The condition means that a user with only the Read permission on the connection cannot get a policy of warren.

When it is true, the program prints an `INFO` line with the cause, and each subsequent case prints `FAIL` with that cause.
Then record the results of E3, E4, E8, and E10 in `docs/protocol.md`, and tell the owner of the project.
Do not give the Write permission on the connection to a test account. With that permission a person can open the files of each instance.

## 7. A new version of the Open WebUI image

The image in `manifests.yaml` has a tag and a digest. Renovate proposes a new version, and a person must approve it, because a new version can change the protocol.
The pull request of Renovate has a note with the steps before the merge (specification, section 6):

1. Start the workflow `e2e.yml` by hand for the branch of the update. Merge only after a green run.
2. Read the changes of the new version in the files that `docs/protocol.md` cites, with the browser files of its section 4.2.3.
3. Update `docs/protocol.md`: the facts, the version of its section 1, and the minimum version of its section 9.5, decision 1.
4. Update the minimum version in `docs/feature-parity.md`, section 17.
5. If the new version has new names for the routes of `docs/protocol.md`, section 10, change `openwebui.py` in the same pull request.

## 8. Continuous integration

The workflow `.github/workflows/e2e.yml` runs each night and on a manual start for a branch or a tag. A pull request does not run it.
It makes the kind cluster, does the cluster checks with `test/cluster/run.sh`, and then does this test. This test also runs when a cluster check failed.
A run is green only when the two scripts end with the status 0.
The workflow keeps the `.out` files, `warren-before-restart.log`, and the last logs of warren, of Open WebUI, and of the model server as an artifact.
The release workflow `release.yml` calls `e2e.yml` for the commit of each release tag (specification, section 7). A release publishes nothing when this run fails.

## 9. Files

| File | Content |
|---|---|
| `run.sh` | The steps of section 4 |
| `openwebui.py` | The test program, with the commands `accounts` and `cases`, and the tables `EXPECTED` and `PREDICTED` |
| `manifests.yaml` | The Deployments and the Services of Open WebUI and of the model server in the namespace `openwebui` |
| `values.yaml` | The chart values of warren for this test |
| `policies.yaml` | The policy file of this test |
| `model.py` | The simulated model server. It uses only the standard library of Python. |
| `agent.py` | The simulated agent of case E40. It uses only the standard library of Python. |
| `requirements.txt` | The package `websockets`, with the hashes of its files. The cluster checks use the same file. |

## 10. Limits

- The test has no browser. It cannot show what the browser client does after a close code. `docs/protocol.md`, section 4.2.3, has those rules from the source code.
- The test has no real model and no real agent program. `model.py` and `agent.py` take their place.
- The test uses one version of Open WebUI: the version of the image in `manifests.yaml`. At this time it is 0.13.4.
- The database of Open WebUI is in an `emptyDir` volume. A new start of the Open WebUI pod removes the accounts and the shares. Then the cases that follow fail.
- `run.sh` and the cluster checks use the same cluster and the release `warren` in the namespace `warren-system`. Do not run them at the same time.
- After the run, the release `warren` and the namespace `openwebui` stay. The next run of `run.sh` removes them.
- Case E7 gives the connection key to one command in the model server pod. That pod is not Open WebUI and not warren. The case shows that the network policy of warren stops a pod that has the key.
- The files of this directory are only for this test. Do not use them for a real installation. [docs/install.md](../../docs/install.md) gives the installation.
