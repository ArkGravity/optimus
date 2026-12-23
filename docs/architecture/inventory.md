# Inventory

Read-only discovery of AWS, Aliyun and GCP resources under Assets > Inventory,
with sections Cloud Accounts, VPCs, Firewalls, Instances, Databases and Sync
Runs. Optimus never creates, changes or deletes cloud resources.

| Family | AWS | Aliyun | GCP |
| --- | --- | --- | --- |
| Instances | EC2 instances | ECS instances | Compute Engine VMs |
| VPCs (with subnets) | VPCs, subnets | VPCs, vSwitches | VPC networks, subnetworks |
| Firewalls | Security groups | Security groups | VPC firewall rules |
| Databases | RDS instances | ApsaraDB RDS instances | Cloud SQL instances |

## Cloud accounts

- `cloud_accounts` binds one cloud key ([credentials](credentials.md)) to a
  provider and one or more explicitly enabled regions; GCP also has a target
  `project_id`, which may differ from the key's home project. Region options
  come from the provider's authenticated catalog
  (`GET /assets/cloud-accounts/region-options`); there is never an implicit
  all-regions scan.
- Provider, cloud key and GCP target project are fixed after creation; use a
  new account to change them. Rotating the key's material in place is allowed.
- AWS and Aliyun pin the account's `external_account_id` from STS
  `GetCallerIdentity` on the first successful sync. Planning and every unit
  re-verify the key's identity before enumerating; a mismatch (`43209`) stops
  the sync without publishing or pruning anything.
- Removing a region soft-deletes that region's resources and increments
  `scope_revision`, so in-flight work for the old scope cannot revive them.
  Deleting an account cascades soft-deletes to its resources; sync history
  remains.
- Accounts are created and deleted under the cloud key's advisory lock; a key
  referenced by a live account (enabled or disabled) cannot be deleted
  (`43001`).

## Synchronization

- Triggers: cron (`assets.sync_cron`, UTC, default every 15 minutes, after
  `assets.sync_startup_delay`) and **Sync now**
  (`POST /assets/cloud-accounts/:id/sync`), which returns immediately; the
  background worker owns the account's in-process lock. A busy account
  rejects a second sync.
- Each sync records a `planning` run, then one run per unit in
  `assets_sync_runs`: AWS and Aliyun run `instance`, `network`, `database` and
  `security_group` per region; GCP runs global `network` and `firewall`,
  regional `subnet` and `database`, and one `instance` unit per discovered
  zone. Runs older than `assets.sync_run_retention_days` are pruned. Cron
  writes runs, not audit rows.
- Each unit fetches fresh key material through the credential Consumer with a
  sync purpose, builds a provider client with explicit credentials and the
  configured request timeout, and wipes the material afterwards. Units are
  capped at 15 minutes; `assets.sync_timeout` bounds the whole account.
- **Soft-delete rule:** only an authoritative, complete, successful sweep may
  mark missing resources deleted. Partial pages, failed detail calls or zone
  catalog failures keep the previous snapshot (`43206` Partial). VPC and subnet
  sweeps are one transaction and one `network` unit.
- Provider failures map to `43201`–`43210` (Unauthorized, Forbidden,
  Unreachable, Throttled, Config, Partial, APIDisabled, Other,
  IdentityMismatch, UnexpectedResponse); AWS also keeps `43102`–`43107`.
  `43205` Config is for input, scope, key-shape and region problems and for
  SDK errors the provider classifies as invalid parameters (Aliyun
  `InvalidParameter*`/`InvalidRegion*`, GCP 400/404). Aliyun and GCP response
  bodies that fail local validation (missing sets, inconsistent pagination,
  unexpected cursors, malformed addresses or references) return `43210`
  (HTTP 502), which the operator cannot fix in configuration.
- Failed units log `assets.sync.unit.failed` with `run_id`, the safe `code`
  and a payload-free diagnosis: `site` (the validating
  `<provider>/<file>.go:<line>` for `43210`), `native_code` (the provider
  error code, filtered to `[A-Za-z0-9._-]{1,64}`) and `status`. The diagnosis
  is never returned by the API or stored in `assets_sync_runs`; the Sync Runs
  tooltip shows the localized code text. Raw SDK payloads, SA JSON, tokens and
  AK/SK are never logged or returned, and collectors never change process-wide
  environment variables.

## Storage and reads

- Each provider/family has its own table (`aws_instances`,
  `aliyun_vswitches`, `gcp_firewalls`, ...) with a restrictive
  `cloud_account_id` foreign key, the native ID, location and network
  references, typed columns for listed fields, JSONB for tags and an
  allowlisted native detail, and `last_seen_at`/`deleted_at`. Unknown facts
  stay NULL rather than guessed. User data, startup scripts, keys and tokens
  are never stored.
- `internal/modules/assets/query` exposes one read projection per family as a
  static `UNION ALL` over the provider tables. Public identifiers are
  `provider:family:rowID` asset keys (`/assets/<family>/:asset_key`).
  GCP networks and firewalls are global and appear once per project.
  GCP firewall source/destination ranges accept a bare host address (as
  GKE-managed rules return them) and store it as `/32` or `/128`; subnet
  CIDRs still require an explicit prefix length.
- Network interfaces keep all private/public IPv4/IPv6 addresses; IP search
  uses address equality, not substring matching.
- `assets.Consumer` is the non-HTTP lookup seam for other modules
  (instance by private IP, scoped by account/network when IPs repeat, by ID,
  by VPC). It returns `ErrAssetsInstanceNotFound` when nothing matches.
- Provider values are lowercase slugs (`aws`, `aliyun`, `gcp`) in storage,
  check constraints, API payloads and filters. The UI shows brand names
  (AWS, Aliyun, GCP) only through `web/src/utils/cloud-provider.ts`, on
  inventory and cloud-key pages alike.

## Permissions

`assets:account:read|write|delete` (write also triggers sync and lists region
options), `assets:resource:read` for all resource families and
`assets:sync:read` for sync runs. Cloud keys use `credentials:cloud_key:*`.

## Decisions

- **Provider-native tables plus unified projections** instead of one generic
  asset table: typed columns per provider, one query surface for the UI.
- **Explicit credentials only**: no ambient credentials, instance metadata,
  AssumeRole, workload identity or CLI dependencies; GCP uses fixed official
  endpoints and rejects `GOOGLE_API_USE_CLIENT_CERTIFICATE=true`.
- **Conservative deletion**: a resource disappears only after a successful
  full sweep or an explicit scope change.
- **Out of scope:** any cloud write or manage API, SQL logins or SSH into
  resources, PolarDB/Spanner/AlloyDB, WAF and dedicated firewall products,
  effective-policy evaluation, organization discovery, GCP hierarchical
  firewall policies.

See also: [configuration](../operations/configuration.md#inventory-sync) and the
[inventory checklist](../testing/inventory.md).
