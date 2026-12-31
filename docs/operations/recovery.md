# Upgrade, backup and recovery

A usable recovery set is the PostgreSQL backup **plus** its matching vault key, application version and configuration. Losing the vault key makes stored credentials unrecoverable. Test restoration on an isolated database before relying on a backup.

## Upgrade a release

Every published release upgrades the previous one in place:

1. Back up the database and keep the matching vault key and configuration.
2. Before migrating, when the target release adds sync rounds, change
   records, relation references or edge-round preparation (migrations
   00027, 00028, 00029 and 00030, see items 8–11): stop every old
   binary or container (with Compose `docker compose stop optimus`, never
   `down -v`) and check that
   `assets.sync_run_retention_days` × 24h exceeds 2 × `assets.sync_timeout`
   (see [configuration](configuration.md#inventory-sync)). Nothing old may
   keep writing while the new version migrates and starts.
3. Switch to the new version: set `OPTIMUS_VERSION` and run `docker compose pull`, or replace the binary.
4. Run `migrate`, then `seed`. Compose does both on `docker compose up -d --no-build`; for the binary run `optimus migrate -config <file> -dir up` and `optimus seed -config <file>`.
5. Start the server and check sign-in and `GET /api/v1/health`.
6. Upgrading to the first release with asset data permissions: seed never adds
   data policies to an existing installation, so the admin sees no asset data
   until they exist. Before upgrading, verify the admin user still holds the
   `admin` role (seed does not repair the binding). After upgrading, create two
   policies for the `admin` role under `/system/data-policies` by hand:
   `resource_read` for all accounts with all four families (instance, network,
   firewall, database), and `account_action` for all accounts with action
   `manage`. Follow the
   [production upgrade checklist](../testing/inventory.md#production-upgrade-to-data-permissions).
7. Upgrading to the first release with asset tag evidence (migration 00026):
   existing data policies whose tag conditions cover databases start matching
   Aliyun RDS rows only after the first successful sync that reads their tags.
   Add the read-only RAM action `rds:ListTagResources` to each Aliyun key's
   policy (see the [inventory checklist](../testing/inventory.md)); without
   it database units keep syncing, their tags stay "not yet observed" and the
   server logs `assets.sync.unit.tags_unavailable` once per unit.
8. Upgrading to the first release with sync rounds (migration 00027):
   - Item 2 applies: every old writer is stopped and the retention check
     passes before migration. A pre-1B writer still running anywhere cannot
     be fenced and could overwrite newer snapshots; with the retention check
     failing the new server refuses to start after migrating.
   - Sync fences initialise from each unit's existing `last_seen_at`. A host
     clock ahead of the database clock can delay a unit's first round until
     database time catches up; the stalled attempt is recorded as a failed run
     with `43101`.
   - Rounds that predate the upgrade read "Unknown (recorded before rounds)"
     on the dashboard until each account completes its first round.
   - Cloud Accounts and Sync Runs moved under Sync Center
     (`/assets/sync/accounts`, `/assets/sync/rounds`, `/assets/sync/runs`);
     the old URLs redirect. Re-run `seed` so the Sync Center menu row exists.
   - Retention keeps each account's latest round outcome however old it
     is, so an account whose last round failed keeps showing that failure
     until a new round is admitted.
   - Verify with the [round, fence and reaper checks](../testing/inventory.md#sync-center-rounds-fences-and-reaper).
9. Upgrading to the first release with change records (migration 00028):
   - Item 2 applies to every writer older than 00028, PR 1 (00027) builds
     included: a pre-00028 writer still running anywhere records neither
     change records nor gaps, so its publishes and cascades leave silent
     holes in history.
   - Change history of a unit is covered from its first successful sync
     with recording enabled after the upgrade
     (`assets_sync_units.change_baseline_at`, the coverage start; a region
     removal or a disabled cascade resets it and the next such sync sets it
     again). Existing units start in baseline mode, so there is no
     `first_seen` flood, while real updates and disappearances since the
     last pre-upgrade sync are recorded. Coverage is not a promise of
     uninterrupted entries; see
     [history coverage](../architecture/inventory.md#change-records).
   - Record the deployment date per environment in the release record;
     the coverage start and the gap fields are read from
     `assets_sync_units`. The gap fields are independent:
     `change_gap_started_at` is the start of the currently open gap and
     `change_gap_ended_at` the end of the last completed one, so when both
     are set they belong to different gaps, and a completed gap's start is
     not kept.
   - Setting `assets.change_records_enabled: false` opens a gap on each
     unit at its first sync or cascade while disabled
     (`change_gap_started_at`), which stays open until that unit's next
     successful sync with recording enabled; that sync sets
     `change_gap_ended_at` and clears the start. Pruning follows
     `assets.change_retention_days` (default 180): a positive value is a
     nominal horizon on `recorded_at`, enforced by the daily job, not a
     statement of how much history exists; `0` disables pruning (no
     cutoff).
   - There is no read UI until Phase 2. Verify with the
     [change-record checks](../testing/inventory.md#change-records).
10. Upgrading to the first release with relation references (migration
    00029, schema head 29):
    - This is a drained-writer upgrade: stop every `optimus` process (API,
      workers and any account editor), run `migrate`, then start the new
      binary. An older writer still running would keep publishing rows
      without the new columns.
    - The new columns start `NULL`, so groups backed by a supported
      reference read "Not collected yet" in the Related card (and reverse
      groups that depend on them read "At least N") until the unit's next
      successful sweep. Groups the provider does not collect (Aliyun
      database firewalls) or does not have (GCP database subnets and
      firewalls) keep their fixed capability text after any sweep.
    - There is no IAM or RAM change: the references come from responses the
      collectors already receive.
    - 00029 Down is allowed: it drops the added columns, constraints and
      indexes.
    - The next release-preparation PR copies this instruction into its
      `docs/releases/vX.Y.Z.md` ([releases](../development/releases.md)).
      Verify with the
      [relationship checks](../testing/inventory.md#relationships).
11. Upgrading to the first release with edge-round preparation (migration
    00030, schema head 30):
    - This is a drained-writer upgrade: stop every `optimus` process (API,
      workers and any account editor), run `migrate`, then start the
      **complete** new binary. The migration moves every stored round plan
      into the deduplicated `assets_sync_plans` table. An older binary
      reads only inline plans, so it would refuse admission to, and fail
      to close, every round head the backfill converted, and the value-list
      swaps hold exclusive locks on the run and change tables until commit.
    - Plan a maintenance window. On the measured host (4 CPU / 6 GiB,
      PostgreSQL 17 defaults, 90 days of 20 accounts at 15-minute rounds:
      4.4 M sync runs and 1.1 M change records) the whole migration took
      13.63 s in one warm sample of the final 00030 (including the
      covering live-heads index), the value-list swaps alone 1.25 s. One
      sample cannot show run-to-run variation, so that is a lower bound: allow a drained window of **at least 20 s** there
      and scale it with the size of `assets_sync_runs`
      ([measurements](../architecture/inventory.md#phase-2-pr-4-measurements)).
      Sizing the window for each installation is an operator release item.
    - There is no user-visible change and no IAM or RAM change. Rounds that
      were open at the stop are closed by the reaper after restart.
    - 00030 Down is refused with `populated edge schema: restore from
      backup` once any `network_edge` or `route` run or unit row, effective
      plan element of those types, or `eip`, `nat_gateway` or
      `route_table` change row exists. Without such rows it re-inlines
      every plan and restores the previous definitions. The rollback for a
      populated system is the pre-upgrade backup.
    - The next release-preparation PR copies this instruction into its
      `docs/releases/vX.Y.Z.md` ([releases](../development/releases.md)).
      Verify with the
      [schema 00030 checks](../testing/inventory.md#schema-00030).

`seed` is idempotent: it adds new built-in menus and permissions and grants them to built-in roles. Custom roles keep their existing grants but must be granted new permissions explicitly (for example `k8s:storage:read`, `docker:environment:read`, `docker:environment:write`, `docker:compose:read`, `docker:compose:write`, `docker:compose:deploy`,
`credentials:git_repo:read`, `credentials:git_repo:write`,
`credentials:git_repo:delete`).

| Releases | Schema head |
| --- | --- |
| v0.1.0–v0.1.2 | 00019 |
| v0.1.3 | 00020 |
| v0.1.4–v0.1.5 | 00021 |
| v0.1.6 | 00023 |
| unreleased (after v0.1.6) | 00030 |

Keep the Compose project name and volumes stable across upgrades. Never use `docker compose down -v` to upgrade, recover or rotate passwords: it deletes the database.

## Rollback

Goose Down migrations drop tables and data; they are not a rollback mechanism. Migration 00020 Down also refuses to run while GKE bindings exist. To roll back, restore a tested backup together with the matching application version, configuration and vault key. Do not run a different version's migrations against a restored database without checking compatibility.

## Secrets and passwords

- **Vault key:** generate once per database with `optimus vault-keygen`. Replacing it does not re-encrypt existing values.
- **Vault key file:** to use `OPTIMUS_VAULT_MASTER_KEY_FILE`, set `vault.master_key: ""` in the YAML and unset `OPTIMUS_VAULT_MASTER_KEY`. An inline key takes precedence over the file; an empty environment variable alone falls back to the YAML's development key.
- **Database password:** an initialized PostgreSQL volume keeps its original password even if `.env` changes. Rotate it with PostgreSQL administration and update every DSN.
- **Administrator password:** `seed` prints a new administrator password once and never resets an existing one. If it is lost, reset it in the database.
