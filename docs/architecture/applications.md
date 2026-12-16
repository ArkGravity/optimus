# Helm applications

Helm-based application lifecycle under Applications > Apps and Chart Repos.
Each application is one Helm release on one registered
[Kubernetes](kubernetes.md) cluster and namespace. Helm's release Secrets in the
cluster remain the source of truth for deployment state; Optimus stores only the
application metadata.

## Chart repositories

- `apps_chart_repos`: name, type (`http` or `oci`), URL, optional username and
  a vault-encrypted password (write-only), description; soft-deleted.
- Browsing lists charts, versions and a version's default values. HTTP repos
  fetch `index.yaml` fresh on every browse; there is no index cache.
- A repository referenced by live applications cannot be deleted (`42002`).
- Permissions: `apps:repo:read|write|delete`.

## Applications

- `apps_applications`: name, cluster, namespace, release name, chart repo,
  chart name, description, tags, owner; soft-deleted.
  `(cluster_id, namespace, release_name)` is unique (`42003`).
- `PUT /apps/applications/:id` edits metadata only. Cluster, namespace,
  release and chart name are fixed; the chart repository changes only through
  an upgrade.
- An application must exist before any release operation; Optimus never acts
  on Helm releases it did not register.
- Deleting an application is refused while its Helm release still exists in
  the cluster (`42204`); uninstall first.
- Permissions: `apps:application:read|write|delete`. Release status and
  history are gated by `apps:application:read`.

## Release lifecycle

| Operation | Route | Permission |
| --- | --- | --- |
| Install | `POST /apps/applications/:id/release/install` | `apps:release:install` |
| Upgrade | `.../release/upgrade` | `apps:release:upgrade` |
| Rollback | `.../release/rollback` | `apps:release:rollback` |
| Uninstall (optionally keep history) | `.../release/uninstall` | `apps:release:uninstall` |
| Status, history | `GET .../release/status`, `.../release/history` | `apps:application:read` |

- Calls are synchronous Helm SDK actions without `--wait`; the UI follows pod
  readiness through the Kubernetes pages. Values are a single raw YAML
  document; the editor starts from chart defaults or the installed values.
- Each call builds a fresh Helm `action.Configuration` from the cluster's
  credential (uploaded kubeconfig or GKE) and discards it afterwards.
  Repository passwords are decrypted through the shared vault cipher.
- Helm mutations and application deletion share a transaction-scoped
  advisory lock per application; the "release still installed" check for
  deletion runs inside that lock.
- Releases use Helm's default `secrets` storage (`sh.helm.release.v1.*`), so
  the `helm` CLI and Optimus see the same state. All writes go through Helm
  actions; Optimus never edits release Secrets directly.
- Errors: `42001`–`42099` application, `42101`–`42199` repository upstream,
  `42201`–`42299` Helm runtime.

## Decisions

- **One application = one release in one cluster and namespace**; deploying
  the same chart elsewhere is another application.
- **Synchronous operations** with no operations table or worker; Helm's own
  history is the audit of revisions, and Optimus audits who ran what.
- `helm.sh/helm/v3` stays pinned at `v3.15.4` so it does not pull a newer
  `client-go` than the `v0.30.14` pin.
- **Out of scope:** schema-driven values forms, multi-environment overlays,
  multi-cluster fleets, Git as a chart source, configurable hook/atomic/force
  flags, asynchronous operation tracking.
