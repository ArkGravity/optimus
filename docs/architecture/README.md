# Architecture

Current-state descriptions of each product area: scope, data, behaviour,
permissions, invariants and the decisions behind them. They describe what the
code does today; update them in the same change as the behaviour.

| Area | Covers |
| --- | --- |
| [Platform](platform.md) | Delivery shape, backend layering, API envelope, authentication, RBAC, menus and seed, audit, web UI serving and shell |
| [Credentials](credentials.md) | Vault, SSH keys, Kubernetes credentials, cloud keys, Git repositories and the Git access service, the credential Consumer, deletion rules |
| [Kubernetes](kubernetes.md) | Clusters, read-only resources, secrets, pod logs, GKE authentication |
| [Helm applications](applications.md) | Chart repositories, applications, release lifecycle |
| [Inventory](inventory.md) | Cloud accounts, multi-cloud synchronization, resource storage and reads |
| [Docker](docker.md) | Docker hosts over SSH, images and containers, Compose GitOps |

New work starts with a design and plan in `docs/superpowers/` (specs and plans,
named `YYYY-MM-DD-<topic>`). When the work is merged, fold its lasting
decisions into the matching document here and delete the spec and plan; Git
history keeps them. Documents removed in the 2026-12-16 consolidation can be
read from commit `97e150e` (see [history](../history.md)).
