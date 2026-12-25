# warren

Warren is a Kubernetes orchestrator for Open Terminal sandboxes.
It gives each Open WebUI user, chat, or model an isolated sandbox pod.
Warren is an independent project with the Apache-2.0 license. It is not an Open WebUI product.

Status: in development. The code has the proxy, the authentication, the sandbox lifecycle, the storage, the file policies, and the isolation of a sandbox.
A file policy is a policy that an administrator defines in the policy file.
The repository has a Helm chart. The project has published no image and no chart at this time.
The release workflow `.github/workflows/release.yml` is in the repository. No release exists yet.
This work is not complete: each function that [docs/feature-parity.md](docs/feature-parity.md) marks with the words "Not in the code at this time".
The documents in [docs/specs/](docs/specs/README.md) describe this work. The status line of each document tells if the owner approved it, and which parts are implemented.

## Documents

| Document | Contents |
|---|---|
| [docs/install.md](docs/install.md) | The installation of warren with the Helm chart, the connection in Open WebUI, the upgrade, and the removal |
| [docs/protocol.md](docs/protocol.md) | How Open WebUI calls a terminal server |
| [docs/open-terminal-api.md](docs/open-terminal-api.md) | The Open Terminal routes that warren must proxy |
| [docs/feature-parity.md](docs/feature-parity.md) | Features of the enterprise orchestrator and the warren plan |
| [docs/policies.md](docs/policies.md) | The policy file, the storage of a sandbox, and the instance operations |
| [docs/templates.md](docs/templates.md) | User templates: the templates that a person makes in Open WebUI, their rules, the warnings, and the procedures |
| [docs/isolation.md](docs/isolation.md) | The security settings of a pod, the network policies, and the test of the network plugin |
| [docs/threat-model.md](docs/threat-model.md) | The threats, the protections, and what stays open |
| [docs/specs/](docs/specs/README.md) | Proposals for the work that is not complete |

## Tests

```bash
go test -race ./...
```

The cluster checks of [test/cluster/](test/cluster/README.md) test warren on a kind cluster. The end-to-end test of [test/e2e/](test/e2e/README.md) tests warren with a real Open WebUI.
The workflow `e2e.yml` runs the two each night and on a manual start. The first complete run of the end-to-end test was on 2026-12-25, and each case passed.

## Contributions

Read [CONTRIBUTING.md](CONTRIBUTING.md) before you open a pull request.

## Clean-room rule

Contributors must not read source code from `github.com/open-webui/terminals` or its forks.
Contributors must not copy that source code.
Contributors must not use that source code as a model for warren, in the same or a different programming language.
