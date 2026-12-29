# Assets Phase 2: history reads, overview, one-hop relationships, network edge families, host lookup

Status: **Draft for review** · Date: 2026-12-29 · Revision 1 ·
Implementation base: `main` `0364977` (PR #48, Phase 1B fully merged), branch
`feature/assets-phase-2` · Schema head 00028 (41 tables incl. Goose) ·
Roadmap: `docs/superpowers/specs/2026-12-23-asset-management-roadmap.md`
(row 2, Target menu) · Format model: the Phase 1B spec at
`113bccf:docs/superpowers/specs/2026-12-25-assets-phase-1b-design.md`.

## Intent

Turn the trustworthy, scoped snapshot that Phases 0–1B built into something an
operator can navigate and question. An operator should be able to open
`/assets/overview` and see, only for what their data scope covers, how many
assets exist per provider, family and region, whether the last rounds were
complete, what changed recently and where tag evidence is missing; open an
instance and see its VPC, subnet, firewalls and EIPs one click away; open a
change list and see what appeared, changed or disappeared, with an honest
statement of how complete that history is; see the public addresses, NAT
gateways and routes of each network; and, from a Docker host or a Kubernetes
node, jump to the cloud instance behind it. Nothing in this phase may widen
what a caller can read, write to a cloud, or present a partial history as a
complete one.

## Delivery: seven pull requests (ruled)

Each PR merges to `main` on its own, is shippable alone, carries its own
measurements, architecture and checklist updates, release checks for its
migration (if any) and its i18n keys. PRs 4–6 are recommended to ship in one
release (see [Rollout](#rollout-and-upgrade)), but each is safe alone.

| PR | Scope | Migration | Depends on | Ends with |
|---|---|---|---|---|
| **PR 1 — History reads** | Change list API and Inventory › Changes section; per-asset timeline API and History tab on every detail page; coverage facts | none | — | Change-read measurements at the 180-day volume model; architecture "Change records" read section; checklist |
| **PR 2 — Overview and Inventory restructure** | `GET /assets/overview`, `/assets/overview` page (first Assets child); Inventory sections `search \| compute \| network \| databases \| changes`, network type switch (`vpcs`, `firewalls`), redirects | none (seed only) | PR 1 (recent changes tile) | Overview measurements; menu matrix gate; `menu-contract.json`; workspace-tabs doc |
| **PR 3 — One-hop relationships (existing families)** | Reference columns on instance and database tables, collectors and publishers filling them, relationship capability table, `GET …/:asset_key/related` for instance, VPC, firewall, database; Related panels | **00029** | PR 2 (network switch routes) | Related-read measurements; head-29 release checks |
| **PR 4 — Network edge families: schema and AWS** | Unit matrix and CHECK widening for all providers; AWS EIPs, NAT gateways, route tables (collect, publish, fence, rounds, change capture, cascades, search, tags, lists, details, related) | **00030** | PR 3 | Publish/capture overhead for the new unit; rounds storage re-measure; head-30 release checks |
| **PR 5 — Network edge families: Aliyun** | Aliyun EIPs, NAT gateways, route tables | **00031** | PR 4 | SDK recording fixtures; head-31 release checks |
| **PR 6 — Network edge families: GCP** | GCP static external addresses, Cloud NAT, network route tables | **00032** | PR 4 | SDK recording fixtures; head-32 release checks |
| **PR 7 — Host lookup** | `assets.Consumer.MatchInstances` with purpose; Docker Hosts and Kubernetes Nodes "Cloud instance" columns and detail rows | none | PR 3 (Consumer shape); best after PR 4 | Batch lookup measurements; docker/kubernetes architecture updates |

**Why this order.** History reads need nothing new in the schema and have
been accumulating since 00028, so they ship first and start paying back the
1B investment. The overview depends only on existing reads plus the change
read. Relationships on existing families decide the reference-column pattern,
the capability table and the `related` contract that PR 4–6 reuse, so they
come before new families. New families split per provider because each
provider needs its own collectors, SDK fixtures and IAM documentation; 00030
widens the shared CHECK constraints once for all three providers so 00031 and
00032 only add tables. Host lookup is last because it touches the Docker and
Kubernetes modules and benefits from EIP public addresses being collected.

**Migration numbering is fixed here.** No PR may reorder its migration
number; if PR 4–6 land out of order the later one rebases and keeps its number
(Goose applies by version, and none of them depends on another's tables except
00031/00032 on 00030's CHECK widening). This spec stays in
`docs/superpowers/specs/` until PR 7 is merged and folded.

## Goals

1. **History reads** that obey the Phase 2 read rule exactly: a change row is
   readable exactly when its asset row is readable through the family detail
   with `include_deleted`, and coverage is reported as separate facts
   (deployment, per-unit baseline, gap fields, retention), never as one
   "history since" date.
2. **Overview** of counts by provider, family and region, sync health, recent
   changes and tag gaps, every figure scope-gated and derived on read.
3. **Read-time one-hop relationships**: every edge defined by a join key over
   stored native references inside one account; both ends evaluated against
   the caller's grants separately; a related asset the caller cannot read is
   never revealed, not even as "exists but hidden".
4. **Three new public families** — `eip`, `nat_gateway`, `route_table` — for
   AWS, Aliyun and GCP where the provider has the concept, plugged into
   unitspec, fencing, rounds, change capture (Projection v1 extended), cascades,
   data policies, search, tag evidence and the network type switch.
5. **Host lookup**: Docker host and Kubernetes node → cloud instance through
   `assets.Consumer`, with an explicit purpose and the caller's grants.
6. Measured performance budgets for every new read path and the new unit's
   publish path, recorded in `docs/architecture/inventory.md`.

## Non-goals

- **Any cloud write or manage API**, SSH into instances, effective-policy or
  reachability evaluation (Phase 2 shows which firewall rules *target* an
  instance, never whether traffic is allowed).
- **Relationship table, graph store or multi-hop traversal** (roadmap
  "deferred until measured or needed"). Edges are joins at read time.
- **Materialized search index or stored address relation** (see
  [IP search index decision](#ip-search-index-decision)).
- **Load balancers, object storage, ownership, tag policies, notifications**
  (Phase 3) and **billing/cost** (Phase 4). The Inventory `storage` section and
  the `load-balancers` network type are not shipped in Phase 2.
- **Change records for relationship fields.** Projection v1 for the existing
  families is unchanged: firewall, network and subnet references of instances
  and databases are not tracked. A later projection version may add them.
- **Cross-account edges** (VPC peering targets, GCP Shared VPC host-project
  networks, transit gateways, CEN): references outside the source row's
  account render as unresolved.
- **Reverse lookups from assets into Docker or Kubernetes** ("which Docker
  host is this instance?"): Docker and Kubernetes have no data scope.
- **Exporting change records**, webhooks, or change subscriptions.
- **New conditions on the `network` policy family**; conditions stay limited
  to `instance` and `database`.
- **GCP global external addresses, internal static addresses, dynamic (BGP)
  routes learned by Cloud Router, peering routes, auto-allocated Cloud NAT
  IPs** (see the GCP provider section for why).
- **Aliyun database security groups** (`rds:DescribeSecurityGroupConfiguration`
  would be one extra call per instance; capability `not_collected`).

## Anti-goals

- No triggers, no current-state copies, no SDK payloads in any new table or
  response; native details stay allowlisted structs.
- No edge that guesses: an empty or unknown reference is never matched by
  name, CIDR or address heuristics. GCP firewall targeting is the only
  computed edge and is labelled "targets" (it evaluates only the rule's
  declared targets).
- No host time in any new ordering, coverage or expiry decision.
- No lookup by DNS name: host lookup never resolves hostnames.
- No second permission cache, no per-component permission fetch, no
  `EventSource`.

## Current state (verified)

Backend paths are relative to `internal/modules/assets/` unless rooted, at
`0364977`.

- **Unit matrix** `unitspec/unitspec.go:20-24`: AWS/Aliyun `instance`,
  `network`, `database`, `security_group` per region; GCP `network`,
  `firewall` global, `subnet`, `database` regional, `instance` per zone.
  Descriptors (`unitspec/descriptors.go:17-38`) name 15 tables; `Tables()` is
  derived, so cascades (`account/repo.go`) and the change projector registry
  (`changes/registry.go:39-49`) pick up a new descriptor automatically.
- **Projection v1** (`changes/projection.go:27-45`): instance `status`,
  `addresses`; database `publicly_accessible`, `engine_version`; vpc, subnet,
  firewall lifecycle only. `rawColumnsFor` (`changes/registry.go:22-34`)
  selects the projector columns per family.
- **CHECKs that name values:** `assets_sync_runs.ck_assets_sync_run_resource_type`
  (`migrations/00019…:24-25`), `assets_changes.ck_assets_changes_family`
  (`00028`). `asset_access_policies.chk_aap_resource_read` restricts families
  to the four policy families (`00025`), which Phase 2 does not change.
- **Policy families** (`scope/grants.go:20-38`): `network` covers public `vpc`
  and `subnet`; whole-account read = all four policy families without
  conditions (`:127-139`).
- **Reads** (`query/repo.go`): static `UNION ALL` projections per family,
  `scopedWhere` applies `Grants.Predicate`, `include_deleted` only for
  whole-account readers, `find` = `page` with `id = ?`; `Count` per policy
  family (`:358-394`).
- **Stored references.** Instances: AWS `vpc_id`, `subnet_id` columns;
  Aliyun/GCP `network_interfaces[].network_ref|subnet_ref` (GCP canonical
  `projects/<p>/global/networks/<n>` and `projects/<p>/regions/<r>/subnetworks/<n>`,
  `providers/gcp/network.go:19-60`). **No firewall references on any
  instance** (AWS `ec2InstanceToModel` drops `SecurityGroups`,
  `sync/ec2_fetcher.go:55`; Aliyun drops `SecurityGroupIds`,
  `providers/aliyun/instances.go:80`); GCP instances keep `network_tags` in
  `native_details`. **No network references on any database.** Firewalls:
  AWS `vpc_id`, Aliyun/GCP `network_ref`. Subnets: AWS `vpc_id`,
  Aliyun/GCP `network_ref`. GCP subnets have no stored self link; their
  canonical ref is `projects/<project_id>/regions/<region>/subnetworks/<name>`.
- **Consumer** (`consume.go`): private-IP lookups go through
  `query.ListInstances` (per-row address derivation, ~1 s p95 at 50k rows);
  ID and VPC lookups are AWS-only. "Resource lookups intentionally have no
  purpose parameter" (`consume.go:1-6`). Only `module/wire.go:102` constructs
  it; no other module consumes it yet.
- **Change records** are write-only; indexes per asset
  `(provider, family, asset_row_id, observed_at DESC, id DESC)` and per
  account `(cloud_account_id, observed_at DESC, id DESC)`; 1B volume model
  1,125,000 rows / 454 MiB at 180 days.
- **Web**: Inventory sections `vpcs, firewalls, instances, databases, search`
  (`web/src/views/assets/sections.ts:17-24`); seed Assets children Inventory
  and Sync Center (`internal/seed/seed.go:290-292`); webui allowlist
  `internal/infra/webui/webui.go:120-125`.
- **Docker/Kubernetes**: `docker_hosts.host` is a free-form address
  (`internal/models/docker_host.go:14`); Kubernetes `NodeSummary`
  (`internal/modules/k8s/clusterscoped/dto.go:21-30`) carries no provider ID or
  addresses; neither module sees asset grants (`scope.Middleware` is mounted
  only on `/assets`, `module/wire.go:208`).

## Decisions (with rationale)

D1. **New public families map onto the existing `network` policy family.**
`publicFamilies[FamilyNetwork] = {vpc, subnet, eip, nat_gateway,
route_table}`. *Why:* a new policy family would change "whole-account read"
(all policy families without conditions), silently demoting every existing
whole-account grant (sync history, `include_deleted`, account detail) until an
operator edited each policy, and would need a policy-table migration. EIPs,
NAT gateways and route tables are network configuration, which is what
`network` grants were written for. *Cost:* existing `network` grants start
showing the new families after upgrade; the release notes and the Data
Policies form help text say so ("network = VPCs, subnets, EIPs, NAT gateways,
route tables").

D2. **One new regional unit `network_edge` per AWS/Aliyun region and per GCP
region, plus one GCP global `route` unit.** AWS/Aliyun `network_edge` publishes
EIPs, NAT gateways and route tables in one transaction (like `network`
publishes VPCs and subnets); GCP `network_edge` publishes addresses and Cloud
NATs, and `route` publishes network route tables. *Why:* a separate unit
isolates the new IAM actions from the existing units (a denial fails only the
new unit, never VPC or instance collection) while adding one unit per region
instead of three, which keeps `planned_units` near the 1B storage threshold
(see [Rounds storage](#rounds-storage-re-measure)). *Cost:* an EIP permission
denial also blocks route tables of that region.

D3. **Relationships read stored native references; no relationship table.**
Missing references are added as nullable columns (00029) filled by the
existing collectors from fields the current API calls already return (no new
cloud call, no new IAM action). `NULL` = not collected for the current
snapshot; `''`/`'{}'` = observed none. *Why:* the roadmap defers a relationship
table until measured; columns follow the tag-evidence pattern (explicit
unknown, never inferred) and keep each edge an indexed equality join.

D4. **Both ends of an edge are scoped independently, and hidden equals absent.**
The source must be readable through its family detail; each target group is
computed only when the target family is in scope, with
`Grants.Predicate(targetFamily)` applied to the target projection. A forward
reference whose target is not readable is shown only with the native
reference already present on the readable source row (`visible: false`), and
a reference to a target that does not exist renders identically. Reverse
groups list and count only readable targets. *Why:* this is the only rule
under which an edge can never reveal the existence, name or state of an asset
the caller cannot read.

D5. **Change list uses keyset paging inside a bounded window, without a
total.** `since`/`until` default to the last 7 days, at most 31 days apart;
pages are `size` ≤ 100 with an opaque cursor `(observed_at, id)`. *Why:* the
read rule joins every candidate change row to its current asset projection,
so an exact total over 180 days is a scan of up to 1.1 M joined rows per
request. This is a documented exception to the numbered-pagination list
layout; the UI shows "Newer / Older" and the window.

D6. **No new permission codes.** History, overview and related reads require
`assets:resource:read`; data policies decide rows. Coverage facts that come
from sync units, and run/round links, additionally require `assets:sync:read`
and whole-account read of the account, exactly like Sync Runs. Host lookup
routes require the Docker/Kubernetes read code **and** `assets:resource:read`.
*Why:* the read rule makes history a view of the same rows the detail page
shows; a separate code would create a combination (history without current
state) the read rule cannot express, and the 1B rule that sync-derived facts
need both codes plus whole-account read already exists.

D7. **GCP route tables are one synthesized row per VPC network.** GCP has no
route-table resource; `routes.list` returns individual global routes, each
naming its network. Optimus stores one `gcp_route_tables` row per network that
has at least one listed route, identified by the network's canonical ref, with
the routes nested. *Why:* it gives the `route_table` family one shape across
providers (a set of routes bound to a VPC) and one edge to the VPC; the row is
labelled "network routes" in the UI, has tag capability `not_applicable` and
never claims an associations list.

D8. **Projection v1 is extended to the new families, never changed for the
old ones.** `projection_version` stays 1: rows of the new families have no
earlier interpretation, so nothing old is reinterpreted. Route tables are
tracked by a stored digest, not by the full route list (see
[Projection v1 extension](#projection-v1-extension)).

D9. **Host lookup is explicit, batched and conservative.** A parseable
Kubernetes provider ID is the only key used when present; IP literals are
tried only without one, private before public; ambiguity is reported, never
resolved by preference; Docker host names are never resolved. The new
Consumer method takes a typed `Purpose` (validated allowlist) and the
caller's grants; lookups still write no audit rows.

D10. **History coverage dates come from the database.** "History available
since" is the Goose apply time of version 28 (`goose_db_version.tstamp`,
database time), read once at startup with `scope.System()`; per-unit facts
come from `assets_sync_units`; the retention horizon is computed with
`clock_timestamp()` at the response's `as_of`.

## PR 1 design: history reads

### API

All routes under `/api/v1/assets`, `assets:resource:read`, behind
`scope.Middleware`, envelope responses, no audit rows.

**`GET /assets/changes`** — the change list.

| Parameter | Rule |
|---|---|
| `since`, `until` | RFC 3339; default `until = as_of`, `since = until − 7 days`; `since < until`, `until − since ≤ 31 days`, `until ≤ as_of + 5 min`; else `CodeValidation` (`40002`) |
| `provider` | `aws\|aliyun\|gcp` |
| `account_id` | positive, ≤ MaxInt64 |
| `family` | public family: `instance\|vpc\|subnet\|firewall\|database` (PR 4 adds `eip\|nat_gateway\|route_table`) |
| `kind` | comma list of `first_seen,updated,missing_sweep,reappeared,scope_removed,account_deleted` (deduplicated; unknown → `40002`) |
| `source` | `sync\|scope_change\|account_delete` |
| `region` | exact; global rows have `''` and are matched by `region=global` |
| `field` | one Projection v1 field name; matches `updated` rows whose `changed_fields` contains it |
| `cursor` | opaque (base64url of `observed_at` microseconds and `id`); malformed → `40002`; a cursor outside the window → empty page |
| `size` | 1–100, default 50 |

Response `data`:

```json
{
  "as_of": "2026-12-29T10:00:00.123456Z",
  "window": {"since": "…", "until": "…"},
  "items": [ChangeItem],
  "next_cursor": "…|null",
  "history": HistoryFacts
}
```

`ChangeItem`:

```json
{
  "id": 1234,
  "asset_key": "aws:instance:42",
  "provider": "aws", "family": "instance",
  "native_id": "i-0abc", "name": "web-1",
  "cloud_account_id": 7, "cloud_account_name": "prod",
  "region": "eu-west-1",
  "kind": "updated", "evidence": "sweep", "source": "sync",
  "trigger": "cron|manual|null",
  "changed_fields": ["status"],
  "before": {"status": "running"}, "after": {"status": "stopped"},
  "projection_version": 1,
  "observed_at": "…", "previous_observed_at": "…|null",
  "asset_deleted_at": "…|null",
  "asset_deleted": false,
  "run_id": 991, "round_id": 990
}
```

- `name` and `asset_deleted` come from the **current** asset row (the row the
  read rule evaluated); `cloud_account_name` from the live account.
- `run_id`/`round_id` are present only when the caller holds both
  `assets:sync:read` and `assets:resource:read` (resolved once per request
  from the permission cache, as for account `last_round`) and reads the
  account whole; otherwise `null`. They may dangle (run retention is
  independent); the UI links them to Sync Runs/Rounds, which then show their
  own not-found state.
- `triggered_by_user_id` and `scope_revision` are **never** returned: the
  trigger user is not the cloud actor (1B anti-goal) and actor identity is
  audit data (`system:audit:read`).
- Order: `observed_at DESC, id DESC`; `next_cursor` is the last item's key
  when one more row exists.

`HistoryFacts` (always present, global configuration and deployment facts;
they reveal no row):

```json
{
  "available_since": "2026-12-30T08:12:00Z|null",
  "recording_enabled": true,
  "retention_days": 180,
  "retention_horizon": "2026-07-02T10:00:00Z|null"
}
```

`available_since` is D10's Goose apply time (null only if version 28 is not
recorded, which startup treats as a migration error elsewhere);
`retention_horizon` is `as_of − retention_days` and null when retention is 0.
The UI words the horizon as nominal ("rows older than this are pruned
daily"), never as "history starts here".

**`GET /assets/{instances|vpcs|firewalls|databases}/:asset_key/changes`** —
the asset timeline (PR 4–6 add `eips`, `nat-gateways`, `route-tables`). Subnet
timelines are reached as `GET /assets/vpcs/:vpc_key/subnets/:subnet_key/changes`
(the subnet must belong to the visible VPC, as the nested subnet read
requires). `cursor`, `size` (1–100, default 20); no window (the per-asset index
serves it). The asset is resolved exactly as the family detail with
`include_deleted=true` resolves it; anything else is `40401` like the detail.

```json
{
  "as_of": "…",
  "asset": {"asset_key": "…", "name": "…", "deleted": false},
  "items": [ChangeItem],
  "next_cursor": "…|null",
  "history": HistoryFacts,
  "coverage": UnitCoverage
}
```

`UnitCoverage` is non-null only for callers with both sync codes and
whole-account read of the asset's account; otherwise `null` and the UI shows
"Coverage details need sync history access".

```json
{
  "unit": {"resource_type": "instance", "location_type": "region", "location": "eu-west-1"},
  "baseline_at": "…|null", "baseline_run_id": 12,
  "gap_open_since": "…|null",
  "last_gap_ended_at": "…|null",
  "earliest_retained_at": "…|null"
}
```

- The unit is derived by `unitspec.UnitFor(provider, table, region, zone)`
  (new, inverse of the descriptor map: GCP instance → zone unit, GCP
  network/firewall/route table → global unit, everything else → regional).
  A missing `assets_sync_units` row returns all-null facts.
- `earliest_retained_at` is the oldest retained `observed_at` of **this asset**
  (`idx_assets_changes_asset`, one probe).
- The UI renders these as separate lines (deployment, coverage start, open
  gap, last gap end, retention, oldest entry), with the 1B caveats: entries
  are at most complete between the later of the coverage start and the last
  gap end, and the open gap start; earlier resets and gaps are not visible.

### Read rule implementation

Package `internal/modules/assets/history` (module layering `dto.go` →
`repo.go` → `service.go` → `handler.go`); `changes` keeps its no-import rule
(`changes/imports_test.go`) and gains nothing.

For each public family `F` with `Grants.Predicate(policy(F)) <> FALSE`
(families outside the scope run no SQL), one branch:

```sql
SELECT c.*, r.name, (r.deleted_at IS NOT NULL) AS asset_deleted, r.cloud_account_name
FROM assets_changes c
JOIN (<family F projection, all providers or the filtered one>) r
  ON r.provider = c.provider AND r.id = c.asset_row_id
WHERE c.family = 'F'
  AND <scopedWhere(g, policy(F), Filter{IncludeDeleted: true, …})>   -- on r
  AND <window, cursor and client filters>                            -- on c
```

- The projection already joins live accounts (`a.deleted_at IS NULL`), so
  changes of deleted accounts (including every `account_deleted` row) are
  hidden for everyone, `System()` included.
- `scopedWhere` with `IncludeDeleted` keeps soft-deleted assets only for
  whole-account readers; conditions (region, name glob, tags) are evaluated on
  the **current** row, as the read rule fixes.
- Client filters only narrow (`AND`), never replace the predicate.
- **Merge strategy (bound, builder chooses the exact shape):** candidate
  accounts are the live accounts any read grant covers (`TRUE` grants: all
  live accounts); per account, a `LATERAL` keyset scan of
  `idx_assets_changes_account` joined to the branches with `LIMIT size + 1`,
  merged by `(observed_at, id)` and cut to `size + 1`. The global top-N is a
  subset of the per-account top-N, so the result is exact. The timeline
  probes `idx_assets_changes_asset` with the same branch for one family.
- One read-only `REPEATABLE READ` transaction per request; `as_of =
  clock_timestamp()` captured first and bound; `SET LOCAL jit = off` (the
  derived projections pass the JIT thresholds, as in search).
- **Gate test (`history/scope_dbtest_test.go`):** for every grant shape of the
  Phase 0 matrix (none, one account, all accounts, regional, name glob, tag
  exact/present, Aliyun database evidence, whole account, action-only), the
  set of change IDs returned equals `{c | FindFamily(g, c.asset_key,
  include_deleted) succeeds}` computed through the existing detail reads.

### UI

- **Inventory › Changes** (`/assets/inventory/changes`, section key
  `changes`, `assets:resource:read`). Filter row: window preset (24 h, 7 d,
  31 d, custom range ≤ 31 d), provider, account, family (scope-filtered list:
  families outside the scope summary are not offered), kinds (multi), source,
  region, field. Table columns: Observed at (24-hour absolute plus relative),
  Kind (tag), Asset (name, link to the detail route; deleted assets show a
  "Deleted" tag and still link, because the read rule only returns them to
  whole-account readers, who can open deleted details), Family, Provider,
  Account, Region, Change (rendered diff: `status running → stopped`,
  `addresses +1 −0` with a popover of the lists, `publicly_accessible
  unknown → true`), Evidence/Source ("Seen missing in a complete sweep",
  "Region removed from account", "Account deleted", "Reappeared after a
  sweep" / "Back in local scope"), Run (link when present). Above the table:
  `HistoryFacts` as a compact line and a "Recording is disabled" warning when
  `recording_enabled` is false. Paging: "Newer" / "Older" buttons.
- **URL state** (documented in `docs/workspace-tabs.md`): every filter, the
  window and `cursor` live in the URL; Back from a detail restores the page;
  a filter change drops `cursor`; one generation token drops late responses.
- **History tab** on instance, VPC (and per-subnet inside the subnet table's
  row action), firewall and database detail pages: newest-first timeline
  (`a-timeline`), "Load older", the coverage panel, and empty states that
  distinguish "No recorded changes since {coverage start}", "Coverage not yet
  established for this unit" (baseline NULL) and "No change history is
  visible" (coverage hidden).
- The empty list never says "no changes happened"; it says "No recorded
  changes in this window", followed by the facts.

### Error codes

None new. Validation uses `CodeValidation` (`40002`); not found `40401`.

## PR 2 design: overview and Inventory restructure

### API

**`GET /assets/overview`** (`assets:resource:read`), optional `provider`.
One read-only `REPEATABLE READ` transaction, one bound `as_of`,
`SET LOCAL jit = off`.

```json
{
  "as_of": "…",
  "accounts": {"visible": 12},
  "counts": [{"family": "instance", "provider": "aws", "region": "eu-west-1", "live": 120}],
  "tag_gaps": [{"family": "instance", "provider": "aws", "capability": "supported",
                "live": 120, "unknown": 3, "untagged": 7}],
  "sync": RoundSummary | null,
  "recent_changes": {"window_hours": 24, "by_kind": {"first_seen": 4, "updated": 9},
                     "items": [ChangeItem]},
  "history": HistoryFacts
}
```

- `counts`: live rows per (public family, provider, region; global rows
  `region = ""`) for every public family whose policy family is in scope,
  each family filtered by `Grants.Predicate(policy family)`. Families outside
  the scope are absent (the UI uses the scope summary to say "outside your
  data scope", never "zero").
- `accounts.visible`: live accounts with any grant
  (`AccountVisiblePredicate`), the same set the account list shows.
- `tag_gaps`: per (family, provider) in scope: `unknown` = live rows with
  `tags_observed_at IS NULL` for `supported` pairs; `untagged` = observed rows
  with `tags = '{}'`; `not_applicable`/`not_collected` pairs carry only
  `live`. Computed in the same per-table scan as `counts` (`count(*) FILTER`).
- `sync`: the existing `GET /sync-rounds/summary` derivation (same function,
  same transaction), only when the caller holds both sync codes; else `null`
  and the tile is not rendered.
- `recent_changes`: last 24 h through the PR 1 read (same branches, `size =
  10`), plus per-kind counts in the window, computed with the same branches
  (bounded to 24 h by the account index).
- Client filters never widen: `provider` only narrows.

### Menus, sections and routes

| Assets child | Path | Seed code | Sections |
|---|---|---|---|
| Overview (new, first) | `/assets/overview` | `assets:resource:read` | none |
| Inventory | `/assets/inventory` | `assets:resource:read` | `search`, `compute`, `network`, `databases`, `changes` |
| Sync Center | `/assets/sync` | NULL | unchanged |

- Seed adds `assets.overview` (`menu.assets.overview`, `/assets/overview`,
  `assets/Overview`, `assets:resource:read`, sort before Inventory; existing
  rows keep their IDs; the reserved-code collision rule applies).
  `menu-contract.json` updated.
- Inventory tab order follows the roadmap; the **default section is
  `compute`** (explicit `defaultSection`, not "first readable"), so
  `/assets/inventory` does not land on an empty search.
- `network` has an in-page type switch above the toolbar (platform rule):
  `/assets/inventory/network/:type`, types `vpcs`, `firewalls` in PR 2;
  PR 4 adds `eips`, `nat-gateways`, `routes`. `/assets/inventory/network`
  replaces itself with the first type. Types are shown by permission (all
  need `assets:resource:read`), never by data presence; a type whose family
  is outside the scope summary shows "scope does not include this resource
  type".
- **Redirects** (guarded, keep query and hash, existing pattern):
  `/assets/inventory/instances` → `/assets/inventory/compute`;
  `/assets/inventory/vpcs` → `/assets/inventory/network/vpcs`;
  `/assets/inventory/firewalls` → `/assets/inventory/network/firewalls`; the
  older `/assets/{vpcs,firewalls,instances,databases,security-groups}` now
  point at the new targets directly (one hop, no chains).
- Detail URLs unchanged (`/assets/{instances,vpcs,firewalls,databases}/:id`);
  "Back to list" goes to the new section paths; `highlightsInventory` keeps
  Inventory selected for detail and network-type paths.
- **Retained list state:** each network type keeps its own in-memory
  filters and page (keyed by its route), as the old sections did; Changes and
  Search keep theirs in the URL.
- **Server allowlist** (`webui.go`): add `/assets/overview`,
  `/assets/inventory/{compute,network,changes}`,
  `/assets/inventory/network/{vpcs,firewalls}` (PR 4 adds the three new
  types and detail paths); keep legacy URLs.
- The global Dashboard keeps its asset nodes; they link to the Overview.

### Overview UI

Layout (Ant Design tokens through `AppTheme`, no custom palette):

1. KPI row: visible assets (sum of `counts`), visible accounts, rounds
   complete (`complete/accounts` from `sync`, hidden without sync codes),
   changes in 24 h, rows without tag evidence (sum of `unknown`).
2. Assets by family × provider (table with inline bars; each cell links to the
   family list filtered by provider), and a region breakdown (top 10 regions,
   "Other" bucket; global rows as "Global").
3. Sync health card: the round summary buckets and the dashboard wording
   (never "synced" unless every readable account is complete), link to Sync
   Center › Rounds.
4. Recent changes: the 10 newest items with kind tags, link "All changes" to
   `/assets/inventory/changes?since=…`.
5. Tag gaps: per family × provider, `unknown` and `untagged` with
   `not_applicable` pairs shown as "—" and a tooltip.

Empty states: no read grant → "no asset scope" with the data-policy hint;
families outside scope → "Outside your data scope". A failed overview request
shows one retry; tiles never show stale numbers from another scope.

## PR 3 design: one-hop relationships

### Migration 00029_add_asset_relation_refs.sql

```sql
-- +goose Up
-- Phase 2 relationship references. NULL means "not collected for the current
-- snapshot" (rows from before this migration until their unit's next
-- successful sweep, or a provider pair that does not collect it); an empty
-- string or empty array means "observed: none". Arrays are canonical
-- (sorted, de-duplicated) like policy arrays.
ALTER TABLE aws_instances    ADD COLUMN firewall_refs TEXT[] NULL;
ALTER TABLE aliyun_instances ADD COLUMN firewall_refs TEXT[] NULL;
ALTER TABLE aws_databases    ADD COLUMN network_ref   TEXT   NULL,
                             ADD COLUMN subnet_refs   TEXT[] NULL,
                             ADD COLUMN firewall_refs TEXT[] NULL;
ALTER TABLE aliyun_databases ADD COLUMN network_ref   TEXT   NULL,
                             ADD COLUMN subnet_refs   TEXT[] NULL;
ALTER TABLE gcp_databases    ADD COLUMN network_ref   TEXT   NULL;

ALTER TABLE aws_instances    ADD CONSTRAINT ck_aws_instances_firewall_refs
  CHECK (firewall_refs IS NULL OR aap_valid_text_array(firewall_refs, 128, true));
ALTER TABLE aliyun_instances ADD CONSTRAINT ck_aliyun_instances_firewall_refs
  CHECK (firewall_refs IS NULL OR aap_valid_text_array(firewall_refs, 128, true));
ALTER TABLE aws_databases    ADD CONSTRAINT ck_aws_databases_refs
  CHECK ((subnet_refs IS NULL OR aap_valid_text_array(subnet_refs, 128, true))
     AND (firewall_refs IS NULL OR aap_valid_text_array(firewall_refs, 128, true)));
ALTER TABLE aliyun_databases ADD CONSTRAINT ck_aliyun_databases_refs
  CHECK (subnet_refs IS NULL OR aap_valid_text_array(subnet_refs, 128, true));

CREATE INDEX idx_aws_instances_firewall_refs    ON aws_instances    USING GIN (firewall_refs);
CREATE INDEX idx_aliyun_instances_firewall_refs ON aliyun_instances USING GIN (firewall_refs);
CREATE INDEX idx_aws_instances_subnet           ON aws_instances    (cloud_account_id, region, subnet_id);
CREATE INDEX idx_aws_databases_network_ref      ON aws_databases    (cloud_account_id, region, network_ref);
CREATE INDEX idx_aws_databases_firewall_refs    ON aws_databases    USING GIN (firewall_refs);
CREATE INDEX idx_aliyun_databases_network_ref   ON aliyun_databases (cloud_account_id, region, network_ref);
CREATE INDEX idx_gcp_databases_network_ref      ON gcp_databases    (cloud_account_id, network_ref);

-- +goose Down
DROP INDEX IF EXISTS idx_gcp_databases_network_ref, idx_aliyun_databases_network_ref,
  idx_aws_databases_firewall_refs, idx_aws_databases_network_ref, idx_aws_instances_subnet,
  idx_aliyun_instances_firewall_refs, idx_aws_instances_firewall_refs;
ALTER TABLE aliyun_databases DROP CONSTRAINT IF EXISTS ck_aliyun_databases_refs,
  DROP COLUMN IF EXISTS subnet_refs, DROP COLUMN IF EXISTS network_ref;
ALTER TABLE aws_databases DROP CONSTRAINT IF EXISTS ck_aws_databases_refs,
  DROP COLUMN IF EXISTS firewall_refs, DROP COLUMN IF EXISTS subnet_refs, DROP COLUMN IF EXISTS network_ref;
ALTER TABLE gcp_databases DROP COLUMN IF EXISTS network_ref;
ALTER TABLE aliyun_instances DROP CONSTRAINT IF EXISTS ck_aliyun_instances_firewall_refs,
  DROP COLUMN IF EXISTS firewall_refs;
ALTER TABLE aws_instances DROP CONSTRAINT IF EXISTS ck_aws_instances_firewall_refs,
  DROP COLUMN IF EXISTS firewall_refs;
```

Table count unchanged (41 incl. Goose); head 29. `aap_valid_text_array` is
the 00025 shape guard.

### Collection (no new calls, no new IAM)

| Column | Source (already in the response) | Validation (`43210`) |
|---|---|---|
| `aws_instances.firewall_refs` | `DescribeInstances` `Instance.SecurityGroups[].GroupId` | empty or duplicate `GroupId` |
| `aliyun_instances.firewall_refs` | `DescribeInstances` `SecurityGroupIds.SecurityGroupId[]` (missing set on a VPC instance → `43210`) | empty element |
| `aws_databases.network_ref`, `subnet_refs` | `DescribeDBInstances` `DBSubnetGroup.VpcId`, `DBSubnetGroup.Subnets[].SubnetIdentifier` (no subnet group → `''`/`'{}'`) | empty identifier |
| `aws_databases.firewall_refs` | `VpcSecurityGroups[].VpcSecurityGroupId` | empty element |
| `aliyun_databases.network_ref`, `subnet_refs` | `DescribeDBInstances` `VpcId`, `VSwitchId` (comma-separated for multi-zone; split, trimmed) | empty fragment |
| `gcp_databases.network_ref` | `settings.ipConfiguration.privateNetwork` through `canonicalRef(…, "networks")` (`''` when absent) | malformed ref |

Publishers write the columns on insert, conflict update and reactivation
alike (the tag-evidence rule). A failed unit publishes nothing, so rows keep
their previous value. Projection v1 does not include them (non-goal).

### Relationship capability (static, `resource/relcap.go`)

`supported` (edge computed), `not_collected` (provider has it, Optimus does not
read it), `not_applicable` (no such concept).

| Edge | AWS | Aliyun | GCP |
|---|---|---|---|
| instance → vpc, subnet | supported | supported | supported |
| instance → firewall | supported (refs) | supported (refs) | supported (computed: targets) |
| instance → eip (PR 4–6) | supported | supported | supported |
| database → vpc | supported | supported | supported |
| database → subnet | supported | supported | not_applicable |
| database → firewall | supported | not_collected | not_applicable |
| firewall → vpc, subnet → vpc | supported | supported | supported |

### Edge definitions

All joins are inside one `cloud_account_id`; regional families also match
`region`; targets are live (`deleted_at IS NULL`); sources are the readable
detail row. `ref ∈ arr` is `arr @> ARRAY[ref]` (GIN) and NIC references use
`network_interfaces @> '[{"network_ref": …}]'` (existing GIN).

| ID | Edge (forward / reverse group) | AWS join | Aliyun join | GCP join |
|---|---|---|---|---|
| R1 | instance → vpc / vpc ← instances | `i.vpc_id = v.vpc_id` | NIC `network_ref = v.native_ref` | NIC `network_ref = n.native_ref` (global) |
| R2 | instance → subnet / subnet ← instances | `i.subnet_id = s.subnet_id` | NIC `subnet_ref = vs.subnet_id` | NIC `subnet_ref = 'projects/'‖project_id‖'/regions/'‖s.region‖'/subnetworks/'‖s.name` |
| R3 | instance → firewall / firewall ← instances | `sg.group_id ∈ i.firewall_refs` | `sg.firewall_id ∈ i.firewall_refs` | `f.network_ref ∈ NIC network_refs` and the rule's declared targets match: no target tags and no target service accounts, or `target_network_tags ∩ native_details.network_tags ≠ ∅`; rules targeting service accounts are listed in a separate "targets service accounts (not evaluated)" group, because instance service accounts are not collected |
| R5 | database → vpc / vpc ← databases | `d.network_ref = v.vpc_id` | `d.network_ref = v.native_ref` | `d.network_ref = n.native_ref` |
| R6 | database → subnet / subnet ← databases | `s.subnet_id ∈ d.subnet_refs` | `vs.subnet_id ∈ d.subnet_refs` | — |
| R7 | database → firewall / firewall ← databases | `sg.group_id ∈ d.firewall_refs` | — | — |
| R8 | firewall → vpc / vpc ← firewalls | `sg.vpc_id = v.vpc_id` | `sg.network_ref = v.native_ref` | `f.network_ref = n.native_ref` |
| R9 | subnet → vpc / vpc ← subnets | existing nested subnets read (unchanged) | | |

PR 4–6 add R4 (instance ↔ eip), R10–R15 (see
[Network edge relationships](#network-edge-relationships)).

### API

**`GET /assets/{instances|vpcs|firewalls|databases}/:asset_key/related`**
(`assets:resource:read`; PR 4–6 add `eips`, `nat-gateways`, `route-tables`).
The source is resolved like the family detail **without** `include_deleted`:
a soft-deleted or unreadable source is `40401` (relationships are a live-view
feature; deleted details show no Related panel).

```json
{
  "as_of": "…",
  "asset_key": "aws:instance:42",
  "groups": [{
    "relation": "vpc",
    "direction": "forward|reverse",
    "target_family": "vpc",
    "status": "ok|out_of_scope|not_collected|not_applicable",
    "total": 1,
    "items": [{"visible": true, "asset_key": "aws:vpc:9", "native_ref": "vpc-1",
               "name": "main", "provider": "aws", "region": "eu-west-1",
               "native_status": "available"}],
    "list_filter": {"section": "network/vpcs", "query": {"network_ref": "vpc-1"}}
  }]
}
```

- **Forward groups** list every reference on the source row, in stored order:
  readable targets as full items, others as `{"visible": false,
  "native_ref": "<ref from the source row>"}`. `total` = number of references.
- **Reverse groups** list at most 20 readable targets ordered by name, id;
  `total` = readable count; `list_filter` links to the target list filtered by
  `network_ref` (new filter on database, firewall, NAT gateway and route
  table lists, same `facts->>'network_ref'` rule as VPC and instance lists).
  Unreadable targets are neither listed nor counted.
- `status`: `out_of_scope` when the target's policy family is not in the
  caller's scope (no SQL runs; the scope summary already reveals the
  families); `not_collected` when the source's reference column is NULL or
  the capability says so; `not_applicable` from the capability table.
- Groups per source (fixed order; groups marked PR 4+ appear once the
  family exists): instance → vpc, subnet, firewall (+ GCP "targets service
  accounts"), eip (PR 4+); vpc ← subnets (count only, the subnets table is
  already on the page), instances, databases, firewalls, nat gateways and
  route tables (PR 4+); firewall → vpc, ← instances, databases;
  database → vpc, subnet, firewall.
- One read-only `REPEATABLE READ` transaction, `SET LOCAL jit = off`, one
  statement per group; account identifiers trimmed by `hideAccountIdentity`.

### UI

A **Related** card on instance, VPC, firewall and database details (below the
facts, above History): one row per group with links to target details, an
"N more in list" link for reverse groups, "Not visible or not collected" for
`visible: false` items (one wording for both, by design), "Not collected yet —
available after the next sync" for `not_collected` caused by NULL columns,
the capability wording otherwise, and "Outside your data scope" for
`out_of_scope`. Instance lists gain no new columns; the database list gains a
VPC column (native ref, linked when the related read resolves it on the
detail only — lists never run related joins).

## PR 4–6 design: network edge families

### Families, providers, units

| Public family | AWS | Aliyun | GCP |
|---|---|---|---|
| `eip` (UI "Elastic IPs" / "弹性公网 IP") | Elastic IP addresses | EIP addresses | Regional static **external** addresses |
| `nat_gateway` | NAT gateways (public and private) | NAT gateways (Enhanced) | Cloud NAT configurations on Cloud Routers |
| `route_table` (UI "Routes") | Route tables with routes | VPC route tables (VRouter) with route entries | Network routes (one synthesized row per VPC network, D7) |

`unitspec` matrix additions: AWS and Aliyun `network_edge: region`; GCP
`network_edge: region`, `route: global`. Descriptors:

| Provider | Unit | Table | Family | Native ID column | Global |
|---|---|---|---|---|---|
| aws | network_edge | `aws_eips` | eip | `allocation_id` | no |
| aws | network_edge | `aws_nat_gateways` | nat_gateway | `nat_gateway_id` | no |
| aws | network_edge | `aws_route_tables` | route_table | `route_table_id` | no |
| aliyun | network_edge | `aliyun_eips` | eip | `allocation_id` | no |
| aliyun | network_edge | `aliyun_nat_gateways` | nat_gateway | `nat_gateway_id` | no |
| aliyun | network_edge | `aliyun_route_tables` | route_table | `route_table_id` | no |
| gcp | network_edge | `gcp_addresses` | eip | `address_id` | no |
| gcp | network_edge | `gcp_nat_gateways` | nat_gateway | `nat_gateway_id` | no |
| gcp | route | `gcp_route_tables` | route_table | `network_ref` | yes |

Everything that derives from descriptors follows: `Tables()` (cascades,
including the GCP global skip on region removal), change projector specs,
neighbour-seeded binding dbtests, `LocationPredicate`, the 1B scripted change
matrix (`assetstest/changematrix`) and the provider plans (`Plan` appends
`network_edge` per region after `security_group`; GCP appends `route` after
`firewall` and `network_edge` per region after `database`). Sync-run and
health filter allowlists (`sync/runs/service.go:196`, `health.go:65`) and the
Sync Center resource-type labels gain `network_edge` and `route`.

`resource.ParseAssetKey` accepts `eip`, `nat_gateway`, `route_table`;
`scope.FamilyOf` maps them to `network`; `query.familySources[network]` adds
the three sources (so `Count`, the overview and data-policy previews include
them).

### Migration 00030_create_aws_network_edge_assets.sql

```sql
-- +goose Up
-- Widen the shared value lists once for all providers (00031/00032 only add
-- tables). NOT VALID + VALIDATE avoids holding ACCESS EXCLUSIVE during the scan.
ALTER TABLE assets_sync_runs DROP CONSTRAINT ck_assets_sync_run_resource_type;
ALTER TABLE assets_sync_runs ADD CONSTRAINT ck_assets_sync_run_resource_type CHECK (resource_type IN
  ('instance','network','database','security_group','subnet','firewall','planning','network_edge','route')) NOT VALID;
ALTER TABLE assets_sync_runs VALIDATE CONSTRAINT ck_assets_sync_run_resource_type;
ALTER TABLE assets_changes DROP CONSTRAINT ck_assets_changes_family;
ALTER TABLE assets_changes ADD CONSTRAINT ck_assets_changes_family CHECK (family IN
  ('instance','vpc','subnet','firewall','database','eip','nat_gateway','route_table')) NOT VALID;
ALTER TABLE assets_changes VALIDATE CONSTRAINT ck_assets_changes_family;

CREATE TABLE aws_eips (
  id                   BIGSERIAL    PRIMARY KEY,
  cloud_account_id     BIGINT       NOT NULL REFERENCES cloud_accounts(id),
  region               VARCHAR(32)  NOT NULL,
  allocation_id        VARCHAR(64)  NOT NULL,
  name                 TEXT         NOT NULL DEFAULT '',
  public_ip            INET         NOT NULL,
  private_ip           INET,
  domain               VARCHAR(16)  NOT NULL DEFAULT '',
  bound_kind           VARCHAR(24)  NOT NULL DEFAULT '',
  bound_ref            TEXT         NOT NULL DEFAULT '',
  association_id       VARCHAR(64)  NOT NULL DEFAULT '',
  network_interface_id VARCHAR(64)  NOT NULL DEFAULT '',
  network_border_group VARCHAR(64)  NOT NULL DEFAULT '',
  public_ipv4_pool     VARCHAR(64)  NOT NULL DEFAULT '',
  tags                 JSONB        NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(tags) = 'object'),
  tags_observed_at     TIMESTAMPTZ,
  last_seen_at         TIMESTAMPTZ  NOT NULL,
  created_at           TIMESTAMPTZ  NOT NULL DEFAULT now(),
  updated_at           TIMESTAMPTZ  NOT NULL DEFAULT now(),
  deleted_at           TIMESTAMPTZ,
  CONSTRAINT ck_aws_eips_bound CHECK (bound_kind IN ('', 'instance', 'network_interface')
                                      AND (bound_kind = '') = (bound_ref = ''))
);
CREATE UNIQUE INDEX uq_aws_eips_keytuple ON aws_eips(cloud_account_id, region, allocation_id);
CREATE INDEX idx_aws_eips_live      ON aws_eips(cloud_account_id, region, last_seen_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX idx_aws_eips_last_seen ON aws_eips(last_seen_at);
CREATE INDEX idx_aws_eips_bound     ON aws_eips(cloud_account_id, region, bound_kind, bound_ref);
CREATE INDEX idx_aws_eips_public_ip ON aws_eips(public_ip);
CREATE INDEX idx_aws_eips_tags      ON aws_eips USING GIN (tags);

CREATE TABLE aws_nat_gateways (
  id                BIGSERIAL    PRIMARY KEY,
  cloud_account_id  BIGINT       NOT NULL REFERENCES cloud_accounts(id),
  region            VARCHAR(32)  NOT NULL,
  nat_gateway_id    VARCHAR(64)  NOT NULL,
  name              TEXT         NOT NULL DEFAULT '',
  state             VARCHAR(16)  NOT NULL DEFAULT '',
  connectivity_type VARCHAR(16)  NOT NULL DEFAULT '',
  vpc_id            VARCHAR(64)  NOT NULL DEFAULT '',
  subnet_id         VARCHAR(64)  NOT NULL DEFAULT '',
  addresses         JSONB        NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(addresses) = 'array'),
  eip_refs          TEXT[]       NOT NULL DEFAULT '{}' CHECK (aap_valid_text_array(eip_refs, 128, true)),
  create_time       TIMESTAMPTZ,
  tags              JSONB        NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(tags) = 'object'),
  tags_observed_at  TIMESTAMPTZ,
  last_seen_at      TIMESTAMPTZ  NOT NULL,
  created_at        TIMESTAMPTZ  NOT NULL DEFAULT now(),
  updated_at        TIMESTAMPTZ  NOT NULL DEFAULT now(),
  deleted_at        TIMESTAMPTZ
);
CREATE UNIQUE INDEX uq_aws_nat_gateways_keytuple ON aws_nat_gateways(cloud_account_id, region, nat_gateway_id);
CREATE INDEX idx_aws_nat_gateways_live      ON aws_nat_gateways(cloud_account_id, region, last_seen_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX idx_aws_nat_gateways_last_seen ON aws_nat_gateways(last_seen_at);
CREATE INDEX idx_aws_nat_gateways_vpc       ON aws_nat_gateways(cloud_account_id, region, vpc_id);
CREATE INDEX idx_aws_nat_gateways_eip_refs  ON aws_nat_gateways USING GIN (eip_refs);
CREATE INDEX idx_aws_nat_gateways_tags      ON aws_nat_gateways USING GIN (tags);

CREATE TABLE aws_route_tables (
  id               BIGSERIAL    PRIMARY KEY,
  cloud_account_id BIGINT       NOT NULL REFERENCES cloud_accounts(id),
  region           VARCHAR(32)  NOT NULL,
  route_table_id   VARCHAR(64)  NOT NULL,
  name             TEXT         NOT NULL DEFAULT '',
  vpc_id           VARCHAR(64)  NOT NULL DEFAULT '',
  is_main          BOOLEAN      NOT NULL DEFAULT false,
  associations     JSONB        NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(associations) = 'array'),
  subnet_refs      TEXT[]       NOT NULL DEFAULT '{}' CHECK (aap_valid_text_array(subnet_refs, 128, true)),
  routes           JSONB        NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(routes) = 'array'),
  route_count      INTEGER      NOT NULL DEFAULT 0,
  routes_digest    CHAR(64)     NOT NULL,
  propagating_vgws TEXT[]       NOT NULL DEFAULT '{}' CHECK (aap_valid_text_array(propagating_vgws, 128, true)),
  tags             JSONB        NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(tags) = 'object'),
  tags_observed_at TIMESTAMPTZ,
  last_seen_at     TIMESTAMPTZ  NOT NULL,
  created_at       TIMESTAMPTZ  NOT NULL DEFAULT now(),
  updated_at       TIMESTAMPTZ  NOT NULL DEFAULT now(),
  deleted_at       TIMESTAMPTZ,
  CONSTRAINT ck_aws_route_tables_count CHECK (route_count = jsonb_array_length(routes))
);
CREATE UNIQUE INDEX uq_aws_route_tables_keytuple ON aws_route_tables(cloud_account_id, region, route_table_id);
CREATE INDEX idx_aws_route_tables_live        ON aws_route_tables(cloud_account_id, region, last_seen_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX idx_aws_route_tables_last_seen   ON aws_route_tables(last_seen_at);
CREATE INDEX idx_aws_route_tables_vpc         ON aws_route_tables(cloud_account_id, region, vpc_id);
CREATE INDEX idx_aws_route_tables_subnet_refs ON aws_route_tables USING GIN (subnet_refs);
CREATE INDEX idx_aws_route_tables_tags        ON aws_route_tables USING GIN (tags);

-- +goose Down
DELETE FROM assets_changes WHERE family IN ('eip','nat_gateway','route_table');
DELETE FROM assets_sync_units WHERE resource_type IN ('network_edge','route');
DELETE FROM assets_sync_runs WHERE resource_type IN ('network_edge','route');
DROP TABLE IF EXISTS aws_route_tables;
DROP TABLE IF EXISTS aws_nat_gateways;
DROP TABLE IF EXISTS aws_eips;
ALTER TABLE assets_changes DROP CONSTRAINT ck_assets_changes_family;
ALTER TABLE assets_changes ADD CONSTRAINT ck_assets_changes_family CHECK (family IN
  ('instance','vpc','subnet','firewall','database'));
ALTER TABLE assets_sync_runs DROP CONSTRAINT ck_assets_sync_run_resource_type;
ALTER TABLE assets_sync_runs ADD CONSTRAINT ck_assets_sync_run_resource_type CHECK (resource_type IN
  ('instance','network','database','security_group','subnet','firewall','planning'));
```

The Down of 00030 is only valid after 00031 and 00032 are down (Goose order
guarantees it). Down leaves `planned_units` elements naming `network_edge` on
old heads (text, unconstrained); a downgraded binary treats such heads as
foreign elements in display only. Counts: **44 tables incl. Goose (43
business)**; head 30.

**Shared JSON shapes** (Go structs in `resource/edge.go`, marshalled with
empty arrays, never `null`):

- NAT `addresses[]`: `{allocation_id, public_ip, private_ip,
  network_interface_id, is_primary, status}` (canonical IPs, `""` when
  absent).
- Route table `associations[]` (AWS): `{association_id, subnet_id, gateway_id,
  main, state}`.
- `routes[]`: `{destination, destination_kind, next_hop_kind, next_hop_ref,
  next_hop_native_type, state, origin, priority, name}`; `destination_kind`
  is `ipv4|ipv6|prefix_list`; IPv4/IPv6 destinations are canonical prefixes
  (`netip.Prefix.Masked`, IPv4-mapped unmapped); `priority`/`name` are GCP
  only (`null`/`""` elsewhere).
- `next_hop_kind` (normalized; unknown native types become `other` and keep
  `next_hop_native_type`): `local`, `internet_gateway`, `nat_gateway`,
  `instance`, `network_interface`, `vpn_gateway`, `vpn_tunnel`,
  `transit_gateway`, `transit_router`, `vpc_peering`, `egress_only_gateway`,
  `carrier_gateway`, `local_gateway`, `core_network`, `vpc_endpoint`,
  `ipv4_gateway`, `ipv6_gateway`, `havip`, `router_interface`, `cen`,
  `ip`, `internal_load_balancer`, `ncc_hub`, `other`. The per-provider
  mapping tables live in each collector with a fixture per native type.
- `routes_digest`: lowercase hex SHA-256 of the canonical JSON array of
  `{destination, next_hop_kind, next_hop_ref, state}` sorted by
  `(destination, next_hop_kind, next_hop_ref, state)` (byte order), computed
  in Go at collect time by `resource.RoutesDigest` and stored, so the change
  pre-read never decodes route lists. Changing this canonical form requires a
  new projection version.

### AWS collection (PR 4)

Unit `network_edge/<region>`; one EC2 client from the existing factory;
three calls, all pages before publish; repeated pagination token →
`ErrEC2PaginationTokenRepeated` (existing mapping); IAM additions:
**`ec2:DescribeAddresses`, `ec2:DescribeNatGateways`,
`ec2:DescribeRouteTables`**.

| Call (aws-sdk-go-v2 `service/ec2`) | Mapping |
|---|---|
| `DescribeAddresses(ctx, &ec2.DescribeAddressesInput{})` (unpaginated, regional) | one row per `Address`; `AllocationId` required (missing → unexpected response, as EC2-Classic no longer exists); `PublicIp` required and valid; `InstanceId` set → `bound_kind = instance`, `bound_ref = InstanceId`; else `NetworkInterfaceId` set → `network_interface`; name from `Name` tag |
| `ec2.NewDescribeNatGatewaysPaginator(c, &ec2.DescribeNatGatewaysInput{MaxResults: aws.Int32(1000)})` | rows for every state except `deleted` (a deleted gateway is returned for about an hour; it is treated as absent so it exits through `missing_sweep`); `eip_refs` = sorted non-empty `NatGatewayAddresses[].AllocationId` |
| `ec2.NewDescribeRouteTablesPaginator(c, &ec2.DescribeRouteTablesInput{MaxResults: aws.Int32(100)})` | one row per table; `is_main` = any association with `Main`; `subnet_refs` from associations with `SubnetId`; routes from `Routes[]` (destination from `DestinationCidrBlock`, `DestinationIpv6CidrBlock` or `DestinationPrefixListId`; next hop from the one non-empty target field, `GatewayId` classified by prefix `igw-`/`vgw-`/`vpce-`/`local`); `PropagatingVgws[].GatewayId` |

Tags inline (`Tags`), `TagsObserved = true` always.

### Migration 00031_create_aliyun_network_edge_assets.sql

```sql
-- +goose Up
CREATE TABLE aliyun_eips (
  id                   BIGSERIAL   PRIMARY KEY,
  cloud_account_id     BIGINT      NOT NULL REFERENCES cloud_accounts(id),
  allocation_id        TEXT        NOT NULL,
  name                 TEXT        NOT NULL DEFAULT '',
  region               TEXT        NOT NULL,
  ip_address           INET        NOT NULL,
  native_status        TEXT        NOT NULL DEFAULT '',
  bound_kind           TEXT        NOT NULL DEFAULT '',
  bound_ref            TEXT        NOT NULL DEFAULT '',
  bound_region         TEXT        NOT NULL DEFAULT '',
  private_ip           INET,
  bandwidth_mbps       INTEGER,
  internet_charge_type TEXT        NOT NULL DEFAULT '',
  isp                  TEXT        NOT NULL DEFAULT '',
  tags                 JSONB       NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(tags) = 'object'),
  tags_observed_at     TIMESTAMPTZ,
  native_details       JSONB       NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(native_details) = 'object'),
  last_seen_at         TIMESTAMPTZ NOT NULL,
  created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
  deleted_at           TIMESTAMPTZ,
  CONSTRAINT ck_aliyun_eips_bound CHECK (bound_kind IN ('', 'instance', 'network_interface', 'nat_gateway', 'load_balancer', 'havip', 'other')
                                         AND (bound_kind = '') = (bound_ref = ''))
);
CREATE UNIQUE INDEX uq_aliyun_eips_keytuple ON aliyun_eips(cloud_account_id, region, allocation_id);
CREATE INDEX idx_aliyun_eips_live       ON aliyun_eips(cloud_account_id, region, last_seen_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX idx_aliyun_eips_last_seen  ON aliyun_eips(last_seen_at);
CREATE INDEX idx_aliyun_eips_bound      ON aliyun_eips(cloud_account_id, region, bound_kind, bound_ref);
CREATE INDEX idx_aliyun_eips_ip_address ON aliyun_eips(ip_address);
CREATE INDEX idx_aliyun_eips_tags       ON aliyun_eips USING GIN (tags);

CREATE TABLE aliyun_nat_gateways (
  id               BIGSERIAL   PRIMARY KEY,
  cloud_account_id BIGINT      NOT NULL REFERENCES cloud_accounts(id),
  nat_gateway_id   TEXT        NOT NULL,
  name             TEXT        NOT NULL DEFAULT '',
  region           TEXT        NOT NULL,
  native_status    TEXT        NOT NULL DEFAULT '',
  nat_type         TEXT        NOT NULL DEFAULT '',
  network_type     TEXT        NOT NULL DEFAULT '',
  spec             TEXT        NOT NULL DEFAULT '',
  network_ref      TEXT        NOT NULL DEFAULT '',
  subnet_ref       TEXT        NOT NULL DEFAULT '',
  addresses        JSONB       NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(addresses) = 'array'),
  eip_refs         TEXT[]      NOT NULL DEFAULT '{}' CHECK (aap_valid_text_array(eip_refs, 128, true)),
  tags             JSONB       NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(tags) = 'object'),
  tags_observed_at TIMESTAMPTZ,
  native_details   JSONB       NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(native_details) = 'object'),
  last_seen_at     TIMESTAMPTZ NOT NULL,
  created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  deleted_at       TIMESTAMPTZ
);
CREATE UNIQUE INDEX uq_aliyun_nat_gateways_keytuple ON aliyun_nat_gateways(cloud_account_id, region, nat_gateway_id);
CREATE INDEX idx_aliyun_nat_gateways_live        ON aliyun_nat_gateways(cloud_account_id, region, last_seen_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX idx_aliyun_nat_gateways_last_seen   ON aliyun_nat_gateways(last_seen_at);
CREATE INDEX idx_aliyun_nat_gateways_network_ref ON aliyun_nat_gateways(cloud_account_id, region, network_ref);
CREATE INDEX idx_aliyun_nat_gateways_eip_refs    ON aliyun_nat_gateways USING GIN (eip_refs);
CREATE INDEX idx_aliyun_nat_gateways_tags        ON aliyun_nat_gateways USING GIN (tags);

CREATE TABLE aliyun_route_tables (
  id               BIGSERIAL   PRIMARY KEY,
  cloud_account_id BIGINT      NOT NULL REFERENCES cloud_accounts(id),
  route_table_id   TEXT        NOT NULL,
  name             TEXT        NOT NULL DEFAULT '',
  region           TEXT        NOT NULL,
  native_status    TEXT        NOT NULL DEFAULT '',
  network_ref      TEXT        NOT NULL DEFAULT '',
  vrouter_id       TEXT        NOT NULL DEFAULT '',
  route_table_type TEXT        NOT NULL DEFAULT '',
  associate_type   TEXT        NOT NULL DEFAULT '',
  subnet_refs      TEXT[]      NOT NULL DEFAULT '{}' CHECK (aap_valid_text_array(subnet_refs, 128, true)),
  routes           JSONB       NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(routes) = 'array'),
  route_count      INTEGER     NOT NULL DEFAULT 0,
  routes_digest    CHAR(64)    NOT NULL,
  tags             JSONB       NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(tags) = 'object'),
  tags_observed_at TIMESTAMPTZ,
  native_details   JSONB       NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(native_details) = 'object'),
  last_seen_at     TIMESTAMPTZ NOT NULL,
  created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  deleted_at       TIMESTAMPTZ,
  CONSTRAINT ck_aliyun_route_tables_count CHECK (route_count = jsonb_array_length(routes))
);
CREATE UNIQUE INDEX uq_aliyun_route_tables_keytuple ON aliyun_route_tables(cloud_account_id, region, route_table_id);
CREATE INDEX idx_aliyun_route_tables_live        ON aliyun_route_tables(cloud_account_id, region, last_seen_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX idx_aliyun_route_tables_last_seen   ON aliyun_route_tables(last_seen_at);
CREATE INDEX idx_aliyun_route_tables_network_ref ON aliyun_route_tables(cloud_account_id, region, network_ref);
CREATE INDEX idx_aliyun_route_tables_subnet_refs ON aliyun_route_tables USING GIN (subnet_refs);
CREATE INDEX idx_aliyun_route_tables_tags        ON aliyun_route_tables USING GIN (tags);

-- +goose Down
DELETE FROM assets_changes WHERE provider = 'aliyun' AND family IN ('eip','nat_gateway','route_table');
DROP TABLE IF EXISTS aliyun_route_tables;
DROP TABLE IF EXISTS aliyun_nat_gateways;
DROP TABLE IF EXISTS aliyun_eips;
```

Counts: **47 tables incl. Goose (46 business)**; head 31.

### Aliyun collection (PR 5)

Unit `network_edge/<region>`; one `vpc-20160428/v7` client from the existing
`vpcClient`; page-number APIs use the existing `pages` guard (declared total,
echoed size, no short middle page, unique IDs); token APIs reject repeated
tokens and stop at 100 pages per table (`43210`). RAM additions:
**`vpc:DescribeEipAddresses`, `vpc:DescribeNatGateways`,
`vpc:DescribeRouteTableList`, `vpc:DescribeRouteEntryList`**.

| Call | Mapping |
|---|---|
| `DescribeEipAddressesWithContext(ctx, &vpc.DescribeEipAddressesRequest{RegionId, PageNumber, PageSize: 100})` | `AllocationId`, `IpAddress` (valid, required), `Status`, `InstanceType` → `bound_kind` (`EcsInstance` instance, `NetworkInterface` network_interface, `Nat` nat_gateway, `SlbInstance` load_balancer, `HaVip` havip, other non-empty → other), `InstanceId` → `bound_ref`, `InstanceRegionId` → `bound_region`, `PrivateIpAddress`, `Bandwidth`, `InternetChargeType`, `ISP`, `Name`; native details allowlist `{allocation_time, mode, resource_group_id}` |
| `DescribeNatGatewaysWithContext(ctx, &vpc.DescribeNatGatewaysRequest{RegionId, PageNumber, PageSize: 50})` | `NatGatewayId`, `Name`, `Status`, `NatType`, `NetworkType`, `Spec`, `VpcId` → `network_ref`, `NatGatewayPrivateInfo.VswitchId` → `subnet_ref`, `IpLists.IpList[]` → `addresses` (`AllocationId`, `IpAddress`, `PrivateIpAddress`, `UsingStatus`), `eip_refs` |
| `DescribeRouteTableListWithContext(ctx, &vpc.DescribeRouteTableListRequest{RegionId, PageNumber, PageSize: 50})` | `RouteTableId`, `RouteTableName`, `Status`, `VpcId`, `VRouterId`, `RouteTableType`, `AssociateType`, `VSwitchIds.VSwitchId[]` → `subnet_refs` |
| `DescribeRouteEntryListWithContext(ctx, &vpc.DescribeRouteEntryListRequest{RegionId, RouteTableId, MaxResult: 100, NextToken})` per table | `DestinationCidrBlock`, `NextHops.NextHop[]` (`NextHopType`, `NextHopId`; ECMP entries become one route per next hop), `Status`, `Type` → `origin`; a foreign `RouteTableId` in the response → `43210` |

**Tags:** EIP, NAT gateway and route table responses carry an inline `Tags`
set; the PR 5 SDK fixtures must prove its presence in the pinned SDK version.
If a set is absent from the pinned response model, that pair ships as
`not_collected` in `tagcap.go` (no extra tag call in Phase 2) and the table
keeps `tags = '{}'` with `tags_observed_at` NULL.

### Migration 00032_create_gcp_network_edge_assets.sql

```sql
-- +goose Up
CREATE TABLE gcp_addresses (
  id               BIGSERIAL   PRIMARY KEY,
  cloud_account_id BIGINT      NOT NULL REFERENCES cloud_accounts(id),
  address_id       TEXT        NOT NULL,
  name             TEXT        NOT NULL DEFAULT '',
  region           TEXT        NOT NULL,
  address          INET        NOT NULL,
  native_status    TEXT        NOT NULL DEFAULT '',
  network_tier     TEXT        NOT NULL DEFAULT '',
  users            TEXT[]      NOT NULL DEFAULT '{}' CHECK (aap_valid_text_array(users, 512, true)),
  bound_kind       TEXT        NOT NULL DEFAULT '',
  bound_ref        TEXT        NOT NULL DEFAULT '',
  tags             JSONB       NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(tags) = 'object'),
  tags_observed_at TIMESTAMPTZ,
  native_details   JSONB       NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(native_details) = 'object'),
  last_seen_at     TIMESTAMPTZ NOT NULL,
  created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  deleted_at       TIMESTAMPTZ,
  CONSTRAINT ck_gcp_addresses_bound CHECK (bound_kind IN ('', 'multiple', 'instance', 'router', 'load_balancer', 'other')
                                           AND (bound_kind IN ('', 'multiple')) = (bound_ref = ''))
);
CREATE UNIQUE INDEX uq_gcp_addresses_keytuple ON gcp_addresses(cloud_account_id, region, address_id);
CREATE INDEX idx_gcp_addresses_live      ON gcp_addresses(cloud_account_id, region, last_seen_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX idx_gcp_addresses_last_seen ON gcp_addresses(last_seen_at);
CREATE INDEX idx_gcp_addresses_bound     ON gcp_addresses(cloud_account_id, bound_kind, bound_ref);
CREATE INDEX idx_gcp_addresses_address   ON gcp_addresses(address);
CREATE INDEX idx_gcp_addresses_tags      ON gcp_addresses USING GIN (tags);

CREATE TABLE gcp_nat_gateways (
  id                 BIGSERIAL   PRIMARY KEY,
  cloud_account_id   BIGINT      NOT NULL REFERENCES cloud_accounts(id),
  nat_gateway_id     TEXT        NOT NULL,   -- "<router numeric id>/<nat name>"
  name               TEXT        NOT NULL DEFAULT '',
  region             TEXT        NOT NULL,
  router_ref         TEXT        NOT NULL DEFAULT '',
  network_ref        TEXT        NOT NULL DEFAULT '',
  nat_type           TEXT        NOT NULL DEFAULT '',
  ip_allocate_option TEXT        NOT NULL DEFAULT '',
  eip_refs           TEXT[]      NOT NULL DEFAULT '{}' CHECK (aap_valid_text_array(eip_refs, 512, true)),
  source_subnet_mode TEXT        NOT NULL DEFAULT '',
  subnet_refs        TEXT[]      NOT NULL DEFAULT '{}' CHECK (aap_valid_text_array(subnet_refs, 512, true)),
  tags               JSONB       NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(tags) = 'object'),
  native_details     JSONB       NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(native_details) = 'object'),
  last_seen_at       TIMESTAMPTZ NOT NULL,
  created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
  deleted_at         TIMESTAMPTZ
);
CREATE UNIQUE INDEX uq_gcp_nat_gateways_keytuple ON gcp_nat_gateways(cloud_account_id, region, nat_gateway_id);
CREATE INDEX idx_gcp_nat_gateways_live        ON gcp_nat_gateways(cloud_account_id, region, last_seen_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX idx_gcp_nat_gateways_last_seen   ON gcp_nat_gateways(last_seen_at);
CREATE INDEX idx_gcp_nat_gateways_network_ref ON gcp_nat_gateways(cloud_account_id, network_ref);
CREATE INDEX idx_gcp_nat_gateways_eip_refs    ON gcp_nat_gateways USING GIN (eip_refs);

CREATE TABLE gcp_route_tables (
  id               BIGSERIAL   PRIMARY KEY,
  cloud_account_id BIGINT      NOT NULL REFERENCES cloud_accounts(id),
  network_ref      TEXT        NOT NULL,   -- native ID: the network's canonical ref
  name             TEXT        NOT NULL DEFAULT '',
  region           TEXT        NOT NULL DEFAULT '' CHECK (region = ''),
  routes           JSONB       NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(routes) = 'array'),
  route_count      INTEGER     NOT NULL DEFAULT 0,
  routes_digest    CHAR(64)    NOT NULL,
  tags             JSONB       NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(tags) = 'object'),
  native_details   JSONB       NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(native_details) = 'object'),
  last_seen_at     TIMESTAMPTZ NOT NULL,
  created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  deleted_at       TIMESTAMPTZ,
  CONSTRAINT ck_gcp_route_tables_count CHECK (route_count = jsonb_array_length(routes) AND route_count > 0)
);
CREATE UNIQUE INDEX uq_gcp_route_tables_keytuple ON gcp_route_tables(cloud_account_id, network_ref);
CREATE INDEX idx_gcp_route_tables_live      ON gcp_route_tables(cloud_account_id, last_seen_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX idx_gcp_route_tables_last_seen ON gcp_route_tables(last_seen_at);

-- +goose Down
DELETE FROM assets_changes WHERE provider = 'gcp' AND family IN ('eip','nat_gateway','route_table');
DROP TABLE IF EXISTS gcp_route_tables;
DROP TABLE IF EXISTS gcp_nat_gateways;
DROP TABLE IF EXISTS gcp_addresses;
```

GCP NAT and route tables have no `tags_observed_at` (capability
`not_applicable`; projections emit `NULL`, like GCP networks). Counts: **50
tables incl. Goose (49 business)**; head 32.

### GCP collection (PR 6)

Compute v1 (`google.golang.org/api/compute/v1`) through the existing
`computeClient` with fixed endpoints; `MaxResults(500)`, the existing `pages`
guard and `partialWarning` handling; refs through `canonicalRef` (new kinds
`addresses`, `routers`, `routes`, `instances`, `forwardingRules`). IAM: all
three list permissions are in **Compute Viewer** (already required):
`compute.addresses.list`, `compute.routers.list`, `compute.routes.list`. No
new role, no new API enablement.

| Unit | Call | Mapping |
|---|---|---|
| `network_edge/<region>` | `client.Addresses.List(project, region)` | rows only for `addressType = EXTERNAL` (internal reservations are not EIPs and are skipped after the full listing; the listing stays authoritative); `Id` (numeric, required), `Name`, `Address` (valid, required), `Status`, `NetworkTier`, `Users[]` canonical and sorted; one user → `bound_kind` from its kind (`instances` instance, `routers` router, `forwardingRules`/`globalForwardingRules` load_balancer, else other) with `bound_ref` the canonical ref; several → `multiple`; `Labels` → tags (`TagsObserved = true`) |
| `network_edge/<region>` | `client.Routers.List(project, region)` | one row per `Router.Nats[]`: `nat_gateway_id = <router Id>/<nat Name>` (nat names are unique per router), `router_ref`, `network_ref` (router `Network`), `Type` (`PUBLIC`/`PRIVATE`) → `nat_type`, `NatIpAllocateOption`, `NatIps[]` canonical address refs → `eip_refs`, `SourceSubnetworkIpRangesToNat` → `source_subnet_mode`, `Subnetworks[].Name` canonical → `subnet_refs`; native details `{min_ports_per_vm, enable_endpoint_independent_mapping, log_filter}`. Routers without NATs produce no row. Auto-allocated NAT IPs (`AUTO_ONLY`) are not addresses and would need `routers.getRouterStatus` per router: not collected |
| `route/global` | `client.Routes.List(project)` | routes grouped by canonical `Network`; one row per network: `name` = network name, `routes[]` with `destination = DestRange`, next hop from the one set `NextHop*` field (`NextHopGateway` default internet gateway → internet_gateway, `NextHopInstance` instance with canonical ref, `NextHopIp` ip, `NextHopVpnTunnel` vpn_tunnel, `NextHopIlb` internal_load_balancer, `NextHopPeering` vpc_peering, `NextHopNetwork`/subnet routes → local, `NextHopHub` ncc_hub), `RouteStatus` → state, `RouteType` → origin, `Priority`, `Name`; route `Tags` (instance network tags the route applies to) are kept on the route object as `instance_tags` |

Dynamic routes learned by Cloud Router (`routers.getRouterStatus`) and
peering routes (`networks.listPeeringRoutes`) are not returned by
`routes.list` and are not collected; the route table detail says "Static and
subnet routes only".

### Projection v1 extension

`projection_version` stays 1 (D8). Only these fields are compared:

| Family | Fields |
|---|---|
| eip | `public_ip` (canonical); `bound_kind`; `bound_ref` (`""` when unbound) |
| nat_gateway | `status` (raw native: AWS `state`, Aliyun `native_status`, GCP `""`); `eip_refs` (sorted) |
| route_table | `subnet_refs` (sorted; `[]` for GCP); `is_main` (AWS boolean; `null` for Aliyun and GCP); `route_count`; `routes_digest` |

EIP `native_status` (`Associating`, `InUse`, …) is excluded as transitional
noise; the binding fields carry the meaningful change. Route tables are
tracked by digest: an `updated` row says *that* routes changed (with
`route_count` before/after), and the detail shows the current routes; the
full route list is never copied into change rows. `changes.Raw` gains
`PublicIP`, `BoundKind`, `BoundRef`, `EIPRefs`, `SubnetRefs`, `IsMain`,
`RouteCount`, `RoutesDigest`; `rawColumnsFor` adds per (provider, family):

| Provider | eip | nat_gateway | route_table |
|---|---|---|---|
| aws | `host(public_ip), bound_kind, bound_ref` | `state, eip_refs` | `subnet_refs, is_main, route_count, routes_digest` |
| aliyun | `host(ip_address), bound_kind, bound_ref` | `native_status, eip_refs` | `subnet_refs, NULL::boolean, route_count, routes_digest` |
| gcp | `host(address), bound_kind, bound_ref` | `''::text, eip_refs` | `'{}'::text[], NULL::boolean, route_count, routes_digest` |

The pre-read memory model is unchanged (one projection per live row); the 1B
heap budget is re-checked for the new unit at 5k rows (route tables) because
the stored digest keeps the projection small.

### Fencing, rounds, baselines, cascades

No new mechanism. The new units take attempts and DB sweep times, are fenced
by their `assets_sync_units` row, settle in the publish transaction, appear in
`planned_units`, coverage and health, start in **baseline mode** (no
`first_seen` flood on the first round after upgrade), honour the kill switch
and gaps, and are pruned with their rounds. Cascades soft-delete the new
tables (GCP `gcp_route_tables` is global and skipped on region removal) and
record one exit per live row. The neighbour-seeded binding dbtests and the
`changematrix` gate cover every new provider × unit; `TestChangesSDKRecording`
gains the new units per provider (empty baseline, populated, changed — EIP
rebind, NAT EIP swap, one route added — empty round, populated again).

### Tag capability and data policies

| | eip | nat_gateway | route_table |
|---|---|---|---|
| aws | supported | supported | supported |
| aliyun | supported (or `not_collected`, see PR 5) | supported (idem) | supported (idem) |
| gcp | supported (labels) | not_applicable | not_applicable |

No pair requires evidence (no rows existed before collection). The new
families belong to policy family `network`, which allows no conditions, so
grant predicates are `account`-only for them; `taglessProviders(network)` is
recomputed from the table but is used only by tag conditions, which `network`
grants cannot carry. Tag filters (`tag_key`, `tag_op`, `tag_value`) work on
the three new lists exactly as on VPCs.

### Lists, details, search

- **APIs** (`assets:resource:read`, shared `ListQuery` and `query.Filter`):
  `GET /assets/eips`, `/assets/eips/:asset_key`, `/assets/nat-gateways`,
  `/assets/nat-gateways/:asset_key`, `/assets/route-tables`,
  `/assets/route-tables/:asset_key`, each with `/related` and `/changes`.
  Filters: provider, account, project, region, `q`, tags, `include_deleted`,
  plus `network_ref` (NAT, route table), `bound_kind` and `unbound=true`
  (EIP), `state` (NAT; raw native status equality).
- **Projections** (`query/eips.go`, `nat_gateways.go`, `route_tables.go`)
  follow `projection()`; facts expose the typed columns above; `routes` are
  returned only by the detail (lists return `route_count`).
- **UI** (network type switch): EIPs list (address, binding with link,
  provider, account, region, status, tags), NAT gateways (VPC, subnet, EIPs,
  status, type), Routes (VPC, main/associations, route count); details with
  facts, Related, History; route table detail shows a routes table sorted by
  destination with next-hop links (R15).
- **Search:** `family` accepts `eip`, `nat_gateway`, `route_table`. EIP:
  text, `ip` equality on public and private address, `cidr` within; NAT: text,
  `ip` equality on its `addresses` public/private IPs; route table: text only
  (`ip`/`cidr` never match, like firewalls). Search groups (EIPs, NAT
  gateways, Routes) render for scopes containing `network`.
  `searchFamilies` gains the narrow relations; no index change.

### Network edge relationships

| ID | Edge (forward / reverse group) | AWS | Aliyun | GCP |
|---|---|---|---|---|
| R4 | instance → eip / eip → instance | `e.bound_kind = 'instance' AND e.bound_ref = i.instance_id` | `e.bound_kind = 'instance' AND e.bound_ref = i.instance_id AND e.bound_region = i.region` | `a.bound_kind = 'instance' AND a.bound_ref = 'projects/'‖project_id‖'/zones/'‖i.zone‖'/instances/'‖i.name` |
| R10 | nat_gateway → vpc / vpc ← nat gateways | `n.vpc_id = v.vpc_id` | `n.network_ref = v.native_ref` | `n.network_ref = v.native_ref` |
| R11 | nat_gateway → subnet / subnet ← nat gateways | `n.subnet_id = s.subnet_id` | `n.subnet_ref = vs.subnet_id` | `subnet ref ∈ n.subnet_refs` when `source_subnet_mode = LIST_OF_SUBNETWORKS`; otherwise the group shows the mode ("All subnetworks in region") and no list |
| R12 | nat_gateway → eip / eip → nat gateway | `e.allocation_id ∈ n.eip_refs` | `e.allocation_id ∈ n.eip_refs` | `'projects/'‖project_id‖'/regions/'‖a.region‖'/addresses/'‖a.name ∈ n.eip_refs` |
| R13 | route_table → vpc / vpc ← route tables | `rt.vpc_id = v.vpc_id` | `rt.network_ref = v.native_ref` | `rt.network_ref = n.native_ref` |
| R14 | route_table → subnet / subnet ← route tables | `s.subnet_id ∈ rt.subnet_refs` (the main table additionally reads "Main: applies to subnets without an explicit association", never a derived list) | `vs.subnet_id ∈ rt.subnet_refs` | not_applicable |
| R15 | route_table → next hops (nat_gateway, instance) / nat gateway ← route tables | `routes[].next_hop_kind = 'nat_gateway'` joined on `nat_gateway_id`; `instance` on `instance_id` | `nat_gateway` on `nat_gateway_id`; `instance` on `instance_id` | `instance` on the canonical instance ref |

Reverse R15 ("route tables pointing at this NAT gateway") uses
`routes @> '[{"next_hop_kind":"nat_gateway","next_hop_ref":"…"}]'` on the
account's route tables of the region (no extra index; route tables per
region are few). The VPC Related card adds NAT gateways and route tables; the
instance card adds EIPs.

## PR 7 design: host lookup

### Consumer extension

```go
// Purpose names why a module resolves a host to an instance. Unknown values
// are rejected; the purpose is logged (payload-free), never audited.
type Purpose string

const (
	PurposeDockerHost     Purpose = "docker_host"
	PurposeKubernetesNode Purpose = "kubernetes_node"
)

type InstanceHint struct {
	Key        string       // caller's correlation key, echoed
	ProviderID string       // Kubernetes spec.providerID, may be empty
	Private    []netip.Addr // node InternalIP or a private host IP literal
	Public     []netip.Addr // node ExternalIP or a public host IP literal
}

type InstanceMatch struct {
	Key       string
	Status    string // matched | not_found | ambiguous | not_applicable
	MatchedBy string // provider_id | private_ip | public_ip | ""
	Instance  *Instance
}

// MatchInstances resolves up to 500 hints in one read-only transaction.
MatchInstances(ctx context.Context, g datascope.Grants, p Purpose, hints []InstanceHint) ([]InstanceMatch, error)
```

- **Tiers, first applicable wins:** a parseable provider ID is used **alone**
  (no IP fallback, because private IPs repeat across networks and a fallback
  could link a different instance); else private addresses; else public
  addresses (instance NIC public addresses, which include associated EIPs;
  EIP rows whose binding resolves to a readable instance count as that
  instance). Several distinct readable instances in the deciding tier →
  `ambiguous` with no instance; none → `not_found`. A hint with no provider ID
  and no IP literal → `not_applicable`.
- **Provider IDs:** AWS `aws:///<zone>/<instance-id>` (also `aws:///<instance-id>`)
  → `aws_instances.instance_id` (and `availability_zone` when given);
  GCP `gce://<project>/<zone>/<name>` → `gcp_instances` with that zone and
  name on accounts whose `project_id` equals the project; Aliyun
  `<region>.<instance-id>` (ACK) → `aliyun_instances` by region and
  instance ID. Anything else is ignored (falls through to the IP tiers only
  when no provider ID was given, never for an unparseable one: an
  unparseable non-empty provider ID → `not_applicable`).
- **Scope:** every tier runs over the instance projection with
  `Grants.Predicate(instance)` and the live-account join; hidden instances
  never count toward ambiguity (the existing Consumer rule).
- **Indexed paths:** IDs by `= ANY(…)` per provider; AWS private/public IPs by
  `private_ip = ANY(?::inet[])` / `public_ip = ANY(…)` (existing btree on
  `private_ip`; `public_ip` gets none — Docker host batches are ≤ 100);
  Aliyun/GCP addresses by `network_interfaces @> '[{"private_ipv4": ["…"]}]'`
  (existing `jsonb_ops` GIN) per hint, then verified in Go with the change
  normaliser. **Gate:** a parity test asserts every collector writes NIC
  addresses in `netip.Addr.String()` form, so the containment prefilter cannot
  miss a stored spelling.
- Logs `assets.consumer.match` (debug: purpose, hint count, matched count,
  duration). No audit rows (read path). The existing four methods keep their
  contract.

### Docker and Kubernetes routes

Composition root (`cmd/optimus/server.go`) passes the assets module's
`Consumer` and its `ScopeMiddleware()` into the Docker and Kubernetes module
constructors as an optional `CloudInstanceMatcher`; when nil (tests, or
assets disabled) the routes are not mounted. Both modules import only
`internal/modules/assets` (Consumer types) and `assets/scope` (Grants).

| Route | Gates (nested groups) | Behaviour |
|---|---|---|
| `GET /docker/hosts/cloud-instances?ids=1,2,…` (≤ 100 ids) | `docker:environment:read` → `assets:resource:read` → asset scope middleware | Reads the host rows; `host` that is an IP literal becomes a private (RFC 1918/ULA/CGNAT) or public hint; hostnames → `not_applicable` (never resolved); unknown ids are omitted |
| `GET /k8s/clusters/:id/nodes/cloud-instances[?name=…]` | `k8s:cluster_resource:read` → `assets:resource:read` → asset scope middleware | Lists nodes live (fresh client, read-only, `k8s/apierr` normalisation); the first 500 nodes in name order are matched and the response carries `truncated: true` beyond that; hint = `spec.providerID`, `InternalIP`, `ExternalIP` |

Response: `{items: [{key, status, matched_by, instance: {asset_key, provider,
name, native_id, state, region, zone, cloud_account_id, cloud_account_name}}]}`;
`instance` is null unless `matched`; account identifiers are trimmed with
`hideAccountIdentity` semantics (no `project_id` in this shape at all).

### UI

- **Docker › Hosts:** a "Cloud instance" column rendered only with
  `v-permission="'assets:resource:read'"`; one batch request per page load
  after the host list resolves (dropped on host-list reload, permission
  change or unmount); cells: link to `/assets/instances/:key` with provider
  icon and name, "Ambiguous" (tooltip: several visible instances share this
  address), "—" for not found, "Hostname (not resolved)" for not applicable.
  The host detail drawer shows the same row.
- **Kubernetes › Nodes:** the same column and node-detail row, one batch per
  node list load for the selected cluster (late responses dropped after
  cluster change).
- No auto-selection, no background polling.

## Scope rules (summary)

| Read | Function codes | Row rule |
|---|---|---|
| Change list, timeline | `assets:resource:read` | Phase 2 read rule (current asset row via family detail with `include_deleted`; live account; deleted assets only for whole-account readers) |
| Change `run_id`/`round_id`, `UnitCoverage` | + `assets:sync:read` | + whole-account read of the account |
| `HistoryFacts` | `assets:resource:read` | global facts, no row |
| Overview counts, tag gaps | `assets:resource:read` | `Grants.Predicate(policy family)` per family, live rows of live accounts |
| Overview sync | + `assets:sync:read` | `WholeAccountReadPredicate` (round summary) |
| Related | `assets:resource:read` | source: family detail (live only); each target group: `Predicate(target family)`; hidden = absent |
| New family lists/details/search | `assets:resource:read` | `Predicate(network)` |
| Host lookup | Docker/K8s read code + `assets:resource:read` | `Predicate(instance)`; hidden instances never count |

The zero `Grants` value denies every read above; `scope.System()` is used
only for the startup read of `available_since`.

## Permissions, menus and i18n

- **No new permission codes** (D6); `codes.go`, `make dump-perms` and
  `make perm-check` unchanged. The Permissions section of
  `docs/architecture/inventory.md` states that `assets:resource:read` covers
  every inventory family, change history, relationships and the overview.
- **Menu matrix gate** (PR 2, extended in PR 4 for network types): none;
  account only (Sync Center › Accounts only, no Overview); resource only
  (Overview, Inventory all sections, no sync tile, no run links, no
  coverage); sync only (nothing); sync + resource (Overview with sync tile,
  run links and coverage for whole-account rows); account + sync without
  resource (Sync Center › Accounts only); all. Each asserts sidebar, first
  accessible section (`compute`), active menu, hidden single-section switcher,
  network type switch, and no unauthorised requests (no `/overview` sync
  branch call is made separately; it is one response).
- **i18n keys** (zh-CN/en-US parity, `bun run i18n:check`):
  `menu.assets.overview`, `menu.assets.compute`, `menu.assets.network`,
  `menu.assets.changes`, `menu.assets.eips`, `menu.assets.nat_gateways`,
  `menu.assets.routes`; `assets.changes.kind.*` (6), `assets.changes.evidence.*`
  (2), `assets.changes.source.*` (3), `assets.changes.field.*` (all v1 fields),
  `assets.changes.window.*`, `assets.changes.empty.*`,
  `assets.changes.coverage.*` (deployment, baseline, baseline_pending,
  gap_open, gap_ended, retention, retention_disabled, oldest, hidden,
  recording_disabled); `assets.overview.*` (tiles, cards, empty states);
  `assets.related.*` (group names, `not_visible`, `not_collected`,
  `not_collected_yet`, `not_applicable`, `out_of_scope`, `more_in_list`,
  `targets_service_accounts`, `main_table_hint`, `all_subnetworks`);
  `assets.eip.*`, `assets.nat_gateway.*`, `assets.route_table.*`
  (incl. `next_hop_kind.*` for every normalized kind and `static_only`);
  `assets.sync.resource_type.network_edge`, `.route`;
  `assets.host_lookup.*` (matched, not_found, ambiguous, not_applicable,
  hostname); `docker.hosts.cloud_instance`, `k8s.nodes.cloud_instance`;
  data-policy help text for `network`.

## Performance budgets and measurement method

**Method (all PRs).** The opt-in harness `tests/perf` (`-tags dbtest`,
`OPTIMUS_PERF=1`, results and `EXPLAIN (ANALYZE, BUFFERS)` plans to
`OPTIMUS_PERF_OUT`), PostgreSQL `17-alpine` defaults, 4 CPU / 6 GiB Colima,
warm buffers, each seed vacuumed, analysed and checkpointed before timing,
30 iterations, p50 = 16th and p95 = 29th of 30 sorted samples, client time of
the repository/service call through the dockertest port forward. The
instrumentation-free run (`go test -tags dbtest -count=1 -timeout 3h
./tests/perf/ -run '<PR tests>' -v`) decides every budget; `-race` project
gate runs report timings only. Each read asserts its result (totals, page
occupancy, edge counts) before timing. Every read runs under **three
scopes**: `System()`, an all-accounts unconditional grant, and a one-account
conditional instance grant (region + tag exact) combined with a one-account
network grant, so predicate cost is measured, not only `TRUE`. Results go
into `docs/architecture/inventory.md` beside the 1A/1B tables.

**Models.**

- *History model:* 20 AWS accounts × 5 regions; 50,000 live rows in each of
  the five existing AWS families spread evenly; 180 days × 6,250 change rows
  per day (the 1B churn model: 1,250 `updated`, 2,500 `first_seen`, 2,500
  `missing_sweep`) with `observed_at` spread over the day = 1,125,000 rows;
  plus 1,000 cascade exits on one account.
- *Inventory model:* the 1A model at N = 5,000 and 50,000 rows per AWS
  family table, all eight families (PR 4 adds the three new tables at
  N/10, route tables with 20 routes each).
- *Host model:* 50,000 instances per provider table (AWS, Aliyun, GCP),
  Aliyun/GCP with 1–2 NICs and 2–4 addresses each.

| PR | Read / write | Budget (p95, instrumentation-free) |
|---|---|---|
| 1 | `GET /changes`, 7-day window, first page (50), each scope | ≤ 300 ms |
| 1 | `GET /changes`, 31-day window, `kind=missing_sweep`, deep cursor (page 20) | ≤ 500 ms |
| 1 | Asset timeline, first page (20), asset with 500 rows | ≤ 50 ms |
| 1 | `UnitCoverage` (unit row + oldest-entry probe) | ≤ 20 ms |
| 2 | `GET /overview`, inventory model N = 5,000 | ≤ 300 ms |
| 2 | `GET /overview`, N = 50,000 | ≤ 1.5 s (gate); a breach triggers the decision below, not a relaxed budget |
| 3 | `/related` instance (all groups), VPC with 1,000 instances (reverse groups) | ≤ 150 ms each, at N = 50,000 |
| 3 | Instance and database publish with the new columns vs PR 2 baseline, 50k zero-change | ≤ max(10 % of off p95, 100 ms) |
| 4 | `network_edge` publish, recording on, N = 1,000 / 5,000 rows across the three tables, zero-change and mass change (every EIP rebound, 10 % routes changed) | 5k mass change ≤ 2 s; heap high-water ≤ 32 MiB above off |
| 4 | Rounds storage: 1B rounds model with 5 AWS types per region | `planned_units` ≤ 200 MB (see below) |
| 4 | Search EIP `ip`, NAT text, at N = 50,000 | ≤ 1.5 s (the existing IP trigger) |
| 7 | `MatchInstances`, 500 Kubernetes hints (provider IDs) and 100 Docker hints (IPs), host model | ≤ 300 ms each |

**Overview breach decision (PR 2, before merge):** if the 50k budget fails,
PR 2 splits `counts` into per-family requests issued by the UI in parallel
(same scope rules) before considering any count cache; a cache or summary
table is out of scope for Phase 2.

### Rounds storage re-measure

1B measured `planned_units` at 150 MiB (157 MB) for 20 units per round; one
more unit per region gives about 25 / 20 × 157 MB ≈ 196 MB, at the 200 MB
threshold. PR 4 re-runs `TestPerfRoundsStorage` with five AWS types; if
`sum(pg_column_size(planned_units))` exceeds 200 MB, **PR 4 adds the
deduplicated plan table to 00030 before merge** (1B's documented fallback;
table counts recalculated) instead of relaxing the threshold.

## IP search index decision

The 1B decision named Phase 2 as owner. **Resolved: still deferred.** Phase 2
edges join by native ID, not address; host lookup uses the existing AWS btree
and the existing NIC GIN containment as indexed prefilters (with a stored-form
parity gate), so no address relation is needed. EIP/NAT IP search reads small
tables. The pull-forward triggers stay (> 50k rows in one family in a real
installation, or IP search p95 > 1.5 s), now measured also for EIP search in
PR 4.

## Rollout and upgrade

- **PR 1, 2, 7:** no migration. PR 2 needs `optimus seed` (adds
  `assets.overview`, idempotent, IDs preserved); until seeded, `/assets/overview`
  is reachable by URL only through the static route and the sidebar lacks it.
- **PR 3 (00029):** additive nullable columns and indexes on the instance and
  database tables (index builds take a write lock for their duration inside
  the Goose transaction; at 50k rows per table this is sub-second). Existing
  rows read `not_collected` until their unit's next successful sweep. Every
  writer must run PR 3 code (a pre-00029 writer would leave refs NULL; it is
  safe, only less complete). No IAM change.
- **PR 4–6 (00030–00032):** new units are planned on the first round after
  upgrade and start in baseline mode (no `first_seen` flood). **Operators
  update IAM/RAM before upgrading** (AWS three EC2 actions, Aliyun four VPC
  actions; GCP none). Without them the `network_edge` unit fails with
  `43202` and the round is `partial`, which is the truthful outcome; existing
  units are unaffected. The release notes list the actions and the
  `network` policy family widening (D1). Recommended: release PR 4–6
  together so no provider shows empty EIP/NAT/route lists while its
  collector is missing; if released apart, the new lists' provider filter
  offers only collected providers and an info line names them.
- **Release checks per migration:** head and table counts in
  `scripts/release/smoke.py`, `scripts/release/test_release.py`,
  `cmd/optimus/migrate_test.go`, `migrations/embed_test.go` (names, expected
  slice, count), the multicloud acceptance tests (business tables non-empty
  before downgrade: the new tables are seeded there) — 41 → 41 (00029) → 44 →
  47 → 50.
- **Downgrade:** each Down is tested; 00030 Down deletes new-family change
  rows, new-unit runs and unit rows before restoring the CHECKs.

## Test strategy

- **Unit:** relcap and tagcap tables; route canonicalization and digest
  (stable across input order, sensitive to each field); next-hop mapping per
  native type; EIP binding classification; provider-ID parser (AWS both
  forms, GCP, ACK, malformed); IP literal classification; change cursor
  encode/decode; window validation; `unitspec.UnitFor` inverse of every
  descriptor.
- **dbtest (`-tags dbtest`, migrated DB per test):** the read-rule gate
  (change IDs equal detail-readable assets for every grant shape, including
  deleted assets, region-removed assets, deleted accounts, Aliyun database
  evidence and conditions evaluated on the current row after a tag change);
  keyset paging completeness (no duplicates or gaps across pages with ties on
  `observed_at`); coverage gating; overview counts equal the family list
  totals for each scope; related groups never contain or count a target the
  scope hides (swap-the-grant tests) and render identically for hidden and
  nonexistent targets; neighbour-seeded binding tests for every new unit;
  cascades over the new tables (region removal skips `gcp_route_tables`);
  Consumer tiers, ambiguity with hidden duplicates, provider-ID precedence.
- **SDK fixtures:** per provider, HTTP transport fixtures for every new call
  (pagination, repeated tokens, malformed refs/IPs → `43210`, denial →
  `43202`), `TestChangesSDKRecording` extended to the new units; Aliyun tag
  presence fixture (PR 5).
- **changematrix:** every new provider × unit through the real engine.
- **Web (Vitest):** Changes URL state (Back, reload, cursor drop on filter
  change, late responses), History tab empty states and coverage wording in
  both locales, Overview tiles per permission combination, network type
  switch and redirects (query and hash kept), Related card states, Docker and
  Kubernetes cloud-instance columns hidden without `assets:resource:read` and
  making no request, menu matrix.
- **Manual (`docs/testing/inventory.md`, separate from fixtures):** real
  provider acceptance for each new family, a Docker host on an EC2 instance,
  an EKS/GKE/ACK node; recorded separately from CI evidence.

## Acceptance criteria

| Scenario | Must hold |
|---|---|
| Region-limited instance reader opens Changes | Only changes of instances in the granted regions, evaluated on the current rows; no VPC changes without `network`; deleted instances absent |
| Whole-account reader | Sees deleted assets' history, run links (with sync codes) and coverage |
| Account deleted | Its change rows disappear for everyone, including `account_deleted` rows |
| Tag condition changes after the change happened | The change follows the current row's visibility |
| Kill switch off | Changes page shows "Recording is disabled"; coverage shows the open gap |
| Fresh install at head ≥ 28 | `available_since` = install migration time; no "history since" single date anywhere |
| Overview with resource read only | No sync tile, no sync request; counts equal the list totals |
| Instance reader without `network` | Related VPC group `out_of_scope`; the instance's own NIC refs still visible on the instance |
| Network reader without `instance` | VPC Related has no instance group content and no instance count |
| Instance referencing a hidden firewall | Item shows only the group ID from the instance row, `visible: false`, same as a deleted firewall |
| Pre-sweep rows after 00029 | Related shows "Not collected yet" |
| New unit denied by IAM | `network_edge` failed `43202`, round `partial`, other units success, nothing soft-deleted |
| AWS NAT gateway deleted | Leaves via `missing_sweep` on the next complete sweep, never as a stored `deleted` row |
| Route added to a table | One `updated` row with `route_count` and `routes_digest` changed |
| K8s node with provider ID of a hidden instance | `not_found`, no IP fallback, even if another visible instance has the node IP |
| Docker host with a hostname | `not_applicable`, no DNS query |
| Two visible instances share the host's private IP | `ambiguous`, no link |
| User without `assets:resource:read` on Docker/Kubernetes pages | No column, no lookup request |

## Constraints kept

Read-only cloud access (new calls are list/describe only); only authoritative,
complete, successful, fenced sweeps soft-delete (filtered listings such as
GCP EXTERNAL addresses and AWS non-deleted NAT gateways are complete over the
whole listing); cron writes runs, fences and change rows, never audit rows;
credentials only through `credentials.Consumer` with the sync purpose; no raw
SDK payload logged or stored; append-only migrations 00029–00032; every new
read takes `scope.Grants`, zero denies, grants evaluated one at a time;
deleted accounts hidden; envelope and `apperr`; permissions only in
`codes.go` (unchanged); menu, API and UI ship together; locale parity;
lowercase kebab-case paths; list-page layout with the documented Changes
paging exception; only approved list state retained; Kubernetes endpoints
stay read-only with a fresh client per request.

## Resolved decisions

| Question | Decision |
|---|---|
| New policy family for EIP/NAT/routes | No: map to `network` (D1) |
| One unit per family or one shared unit | One `network_edge` per region, GCP `route` global (D2) |
| Relationship table | No: stored refs + read-time joins (D3) |
| Hidden related assets | Rendered exactly like missing ones (D4) |
| Change list totals | No total; 31-day window, keyset (D5) |
| Change permission code | None; coverage and run links need sync codes + whole-account read (D6) |
| GCP route tables | One synthesized row per network (D7) |
| Projection for new families | v1 extended; route lists by digest (D8) |
| Host lookup fallback | Provider ID alone when present; IPs otherwise; ambiguity never resolved (D9) |
| History start date | Goose apply time of 00028 plus separate coverage facts (D10) |
| IP search index | Still deferred, triggers unchanged |
| Relationship fields in change records | Not in Phase 2 |
| Storage section, load balancers | Phase 3 |

## Open decisions

None blocking. Measured values (overview at 50k, rounds storage with five
types, publish heap for `network_edge`) are recorded in the architecture
document, and the named fallbacks apply (per-family overview requests;
deduplicated plan table inside 00030).

## Left to the builder

- Exact SQL shape of the change-list merge within the binding rules
  (per-account keyset, predicate before limit, exact top-N).
- Projection SQL for the new families and the related-group statements.
- Native-details allowlists beyond the fields named here (additions need a
  struct field and a fixture, never a pass-through map).
- Whether the Docker host private/public classification uses
  `netip.Addr.IsPrivate` plus CGNAT (`100.64.0.0/10`) or an explicit table
  (it only decides tier order).
- Seed sort values and component file names.

## Self-review notes

- Migration numbers and table counts: 00029 (41), 00030 (44), 00031 (47),
  00032 (50); CHECK widening only in 00030; every Down reverses its Up.
- Every new family is in: unitspec matrix and descriptors, CHECKs, asset key
  parser, `FamilyOf`, `familySources`, projector `rawColumnsFor`, tagcap,
  relcap, search, sync-run filters, Sync Center labels, webui allowlist,
  i18n, release counts.
- Every new read names its scope rule in [Scope rules](#scope-rules-summary)
  and a budget in [Performance](#performance-budgets-and-measurement-method).
- No new permission code, so no `make dump-perms` change; handlers and DTOs
  run `make swag` and `make swagger-diff` in every PR that adds routes.
