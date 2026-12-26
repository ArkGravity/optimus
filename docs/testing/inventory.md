# Inventory manual smoke checklist

Run on Dev with separately supplied, disposable, read-only AWS, Aliyun and GCP
credentials. Optimus only reads cloud inventory and performs no cloud writes.
Do not import private environment identifiers or real secret material into
tests. Real AWS, Aliyun and GCP inventory was accepted in Production at
`main-1bbb8fe` (2026-11-05); rerun this checklist when inventory, cloud-key or
provider code changes. Fixture results are never real-provider acceptance.

## Database and permissions

1. Use a disposable Dev database at the current schema head (`make migrate-up`,
   then `make seed`). Never use `docker compose down -v` on a shared database.
2. Rerun seed. Expect exactly the Assets parent (no permission code), Inventory
   (`assets:resource:read`) and Sync Center (no code), no duplicates, and
   unchanged grants. Legacy URLs `/assets/firewalls` and
   `/assets/security-groups` forward to `/assets/inventory/firewalls`;
   `/assets/cloud-accounts` and `/assets/inventory/accounts` forward to
   `/assets/sync/accounts`, `/assets/sync-runs` and
   `/assets/inventory/sync-runs` to `/assets/sync/runs`, each keeping query
   and hash.
3. Permissions are `credentials:cloud_key:*`,
   `assets:account:read|write|delete`, `assets:resource:read` and
   `assets:sync:read`. Unauthenticated requests return 401, missing permissions
   403 and authorized reads 200. Provider filters do not authorize rows.
4. On a fresh database the seeded admin role holds two data policies under
   `/system/data-policies` (read all families of all accounts; manage all
   accounts) and sees every account and row. Rerunning seed, or deleting the
   policies and rerunning seed, never recreates them.

## Cloud prerequisites

**AWS:** an AK/SK for a disposable IAM identity with this policy:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": [
        "ec2:DescribeRegions",
        "ec2:DescribeInstances",
        "ec2:DescribeVpcs",
        "ec2:DescribeSubnets",
        "ec2:DescribeSecurityGroups",
        "rds:DescribeDBInstances"
      ],
      "Resource": "*"
    }
  ]
}
```

Planning and every fresh unit verify the selected identity with
[GetCallerIdentity](https://docs.aws.amazon.com/STS/latest/APIReference/API_GetCallerIdentity.html),
which needs no IAM permission.

**Aliyun:** an AK/SK for a disposable RAM identity with read actions only:

```json
{
  "Version": "1",
  "Statement": [{
    "Effect": "Allow",
    "Action": [
      "ecs:DescribeRegions",
      "ecs:DescribeInstances",
      "ecs:DescribeNetworkInterfaces",
      "ecs:DescribeSecurityGroups",
      "ecs:DescribeSecurityGroupAttribute",
      "vpc:DescribeVpcs",
      "vpc:DescribeVSwitches",
      "rds:DescribeDBInstances",
      "rds:DescribeDBInstanceAttribute",
      "rds:DescribeDBInstanceNetInfo",
      "rds:ListTagResources"
    ],
    "Resource": "*"
  }]
}
```

NIC enrichment needs
[ecs:DescribeNetworkInterfaces](https://next.api.alibabacloud.com/document/Ecs/2014-05-26/DescribeNetworkInterfaces);
database detail uses
[rds:DescribeDBInstanceNetInfo](https://www.alibabacloud.com/help/en/rds/developer-reference/api-rds-2014-08-15-describedbinstancenetinfo).
Database tags use `rds:ListTagResources`; without it database units still
succeed with tags shown as not yet observed, and the server logs
`assets.sync.unit.tags_unavailable` ("tag read denied") once per database unit.
STS [GetCallerIdentity](https://help.aliyun.com/zh/ram/developer-reference/api-sts-2015-04-01-getcalleridentity)
must succeed with the AK/SK; it needs no extra RAM action.

**GCP:** a Service Account JSON key. Grant
[Compute Viewer](https://docs.cloud.google.com/iam/docs/roles-permissions/compute)
and [Cloud SQL Viewer](https://docs.cloud.google.com/iam/docs/roles-permissions/cloudsql)
on the **target project**, and enable the Compute Engine and Cloud SQL Admin
APIs there. The target Project ID may differ from the key's home `project_id`;
home-project permissions alone do not authorize discovery. Do not grant Editor
or Owner. Optimus uses fixed official endpoints;
`GOOGLE_API_USE_CLIENT_CERTIFICATE` must be unset or `false`, otherwise the
sync fails with Config before SDK discovery.

## Inventory and scope

1. Create one cloud key per provider under `/credentials/cloud-keys`
   (AWS/Aliyun `access_key`, GCP `service_account_json`). List, get, create and
   update responses return metadata only: no AK/SK, SA JSON, private key or
   token. Keep screenshots and reports free of secrets.
2. Create Cloud Accounts at `/assets/sync/accounts` with explicitly
   selected regions (never all regions). For GCP, also test a target project
   distinct from the home project. Provider, cloud key and target project are
   immutable; use a new account for a different binding.
3. Click **Sync now**. The request returns immediately; the worker plans and
   runs the units. At `/assets/sync/runs` expect a successful
   `planning` run, then for AWS/Aliyun `instance`, `network`, `database` and
   `security_group` per region; for GCP global `network`/`firewall`, regional
   `subnet`/`database` and one `instance` unit per discovered zone (an empty
   zone list still runs the global and regional units). `items_seen` matches
   the discovered resources; a failed run shows its code, with detail only in
   the error tooltip.
4. Compare Instances, VPCs, Firewalls and Databases with the cloud consoles.
   Exercise provider/account/project/region/zone and family filters,
   pagination and `provider:family:rowID` links. Include stopped instances,
   all NIC IPs (also private-only), tags, nullable facts, 64-bit capacities,
   network references and a VPC's subnet list (Enter and Space also open a
   selected VPC).
5. Compare firewall rules: AWS/Aliyun inbound/outbound ranges (IPv4/IPv6),
   group references, prefix or port lists, port ranges and ICMP type/code; GCP
   allow/deny, priority, enabled state, source/target ranges, tags and service
   accounts. GCP VPCs and firewalls are global and must not repeat per region.
6. With inventories that reuse private IPs across accounts or networks, scoped
   downstream lookups keep the ambiguity when scope is insufficient and find
   the matching NIC when it resolves it (needs an approved consumer harness,
   not a new public API).
7. Rotate a disposable GCP key on the same cloud-key record and sync: fresh
   clients use the new key with the existing target project. For AWS/Aliyun, a
   key for a different account fails with IdentityMismatch (`43209`) before
   anything is published; restoring the intended identity allows a later sync.
8. Remove one region from an account. Regional and zonal resources there are
   soft-deleted (visible with **Include deleted**), the scope revision
   increments and stale in-flight work cannot revive them; GCP global
   resources remain. A resource deleted in the cloud is soft-deleted only after
   a successful full sweep.
9. Delete a cloud key that a live (enabled or disabled) account references:
   expect `43001` without a count. Delete the account (the response is `{id}`;
   the cascaded counts are in the audit event; its sync runs and the policies
   naming it disappear), then retry the key deletion: it succeeds and records
   the shared audit event.
10. Search from the header box (Enter opens `/assets/inventory/search?q=…`;
    below 768 px it collapses to an icon). Check the echoed match chip for a
    name, a full `provider:family:id` key, an IP, a canonical CIDR (a prefix
    with host bits set is refused unless **Treat as text** is on), `k=v` and a
    bare number (text). Groups appear only for families in your scope, page
    independently and link to details; subnets show their network reference.
    On the family lists and in search, the tag operators `empty` and
    `missing` never match rows whose tags read "Tags not yet observed" or "—".
11. Open Sync Runs > **Health**. Each unit (account, resource type, location)
    at the current scope revision shows its state, last attempt and last
    success; a failed planning run shows a "Planning failed at …" banner.
    The Cloud Accounts "last sync" link opens Health filtered by that account
    only for whole-account readers holding both sync codes.
12. Open Sync Center (`/assets/sync`). The tabs are Cloud Accounts, Sync
    Rounds and Sync Runs (a user without both sync codes sees only the first).
    The old `/assets/inventory/accounts`, `/assets/cloud-accounts`,
    `/assets/inventory/sync-runs` and `/assets/sync-runs` URLs redirect. After a sync, Sync Rounds lists the
    round with its state tag and `succeeded/planned` coverage; its drawer lists
    one row per planned unit and links to Sync Runs filtered by `round_id`
    (Back restores the rounds page, clearing the chip shows every run). The
    dashboard sync line reads "Unknown (recorded before rounds)" for an
    account until its first round, then the round freshness; the Cloud
    Accounts "Round" cell shows the latest round's state and coverage and
    links to it.

## Sync Center rounds, fences and reaper

Run these against a disposable database after at least two syncs per account
(include one skipped round and one account with pre-1B history if available).
A skipped round comes only from scheduler contention: set a short
`assets.sync_cron` on Dev (for example `*/2 * * * *`), press **Sync now** on an
account whose round lasts past the next tick, and let the tick find it busy.
A manual duplicate (**Sync now** twice) is refused with `43101`/`43010` and
creates no round. Every query is read-only. Storage variant: plans are inline (`cardinality(planned_units)`).

1. **Latest head per account** (the API rule: skips excluded first, highest
   `id` among `round_version = 1`, else the highest legacy `id`):

   ```sql
   SELECT DISTINCT ON (h.cloud_account_id)
          h.cloud_account_id AS account, h.id AS head, h.round_version, h.status,
          h.close_reason, h.closed_at IS NOT NULL AS closed,
          COALESCE(h.expires_at <= clock_timestamp(), false) AS expired
   FROM assets_sync_runs h
   JOIN cloud_accounts a ON a.id = h.cloud_account_id AND a.deleted_at IS NULL
   WHERE h.resource_type = 'planning' AND h.parent_run_id IS NULL
     AND h.status <> 'skipped'
   ORDER BY h.cloud_account_id, (h.round_version = 1) DESC NULLS LAST, h.id DESC;
   ```

   Compare it with the API as a whole reader (a user whose data policy reads
   every family of every account): fetch
   `GET /sync-rounds?latest=true&skipped=false&size=200` and every further
   page until `total` items are collected, then match each item's
   `round_id` to `head` by `cloud_account_id`. Expect one row per live
   account that has a retained non-skipped head (prune never deletes an
   account's latest one), the same set of accounts on both sides and equal
   heads. A caller with a narrower scope sees fewer accounts, never other
   heads. The row's state is `legacy`
   (null `round_version`), `planning` (status `running`, not expired) or
   `planning_interrupted` (running and expired, or failed `43211`),
   `planning_failed` (failed otherwise), `running` (success, not closed, not
   expired) or `complete`/`partial` (closed, or open and expired). The
   dbtests in `summary_dbtest_test.go` and `prune_dbtest_test.go` assert this
   rule; do the comparison live on Dev.
2. **Open heads past expiry with no running child** (expect 0 rows after one
   reaper pass, five minutes after start or after a prune):

   ```sql
   SELECT h.id, h.cloud_account_id AS account, h.expires_at
   FROM assets_sync_runs h
   WHERE h.resource_type = 'planning' AND h.status = 'success'
     AND h.planned_units IS NOT NULL AND h.closed_at IS NULL
     AND h.expires_at <= clock_timestamp()
     AND NOT EXISTS (SELECT 1 FROM assets_sync_runs c
                     WHERE c.parent_run_id = h.id AND c.status = 'running');
   ```

   A head may survive one pass while it or a child is locked or a child is
   still settling; recheck after the lock is released. A row that persists
   across several passes is a defect.
3. **Children against the plan**:

   ```sql
   SELECT h.id AS head, cardinality(h.planned_units) AS planned,
          count(c.id) AS children,
          count(c.id) FILTER (WHERE c.status = 'success') AS succeeded
   FROM assets_sync_runs h LEFT JOIN assets_sync_runs c ON c.parent_run_id = h.id
   WHERE h.resource_type = 'planning' AND h.planned_units IS NOT NULL
   GROUP BY h.id ORDER BY h.id DESC LIMIT 20;
   ```

   Expect `children <= planned` always; a `complete` round has
   `succeeded = planned` (an empty success is still status `success`); a closed round with fewer children shows the missing
   units as `omitted` in the drawer.
4. **Fences advance per round**: run the fence query below before and after a
   sync. `accepted_attempt` and `accepted_sweep_at` of every unit that
   published must increase and `accepted_run_id` must name that round's child;
   a unit whose run failed keeps its previous values.

   ```sql
   SELECT cloud_account_id AS account, resource_type, location,
          accepted_attempt, accepted_sweep_at, accepted_run_id
   FROM assets_sync_units ORDER BY 1, 2, 3;
   ```
5. **No ordinary failure after expiry** (expect 0 rows; an expired worker must
   be recorded as `43211`):

   ```sql
   SELECT id, cloud_account_id AS account, error_code, expires_at, finished_at
   FROM assets_sync_runs
   WHERE error_code = 43208 AND expires_at < finished_at;
   ```
6. **Interruption and fence smoke**: stop the server only once planning has
   finished and a child unit is `running`; a stop during planning yields a
   `planning_interrupted` head, a different outcome. For the graceful case
   also ensure at least one further unit is still pending, because on the
   last unit the loop can finish without another context check and the head
   then closes normally. Stop the server abruptly in the middle of
   a sync (`docker kill`, or `kill -9` for the binary, so nothing finalises),
   start it again and note the head's stored `expires_at`. The reaper pass at
   startup can run before that instant and change nothing; after a pass that
   runs once `expires_at` has passed (every five minutes, or at a later
   restart or prune) the interrupted children read `interrupted` (`43211`)
   and the head `complete`/`partial`, never `running`. A graceful stop
   (`docker compose stop`, SIGTERM) is different: it cancels the round, the
   running unit is finalised at once as a failed run and the head closes
   `stopped_canceled`, without waiting for expiry.
   A publish by an older attempt after a newer one was accepted is refused
   with `43101` and writes nothing (the unit's rows stay as the newer attempt
   left them).

Fixture evidence (PostgreSQL 17 at head 27; account 1 has a closed round, an
open expired round 11 and a newer skip 12, account 2 a round 20 with a
legacy head 30 of higher `id`, account 3 only legacy heads; one planted `43208`
after expiry; timestamps trimmed). Query 1 returned heads 11 / 20 / 4
(including skips: 12 / 20 / 4). Query 2 returned head 11 only (account 1, no
reaper had run). Query 3 returned `10: 2/2/2`, `11: 2/1/1`, `20: 2/2/0`
(planned/children/succeeded). Query 4 returned the two fences of account 1
(attempts 3 and 2, runs 111 and 102). Query 5 returned run 202, the planted
row. These are fixture outputs only (the live API comparison was not run on the
fixture); Dev or Production acceptance is recorded
separately.

## Data permissions

Run as the admin unless noted; use a disposable database.

1. Create a `dba` role holding `assets:resource:read`, `assets:account:read`
   and `assets:sync:read`, and a user with that role. Under
   `/system/data-policies` create a `resource_read` policy for the role: one
   account, family `database`, one enabled region. All-accounts targets need
   the explicit confirmation; regions are offered only from the account's
   enabled regions; conditions are refused for network and firewall.
2. Sign in as the dba user. Cloud Accounts shows that account as a limited
   summary (name and provider only, no key, project, regions or last sync;
   no row actions without an action grant). Databases show only rows of that
   account and region, and totals match the rows. Instances, VPCs and
   Firewalls show the "scope does not include this resource type" state (no
   "configure data policies" link) instead of an empty table; Sync Runs are
   empty. The dashboard counts match these lists and its sync line reads "No
   visible sync runs", never "never synced"; its Instances node reads
   "Outside your data scope" rather than offering a sync. An unfiltered empty database list
   says the scope holds no such resources; with a filter it says nothing
   matches.
3. Detail URLs of out-of-scope rows (other account, other region, other
   family, including legacy security group and numeric VPC URLs) return not
   found, never 403 with details. **Include deleted** shows no deleted rows
   for a partial grant.
4. Add a name pattern or tag condition and confirm only matching rows remain;
   Aliyun databases match a tag condition only after a sync that read their
   tags (`tag_status` `observed`). Delete the policy: the next
   request shows nothing. Repeat with the policy attached to a user group and
   directly to the user; the user detail shows each grant's source.
5. Add `assets:account:write` to the dba role (Sync now needs the write code
   and an action grant) and give the role an `account_action` `operate`
   policy on the account: Sync now is offered and queues, but no extra data
   becomes visible. Edit stays forbidden (403 on a visible account, not found
   on an invisible one). To check deletion, also add `assets:account:delete`:
   delete stays forbidden without a `manage` grant (403 visible, not found
   invisible); remove the code afterwards.
6. Disable the dba user while it holds a valid token: the next request returns
   `40105`, its refresh token is refused and the SPA returns to sign-in.
   Re-enable the user, sign in again and confirm the step 2 baseline (database
   rows visible). Then remove the role from the user: access ends on the next
   request.
7. Open the same policy in two admin sessions; save a name change in the
   first, then a description change in the second: the second save fails with
   `46103`, the form keeps its draft and asks to reload, and the first change
   survives.
8. Delete the account as admin: the policies naming it are deleted in the same
   transaction; all-accounts policies remain.

## Production upgrade to data permissions

Production has a single admin user; seed never adds data policies to an
existing installation, so without these steps the admin sees no asset data
(function permissions still pass; Inventory shows the "no asset scope" state).
Cron, sync and integrity checks run unscoped and are unaffected in between.

1. Before upgrading, confirm the admin user still holds the `admin` role:
   `SELECT u.username, r.code FROM users u JOIN user_roles ur ON ur.user_id = u.id
   JOIN roles r ON r.id = ur.role_id WHERE u.deleted_at IS NULL AND
   r.deleted_at IS NULL;` (seed returns early for an existing admin user and
   does not repair the binding).
2. Upgrade: migrations to `00025`, then seed, which registers the
   `system:user_group:*` and `system:data_policy:*` codes for `admin` and adds
   the User Groups and Data Policies menus.
3. Sign in as admin and create, under `/system/data-policies`, two policies for
   the `admin` role:
   - `resource_read`, all accounts (confirm), families instance, network,
     firewall and database, no conditions;
   - `account_action`, all accounts (confirm), action `manage`.
4. Confirm Inventory shows every account in full detail with row actions,
   every family and Sync Runs; record both policy IDs and the audit events.


## Failures, timeouts and evidence

Use only independently prepared read-only failure credentials or projects.
OAuth acquisition errors stay distinct from target-API Forbidden/APIDisabled,
and provider Unauthorized never triggers an application JWT refresh. Codes:
`43201` Unauthorized, `43202` Forbidden, `43203` Unreachable, `43204`
Throttled, `43205` Config, `43206` Partial, `43207` APIDisabled, `43208` Other,
`43209` IdentityMismatch; AWS also keeps `43102`–`43107`. Partial pages,
required detail failures and zone catalog failures keep previous snapshots and
delete nothing.

Timeouts: `OPTIMUS_ASSETS_REQUEST_TIMEOUT` (Aliyun/GCP, default 30s),
`OPTIMUS_ASSETS_AWS_REQUEST_TIMEOUT` (AWS, default 30s; for example set 60s to
exercise it independently) and `OPTIMUS_ASSETS_SYNC_TIMEOUT` (account ceiling,
default 15m; a configured 25m stays 25m). Each unit is capped at 15m and the
planned units determine the summed budget. Cancellation or shutdown releases
account locks and finalizes running records.

Record the date, application revision and schema, provider, a non-secret scope
alias, role, envelope `code`/`message_key`, run IDs/status/counts and sanitized
audit or log evidence. Never attach SA JSON, JWTs, AK/SK, private identifiers or
raw SDK request/response/error bodies. Record each real provider separately as
passed or failed.
