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
2. Rerun seed. Expect exactly the Assets parent (no permission code),
   Overview and Inventory (`assets:resource:read`) and Sync Center (no code),
   no duplicates, and unchanged grants. Legacy URLs `/assets/firewalls` and
   `/assets/security-groups` forward to `/assets/inventory/network/firewalls`;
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

## Change records

Check the stored change records (migration 00028) with the read-only SQL
below against a disposable database, then on Dev; the reads through the API
and UI are checked under [History reads](#history-reads). Rules:
[change records](../architecture/inventory.md#change-records). The
queries use psql variables: set them with `psql -v account=7 -v round=42
-v region=us-east-1 -v days=30` or `\set`; `:'region'` and
`:'prune_cutoff'` are interpolated as quoted literals, `:account`,
`:round`, `:days` and `:removal_revision` (set by `\gset` in query 4)
as bare numbers (outside psql, replace them with
literals of the same form). The region queries list the AWS tables; use
`aliyun_{instances,vpcs,vswitches,security_groups,databases}` or the
regional `gcp_{instances,subnets,databases}` for the other providers. Run
the checks as one sequence: a first sync after upgrade, a zero-change
sync, a sync with real changes, one region removal and re-add, and one
disabled-switch window (set `assets.change_records_enabled: false` and
restart, sync, set it back to `true` and restart again; the switch is
read only at startup).

1. **Last round of an account** (the `:round` for the next queries):

   ```sql
   SELECT max(id) AS round FROM assets_sync_runs
   WHERE cloud_account_id = :account AND resource_type = 'planning'
     AND parent_run_id IS NULL AND round_version = 1 AND status <> 'skipped';
   ```

2. **Rows per kind and unit over one round**:

   ```sql
   SELECT r.id AS run, r.resource_type, r.location, r.status,
          r.items_softdeleted,
          count(c.id) FILTER (WHERE c.kind = 'first_seen')    AS first_seen,
          count(c.id) FILTER (WHERE c.kind = 'updated')       AS updated,
          count(c.id) FILTER (WHERE c.kind = 'missing_sweep') AS missing_sweep,
          count(c.id) FILTER (WHERE c.kind = 'reappeared')    AS reappeared
   FROM assets_sync_runs r
   LEFT JOIN assets_changes c ON c.run_id = r.id
   WHERE r.parent_run_id = :round
   GROUP BY r.id ORDER BY r.resource_type, r.location;
   ```

   Expect `missing_sweep = items_softdeleted` on every `success` run
   published with recording enabled whose rows are still retained (a run
   of a disabled window records no rows, and a round older than the
   retention horizon may have lost its rows while the run is kept), no
   rows on failed runs, and only the kinds the sweep explains (a status or
   address change is one `updated` row; a new ID is `first_seen` only once
   the unit has a baseline).
3. **Zero-change round** (expect `0`; the run is still `success` and its
   fence advanced):

   ```sql
   SELECT count(*) AS change_rows FROM assets_changes WHERE round_id = :round;
   ```

4. **Region removal.** Immediately after saving the removal of `:region`
   (before any other scope edit), capture the account's new revision, which
   identifies this removal:

   ```sql
   SELECT scope_revision AS removal_revision FROM cloud_accounts WHERE id = :account \gset
   ```

   Then check its exits (expect `exits = tombstoned`, both equal to the
   region's live rows before the removal, and `exit_times = 1`; an empty
   removal returns `exits = 0`, `exit_times = 0`, never an earlier
   removal's exits):

   ```sql
   WITH exits AS (
     SELECT provider, family, asset_row_id, observed_at
     FROM assets_changes
     WHERE cloud_account_id = :account AND kind = 'scope_removed' AND region = :'region'
       AND scope_revision = :removal_revision),
   tombstones AS (
               SELECT 'instance' AS family, id, deleted_at FROM aws_instances       WHERE cloud_account_id = :account AND region = :'region'
     UNION ALL SELECT 'vpc',      id, deleted_at FROM aws_vpcs            WHERE cloud_account_id = :account AND region = :'region'
     UNION ALL SELECT 'subnet',   id, deleted_at FROM aws_subnets         WHERE cloud_account_id = :account AND region = :'region'
     UNION ALL SELECT 'firewall', id, deleted_at FROM aws_security_groups WHERE cloud_account_id = :account AND region = :'region'
     UNION ALL SELECT 'database', id, deleted_at FROM aws_databases       WHERE cloud_account_id = :account AND region = :'region')
   SELECT (SELECT count(*) FROM exits) AS exits,
          (SELECT count(DISTINCT observed_at) FROM exits) AS exit_times,
          (SELECT count(*) FROM exits e
            JOIN tombstones t ON t.family = e.family AND t.id = e.asset_row_id
                             AND t.deleted_at = e.observed_at) AS tombstoned;
   ```

   Each selected exit is matched to its own tombstone by family, row ID
   and stored deletion time, so an unrelated tombstone with the same
   timestamp is not counted.

5. **Re-add**, on the first round after adding `:region` back (`:round`
   from query 1, `:removal_revision` from query 4). The check lists
   exactly that removal's exits, selected by its revision rather than by
   time, so a clock step or a later removal cannot change the selection.
   Expect `returned = true` with `evidence = local_scope` and
   `bound_to_removal = true` for every ID back in the cloud (the bound is
   NULL, not true, when the timestamps are ambiguous or the sweep is at or
   before the exit), and `returned
   = false` for IDs still gone; an empty removal lists no rows. Query 2
   shows no `first_seen` for the re-added region's units, whose new IDs
   are baselined. `reappeared` rows of other regions, or of IDs already
   absent before the removal, are outside this check:

   ```sql
   WITH exits AS (
     SELECT x.provider, x.family, x.asset_row_id, x.native_id, x.observed_at
     FROM assets_changes x
     WHERE x.cloud_account_id = :account AND x.kind = 'scope_removed' AND x.region = :'region'
       AND x.scope_revision = :removal_revision)
   SELECT e.native_id, c.id IS NOT NULL AS returned, c.evidence,
          c.previous_observed_at = e.observed_at AS bound_to_removal
   FROM exits e
   LEFT JOIN assets_changes c
     ON c.provider = e.provider AND c.family = e.family AND c.asset_row_id = e.asset_row_id
    AND c.kind = 'reappeared' AND c.round_id = :round
   ORDER BY e.native_id;
   ```

   If the re-add round is a recovery after a disabled window, returned
   rows read `evidence = sweep` with `bound_to_removal` NULL: a recovery
   publish pairs nothing and no exit binds across a gap.
6. **Baseline** (expect `first_seen = 0` on every unit: its baseline run,
   the first successful sync after upgrade or after a region re-add,
   records no entries):

   ```sql
   SELECT u.resource_type, u.location, u.change_baseline_run_id AS baseline_run,
          count(c.id) FILTER (WHERE c.kind = 'first_seen') AS first_seen
   FROM assets_sync_units u
   LEFT JOIN assets_changes c ON c.run_id = u.change_baseline_run_id
   WHERE u.cloud_account_id = :account
   GROUP BY u.resource_type, u.location, u.change_baseline_run_id
   ORDER BY u.resource_type, u.location;
   ```

7. **Per-unit coverage start and gaps**:

   ```sql
   SELECT u.cloud_account_id AS account, u.resource_type, u.location,
          u.change_baseline_at AS coverage_start,
          u.change_gap_started_at AS open_gap_since,
          u.change_gap_ended_at AS last_gap_end,
          a.deleted_at IS NOT NULL AS account_deleted
   FROM assets_sync_units u JOIN cloud_accounts a ON a.id = u.cloud_account_id
   ORDER BY 1, 2, 3;
   ```

   `coverage_start` is set only by a successful enabled sweep and is NULL
   again after a reset (region removal, disabled cascade). A gap is open
   while `open_gap_since IS NOT NULL`; it may outlive re-enablement: it
   stays open after the switch is back on until that unit's next
   successful enabled sweep (then `last_gap_end` is that sweep's time or a
   later retained exit and `open_gap_since` NULL), and indefinitely for
   units of a deleted account. `open_gap_since` and `last_gap_end` are
   independent: when both are set, `last_gap_end` closed an earlier gap.
   Record coverage start and gaps per unit, apart from the deployment
   date.
8. **Retention**, with positive `R = assets.change_retention_days`
   (`:days`; `0` disables pruning and there is nothing to check). The
   prune deletes `recorded_at < clock_timestamp() − R` at each batch, so
   its cutoff is never earlier than a database time read before the job
   starts. On a quiescent database (no sync, cascade or other prune
   running), capture that conservative cutoff in the psql session
   immediately before the job runs (before invoking it on a fixture, or
   shortly before the `30 3 * * *` entry on Dev):

   ```sql
   SELECT clock_timestamp() - make_interval(days => :days) AS prune_cutoff \gset
   ```

   After `assets.changes.prune.completed` is logged, in the same session
   (expect `older_than_cutoff = 0`):

   ```sql
   SELECT count(*) AS older_than_cutoff, min(recorded_at) AS oldest,
          :'prune_cutoff'::timestamptz AS prune_cutoff
   FROM assets_changes
   WHERE recorded_at < :'prune_cutoff'::timestamptz;
   ```

   Rows between the captured cutoff and the job's own batch cutoffs may
   legitimately remain. Never flag a boundary row from the completion log
   timestamp alone: it is host time taken after the last batch, so the log
   time minus R is later than every batch cutoff and on a different clock.

Fixture evidence (PostgreSQL 17 at head 28, re-run on 2026-12-29 after the
psql-variable rewrite: the Task 8 cascade fixture with the real AWS engine,
account service and change recorder; one AWS account with regions
`us-east-1`/`us-west-2`, four units each; every query run verbatim by
`psql -f` with `-v` variables). Round 1 (first sync, `i-a`, `i-b`,
`i-gone`; `i-w`, `i-w2`): query 1 returned `1`, query 2 all zeros, query 6
`first_seen = 0` on all eight units. Round 10 (`i-gone` and `i-w2` gone):
query 2 returned `items_softdeleted 1, missing_sweep 1` on both instance
units, zeros elsewhere. Round 19 (zero change): query 3 returned `0`.
Removing `us-east-1`: the former query 4 (before it was joined by family,
row ID and deletion time; historical output, not re-run) returned
`exits 2, tombstoned 2, scope_revision 2, account_revision 2`. Re-adding it with `i-a`, `i-gone`
and `i-new` in `us-east-1` and `i-w2` back in `us-west-2` (round 28):
query 2 returned `reappeared 2` (`us-east-1`) and `1` (`us-west-2`) and no
`first_seen`; query 5 returned exactly `i-a | t | local_scope | t` and
`i-b | f | |`, leaving out `i-gone` (absent before the removal) and
`i-w2` (other region); query 6 showed the re-added region's units on
round 28 baseline runs (29–32), `first_seen = 0`. A disabled round
(round 37, `i-w2` gone again): query 2 returned `items_softdeleted 1,
missing_sweep 0` on `us-west-2/instance`, the qualified case of the
count rule; query 7 showed all eight units with `open_gap_since` set and
`last_gap_end` NULL, and after the next enabled round `open_gap_since`
NULL and `last_gap_end` set, `coverage_start` unchanged. With round 10's
two rows aged 40 days and one round 28 row aged 29 days, query 8a captured
`prune_cutoff = 2026-11-29 16:11:15.807812+00`, `Prune(R = 30)` deleted 2
rows, query 8b returned `older_than_cutoff 0`, and query 2 on round 10 then
showed `items_softdeleted 1, missing_sweep 0` (rows pruned, runs kept).
These are fixture outputs only; Dev acceptance (one region removal and
re-add, one disabled-switch window, on a real provider) is recorded
separately.

## History reads

Phase 2 PR 1 acceptance for the Changes section, the History tab, run
focus and the subnet surface. Rules: [reads](../architecture/inventory.md#reads)
and [workspace state](../workspace-tabs.md). Run on Dev against real
providers after the change-record checks above have produced rows (a first
sync, a sync with real changes, one region removal and re-add, one
disabled-switch window). Record the results in an acceptance record,
separately from CI and fixture evidence, which never substitute for it.
Create each test user with `assets:resource:read` (and `assets:sync:read`
only where stated) and the stated data policy, and compare every visible
row with the operator SQL above or the admin's view.

1. **Region-limited reader.** Give a user a `resource_read` policy on one
   account, family `instance`, one enabled region, without
   `assets:sync:read`. Open **Inventory > Changes**. Expect: only changes of
   instances of that account and region, judged by the instances' current
   rows; no VPC, subnet, firewall or database rows (the family filter offers
   only Instances); no rows of deleted instances, also with a 31-day
   window; no Run column links. An instance detail of another region (and
   `GET /api/v1/assets/instances/<key>/changes` for it) returns not found
   (`40401`), identical to a nonexistent key; a malformed key is `40002`.
2. **Whole-account reader with focused run links and coverage.** Give a
   user an unconditional read of all four families on one account and both
   `assets:sync:read` and `assets:resource:read`. Expect: deleted assets'
   changes are listed with a "Deleted" tag and still link to the detail;
   sync rows show a Run link. Open a Run link on a run that is not on Sync
   Runs page one: Sync Runs opens on that run's page with the "Round #id"
   chip, the run highlighted as "Linked run" and scrolled into view, and
   changing a filter, the page or the size removes `focus_run` from the URL.
   The History tab of an asset shows the coverage lines (coverage start,
   any gap lines, the caveat) and the oldest retained entry. The same user
   without `assets:sync:read` sees no Run links and the History tab reads
   "Coverage details need sync history access". A Run link to a run pruned
   by run retention reads "This run is not available" on page one.
3. **Deleted account.** As admin, note an account's changes in Changes,
   then delete the account. Expect: its rows (including `account_deleted`
   exits) disappear from Changes for every user, admin included; its assets'
   timelines return not found; the kind and source filters never offer
   `account_deleted` or `account_delete`.
4. **Tag change after the change happened.** Give a user an instance policy
   with tag condition `env=prod` on one account. Pick an instance without
   that tag that has recorded changes. Expect: neither its changes nor its
   History tab are visible. Add the tag in the cloud and sync: its earlier
   changes (from before the tag) now appear in Changes and the History tab.
   Remove the tag and sync again: they disappear again.
5. **Kill switch off.** Set `assets.change_records_enabled: false`,
   restart, and open Changes and a History tab before any sync. Expect:
   "Recording is disabled" shown once in the facts above the table, after
   the unchanged "Recording begins with eligible writes …" line, and no
   gap line in the coverage yet (switching off opens no gap by itself). Sync
   once: the asset's History tab shows "Open gap since <time>" for its unit,
   and no new rows were recorded. Set it back to `true`, restart and sync:
   the open gap line is replaced by "Previous gap ended <time>; entries
   before this may be incomplete".
6. **Fresh-install date wording.** On a fresh install (all migrations
   applied in one `migrate`), open Changes. Expect: "Change-record schema
   installed on <YYYY-MM-DD> (database server time)", the date of that
   migrate, followed by "Recording begins with eligible writes — sync
   publishes and account cascades — of a release containing it; see the
   release record for this environment's deployment date". Nothing on the
   page presents the date as the start of recording or as "history since".
   Before the first sync the list is empty ("No recorded changes match these
   filters in this window"). After the first sync (a baseline, which records
   no `first_seen` rows) an admin's History tab shows "Coverage start:
   <time>" and "No recorded changes since <time>".
7. **Subnet parent states.** Open subnet details from a VPC detail's
   subnet links and from Search: the URL is `/assets/subnets/<key>`, the
   Network tab stays highlighted, and Back returns to the search when opened
   from it. Expect a "Parent network" link to the VPC when the parent is a
   live, readable VPC of the same provider, account and (AWS, Aliyun)
   region. Expect the single text "Parent network unavailable", with no
   link and no reason, for each of: a deleted subnet opened with
   **Include deleted** by a whole-account reader after its VPC was deleted
   with it, a GCP Shared VPC subnet whose host network is in another project
   (not collected by this account), and any other subnet whose parent is not
   collected. `GET /api/v1/assets/subnets?include_deleted=true` lists
   orphaned subnets; a hidden and a nonexistent subnet key both return
   `40401`.

## Overview and Inventory restructure

Phase 2 PR 2 acceptance for the Overview page, the Inventory sections, the
network type switch and the legacy redirects. Rules:
[overview](../architecture/inventory.md#overview),
[application shell](../architecture/platform.md#application-shell) and
[workspace state](../workspace-tabs.md). Run on Dev after `optimus seed`,
with the embedded server (`make build`, then `bin/optimus`), against real
providers. Record each result with its expected outcome in an acceptance
record, separately from CI and fixture evidence (the Vitest menu matrix and
synthetic header geometry), which never substitute for it.

1. **Seven-role matrix, both languages.** Create one role and user per
   permission combination: none; `assets:account:read` only;
   `assets:resource:read` only; `assets:sync:read` only; sync + resource;
   account + sync without resource; all three. Give the resource roles an
   all-account read policy. Sign in as each in en-US and zh-CN. Expect:
   the sidebar shows Overview, Inventory and Sync Center in that order where
   readable (Overview and Inventory need resource read; Sync Center needs
   any readable section), with translated labels; users without `assets:resource:read`
   get the 404 page at `/assets/overview` and `/assets/inventory` and send
   no asset request (Network tab: browser devtools); Inventory shows the
   five tabs Search, Compute, Network, Databases, Changes and lands on
   Compute; Sync Center keeps its tabs and 403 rule.
2. **Overview with resource read only.** As a user holding only
   `assets:resource:read` and an all-account read policy, open
   `/assets/overview`. Expect: no sync card and no Rounds complete KPI; no
   Run column in Recent changes; each family × provider count equals the
   total of the matching list opened from that cell; Accounts in your data
   scope counts only accounts covered by a read policy (add an
   `account_action` `operate` policy on another account: the number does
   not change). With `assets.change_records_enabled: false`, "Recording is
   disabled" appears beside Recent changes for this user too. Add
   `assets:sync:read`: the sync card names "N accounts you read whole", the
   KPI shows `complete / N`, and sync items show a Run link that opens the
   focused run.
3. **Conditional reader.** Give a user a `resource_read` policy on one
   account, families `instance` and `network`, with one region. Expect:
   Firewalls and Databases cells read "Outside your data scope" without a
   link; an in-scope family with no rows reads 0 and links to its list; the
   region breakdown lists only that region (plus "Global" only for global
   rows); with `assets:sync:read` the sync card reads "No account is in your
   whole-account scope" and no Rounds complete KPI is shown.
4. **Provider narrowing.** Pick a provider in the selector. Expect: the URL
   gains `?provider=<p>` without a new history entry, every tile (accounts,
   grid columns, regions, sync card, recent changes, tag gaps) narrows to
   it, and "All providers" removes the key. Open
   `/assets/overview?provider=azure`: the key is removed and the page shows
   all providers; `GET /api/v1/assets/overview?provider=azure` and
   `?provider=` return `40002`. Click a count cell: the list opens on its
   canonical path with the provider filter applied, the URL no longer shows
   `overview_provider`, and Back returns to the Overview without re-applying
   it. Open the same cell in a new tab: the list opens narrowed too.
5. **Firewall-only network landing.** Give a user a read policy on family
   `firewall` only and open `/assets/inventory/network`. Expect: it lands on
   `/assets/inventory/network/firewalls` with no VPC or subnet request; VPCs
   and Subnets read "scope does not include this resource type". A user
   without any read grant lands on VPCs with the "no asset scope" notice and
   no list request. Set a VPCs filter and page 2, switch to Subnets and
   back: the VPCs filter and page are restored and Subnets starts clean.
6. **Legacy bookmarks.** Open each of `/assets/inventory/instances`,
   `/assets/instances`, `/assets/inventory/vpcs`, `/assets/vpcs`,
   `/assets/inventory/firewalls`, `/assets/firewalls`,
   `/assets/security-groups` and `/assets/databases` with `?provider=aws#x`.
   Expect: the address becomes the new path with `?provider=aws#x` kept,
   Back skips the legacy URL, and a user without `assets:resource:read`
   gets the forbidden page with no request. Detail pages highlight Compute,
   Network or Databases, and their Back goes to the new list paths. The
   dashboard Instances and Databases nodes open the Overview.
7. **Direct reload on the embedded server.** Reload each of
   `/assets/overview`, `/assets/inventory`, `/assets/inventory/search`,
   `/assets/inventory/compute`, `/assets/inventory/network`,
   `/assets/inventory/network/{vpcs,subnets,firewalls}`,
   `/assets/inventory/databases` and `/assets/inventory/changes`. Expect: each
   serves the SPA and renders its page; `/assets/inventory/network/eips`
   returns 404 from the server.
8. **Header tabs in a real browser.** At viewport widths of 800, 1000 and
   1440 px, in en-US and zh-CN, on an Inventory section: toggle the sidebar,
   resize the window, switch the language, expand the search box (where it
   is collapsed) and change the Network type. After each step, once the
   layout has settled, expect the active tab to lie fully inside the tab
   strip, and `document.elementFromPoint` at the tab's centre to return that
   tab's link before it is clicked. Then scroll the strip manually: it
   stays where it was put until the next layout change.
9. **Seed on an upgraded database.** On a copy of a database seeded by
   v0.1.6, run `optimus seed`. Expect: Overview is added first under Assets
   (Overview 1, Inventory 2, Sync Center 3), every existing menu ID and
   grant is unchanged, and a second run changes nothing. On another copy,
   insert a custom menu row with code `assets.overview` and a different path
   (or a soft-deleted row with that code), then run seed. Expect: it fails
   with `assets overview menu collision: reconcile reserved menu codes
   before seeding`, and the menus and grants are unchanged.

## Relationships

Phase 2 PR 3 acceptance for the Related card and the relation drill-downs.
Rules: [relationships](../architecture/inventory.md#relationships) and
[workspace state](../workspace-tabs.md). Run on Dev with the embedded server
against real AWS, Aliyun and GCP accounts. Record each result with its
expected outcome in an acceptance record, separately from CI and fixture
evidence (dbtests, perf models and Vitest), which never substitute for it.

1. **Drained-writer upgrade.** On a copy of a populated head-28 database,
   stop every `optimus` process, run `migrate`, then start the new binary.
   Expect: Goose head 29, 41 tables, the existing rows unchanged, and the new
   reference columns `NULL`. On the copy, `optimus migrate -config <file>
   -dir down` (one step, to 28) removes the added columns, constraints and
   indexes, and `-dir up` returns to 29.
2. **Before the first sweep.** Open an instance and a database detail
   before their units sync again. Expect: only groups backed by a supported
   nullable reference read "Not collected yet — available after the next
   sync": the instance firewall group (AWS, Aliyun), the database VPC group
   (AWS, Aliyun, GCP), the database subnet group (AWS, Aliyun) and the
   database firewall group (AWS only). A VPC's Databases group reads "At
   least N (some rows not collected yet)" while some databases it could
   match are still uncollected (AWS, Aliyun: in its account and region;
   GCP: anywhere in its account, since Cloud SQL networks are global). Run
   one sync of the account. Expect: exactly those groups are populated or
   read "None". The permanent provider exceptions never change with a
   sync: the Aliyun database firewall group reads "Not collected by
   Optimus", and the GCP database subnet and firewall groups read "Not
   applicable to this provider".
3. **Instance neighbours, each provider.** For a real AWS, Aliyun and GCP
   instance, open its detail. Expect: the VPC, subnet and security groups
   (GCP: the firewalls whose declared targets include the instance, and the
   service-account firewalls on its network as a separate "not evaluated"
   group) match the provider console, each linking to its detail. Every link
   opens the right detail, and that detail's Related card lists the instance
   back (VPC Instances, subnet Instances, firewall Instances). When the
   reverse group has more than 20 members the instance may be beyond the
   first 20: open "N more" and find it in the filtered list instead. A GCP
   firewall that targets service accounts is the exception: its Instances
   group reads "Targets service accounts (not evaluated)" and lists no
   instances, because Optimus does not evaluate service-account membership.
   On a GCP instance with more than 20 firewalls in a group, its "N more"
   opens the firewall list with the banner and that group's own line below
   it (declared targets, or service accounts "not evaluated"); the two
   groups never show the same text.
4. **RDS instance (AWS).** Open an RDS database in a DB subnet group with
   security groups. Expect: its VPC, every subnet of the subnet group and
   every VPC security group appear. The subnet and security-group details
   list the database under Databases.
5. **Multi-zone Aliyun RDS.** Open an Aliyun RDS instance whose `VSwitchId`
   lists several vSwitches. Expect: each vSwitch appears once under Subnet,
   and the firewall group reads "Not collected by Optimus".
6. **Cloud SQL private IP on a Shared VPC.** Open a Cloud SQL instance with a
   private IP on a Shared VPC host network, first as a whole-account reader
   of the service project, then as a conditional reader holding two
   separate grants on the service project only: a `resource_read` grant on
   `database` with a region or tag condition, and an unconditional
   `resource_read` grant on `network`. Expect: the host network belongs to another
   project's account, so VPC is a placeholder ("Not visible or not
   collected"). The whole-account reader sees the full
   `projects/<host>/global/networks/<name>` reference; the conditional
   reader sees the reference
   without `projects/<id>/` (`global/networks/<name>`) and never the host
   project ID. Subnet reads "Not applicable to this provider" for both
   readers. Firewall reads "Not applicable to this provider" for the
   whole-account reader and "Outside your data scope" for the conditional
   reader, because it holds no grant on the firewall family.
7. **Instance reader without `network`.** Give a user a read policy on
   `instance` only and open an instance. Expect: VPC and Subnet read
   "Outside your data scope" without any reference, the firewall group also
   reads "Outside your data scope", and `GET …/vpcs/<key>/related` returns
   the same `40401` as a nonexistent VPC.
8. **Hidden equals absent.** Use two accounts A and B. Give a reader
   `instance` read on A and `firewall` read on B only (no `firewall` on A),
   then open an A instance whose security group lives in A. Expect: the
   group reads "Not visible or not collected" with the
   security-group ID, and the response item (browser devtools) is exactly
   `{"visible":false,"ref":"sg-…"}`, with no name, region or status.
9. **"N more".** Open a VPC (or a firewall) with more than 20 instances.
   Expect: 20 instances by name and "N more". Clicking it opens the
   instance list with the banner "Showing Instances related to <key>" and a
   total equal to the group's total; Back returns to the VPC. Open the same
   link in a new tab: the same exact list loads. Add a region filter: it
   combines with the relation. "Clear relation" removes the banner without
   a new history entry and keeps the region filter.
10. **Stale or edited drill-down URLs.** Edit the URL to
    `relation=R1.rev` on the firewall list, or to `relation=` only. Expect:
    the pair is removed by replace and the unfiltered list loads. Delete or
    hide the source after opening a drill-down, then reload. Expect: an
    empty list, not an error.

## Schema 00030

Phase 2 PR 4 acceptance for the shared edge value lists and the
deduplicated round plans. Rules: [rounds, fencing and
expiry](../architecture/inventory.md#synchronization) and the
[upgrade](../operations/recovery.md#upgrade-a-release). There is no
user-visible change to check. Record each result with its expected outcome
in an acceptance record, separately from CI and fixture evidence (dbtests
and the perf models), which never substitute for it.

1. **Drained upgrade of a populated copy.** On a copy of a populated
   head-29 database, keep the compared rounds stable. Pause scheduling
   for the whole check, on both starts (before and after the upgrade):
   set `assets.sync_startup_delay` longer than the check, so neither the
   sync cron nor the daily 03:00 UTC run prune starts, or keep the whole
   check clear of 03:00 UTC with `assets.sync_cron` set to a schedule that
   cannot fire during it (for example `0 0 1 1 *`); changing
   `assets.sync_cron` alone leaves the prune job active. Trigger no
   **Sync now**. Then wait until no round is open and no run is running:
   `SELECT count(*) FROM assets_sync_runs WHERE status = 'running' OR
   (resource_type = 'planning' AND parent_run_id IS NULL AND
   round_version IS NOT NULL AND closed_at IS NULL)` returns 0. (Terminal
   legacy planning rows keep a NULL `closed_at` forever and are not
   counted; running children of closed heads are.) An open
   round can expire during the upgrade and legitimately change the saved
   summary; that case is item 2. Save the Sync Center rounds list (first
   page, and the summary) and the detail of one recent closed round, well
   inside the retention period. Stop every `optimus` process, time
   `migrate`, then start the complete new binary with the same paused
   scheduling (the same startup delay, or the same cron outside 03:00 UTC). Expect: Goose head 30, 42 tables, the migration within the
   published window, and the rounds list, summary and the same round's
   detail identical to the saved ones (states, counts, unit rows and
   order; only `as_of` differs). `assets_sync_plans` holds one row per
   distinct pre-upgrade plan, and no planning head keeps `planned_units`.
   Restore the schedule afterwards.
2. **An open round at upgrade time.** Stop the processes while a round is
   still running (its head open), then upgrade and restart. Expect: the
   round closes after restart (`expired` once its expiry passes, through
   the reaper) and reads as closed with its stored counts; no error in the
   server log.
3. **Down without edge data.** On a copy with no `network_edge` or `route`
   run, unit or plan element and no `eip`, `nat_gateway` or `route_table`
   change row, run `optimus migrate -config <file> -dir down` (one step, to
   29). Expect: it succeeds, every head carries its plan inline again,
   `assets_sync_plans` is gone (41 tables), and `-dir up` returns to 30
   with the same rounds list.
4. **Plan reuse.** On Dev at head 30, keep one account's settings
   (scope, regions) unchanged and run **Sync now** on it until its
   planning head succeeds. Note the head's `id` and `plan_id`. Then start
   a second round of the same account (**Sync now** again, or the next
   cron round) and wait until that planning head succeeds as well. Read
   both heads' units with
   `SELECT h.id, h.plan_id, p.units FROM assets_sync_runs h JOIN
   assets_sync_plans p ON p.id = h.plan_id WHERE h.id IN (<first>,
   <second>)`. Expect: both rows return identical canonical units, the
   first head still references its plan (its reference was retained, not
   pruned), and the two `plan_id` values are equal. Compare the two plan
   IDs directly, never a global plan count, which unrelated cron rounds
   and pruning change. If the units differ (for example because the GCP
   zone catalog changed between the attempts), the check is inconclusive,
   not failed: a new plan row is then expected; repeat with two attempts
   whose units match.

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
