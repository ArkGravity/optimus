# Troubleshooting

## Inventory sync errors

Failed rows in **Sync Runs** show a sanitized error code; hover it for the message. A failed unit keeps the previous snapshot. Only a complete successful sweep removes resources that disappeared.

| Code | Meaning | What to check |
| --- | --- | --- |
| `43201` | Unauthorized | The Cloud Key is invalid, expired or revoked. Rotate its secret. |
| `43202` | Forbidden | The identity lacks a read permission for this resource type. See the [inventory checklist](../testing/inventory.md). |
| `43203` | Unreachable | Network, DNS or timeout from the Optimus server to the provider API. See [timeouts](configuration.md#inventory-sync). |
| `43204` | Throttled | Provider rate limit or quota after retries. Reduce sync frequency or raise the quota. |
| `43205` | Config | Invalid region, project or request, for example a wrong GCP target Project ID. |
| `43206` | Partial | Some units failed; check the other rows of the same sync. |
| `43207` | API disabled | The provider API is not enabled. For GCP, enable **Compute Engine API** and **Cloud SQL Admin API** on the target project (`gcloud services enable compute.googleapis.com sqladmin.googleapis.com --project=<id>`). If the Service Account belongs to a different project, enable them there too. Allow a few minutes to propagate. |
| `43208` | Other | Unclassified provider error; check the server log. |
| `43209` | Identity mismatch | The credential now resolves to a different cloud identity than the one the Cloud Account was created with. |

Legacy AWS codes `43102`–`43107` (unauthorized, forbidden, unreachable, throttled, other, config) have the same meaning as the provider-neutral codes. `43101` as an answer to **Sync now** means a sync for that account is already running; stored on a sync run it means the attempt was rejected because it was stale or its order was unclear (a newer attempt of that unit had already committed, the sweep times were equal or reversed, or, right after the sync-rounds upgrade, a host clock ahead of the database delayed the unit's first round), and nothing was written. `43010` is the neutral answer given to callers without account detail access when the account is disabled or a sync is running.

A provider `43201` is unrelated to an Optimus session expiry (HTTP 401).

## Credential and account changes

- **Cannot delete a Cloud Key (`43001`):** a Cloud Account still references it, even a disabled one. Delete the account first. A Cloud Key referenced by a GKE Kubernetes credential also cannot be deleted or converted to another provider.
- **Cannot delete a kubeconfig or SSH key:** a live cluster or Docker host still references it.
- **Changing provider, credential or GCP project of a Cloud Account:** these are immutable. Rotate the secret on the existing Cloud Key, or create a new account.
- **GCP key shows `needs_configuration`:** a legacy record without valid Service Account JSON. Replace its secret before syncing.

## Deployment

- **Server refuses to start:** check that `OPTIMUS_JWT_SECRET` is at least 32 bytes and the vault key is present and valid. See [configuration](configuration.md).
- **Database password rejected after editing `.env`:** an initialized PostgreSQL volume keeps its original password. See [recovery](recovery.md#secrets-and-passwords).
- **PostgreSQL 17 does not start on an old volume:** volumes initialized by PostgreSQL 16 need a PostgreSQL upgrade procedure. Only disposable development volumes may simply be recreated.
- **Image builds hang downloading packages on a remote Linux host:** the Docker bridge MTU may be too large for the network. After confirming the right value (1460 fixed one incident), set `"mtu": 1460` and `"default-network-opts": {"bridge": {"com.docker.network.driver.mtu": "1460"}}` in `/etc/docker/daemon.json`, restart Docker and recreate existing networks without deleting volumes.
- **Native binary cannot reach HTTPS endpoints:** install the distribution's CA certificate bundle; the binary does not include one. The container image does.
