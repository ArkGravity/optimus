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
