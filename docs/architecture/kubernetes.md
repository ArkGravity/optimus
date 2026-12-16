# Kubernetes

A read-only Kubernetes console under Containers > Kubernetes, with sections
Clusters, Nodes, Namespaces, Workloads, Network, Storage and Configs.
Applications deployed with Helm are described in [applications](applications.md).

## Clusters

- `clusters` rows hold a name, a Kubernetes credential (`kubeconfig_id`), the
  context inside it, description, free-form tags and the last health result
  (`last_health_at/ok/msg`). Nothing derived from the API server (endpoint,
  CA, version, node count) is stored; it is read live.
- Health is checked on demand with `POST /k8s/clusters/:id/ping`
  (`ServerVersion`); there is no background poller and no history table.
- The credential foreign key is restrictive. Deleting a cluster is refused
  while live Helm applications reference it.
- In the UI, `ClusterPicker` and the Kubernetes store select the cluster for
  every section except Clusters. An absent selection shows a prompt; the UI
  never auto-selects or redirects.

## Resources

Every call builds a fresh client from `credentials.Consumer.GetKubeconfig`
(or the GKE flow below) and discards it after the response. Failures are
normalized through `k8s/apierr` into `41xxx` codes.

| Section | Routes under `/k8s/clusters/:id` | Kinds | Permission |
| --- | --- | --- | --- |
| Nodes, Namespaces, events | `/nodes`, `/nodes/:name`, `/namespaces`, `/events` | Node, Namespace, Event | `k8s:cluster_resource:read` |
| Workloads | `/workloads/:kind[/:ns/:name]` | pods, deployments, statefulsets, daemonsets, replicasets, jobs, cronjobs | `k8s:workload:read` |
| Network | `/network/:kind[/:ns/:name]` | services, ingresses | `k8s:network:read` |
| Storage | `/storage/:kind` | persistentvolumes, persistentvolumeclaims, storageclasses | `k8s:storage:read` |
| Configs | `/config/configmaps[/:ns/:name]` | ConfigMap | `k8s:config:read` |
| Configs (secrets) | `/secrets[/:ns/:name]` | Secret metadata and key names | `k8s:secret:read` |
| Secret values | `/secrets/:ns/:name/data` | decoded values | `k8s:secret:reveal` |
| Pod logs | `/pods/:ns/:name/log` | SSE stream | `k8s:log:read` |
| YAML | `/yaml?kind=...` | any kind above | the kind's own permission, checked in the handler |

- `/secrets/:ns/:name/data` is the only path that returns plaintext secret
  values.
- Pod logs are Server-Sent Events flushed with
  `http.ResponseController(...).Flush()`, with `container`, `tailLines`,
  `follow` and `previous` options. The browser consumes them with `fetch` +
  `ReadableStream` (never `EventSource`) so the JWT stays in the
  `Authorization` header; reconnects are manual and logout aborts streams.
- Lists are refreshed manually; there are no watches or informers.

## GKE authentication

A Kubernetes credential in GKE mode references a GCP Service Account cloud key
plus project, location, cluster name and endpoint kind (default, public,
private or DNS); its context is `gke`.

- At use time Optimus exchanges the service account for an OAuth token at the
  fixed Google endpoints, reads the cluster's endpoint and CA from the GKE API,
  and builds the REST config. Kubernetes and Helm share this builder.
- Tokens are never stored or returned and are not reused across operations.
  The endpoint comes only from authenticated GKE metadata, never from user
  input; redirects are refused and bearer tokens are sent only to the resolved
  HTTPS authority. DNS endpoints use public PKI; IP endpoints validate the
  cluster CA.
- The Google identity needs `container.clusters.get` plus Kubernetes RBAC for
  what users will browse (and Secret/chart-resource writes for Helm).
- See [GKE operations](../operations/gke.md).

## Decisions

- **Read-only console**: no apply, edit, delete, exec, port-forward, `cp` or
  debug containers. Adding write verbs or watches requires a new design.
- **No client cache**: a fresh client per request keeps credential rotation
  and deletion effective immediately.
- **Kubeconfig plugins are banned** (`exec`, `auth-provider`) because they run
  programs on the Optimus host; GKE is supported natively instead.
- **Out of scope:** CRDs/custom resources, RBAC objects, NetworkPolicy, HPA,
  PDB, metrics, background health polling, log replay or auto-reconnect.
