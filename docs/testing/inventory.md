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
2. Rerun seed. Expect one menu each for Cloud Accounts, VPCs, Firewalls,
   Instances, Databases and Sync Runs, no duplicates, and unchanged grants.
   Legacy URLs `/assets/cloud-accounts`, `/assets/firewalls` and
   `/assets/security-groups` forward to `/assets/inventory/*`.
3. Permissions are `credentials:cloud_key:*`,
   `assets:account:read|write|delete`, `assets:resource:read` and
   `assets:sync:read`. Unauthenticated requests return 401, missing permissions
   403 and authorized reads 200. Provider filters do not authorize rows.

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
      "rds:DescribeDBInstanceNetInfo"
    ],
    "Resource": "*"
  }]
}
```

NIC enrichment needs
[ecs:DescribeNetworkInterfaces](https://next.api.alibabacloud.com/document/Ecs/2014-05-26/DescribeNetworkInterfaces);
database detail uses
[rds:DescribeDBInstanceNetInfo](https://www.alibabacloud.com/help/en/rds/developer-reference/api-rds-2014-08-15-describedbinstancenetinfo).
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
2. Create Cloud Accounts at `/assets/inventory/accounts` with explicitly
   selected regions (never all regions). For GCP, also test a target project
   distinct from the home project. Provider, cloud key and target project are
   immutable; use a new account for a different binding.
3. Click **Sync now**. The request returns immediately; the worker plans and
   runs the units. At `/assets/inventory/sync-runs` expect a successful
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
   expect `43001`. Delete the account (the response reports the cascaded
   soft-delete count; sync history remains), then retry the key deletion: it
   succeeds and records the shared audit event.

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
