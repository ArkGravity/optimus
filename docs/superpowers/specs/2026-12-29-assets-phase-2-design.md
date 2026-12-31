# Assets Phase 2: history reads, overview, one-hop relationships, network edge families, host lookup

Status: **Approved** (Codex round 4, `tmp/specs/codex-p2-spec-review-r4.md`) · Date: 2026-12-29 · Revision 4
(resolves Codex reviews `tmp/specs/codex-p2-spec-review.md` — C1, I1–I17,
M1–M4 — and `tmp/specs/codex-p2-spec-review-r2.md` — N1–N10, m1–m4 — and
the coordinator rulings in
`.superpowers/sdd/2026-12-29-assets-phase-2/decisions.md`; see
[Review resolution](#review-resolution)) ·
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

## Delivery: eight pull requests (ruled)

Each PR merges to `main` on its own, is shippable alone, carries its own
measurements, architecture and checklist updates, release checks for its
migration (if any) and its i18n keys. PRs 5–7 are recommended to ship in one
release (see [Rollout](#rollout-and-upgrade)), but each is safe alone. The
sequence was renumbered once after the second review (plan storage split
out of the AWS PR, N4); it is now fixed.

| PR | Scope | Migration | Depends on | Ends with |
|---|---|---|---|---|
| **PR 1 — History reads** | Change list API and Inventory › Changes section (incl. its webui allowlist entry, detail return path and URL-state rules); per-asset timeline API and History tab on every detail page; standalone subnet list and detail; run focus on Sync Runs; coverage facts | none | — | Change-read measurements at the 180-day volume model; architecture "Change records" read section; checklist |
| **PR 2 — Overview and Inventory restructure** | `GET /assets/overview`, `/assets/overview` page (first Assets child); Inventory sections `search \| compute \| network \| databases \| changes`, network type switch (`vpcs`, `subnets`, `firewalls`), redirects, dashboard links | none (seed only) | PR 1 | Overview measurements; menu matrix gate; `menu-contract.json`; workspace-tabs doc |
| **PR 3 — One-hop relationships (existing families)** | Reference columns on instance and database tables, collectors and publishers filling them, relationship capability table, `GET …/:asset_key/related` and exact relation drill-downs for instance, VPC, subnet, firewall, database; Related panels | **00029** | PR 2 | Related-read measurements; head-29 release checks |
| **PR 4 — Plan storage and shared edge CHECKs** | Rounds-storage decision measured first; if triggered, the deduplicated plan table and the effective-plan contract across every round reader and writer; shared CHECK widening (run resource types, change families) | **00030** | PR 3 | Rounds-storage decision record; CHECK-swap and backfill timing; admission/closure/reaper/prune costs; head-30 release checks |
| **PR 5 — Edge policy families and AWS** | Data-policy families `eip`, `nat_gateway`, `route_table` (policy CHECK, resolver, preview, effective grants, scope summary, UI, seed, upgrade gate); unit-facts redaction in rounds, runs, health and history; AWS EIPs, NAT gateways, route tables (collect, publish, fence, rounds, change capture, cascades, search, tags, lists, details, related) | **00031** | PR 4 | Upgrade comparison gate; publish/capture overhead; head-31 release checks |
| **PR 6 — Edge families: Aliyun** | Aliyun EIPs, NAT gateways, route tables | **00032** | PR 5 | SDK recording fixtures; provider budgets re-run; head-32 release checks |
| **PR 7 — Edge families: GCP** | GCP regional static external addresses, Cloud NAT, network route sets | **00033** | PR 6 | SDK recording fixtures; provider budgets re-run; head-33 release checks |
| **PR 8 — Host lookup** | `assets.Consumer.MatchInstances` (NIC addresses and provider IDs only) with purpose; Docker Hosts and Kubernetes Nodes "Cloud instance" columns and detail rows; node UID in Kubernetes node DTOs | none | none (reads only instance tables); ordered last for review load | Batch lookup measurements; docker/kubernetes architecture updates |

**Why this order.** History reads need nothing new in the schema and have
been accumulating since 00028, so they ship first. The overview depends only
on existing reads plus the change read. Relationships on existing families
decide the reference-column pattern, the capability table and the `related`
contract that PR 5–7 reuse. PR 4 changes only sync-run storage and shared
value lists, so its effective-plan contract is reviewed and measured on its
own, before any edge row can exist. PR 5 decides the authorization contract
of the new families (their own policy families, C1) together with the first
provider, so the upgrade gate runs with real edge rows. Host lookup is
NIC-only, so it consults no edge table and can merge at any point; it is
last only to spread review load.

**Fixed order and migration numbers (I8).** 00029 (PR 3) → 00030 (PR 4) →
00031 AWS (PR 5) → 00032 Aliyun (PR 6) → 00033 GCP (PR 7), strictly in that
order: Goose v3.22.1 `up` refuses a missing lower version
(`cmd/optimus/migrate.go:60`). 00030 widens the shared run and change CHECKs
for all three providers once; 00031 widens the policy CHECK. Every
provider's descriptors, unit-matrix entries, plan units, collectors,
projections, projector columns, capability rows and search relations are
registered **only in the PR that creates its tables**, so no code path at
heads 30–32 names a table that does not exist yet (see [Available
sources](#available-sources-and-intermediate-heads)). This spec stays in
`docs/superpowers/specs/` until PR 8 is merged and folded.

## Goals

1. **History reads** that obey the Phase 2 read rule exactly: a change row is
   readable exactly when its asset row is readable through the family detail
   with `include_deleted`, and coverage is reported as separate facts
   (schema installation, configuration, per-unit baseline, gap fields,
   retention, oldest retained event), never as one "history since" date.
2. **Overview** of counts by provider, family and region, sync health, recent
   changes and tag gaps, every figure scope-gated, each with a named
   denominator, derived on read.
3. **Read-time one-hop relationships**: every edge defined by a join key over
   stored native references inside one account; both ends evaluated against
   the caller's grants separately; a related asset the caller cannot read is
   never revealed, not even as "exists but hidden", and no response differs
   between a hidden and an absent target.
4. **Three new public families** — `eip`, `nat_gateway`, `route_table` — for
   AWS, Aliyun and GCP where the provider has the concept, each its **own
   data-policy family** that no existing grant implies, plugged into
   unitspec, fencing, rounds, change capture (Projection v1 extended),
   cascades, search, tag evidence and the network type switch.
5. **Host lookup**: Docker host and Kubernetes node → cloud instance through
   `assets.Consumer`, with an explicit purpose and the caller's grants, from
   instance NIC addresses and provider IDs only.
6. Measured performance budgets for every new read path and the new units'
   publish paths, recorded in `docs/architecture/inventory.md`.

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
- **Conditions on the network-type policy families** (`network`, `firewall`,
  `eip`, `nat_gateway`, `route_table`); conditions stay limited to `instance`
  and `database`.
- **Automatic widening of any existing grant** to the new families (D1).
- **EIP-based host lookup** (D9); hosts reachable only through an EIP that
  instance NIC data does not show read `not_found`.
- **GCP global external addresses, internal static addresses, dynamic (BGP)
  routes learned by Cloud Router, peering routes, auto-allocated Cloud NAT
  IPs** (see the GCP provider section for why); route-set completeness is
  claimed only for collected routes.
- **Populated destructive downgrades** of 00030–00033 (refused; restore from
  backup, see [Migration safety](#migration-safety)).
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
  to the four policy families (`00025`); Phase 2 widens it to seven in 00031
  (D1).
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

D1. **The new public families are their own data-policy families** (`eip`,
`nat_gateway`, `route_table`), never implied by `network` (review C1,
coordinator ruling). *Why:* the current contract defines `network` as VPCs
and subnets; mapping new families onto it would give every existing
network-bearing grant (direct, group, role, all-accounts) EIP bindings, NAT
configuration and routing data, with history, counts, search hits and
relationships, without anyone approving it. Help text cannot satisfy the
no-widening rule. Existing grants gain nothing on upgrade; administrators opt
in per policy by adding families. *Cost:* a policy-schema change (00031),
resolver, preview, effective-grants, scope-summary, UI, seed and upgrade
work, and a manual opt-in after upgrade. The full contract is in
[Edge policy families](#edge-policy-families-pr-5-00031).

D2. **One new regional unit `network_edge` per AWS/Aliyun region and per GCP
region, plus one GCP global `route` unit**, scheduled after every legacy unit
of the account. AWS/Aliyun `network_edge` publishes EIPs, NAT gateways and
route tables in one fenced transaction; GCP `network_edge` publishes
addresses and Cloud NATs, and `route` publishes network route sets
independently. *Why:* the new IAM actions fail only the new units, never
legacy collection, and one unit per region keeps `planned_units` growth to
one element per region. *Cost:* one denied action blocks all three families
of that region; the storage gate is tight (see
[Rounds storage](#rounds-storage-decision)). Conditions (review D2): every
component listing completes before the one publish, scheduling and deadlines
per [Unit isolation](#unit-isolation-scheduling-and-error-codes).

D3. **Relationships read stored native references; no relationship table.**
Missing references are nullable columns (00029) filled from fields the
current API calls already return (no new cloud call, no new IAM action).
`NULL` = not collected for the current snapshot; `''`/`'{}'` = observed none.
Conditions (review D3): every insert, conflict-update and reactivation path
writes them, both directions report unknown evidence
([Evidence completeness](#evidence-completeness)), and old writers are
drained before upgrade ([Rollout](#rollout-and-upgrade)).

D4. **Placeholders only from source-owned evidence; inferred and reverse sets
show readable targets only; hidden equals absent.** Each group is classified
by where its evidence is stored ([Edge classes](#edge-classes)). Only a
reference stored on the readable source row may appear as a `visible: false`
placeholder, and only in the same public form the source row already returns.
Groups whose membership is derived from target rows (GCP firewall targeting,
instance → EIP, EIP → NAT, every reverse group, next hops resolved through
targets) are scoped before counting, ordering, limiting or linking, list and
count only readable targets, and never emit placeholders. `out_of_scope`
takes precedence over everything: no lookup, no count, no content. *Why:*
under this rule the complete response is identical whether a target is
hidden, deleted or absent.

D5. **Change list: keyset paging in both directions inside a bounded,
URL-frozen window, without a total.** `since`/`until` default to the last
7 days, at most 31 days apart, and are stored in the URL as the absolute,
normalized bounds the server returns; pages are `size` ≤ 100 with
`older`/`newer` cursors. *Why:* the read rule joins every candidate change
row to its current asset projection, so an exact total over 180 days is a
scan of up to 1.1 M joined rows per request. This is a documented exception
to numbered pagination; the asset timeline pages independently.

D6. **No new permission codes.** History, overview and related reads require
`assets:resource:read`; data policies decide rows. Coverage facts derived
from sync units, run/round links and the run trigger additionally require
`assets:sync:read` and whole-account read of the account, exactly like Sync
Runs. Host lookup routes require the Docker/Kubernetes read code **and**
`assets:resource:read`. *Why:* the read rule makes history a view of the same
rows the detail page shows: a caller who can currently read an asset
intentionally also sees its earlier changes, including changes from before a
tag or name made it readable. A separate conjunctive code would be possible
but adds a role dimension no user has asked for; actor IDs are never exposed
(audit data).

D7. **GCP route tables are one synthesized "route set" per non-empty
canonical network within an account.** GCP has no route-table resource;
`routes.list` returns individual global routes, each naming its network.
Optimus stores one `gcp_route_tables` row per network that has at least one
listed route, keyed by the network's canonical ref, with the routes nested.
*Why:* one shape across providers (a set of routes bound to a VPC) and one
edge to the VPC. *Limits (review D7, M3):* completeness claims cover only
collected (static and subnet) routes; the row's history is the lifecycle of
that named route set — it disappears when its last listed route disappears,
and a recreated network with the same name reuses the key — never proof of
VPC deletion or continuity.

D8. **Projection v1 is extended to the new families, never changed for the
old ones.** `projection_version` stays 1: rows of the new families have no
earlier interpretation, and the old families' projection bytes are pinned by
golden tests. Route sets are tracked by a stored digest over a frozen
canonical field list (see [Projection v1 extension](#projection-v1-extension)).

D9. **Host lookup is NIC-only, explicit, batched and conservative** (review
I1, coordinator ruling). A parseable Kubernetes provider ID is the only key
when present; a non-empty unparseable one is terminal `not_applicable`;
otherwise private NIC addresses decide when any private address is given,
and public NIC addresses only when none is. No EIP rows are consulted, so a
hidden EIP can never change a result; ambiguity is reported, never resolved;
Docker host names are never resolved. *Cost:* a host reachable only through
an EIP that the instance NIC data does not show reads `not_found` ("No matching readable instance in collected NIC data"). The new
Consumer method takes a typed `Purpose` and the caller's grants; lookups
write no audit rows.

D10. **Coverage facts are labelled by what proves them.** The Goose apply
time of version 28 (`goose_db_version.tstamp`) is shown as "change-record
schema installed", never as the start of recording: the schema can precede
the writer deployment, and recording can be disabled. The per-environment
deployment date stays in the release record. Per-unit facts come from
`assets_sync_units`; the retention horizon is computed with
`clock_timestamp()` at the response's `as_of`; all are UTC RFC 3339 with
microseconds and rendered in local 24-hour time.

## PR 1 design: history reads

### API

All routes under `/api/v1/assets`, `assets:resource:read`, behind
`scope.Middleware`, envelope responses, no audit rows; `make swag` and
`make swagger-diff` run in this PR (as in every PR that adds routes).

**`GET /assets/changes`** — the change list.

| Parameter | Rule |
|---|---|
| `since`, `until` | RFC 3339 (UTC normalized); default `until = as_of`, `since = until − 7 days`; `since < until`, `until − since ≤ 31 days`, `until ≤ as_of + 5 min`; else `CodeValidation` (`40002`). The response echoes the normalized absolute bounds, which the UI writes to the URL (presets never re-resolve on reload) |
| `provider` | `aws\|aliyun\|gcp` |
| `account_id` | positive, ≤ MaxInt64 |
| `family` | public family: `instance\|vpc\|subnet\|firewall\|database` (PR 5–7 add `eip\|nat_gateway\|route_table` for installed providers) |
| `kind` | comma list of `first_seen,updated,missing_sweep,reappeared,scope_removed` (deduplicated; unknown → `40002`). `account_deleted` is accepted for API completeness but can never match (deleted accounts are hidden), and the UI does not offer it |
| `source` | `sync\|scope_change` (`account_delete` accepted, never matches) |
| `region` | exact; global rows have `''` and are matched by `region=global` |
| `field` | one Projection v1 field name of the selected family; matches `updated` rows whose `changed_fields` contains it |
| `cursor`, `direction` | opaque cursor (base64url of `observed_at` microseconds and `id`) plus `direction=older` (default) or `newer`; malformed → `40002`; a cursor outside the window → empty page |
| `size` | 1–100, default 50 |

Response `data`:

```json
{
  "as_of": "2026-12-29T10:00:00.123456Z",
  "window": {"since": "…", "until": "…"},
  "items": [ChangeItem],
  "older_cursor": "…|null",
  "newer_cursor": "…|null",
  "history": HistoryFacts
}
```

**Bidirectional keyset (I6).** Display order is always `observed_at DESC,
id DESC`. `older` seeks `(observed_at, id) < cursor` in descending order;
`newer` seeks `(observed_at, id) > cursor` in ascending order with `LIMIT
size + 1`, then reverses the page for display. `older_cursor` is the last
displayed tuple when an older row exists; `newer_cursor` is the first
displayed tuple when a newer row exists inside the window. A deep URL can
therefore reconstruct both neighbours without client state. Ties on
`observed_at` are broken by `id`; pruning between requests only shortens
pages (never duplicates).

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
  "changed_fields": ["status"],
  "before": {"status": "running"}, "after": {"status": "stopped"},
  "projection_version": 1,
  "observed_at": "…", "previous_observed_at": "…|null",
  "asset_deleted_at": "…|null",
  "asset_deleted": false,
  "sync": {"trigger": "cron|manual", "run_id": 991, "round_id": 990} | null
}
```

- `name` and `asset_deleted` come from the **current** asset row (the row the
  read rule evaluated); `cloud_account_name` from the live account.
- `sync` (trigger, run and round IDs) is a sync-only fact (I7): present only
  for `source = sync` rows, when the caller holds both `assets:sync:read` and
  `assets:resource:read` (resolved once per request from the permission
  cache, as for account `last_round`) and passes the **unit-facts test** of
  the row's unit ([Edge policy families](#edge-policy-families-pr-5-00031));
  otherwise `null`. Scope-change and account-delete exits always carry
  `sync: null` (m1).
- `triggered_by_user_id` and `scope_revision` are **never** returned.
- Reference values inside `before`/`after` (new families: `bound_ref`,
  `eip_refs`, `subnet_refs`) follow the [public reference
  contract](#public-reference-contract).

`HistoryFacts` (always present; configuration and installation facts that
reveal no row):

```json
{
  "schema_installed_on": "2026-12-30|null",
  "recording_enabled": true,
  "retention_days": 180,
  "retention_horizon": "2026-07-02T10:00:00.000000Z|null"
}
```

- `schema_installed_on` (m1): the **date** of Goose version 28's apply time
  (D10). Goose stores a timezone-free timestamp in the migrating session's
  zone, which Optimus cannot establish after the fact, so no instant is
  claimed: the UI shows "Change-record schema installed on {date} (database
  server time)" and adds "Recording begins with eligible writes — sync
  publishes and account cascades — of a release containing it; see the
  release record for this environment's deployment date". Null when the Goose
  row is absent.
- `recording_enabled` is the current configuration only. Switching recording
  off opens no gap by itself; a unit's gap starts at its first disabled
  publish or cascade.
- `retention_horizon` is `as_of − retention_days` on `recorded_at`, nominal
  ("rows older than this are pruned daily"), null when retention is 0
  ("Retention disabled: rows are kept indefinitely").

**Asset timeline** — `GET /assets/{instances|vpcs|subnets|firewalls|databases}/:asset_key/changes`
(PR 5–7 add `eips`, `nat-gateways`, `route-tables`). Subnets use the new
standalone subnet detail key (see [Subnet surface](#subnet-surface)), so
timeline eligibility is exactly the read rule's standalone family lookup.
`cursor`, `direction`, `size` (1–100, default 20); no window (the per-asset
index serves it). The asset is resolved exactly as the family detail with
`include_deleted=true`; anything else is `40401` like the detail.

```json
{
  "as_of": "…",
  "asset": {"asset_key": "…", "name": "…", "deleted": false},
  "items": [ChangeItem],
  "older_cursor": "…|null", "newer_cursor": "…|null",
  "history": HistoryFacts,
  "earliest_retained_at": "…|null",
  "coverage": UnitCoverage | null
}
```

- `earliest_retained_at` is the oldest retained `observed_at` of **this
  asset** (`idx_assets_changes_asset`, one probe); it is independent of the
  unit row and always returned (it describes rows the caller can already
  read).
- `UnitCoverage` is non-null only for callers with both sync codes who pass
  the unit-facts test of the asset's unit (for legacy units: today's
  whole-account read; see [Edge policy
  families](#edge-policy-families-pr-5-00031)); otherwise `null` and the UI
  shows "Coverage details need sync history access".

```json
{
  "unit": {"resource_type": "instance", "location_type": "region", "location": "eu-west-1"},
  "unit_known": true,
  "baseline_at": "…|null", "baseline_run_id": 12,
  "gap_open_since": "…|null",
  "previous_gap_ended_at": "…|null"
}
```

- The unit comes from `unitspec.UnitFor(provider, table, region, zone)` (new,
  inverse of the descriptor map). A missing `assets_sync_units` row gives
  `unit_known: false` and null facts ("No sync of this unit recorded yet").
- The UI renders separate lines — schema installed, recording configuration,
  coverage start (`baseline_at`; "Coverage not yet established" when null),
  open gap since, previous gap ended ("entries before this may be
  incomplete"; when both gap facts are set, the end belongs to an earlier
  gap), retention horizon, oldest retained entry — with the 1B caveat that
  entries are at most complete between the later of the coverage start and
  the previous gap end, and the open gap start; earlier resets and gaps are
  not visible. Rows older than `baseline_at` (from before a reset, or
  cascade exits) are shown normally and explained by that caveat.

### Read rule implementation

Package `internal/modules/assets/history` (layering `dto.go` → `repo.go` →
`service.go` → `handler.go`); `changes` keeps its no-import rule.

For each public family `F` whose policy family has `Predicate <> FALSE`
(families outside the scope run no SQL; zero grants run no asset query at
all), one branch. Scope is applied **inside** a derived family projection
with qualified columns (M1), never through unqualified helper output shared
with `assets_changes`:

```sql
SELECT c.*, r.name, (r.deleted_at IS NOT NULL) AS asset_deleted, r.cloud_account_name
FROM assets_changes c
JOIN (SELECT * FROM (<family F projection>) p
      WHERE <scope predicate for F, include_deleted rule>) r
  ON r.cloud_account_id = c.cloud_account_id
 AND r.provider = c.provider AND r.id = c.asset_row_id
WHERE c.family = 'F'
  AND <window, cursor and client filters on c>
```

- The projection joins live accounts, so changes of deleted accounts are
  hidden for everyone, `System()` included.
- Deleted assets are kept only for the family-aware whole-account read;
  conditions (region, name glob, tags) are evaluated on the **current** row.
- Client filters only narrow (`AND`).
- **Merge strategy (bound; builder chooses the exact SQL):** candidate
  accounts are the live accounts any read grant covers; per account, a
  `LATERAL` keyset scan of `idx_assets_changes_account` joined to the scoped
  branches with `LIMIT size + 1` (scope applied before each per-account
  limit), merged by `(observed_at, id)` and cut to `size + 1`. The global
  top-N is a subset of the per-account top-N, so the result is exact. The
  timeline probes `idx_assets_changes_asset` with one branch.
- One read-only `REPEATABLE READ` transaction per request; `as_of =
  clock_timestamp()` captured first and bound; `SET LOCAL jit = off`. Helpers
  take the transaction and `as_of` so the overview can reuse them (I4).
- **Gate tests (`history/scope_dbtest_test.go`):** for every grant shape of
  the Phase 0 matrix (none, one account, all accounts, regional, name glob,
  tag exact/present, Aliyun database evidence, whole account, action-only,
  and from PR 5 each edge family), the set of change IDs returned equals
  `{c | FindFamily(g, c.asset_key, include_deleted) succeeds}`; bound
  predicates appear before every limit in the plan; zero grants issue no
  asset query; paging both directions over tied timestamps is complete and
  duplicate-free; reload, Back/Forward and pruning between pages behave as
  specified.

### UI

- **Inventory › Changes** (`/assets/inventory/changes`, section key
  `changes`, `assets:resource:read`), shipped in PR 1 as an additional
  Inventory section (PR 2 moves it into the final order), with its **webui
  allowlist entry**, safe detail return path (only an internal
  `/assets/inventory/changes` location is honoured, as for Search) and
  workspace-state rules in the same PR. Filter row: window preset (24 h,
  7 d, 31 d, custom range ≤ 31 d), provider, account, family
  (scope-filtered), kinds (multi; no `account_deleted`), source, region,
  field. Columns: Observed at, Kind, Asset (link to the detail; deleted
  assets show "Deleted" and still link, since only whole-account readers
  receive them), Family, Provider, Account, Region, Change (localized
  rendered diff), Evidence/Source, Run. Above the table: `HistoryFacts` and a
  "Recording is disabled" warning when `recording_enabled` is false. Paging:
  "Newer" / "Older".
- **Run links** (N9) open `/assets/sync/runs?round_id=<round_id>&focus_run=<run_id>`.
  The runs list API gains `focus_run`: under the caller's sync scope and the
  list's own ordering (`started_at DESC, id DESC`) and filters, the server
  counts the rows ahead of that run (one keyset count) and returns the page
  that contains it — position and page in the list's existing single read
  transaction — with `focused: true`; the row is highlighted and
  scrolled into view. A run that is purged, outside the caller's scope or not
  in the filtered round gives page 1 with `focused: false` and the neutral
  line "This run is not available" (one wording for purged and inaccessible).
  Changing the round or any filter drops `focus_run`. Tests: a page-two child
  of a 25-unit round, round change, purge, loss of access.
- **URL state** (`docs/workspace-tabs.md`): every filter, the frozen window,
  `cursor` and `direction` live in the URL; Back from a detail restores the
  page; any filter or window change drops both cursor fields; one generation
  token drops late responses.
- **History tab** on instance, VPC, subnet, firewall and database details:
  newest-first timeline, "Load older"/"Newer", the facts panel, and empty
  states "No recorded changes since {coverage start}", "Coverage not yet
  established for this unit" and "No coverage details visible" (coverage
  hidden). The empty list never says "no changes happened".
- Diff values and labels render through `assets.changes.field.*` and the
  family renderers; tests assert rendered text in both locales, not only key
  parity (M2).

### Subnet surface

(I5, N5) PR 1 adds a standalone subnet list and detail, policy family
`network`:

- `GET /assets/subnets` — paged list (shared `ListQuery`: provider, account,
  project, region, `q`, tags, `include_deleted` with the usual rule; plus the
  PR 3 `related_to`/`relation` drill-down). It includes orphaned subnets
  whose parent VPC is absent or hidden; it is the destination of the VPC ←
  subnets drill-down and of the overview's subnet cells.
- `GET /assets/subnets/:asset_key` — the subnet projection plus `parent`:
  `{"asset_key": "…"}` when the parent VPC is readable and live in the same
  account, else `{"status": "unavailable"}` (hidden, absent, not collected
  or a GCP Shared VPC host network — one state).
- UI: detail page `/assets/subnets/:id` (facts, Related from PR 3, History);
  PR 2 adds the `subnets` network type over the list. Subnet rows in the VPC
  subnets table and in Search link to the detail. The nested
  `GET /assets/vpcs/:asset_key/subnets` is unchanged.
- Test: overview subnet counts equal the subnet list total including
  orphaned subnets; the VPC ← subnets count covers only matched subnets.

### Error codes

None new. Validation uses `CodeValidation` (`40002`); not found `40401`.

## PR 2 design: overview and Inventory restructure

### API

**`GET /assets/overview`** (`assets:resource:read`), optional `provider`
(narrows **every** tile). One read-only `REPEATABLE READ` transaction, one
bound `as_of`, `SET LOCAL jit = off`. The round-summary and history reads are
refactored into helpers that accept the transaction and `as_of` (today
`sync/runs/summary.go:86-112` opens its own transaction and clock), including
their zero-scope branches, so every tile is one snapshot (I4).

```json
{
  "as_of": "…",
  "accounts": {"in_read_scope": 12},
  "counts": [{"family": "instance", "provider": "aws", "region": "eu-west-1", "live": 120}],
  "tag_gaps": [{"family": "instance", "provider": "aws", "capability": "supported",
                "live": 120, "unknown": 3, "untagged": 7}],
  "sync": {"whole_account_accounts": 5, "summary": RoundSummary} | {"whole_account_accounts": 0, "summary": null} | null,
  "recent_changes": {"window_hours": 24, "by_kind": {"first_seen": 4, "updated": 9},
                     "items": [ChangeItem]},
  "history": HistoryFacts
}
```

- `counts`: live rows per (public family, provider, region; global rows
  `region = ""`) for every public family whose policy family is in scope and
  whose provider sources are installed, each filtered by its own policy
  family predicate. Families outside the scope are absent (the UI says
  "outside your data scope", never "zero").
- `accounts.in_read_scope`: live accounts covered by at least one
  `resource_read` grant (action-only accounts are **not** counted), labelled
  "Accounts in your data scope". The account list (with `assets:account:read`)
  stays the place where action-only accounts appear.
- `tag_gaps`: per (family, provider) in scope: `unknown` = live rows with
  `tags_observed_at IS NULL` for `supported` pairs; `untagged` = observed rows
  with `tags = '{}'`; other capabilities carry only `live`. Same per-table
  scan as `counts`.
- `sync`: `null` without both sync codes (tile not rendered). Otherwise the
  denominator is named: `whole_account_accounts` = live accounts the caller
  reads whole; the summary covers exactly those, labelled "N accounts you
  read whole"; zero gives `summary: null` and the explicit state "No account
  is in your whole-account scope". A complete summary never claims coverage
  for accounts outside that set.
- `recent_changes`: last 24 h through the PR 1 helpers (`size = 10`), plus
  per-kind counts in the window.
- **Breach fallback** (see [Performance](#performance-budgets-and-measurement-method)):
  if the 50k budget fails, `counts` moves to per-family requests issued in
  parallel by the UI. Each then carries its own `as_of`, renders its own
  failure with a retry, and all are cancelled on scope, provider or identity
  change; the page then says "figures are read separately" instead of
  promising one snapshot.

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
- Inventory tab order follows the roadmap. The **inventory root redirects
  explicitly to `compute`** (an explicit default, not the generic
  first-accessible fallback of `useSectionNav.ts:71-84`); direct Search links
  and the header search box keep opening `search` (I17).
- `network` has an in-page type switch above the toolbar:
  `/assets/inventory/network/:type`, types `vpcs` and `subnets` (family
  `network`), `firewalls` (family `firewall`) in PR 2; PR 5–7 add `eips` (`eip`),
  `nat-gateways` (`nat_gateway`), `routes` (`route_table`). Each type's family
  is resolved independently from the scope summary: `/assets/inventory/network`
  replaces itself with the **first type whose family is in scope** (a
  firewall-only reader lands on Firewalls), else the first type, which then
  shows "scope does not include this resource type". Types are shown by
  permission, never by data presence.
- **Redirects** (guarded, keep query and hash): `/assets/inventory/instances`
  → `/assets/inventory/compute`; `/assets/inventory/vpcs` →
  `/assets/inventory/network/vpcs`; `/assets/inventory/firewalls` →
  `/assets/inventory/network/firewalls`; the older
  `/assets/{vpcs,firewalls,instances,databases,security-groups}` point at the
  new targets directly (one hop).
- Detail URLs unchanged; "Back to list" goes to the new section paths;
  `highlightsInventory` keeps Inventory selected for detail and network-type
  paths.
- **Retained list state:** each network type keeps its own in-memory filters
  and page (keyed by its route); Changes and Search keep theirs in the URL.
- **Server allowlist** (`webui.go`): add `/assets/overview`,
  `/assets/inventory/{compute,network}`, `/assets/inventory/network/{vpcs,subnets,firewalls}`
  (`changes` and `/assets/subnets/:id` already shipped in PR 1; PR 5–7 add
  their types and detail paths); keep legacy URLs.
- **Dashboard (I17):** resource-backed asset nodes link to the Overview only
  for callers with `assets:resource:read`; the Cloud Accounts node keeps
  linking to Sync Center › Accounts (it needs only `assets:account:read`), so
  account-only users are never sent to a page they cannot open.

### Overview UI

Layout (Ant Design tokens through `AppTheme`):

1. KPI row: visible assets (sum of `counts`), accounts in your data scope,
   rounds complete (`complete / whole_account_accounts`, hidden without sync
   codes), changes in 24 h, rows without tag evidence.
2. Assets by family × provider (each cell links to the family list filtered
   by provider) and a region breakdown (top 10, "Other", "Global").
3. Sync health card with the named denominator and the dashboard wording
   (never "synced" unless every whole-read account is complete).
4. Recent changes (10 newest), link "All changes" with the absolute window.
5. Tag gaps per family × provider.

Empty states: no read grant → "no asset scope" with the data-policy hint;
families outside scope → "Outside your data scope"; provider not yet
collected in this version → "Not collected for {provider} yet" (I8). A failed
request shows one retry; tiles never show stale numbers from another scope.

**Menu and navigation gate (I17):** the seven permission combinations of the
matrix (see [Permissions](#permissions-menus-and-i18n)) are tested for seed
and fixture, route meta, query- and hash-preserving legacy redirects, direct
embedded reload of every new path, active menu, workspace tabs, network type
landing per scope, and zero unauthorized requests, in both languages,
including the missing-scope and disabled-recording states.

## PR 3 design: one-hop relationships

### Migration 00029_add_asset_relation_refs.sql

> **Deviation (2026-12-31, pending operator sign-off).** The block below is
> the shipped migration. It replaces the original CHECKs
> `CHECK (<col> IS NULL OR aap_valid_text_array(<col>, 128, true))` with
> shape-only, inlinable `CASE` CHECKs (one dimension, lower bound 1, no
> `NULL` element), and drops the three `firewall_refs` GIN indexes
> (`idx_aws_instances_firewall_refs`, `idx_aliyun_instances_firewall_refs`,
> `idx_aws_databases_firewall_refs`). Canonical byte order, uniqueness, blank
> elements and the 128-character bound are enforced by
> `resource.CanonicalRefs` in every collector. Reason: with the original
> design the 50k zero-change publish overhead was +2,255 ms (instances) and
> +3,407 ms (databases). None of the tested variants passed the 10 % budget
> for both families: in a ten-sample spike (p95 = sample maximum), writing
> the populated columns alone, with no CHECK and no index, cost +356 ms and
> +531 ms. Shipped (30 samples): publish +207 ms (instances, which passes
> 10 %) and +474 ms (databases, which does not); related reads ≤ 13.3 ms
> p95; a sparse no-GIN reverse firewall scan (one match among 50,000
> candidates per family) 79 ms p95 (spike, `tmp/perf/pr3-spike`); a dense
> shared group (95 % of 50,000 candidates, `TestRelatedPerf`) 204 ms p95,
> over the 150 ms related budget and report-only; `R3.rev`/`R7.rev`
> drill-downs 145–310 ms p95 (spike); other drill-downs 125–189 ms p95
> (report only).
> The PR 3 publish budget is revised accordingly
> ([Performance budgets](#performance-budgets-and-measurement-method)).
> Because 00029 is unreleased, stricter CHECKs or the GIN indexes can still
> be restored before the release.

```sql
-- +goose Up
-- Phase 2 relationship references. NULL means "not collected for the current
-- snapshot" (rows from before this migration until their unit's next
-- successful sweep, or a provider pair that does not collect it); an empty
-- string or empty array means "observed: none". Arrays are canonical
-- (sorted, de-duplicated), enforced by the collectors (see the CHECKs).
ALTER TABLE aws_instances    ADD COLUMN firewall_refs TEXT[] NULL;
ALTER TABLE aliyun_instances ADD COLUMN firewall_refs TEXT[] NULL;
ALTER TABLE aws_databases    ADD COLUMN network_ref   TEXT   NULL,
                             ADD COLUMN subnet_refs   TEXT[] NULL,
                             ADD COLUMN firewall_refs TEXT[] NULL;
ALTER TABLE aliyun_databases ADD COLUMN network_ref   TEXT   NULL,
                             ADD COLUMN subnet_refs   TEXT[] NULL;
ALTER TABLE gcp_databases    ADD COLUMN network_ref   TEXT   NULL;

-- The CHECKs bound only the array shape (one dimension from index 1, no NULL
-- element) with an inlinable expression; the CASE keeps array_position away
-- from multidimensional arrays, where it raises instead of returning. Byte
-- order, uniqueness and the 128-character bound are enforced by
-- resource.CanonicalRefs in every collector: a per-row canonical-order CHECK
-- (aap_valid_text_array) re-evaluated on every zero-change upsert broke the
-- publish budget (Phase 2 PR 3 measurements).
ALTER TABLE aws_instances    ADD CONSTRAINT ck_aws_instances_firewall_refs
  CHECK (firewall_refs IS NULL OR CASE WHEN cardinality(firewall_refs) = 0 THEN TRUE
    WHEN array_ndims(firewall_refs) = 1 AND array_lower(firewall_refs, 1) = 1 THEN array_position(firewall_refs, NULL) IS NULL ELSE FALSE END);
ALTER TABLE aliyun_instances ADD CONSTRAINT ck_aliyun_instances_firewall_refs
  CHECK (firewall_refs IS NULL OR CASE WHEN cardinality(firewall_refs) = 0 THEN TRUE
    WHEN array_ndims(firewall_refs) = 1 AND array_lower(firewall_refs, 1) = 1 THEN array_position(firewall_refs, NULL) IS NULL ELSE FALSE END);
ALTER TABLE aws_databases    ADD CONSTRAINT ck_aws_databases_refs
  CHECK ((subnet_refs IS NULL OR CASE WHEN cardinality(subnet_refs) = 0 THEN TRUE
    WHEN array_ndims(subnet_refs) = 1 AND array_lower(subnet_refs, 1) = 1 THEN array_position(subnet_refs, NULL) IS NULL ELSE FALSE END)
     AND (firewall_refs IS NULL OR CASE WHEN cardinality(firewall_refs) = 0 THEN TRUE
    WHEN array_ndims(firewall_refs) = 1 AND array_lower(firewall_refs, 1) = 1 THEN array_position(firewall_refs, NULL) IS NULL ELSE FALSE END));
ALTER TABLE aliyun_databases ADD CONSTRAINT ck_aliyun_databases_refs
  CHECK (subnet_refs IS NULL OR CASE WHEN cardinality(subnet_refs) = 0 THEN TRUE
    WHEN array_ndims(subnet_refs) = 1 AND array_lower(subnet_refs, 1) = 1 THEN array_position(subnet_refs, NULL) IS NULL ELSE FALSE END);

-- Reverse firewall reads (R3.rev, R7.rev) filter on the account/region
-- prefix of the key-tuple indexes; GIN indexes on firewall_refs cost every
-- publish more than they save those reads.
CREATE INDEX idx_aws_instances_subnet           ON aws_instances    (cloud_account_id, region, subnet_id);
CREATE INDEX idx_aws_databases_network_ref      ON aws_databases    (cloud_account_id, region, network_ref);
CREATE INDEX idx_aliyun_databases_network_ref   ON aliyun_databases (cloud_account_id, region, network_ref);
CREATE INDEX idx_gcp_databases_network_ref      ON gcp_databases    (cloud_account_id, network_ref);

-- +goose Down
DROP INDEX IF EXISTS idx_gcp_databases_network_ref, idx_aliyun_databases_network_ref,
  idx_aws_databases_network_ref, idx_aws_instances_subnet;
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

Table count unchanged (41 incl. Goose); head 29. 00029 does not use
`aap_valid_text_array` (the 00025 shape guard); see the deviation above.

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

`supported` (edge computed), `not_collected` (provider has it, Optimus does
not read it), `not_applicable` (no such concept). Rows for edge families are
added only by the PR that installs that provider's tables (I8).

| Edge | AWS | Aliyun | GCP |
|---|---|---|---|
| instance → vpc, subnet | supported | supported | supported |
| instance → firewall | supported (refs) | supported (refs) | supported (computed: targets) |
| instance → eip (PR 5/6/7) | supported | supported | supported |
| database → vpc | supported | supported | supported |
| database → subnet | supported | supported | not_applicable |
| database → firewall | supported | not_collected | not_applicable |
| firewall → vpc, subnet → vpc | supported | supported | supported |

### Edge definitions

All joins are inside one `cloud_account_id`; regional families also match
`region`; targets are live (`deleted_at IS NULL`); sources are the readable
detail row. `ref ∈ arr` is `arr @> ARRAY[ref]` (no GIN index since the 2026-12-31
deviation; reads filter on the account and region key prefix) and NIC references use
`network_interfaces @> '[{"network_ref": …}]'` (existing GIN).

| ID | Edge (forward / reverse group) | AWS join | Aliyun join | GCP join |
|---|---|---|---|---|
| R1 | instance → vpc / vpc ← instances | `i.vpc_id = v.vpc_id` | NIC `network_ref = v.native_ref` | NIC `network_ref = n.native_ref` (global) |
| R2 | instance → subnet / subnet ← instances | `i.subnet_id = s.subnet_id` | NIC `subnet_ref = vs.subnet_id` | NIC `subnet_ref = 'projects/'‖project_id‖'/regions/'‖s.region‖'/subnetworks/'‖s.name` |
| R3 | instance → firewall / firewall ← instances | `sg.group_id ∈ i.firewall_refs` | `sg.firewall_id ∈ i.firewall_refs` | `f.network_ref ∈ NIC network_refs` and the rule's declared targets match: no target tags and no target service accounts, or `target_network_tags ∩ native_details.network_tags ≠ ∅`; rules targeting service accounts form a separate "targets service accounts (not evaluated)" group |
| R5 | database → vpc / vpc ← databases | `d.network_ref = v.vpc_id` | `d.network_ref = v.native_ref` | `d.network_ref = n.native_ref` |
| R6 | database → subnet / subnet ← databases | `s.subnet_id ∈ d.subnet_refs` | `vs.subnet_id ∈ d.subnet_refs` | — |
| R7 | database → firewall / firewall ← databases | `sg.group_id ∈ d.firewall_refs` | — | — |
| R8 | firewall → vpc / vpc ← firewalls | `sg.vpc_id = v.vpc_id` | `sg.network_ref = v.native_ref` | `f.network_ref = n.native_ref` |
| R9 | subnet → vpc / vpc ← subnets | `s.vpc_id = v.vpc_id` | `vs.network_ref = v.native_ref` | `s.network_ref = n.native_ref` |

PR 5–7 add R4 (instance ↔ eip) and R10–R15 (see
[Network edge relationships](#network-edge-relationships)).

### Edge classes

(I2, N5) Every group has a stable **group ID** (its drill-down
discriminator), one direction and one target family, and is classified by
**where its evidence is stored**:

| Group ID (source → target family) | Class |
|---|---|
| `R1`, `R2`, `R3` (AWS/Aliyun instance → firewall), `R5`–`R8`, `R9`, `R10`, `R11` (AWS/Aliyun), `R12.active` (NAT → eip), `R13`, `R14`, `R4.bound` (EIP → instance, from `bound_ref`) | source-owned forward |
| `R3.declared` and `R3.service_accounts` (GCP instance → firewall), `R4.eips` (instance → eip), `R11.list` (GCP), `R12.drain` and `R12.rule` (GCP NAT → eip), `R12.nat` (EIP → nat_gateway) | inferred forward |
| every `←` group, one ID per target family (e.g. `R1.rev`, `R3.rev`, `R15.rev` NAT ← route tables) | reverse |
| `R15.nat_gateway`, `R15.instance` (route → next-hop target) | route text source-owned; link inferred (below) |

| Class | Placeholders | Count, order, limit |
|---|---|---|
| Source-owned forward | allowed: a stored reference whose target is not readable is `{"visible": false, "ref": <public form>}` | `total` = stored references |
| Inferred forward | none | scoped before counting, ordering, limiting or linking; `total` = readable matches; ≤ 20 items |
| Reverse | none | scoped first; `total` = readable count; ≤ 20 items by name, id |

- **Route next hops (R15).** The route list on a route-table detail always
  shows each hop as text in its public form (source-owned); a **link** to
  the target is resolved independently under the target family's scope in
  the same snapshot, and appears only when readable. The same rule gates
  every link outside the Related card: EIP binding, NAT EIPs and route next
  hops in detail tables.
- `out_of_scope` (target policy family not in the caller's scope) takes
  precedence over every class: no SQL, `total: null`, `items: []`, no
  placeholders, no evidence status. Example (m4): an instance referencing a
  firewall of another account, with `firewall` in scope, yields an R3
  placeholder; with `firewall` not in scope, the whole R3 group is
  `out_of_scope`.
- **Equality gate (m4):** with a frozen request clock (`as_of` injected) and
  a fixed caller scope, the complete response (groups, totals, statuses,
  items, order) is identical when a target is hidden by scope, soft-deleted
  or absent. Tests also cover both GCP R3 subgroups above 20 items and mixed
  R15 target permissions.

### Evidence completeness

(I10) Status per group: `ok`, `empty`, `partial` (exact for collected
evidence, but some in-scope candidates are not collected yet),
`not_collected` (source evidence NULL, or capability `not_collected`),
`not_applicable`, `out_of_scope`.

- **Forward, source-owned:** NULL source column → `not_collected`; `'{}'` →
  `empty`.
- **Reverse and inferred over reference columns:** the server also counts
  **unknown candidates** — live, readable rows of the evidence-owning family
  in the same account (and region) whose reference column is NULL; > 0 gives
  `partial` with `unknown_candidates: n` and "at least {total}". Counted
  over scoped rows only.
- Values reflect each row's last successful sweep; items carry the evidence
  row's `last_seen_at`. Tests: NULL, empty, mixed, hidden-only unknowns, both
  directions.

### Public reference contract

(I3, N3) Canonical references (GCP `projects/<project>/…`, including Shared
VPC host projects; AWS ARNs carrying an account ID) are **internal join
keys**. One typed reference policy (`resource/refpolicy.go`) maps each
reference type to its viewer-safe form, applied **recursively** to every
field introduced by Phase 2 — related items and placeholders, the new
families' facts and nested values (`bound_ref`, `users`, `eip_refs`,
`drain_eip_refs`, NAT `rules[].*_ip_refs`, `subnets[].ref`, `subnet_refs`,
`router_ref`, `network_ref`, route `next_hop_ref`/`next_hop_secondary_ref`),
the PR 3 `gcp_databases.network_ref`, and history `before`/`after` values and
native IDs — in lists, details, related, history, search and the overview:

- full canonical form when the caller `ReadsAccountDetail` of the row's
  account;
- otherwise GCP paths without `projects/<id>/`, and AWS ARNs without the
  account field (`arn:aws:<service>:<region>::<resource>`).

**Matching uses only viewer-safe values.** The canonical key never feeds
text matching: the GCP route set's `native_id` is `global/networks/<name>`
for everyone (the canonical network ref stays an internal join column), and
search, `q` and list filters of the new families match only names,
viewer-safe native IDs and addresses, never nested references. Gate: rows
that differ only in private prefixes give equal IDs, totals and cursor
presence, including a Shared VPC instance and nested Cloud NAT rule refs.

Existing fields keep their current contract as a documented exception:
instance NIC `network_ref`/`subnet_ref`, subnet and firewall `network_ref`
(placeholders echo the form the source row returns). Drill-downs use asset
keys, the `project_id` guard (`AccountDetailPredicate`) applies unchanged,
and the GCP provider-ID tier of host lookup applies the same guard
([PR 8](#pr-8-design-host-lookup)). Access to a source never grants access
to a target or vice versa. Tests: conditional reader, manager without
resource read, Shared VPC instance.

### API

**`GET /assets/{instances|vpcs|subnets|firewalls|databases}/:asset_key/related`**
(`assets:resource:read`; PR 5–7 add `eips`, `nat-gateways`, `route-tables`).
The source is resolved like the family detail **without** `include_deleted`:
a soft-deleted or unreadable source is `40401` (deleted details show no
Related panel).

```json
{
  "as_of": "…",
  "asset_key": "aws:instance:42",
  "groups": [{
    "relation": "R1",
    "group": "R1",
    "name": "vpc",
    "direction": "forward|reverse",
    "class": "source_owned|inferred|reverse",
    "target_family": "vpc",
    "status": "ok|empty|partial|not_collected|not_applicable|out_of_scope",
    "total": 1,
    "unknown_candidates": 0,
    "items": [{"visible": true, "asset_key": "aws:vpc:9", "ref": "vpc-1",
               "name": "main", "provider": "aws", "region": "eu-west-1",
               "native_status": "available"}],
    "drill_down": {"related_to": "aws:vpc:9", "relation": "R1"} | null
  }]
}
```

- Group order per source is fixed: instance → vpc, subnet, firewall (+ GCP
  service-account group), eip (PR 5+); vpc ← subnets, instances, databases,
  firewalls, NAT gateways and route tables (PR 5+); subnet → vpc, ←
  instances, databases, NAT gateways and route tables (PR 5+); firewall →
  vpc, ← instances, databases; database → vpc, subnet, firewall.
- One read-only `REPEATABLE READ` transaction, `SET LOCAL jit = off`, one
  statement per group; account identifiers trimmed by `hideAccountIdentity`
  and references by the public reference contract.

**Exact drill-down (I5, N5).** Reverse and inferred groups with more than 20
items link to the target family list (for subnets, the PR 1 subnet list)
with `related_to=<source asset key>&relation=<group ID>`. In one snapshot the
list service re-resolves the **live** source through its own family detail
(not readable or deleted → empty page), then applies **the same group
predicate** (account, location, join key and subgroup) as an extra `AND`
beside the target's scope predicate and client filters, and forces live
targets (a client `include_deleted` is ignored for drill-downs). Gate: for
groups of 21+ rows, including refs reused across accounts and both GCP R3
subgroups, the drill-down yields precisely the group's `total`.

### UI

A **Related** card on instance, VPC, subnet, firewall and database details
(below the facts, above History): one row per group with links to target
details; "N more" for drill-downs; "Not visible or not collected" for
placeholders (one wording for hidden, absent and deleted, by design); "Not
collected yet — available after the next sync" for `not_collected` from NULL
columns; "At least N (some rows not collected yet)" for `partial`; the
capability wording otherwise; "Outside your data scope" for `out_of_scope`.
Lists never run related joins.

## PR 4 design: plan storage and shared edge CHECKs

### Migration 00030_prepare_edge_rounds.sql

```sql
-- +goose Up
-- Shared value lists for all three providers: the run resource-type and
-- change-family lists need no further widening in 00031–00033 (00031 still
-- replaces the data-policy family CHECK).
-- Applied with every writer drained; the swap holds ACCESS EXCLUSIVE on each
-- table until commit, including the validation scan; its duration is measured.
ALTER TABLE assets_sync_runs DROP CONSTRAINT ck_assets_sync_run_resource_type;
ALTER TABLE assets_sync_runs ADD CONSTRAINT ck_assets_sync_run_resource_type CHECK (resource_type IN
  ('instance','network','database','security_group','subnet','firewall','planning','network_edge','route'));
ALTER TABLE assets_changes DROP CONSTRAINT ck_assets_changes_family;
ALTER TABLE assets_changes ADD CONSTRAINT ck_assets_changes_family CHECK (family IN
  ('instance','vpc','subnet','firewall','database','eip','nat_gateway','route_table'));
-- Only when the rounds-storage decision triggers (below):
--   CREATE TABLE assets_sync_plans (...); ALTER TABLE assets_sync_runs ADD COLUMN plan_id ...;
--   replace ck_assets_sync_run_planned and the 00027 open-head partial index;
--   backfill existing heads.
```

Counts: 41 / 40 at head 30 without the plan table, **42 / 41** with it.
Down: refused while any `network_edge`/`route` run or unit row, or any such
effective-plan element, exists ([Migration safety](#migration-safety));
otherwise it re-inlines every plan into its heads, drops the FK, column,
index replacement and table, restores the 00027 index and CHECK, and
restores the two value CHECKs.

### Rounds storage decision

(I15) 1B measured 150 MiB (157 MB) of `planned_units` at 20 units per round.
Linear estimates for 25 units are **198,021,552 bytes** when failed-planning
heads carry no plan and **201,830,400 bytes** when every head is planned.
The decision is the **first step of PR 4**, against the fully planned
variant, with the decimal threshold **200,000,000 bytes**
(`sum(pg_column_size(planned_units))`); the estimate says it is likely
triggered. `TestPerfRoundsStorage` is parameterised (units per round
20 → 25, child generation, stored final counts, cardinalities, head-ID
stride 21 → 26) and asserts 25 distinct unit identities per head; both
variants are recorded. Because the pre-00030 run CHECK still rejects edge
children during the first measurement, it runs on an isolated fixture with
the widened run CHECK (or a plan-only size probe); real child writes are
exercised after widening, without moving provider registration into PR 4.
If not triggered, 00030 carries only the CHECKs and
the measured bytes are recorded; the numbering does not change either way.

### Effective-plan contract (if triggered)

(N4) One contract for every reader and writer of a round's plan.

- **Storage.** `assets_sync_plans(id BIGSERIAL PRIMARY KEY, plan_hash BYTEA
  NOT NULL UNIQUE, units TEXT[] NOT NULL CHECK (cardinality(units) > 0))`; plans are immutable (no code
  path updates them; a dbtest asserts it). `assets_sync_runs.plan_id BIGINT
  NULL REFERENCES assets_sync_plans(id) ON DELETE RESTRICT`. The planned
  CHECK becomes: plan storage only on `planning` heads, and `plan_id` and
  `planned_units` mutually exclusive. The 00027 open-head partial index is
  re-created with `(planned_units IS NOT NULL OR plan_id IS NOT NULL)`.
- **Effective plan** = `COALESCE(p.units, h.planned_units)` through one
  repository fragment. Every path uses it: the guarded child insert (unit
  membership checked **after** the head's `FOR UPDATE` lock), closure and
  `final_*` counts, unplanned-run detection, expiry and the reaper,
  rounds/summary/health/coverage reads, pruning and the Down checks. Inline
  heads stay valid (a preserved inline regression fixture).

  **Clarification (2026-12-31, pending operator sign-off).** "After the
  head's `FOR UPDATE` lock" means ordering: membership is evaluated against
  the head row as it stands after the lock wait. The implementation keeps
  the 1B `FOR SHARE` lock in a materialized CTE, which conflicts with the
  closure's `FOR UPDATE` and with the plan attach `UPDATE`, so concurrent
  admissions of one head do not serialize. Under `READ COMMITTED` a
  statement that waited on the lock sees the head's new `plan_id` but may
  not see the plan row committed after its snapshot; it then admits
  nothing and reports `stale_plan`, and the whole locking statement re-runs
  once with a fresh snapshot that rechecks every guard (a concurrent
  closure or expiry still wins over admission). A second stale result is
  an error, not a refusal.
- **Write (R3-1).** Inside the existing pin transaction
  (`sync/scoped_engine.go`), planning canonicalizes the unit list and
  computes `plan_hash` (SHA-256 of the canonical array), then runs
  get-or-create: `INSERT … ON CONFLICT (plan_hash) DO NOTHING RETURNING id`;
  on conflict, `SELECT … WHERE plan_hash = $1 FOR KEY SHARE`. A missing row
  (prune committed between conflict and lookup) loops back to the insert,
  bounded to three attempts. It verifies `units` equals the canonical array
  (mismatch → internal error, never reuse) and **holds the key-share lock
  through attaching** `plan_id` to the head in the same transaction, with the
  existing head-status and database-expiry guard (`sync/runs/repo.go`
  guarded finish) unchanged: an expired head attaches nothing and leaves no
  partial pin. Any foreign-key error is handled only after rolling back to a
  planner-side savepoint taken before get-or-create, or by retrying the whole
  pin transaction; SQL is never reissued in an aborted transaction.
- **Prune.** Whole-round pruning deletes heads and children first, then
  deletes plans with no referencing head, per batch in a savepoint; a plan
  locked or re-referenced by a concurrent planner raises a foreign-key error
  or waits, and that batch is skipped. Cleanup candidates are not derived
  from the deleted heads: each prune also sweeps unreferenced plans
  (`NOT EXISTS` a referencing head, bounded batch), so a skipped plan is
  revisited after its original heads are gone. Planning never waits on
  prune's head locks, so the two cannot deadlock.
- **Backfill** in 00030 (drained): insert distinct plans of existing heads,
  set `plan_id`, clear `planned_units`, atomically. Open heads from before
  the stop are converted too and closed by the reaper through the effective
  plan after restart.
- **Measured** (PR 4, 1B rounds model with 25 units): storage, migration time
  over the whole transaction including backfill, admission, closure, reaper
  and prune costs against the 1B baselines.
- **Tests:** mixed inline and plan-ID heads, in-flight upgrade, rollback of a
  planning transaction, final-reference cleanup, hash-collision guard.
  **Reuse-race gate:** two database sessions with barriers, both orderings —
  prune commits after conflict detection but before lookup; reuse wins the
  row lock before prune — asserting attachment to the exact plan for an
  eligible head, no partial pin on expiry, no dangling reference, and
  eventual cleanup once the final reference disappears.

## PR 5–7 design: network edge families

### Families, providers, units

| Public family (= policy family) | AWS (PR 5) | Aliyun (PR 6) | GCP (PR 7) |
|---|---|---|---|
| `eip` (UI "Elastic IPs" / "弹性公网 IP") | Elastic IP addresses | EIP addresses | Regional static **external** addresses |
| `nat_gateway` | NAT gateways (public and private) | NAT gateways (Enhanced) | Cloud NAT configurations on Cloud Routers |
| `route_table` (UI "Routes") | Route tables with routes | VPC route tables (VRouter) with route entries | Network route sets (one synthesized row per VPC network, D7) |

`unitspec` matrix additions, each **registered only by its provider's PR**:
AWS `network_edge: region` (PR 5), Aliyun `network_edge: region` (PR 6), GCP
`network_edge: region` and `route: global` (PR 7). Descriptors:

| PR | Provider | Unit | Table | Family | Native ID column | Global |
|---|---|---|---|---|---|---|
| 5 | aws | network_edge | `aws_eips` | eip | `allocation_id` | no |
| 5 | aws | network_edge | `aws_nat_gateways` | nat_gateway | `nat_gateway_id` | no |
| 5 | aws | network_edge | `aws_route_tables` | route_table | `route_table_id` | no |
| 6 | aliyun | network_edge | `aliyun_eips` | eip | `allocation_id` | no |
| 6 | aliyun | network_edge | `aliyun_nat_gateways` | nat_gateway | `nat_gateway_id` | no |
| 6 | aliyun | network_edge | `aliyun_route_tables` | route_table | `route_table_id` | no |
| 7 | gcp | network_edge | `gcp_addresses` | eip | `address_id` | no |
| 7 | gcp | network_edge | `gcp_nat_gateways` | nat_gateway | `nat_gateway_id` | no |
| 7 | gcp | route | `gcp_route_tables` | route_table | `network_ref` | yes |

Everything derived from descriptors follows per provider: `Tables()`
(cascades, incl. the GCP global skip on region removal), change projector
specs, neighbour-seeded binding dbtests, `LocationPredicate`, the 1B scripted
change matrix, and the plans (see [Unit isolation](#unit-isolation-scheduling-and-error-codes)
for ordering). Sync-run and health filter allowlists
(`sync/runs/service.go:196`, `health.go:65`) and the Sync Center labels gain
`network_edge` (PR 5) and `route` (PR 7), under the plural namespace the
dashboard already reads, `assets.sync.resource_types.*` (M2).
`resource.ParseAssetKey` accepts `eip`, `nat_gateway`, `route_table` from
PR 5; `scope.FamilyOf` maps each to **its own policy family**.

### Edge policy families (PR 5, 00031)

(C1, coordinator ruling.) Policy families become seven, in canonical byte
order: `database, eip, firewall, instance, nat_gateway, network,
route_table`. `network` keeps meaning VPCs and subnets.

- **Schema (00031):** `chk_aap_resource_read` is replaced (drained
  migration) with `cardinality(families) BETWEEN 1 AND 7 AND families <@
  ARRAY['database','eip','firewall','instance','nat_gateway','network','route_table']`;
  the canonical-array guard and the condition rule (conditions only when
  families ⊆ {instance, database}) are unchanged. No row is rewritten.
- **Go:** `scope.Family` gains `FamilyEIP`, `FamilyNATGateway`,
  `FamilyRouteTable`; `familiesSorted` and `publicFamilies` gain them. A
  separate fixed `legacyWholeFamilies = {database, firewall, instance,
  network}` is what `wholeAccount()` loops over (N2), so extending
  `familiesSorted` revokes nothing.
- **Three distinct tests** (N2), each existential over **one** grant on the
  row's account, never pooled across grants:

| Test | Holds when one grant on the account … | Gates |
|---|---|---|
| Live read of family F | lists F (and its conditions, if any, match) | lists, details, counts, search, related, live history |
| Deleted read of family F | is unconditional and lists `legacyWholeFamilies` ∪ {F} | `include_deleted`, deleted rows and their history (for legacy F this is today's rule) |
| Unit facts of unit U | is unconditional and lists `legacyWholeFamilies` ∪ families(U) | `UnitCoverage`, history `sync` metadata, per-unit item counts and ok/empty states in rounds, runs and health |

  `families(U)` derives from the unit descriptors: AWS and Aliyun
  `network_edge` → {eip, nat_gateway, route_table}; GCP `network_edge` →
  {eip, nat_gateway}; GCP `route` → {route_table}; legacy units → ∅ (so the
  test equals today's whole-account read). Tests: split grants (legacy + eip
  and legacy + nat on the same account) fail an AWS `network_edge`; one
  superset grant passes; removing it closes; GCP regional versus global
  units differ; on GCP, split legacy + eip and legacy + nat grants fail the
  regional `network_edge` unit.
- **Redaction for a unit that fails the unit-facts test** (N1, judgment
  call 1 as accepted). Visible: unit identity, state with `ok` and `empty`
  collapsed to `succeeded`, the generic typed error code, attempt and times,
  round coverage. Redacted (`null`): `items_seen`, `items_softdeleted`, the
  outcome and counts of its previous success (its time stays). Applied:
  - **Rounds:** the public `RoundItem.ok` and `.empty` become nullable and
    are `null` whenever any planned unit of the round is restricted for the
    caller; the existing inclusive `succeeded` field stays and carries the
    total. Internal counts used by closure are untouched. Open and closed
    rounds, the round drawer and `final_*`-derived fields follow the same
    rule.
  - **Health:** the state is collapsed **before** filtering, totals and
    paging. Filter `succeeded` matches ok and empty for everyone; filters
    `ok`/`empty` never match a restricted unit.
  - **Runs:** edge-unit runs, planned or unplanned, carry the same
    redaction.
  - DTO fields become nullable with Swagger and client types; the UI shows
    "Succeeded" (localized) and "—" for redacted counts.
  - **Gate:** pairs of fixtures differing **only** in a restricted unit's
    asset cardinality (0 vs N rows) give identical responses across open and
    closed rounds, the drawer, health filters and totals, previous success
    and runs.
- **Resolver and scope summary:** `scope.Resolve` reads the new values like
  any family; `GET /assets/scope` returns them only when granted; the web
  maps network types to families independently (`vpcs`/`subnets→network`,
  `firewalls→firewall`, `eips→eip`, `nat-gateways→nat_gateway`,
  `routes→route_table`).
- **Preview and effective grants** count and list the new families through
  `query.familySources` (providers added by their PR).
- **Data-policy UI:** seven checkboxes in two groups ("Compute and data":
  instance, database; "Network": VPCs and subnets, firewalls, EIPs, NAT
  gateways, routes), i18n `data_policy.family.{eip,nat_gateway,route_table}`,
  help text "no family implies another"; condition fields disabled unless
  only instance/database are selected.
- **Seed:** only a completely fresh install gets the admin policy, listing
  all seven families. Upgrades, reruns and restores get nothing.
- **Upgrade notes:** "Existing data policies do not grant EIPs, NAT gateways
  or routes. To show them, edit each policy and add the families", plus the
  IAM/RAM additions.
- **Upgrade comparison gate (PR 5, dbtest):** seed pre-Phase-2 policies at
  head 30 — role, group and direct subjects; one-account, all-accounts,
  regional, name, tag and whole-account grants; action-only — migrate to 31
  and run AWS edge units so edge rows, runs and changes exist. For every
  surface (scope summary, lists, details, counts, search, overview,
  history, related, runs, rounds, summary, health, account
  list/detail/`last_round`, `include_deleted`, data-policy preview and
  effective grants), **stable legacy fields** equal their head-30 values,
  edge families are absent or `out_of_scope`, and the only allowed deltas
  are listed: new edge-unit rows in rounds/runs/health (redacted as above),
  coverage counts including those units, timestamps and `as_of`, and the
  redacted fields. Then add families to one policy and assert that exactly
  those surfaces open for exactly that policy's accounts.

### Available sources and intermediate heads

(I8) `query.union` and every per-family source map iterate **installed
sources only**, so no SQL branch names a missing table. Each new family's
list, search group and overview row carries `providers: [{provider, status:
collected|not_collected_in_this_version}]`; an explicit `provider` filter
for an uninstalled provider returns an empty page with
`provider_unavailable: true`, and the UI says "Not collected for {provider}
in this version". At heads 31 and 32 the gate runs unfiltered and
explicit-provider search, preview, overview, history, runs, account
cascades (region removal and deletion) and upgrade from the preceding head,
over installed families only.

### Unit isolation, scheduling and error codes

(I11)

- **Schedule:** plans list every legacy unit of the account first (all
  regions), then the `network_edge` units in region order, then GCP `route`.
  At the account deadline the remaining planned units are `omitted`
  (`stopped_deadline`) by the existing closure.
- **Bounded calls:** the configured request timeout, existing page bounds
  and the 15-minute unit cap apply.
- **Completeness:** every component listing, page and per-table call
  (Aliyun route entries) of a unit completes before its one fenced publish;
  any failure publishes and prunes nothing; GCP `route` settles
  independently of the regional units.
- **Codes:** providers keep their typed mappings — AWS denial `43103`,
  throttling `43105` and the other `43102`–`43107` codes; a repeated AWS
  pagination token is the typed `ErrEC2PaginationTokenRepeated`, mapped
  deliberately to `43206` at the `network_edge` boundary; Aliyun and GCP keep
  `43201`–`43210` (denial `43202`, malformed `43210`).
- **Round outcome (N7):** unchanged 1B rule — a successfully planned, closed
  round with any non-success unit is `partial`, including zero successful
  units; planning failure or interruption is classified separately.
- **Tests:** denial after earlier streams succeeded, timeout with later
  regions pending, stale attempt (`43101`), expiry and settlement rollback,
  each comparing all component tables, change rows, baseline and gap
  fields, the child run and the head's final counts; and all-failed,
  all-omitted, mixed and planning-failure rounds across list, summary and
  dashboard.

### Migration 00031_create_aws_network_edge_assets.sql

```sql
-- +goose Up
-- Edge policy families (D1/C1). Re-created with the current 00025 body; only
-- the family list and cardinality change. No row is rewritten.
ALTER TABLE asset_access_policies DROP CONSTRAINT chk_aap_resource_read;
ALTER TABLE asset_access_policies ADD CONSTRAINT chk_aap_resource_read CHECK (
  kind <> 'resource_read' OR (
    cardinality(families) BETWEEN 1 AND 7
    AND families <@ ARRAY['database','eip','firewall','instance','nat_gateway','network','route_table']::TEXT[]
    AND <remaining 00025 conditions, unchanged>));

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
-- Refuses a populated downgrade (see Migration safety): raises when any edge
-- row, edge change row, edge unit or run row, a planned_units element naming
-- network_edge/ or route/, or a policy listing an edge family exists.
SELECT assets_refuse_populated_edge_down('aws');   -- a DO block in the real file
DROP TABLE IF EXISTS aws_route_tables;
DROP TABLE IF EXISTS aws_nat_gateways;
DROP TABLE IF EXISTS aws_eips;
ALTER TABLE asset_access_policies DROP CONSTRAINT chk_aap_resource_read;
ALTER TABLE asset_access_policies ADD CONSTRAINT chk_aap_resource_read CHECK (<00025 body>);
```

Down runs only after 00032 and 00033 are down (Goose order) and only on an
unpopulated edge schema, so it can never leave plans, final counts, fences or
baselines that disagree with the remaining rows. Counts: **44 tables incl.
Goose (43 business)**; head 31 — **45 / 44** if the plan table is added.

**Shared JSON shapes** (Go structs in `resource/edge.go`, marshalled with
empty arrays, never `null`):

- NAT `addresses[]`: `{allocation_id, public_ip, private_ip,
  network_interface_id, is_primary, status}` (canonical IPs, `""` when
  absent).
- Route table `associations[]` (AWS): `{association_id, subnet_id, gateway_id,
  main, state}`.
- `routes[]`: `{destination, destination_kind, next_hop_kind, next_hop_ref,
  next_hop_native_type, next_hop_secondary_ref, state, origin, type, weight,
  priority, instance_tags, name, entry_id}`; `destination_kind` is
  `ipv4|ipv6|prefix_list`; IPv4/IPv6 destinations are canonical prefixes
  (`netip.Prefix.Masked`, IPv4-mapped unmapped). Provider-specific fields are
  `null` (never `false` or `""`) where the provider has no such concept:
  `weight` and `type` (Aliyun), `priority`, `instance_tags` (sorted, unique)
  and `name` (GCP), `entry_id` (Aliyun entry ID, GCP route ID),
  `next_hop_secondary_ref` (AWS network interface when the instance is the
  primary target). A route without any target keeps
  `next_hop_kind = "none"` (AWS blackholes, Aliyun entries without hops are
  rejected, see PR 6).
- `next_hop_kind` (normalized; unknown native types become `other` and keep
  `next_hop_native_type`): `local`, `internet_gateway`, `nat_gateway`,
  `instance`, `network_interface`, `vpn_gateway`, `vpn_tunnel`,
  `transit_gateway`, `transit_router`, `vpc_peering`, `egress_only_gateway`,
  `carrier_gateway`, `local_gateway`, `core_network`, `vpc_endpoint`,
  `ipv4_gateway`, `ipv6_gateway`, `havip`, `router_interface`, `cen`,
  `ip`, `internal_load_balancer`, `interconnect_attachment`, `ncc_hub`,
  `none`, `other`. Mapping tables live in each collector with a fixture per
  native type; an unseen native type maps to `other` without dropping the
  route.
- `routes_digest` (I13, frozen before v1 ships): lowercase hex SHA-256 of the
  canonical JSON array of every route's `{destination, destination_kind,
  next_hop_kind, next_hop_native_type, next_hop_ref, next_hop_secondary_ref,
  state, origin, type, weight, priority, instance_tags}` (JSON `null`
  distinct from `false`/`""`; sets sorted; multiplicity kept, so ECMP hops
  and duplicate entries count), the array sorted by the canonical encoding
  of each element (byte order). `name` and `entry_id` are excluded
  (identity, not routing). Computed in Go at collect time by
  `resource.RoutesDigest` and stored. Any change to this list requires a new
  projection version.
- `rules_digest` (GCP NAT, m2, frozen likewise): SHA-256 of the canonical JSON
  `{rules, subnets}` where `rules` is sorted by `rule_number`, each with
  `match` verbatim and `active_ip_refs`/`drain_ip_refs` as sorted unique
  arrays, and `subnets` is sorted by `ref`, each with
  `source_ip_ranges_to_nat` and `secondary_range_names` as sorted unique
  arrays; absent API lists are encoded as `[]` (the API does not distinguish
  them from empty). Computed by `resource.NATRulesDigest` and stored.

### AWS collection (PR 5)

Unit `network_edge/<region>`; one EC2 client from the existing factory;
three calls, all pages before publish; codes per
[Unit isolation](#unit-isolation-scheduling-and-error-codes); a malformed or
incomplete stream never publishes; IAM additions:
**`ec2:DescribeAddresses`, `ec2:DescribeNatGateways`,
`ec2:DescribeRouteTables`**.

| Call (aws-sdk-go-v2 `service/ec2`) | Mapping |
|---|---|
| `DescribeAddresses(ctx, &ec2.DescribeAddressesInput{})` (unpaginated, regional) | one row per `Address`; `AllocationId` required (missing → unexpected response, as EC2-Classic no longer exists); `PublicIp` required and valid; `InstanceId` set → `bound_kind = instance`, `bound_ref = InstanceId`; else `NetworkInterfaceId` set → `network_interface`; name from `Name` tag |
| `ec2.NewDescribeNatGatewaysPaginator(c, &ec2.DescribeNatGatewaysInput{MaxResults: aws.Int32(1000)})` | rows for every state except `deleted` (a deleted gateway is returned for about an hour; it is treated as absent so it exits through `missing_sweep`); `eip_refs` = sorted non-empty `NatGatewayAddresses[].AllocationId` |
| `ec2.NewDescribeRouteTablesPaginator(c, &ec2.DescribeRouteTablesInput{MaxResults: aws.Int32(100)})` | one row per table; `is_main` = any association with `Main`; `subnet_refs` from associations with `SubnetId`; routes from `Routes[]` (destination from `DestinationCidrBlock`, `DestinationIpv6CidrBlock` or `DestinationPrefixListId`; next hop by fixed precedence `NatGatewayId`, `TransitGatewayId`, `VpcPeeringConnectionId`, `CarrierGatewayId`, `LocalGatewayId`, `CoreNetworkArn`, `EgressOnlyInternetGatewayId`, `OdbNetworkArn` (→ `other`, native type `odb_network`, ARN under the public reference contract), `InstanceId` (with `NetworkInterfaceId` kept as `next_hop_secondary_ref`), `NetworkInterfaceId`, `IpAddress` (→ `ip`, canonical address), `GatewayId` (classified by prefix `igw-`/`vgw-`/`vpce-`/`local`, else `other`); none set → `none` (N8: every target field of the pinned EC2 v1.316.1 `types.Route` is listed; a fixture enumerates the struct so a new field fails the build test); prefix-list destinations and `blackhole` state kept); `PropagatingVgws[].GatewayId` |

Tags inline (`Tags`), `TagsObserved = true` always. Typed SDK fixtures
cover an `IpAddress`-only and an `OdbNetworkArn`-only hop change (one
`updated`) and an unchanged replay (no row).


### Migration 00032_create_aliyun_network_edge_assets.sql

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
SELECT assets_refuse_populated_edge_down('aliyun');   -- refuses a populated Down
DROP TABLE IF EXISTS aliyun_route_tables;
DROP TABLE IF EXISTS aliyun_nat_gateways;
DROP TABLE IF EXISTS aliyun_eips;
```

Counts: **47 tables incl. Goose (46 business)**; head 32 — **48 / 47** with
the plan table.

### Aliyun collection (PR 6)

Unit `network_edge/<region>`; one `vpc-20160428/v7` client from the existing
`vpcClient`; page-number APIs use the existing `pages` guard (declared total,
echoed size, no short middle page, unique IDs); token APIs reject repeated
tokens, and a token still continuing at the 100-page cap is `43210` (never
a silent stop). All four calls pass the SDK's third argument,
`runtimeOptions()`, like the existing collectors. RAM additions:
**`vpc:DescribeEipAddresses`, `vpc:DescribeNatGateways`,
`vpc:DescribeRouteTableList`, `vpc:DescribeRouteEntryList`**.

| Call | Mapping |
|---|---|
| `DescribeEipAddressesWithContext(ctx, &vpc.DescribeEipAddressesRequest{RegionId, PageNumber, PageSize: 100})` | `AllocationId`, `IpAddress` (valid, required), `Status`, `InstanceType` → `bound_kind` (`EcsInstance` instance, `NetworkInterface` network_interface, `Nat` nat_gateway, `SlbInstance` load_balancer, `HaVip` havip, other non-empty → other), `InstanceId` → `bound_ref`, `InstanceRegionId` → `bound_region`, `PrivateIpAddress`, `Bandwidth`, `InternetChargeType`, `ISP`, `Name`; native details allowlist `{allocation_time, mode, resource_group_id}` |
| `DescribeNatGatewaysWithContext(ctx, &vpc.DescribeNatGatewaysRequest{RegionId, PageNumber, PageSize: 50})` | `NatGatewayId`, `Name`, `Status`, `NatType`, `NetworkType`, `Spec`, `VpcId` → `network_ref`, `NatGatewayPrivateInfo.VswitchId` → `subnet_ref`, `IpLists.IpList[]` → `addresses` (`AllocationId`, `IpAddress`, `PrivateIpAddress`, `UsingStatus`), `eip_refs` |
| `DescribeRouteTableListWithContext(ctx, &vpc.DescribeRouteTableListRequest{RegionId, PageNumber, PageSize: 50})` | `RouteTableId`, `RouteTableName`, `Status`, `VpcId`, `VRouterId`, `RouteTableType`, `AssociateType`, `VSwitchIds.VSwitchId[]` → `subnet_refs` |
| `DescribeRouteEntryListWithContext(ctx, &vpc.DescribeRouteEntryListRequest{RegionId, RouteTableId, MaxResult: 100, NextToken}, runtimeOptions())` per table | Before ECMP expansion: `TotalCount` stable across pages and equal to the entries received, `RouteEntryId` present and unique; then `DestinationCidrBlock`, `NextHops.NextHop[]` (`NextHopType`, `NextHopId`, `Weight`; ECMP entries become one route per hop, each with `entry_id`), `Status` → state, `Origin` → `origin` and `Type` → `type` kept separately; a missing `NextHops` set or an empty hop list → `43210`; a foreign `RouteTableId` → `43210` |

**Tags:** EIP, NAT gateway and route table responses carry an inline `Tags`
set; the PR 6 SDK fixtures must prove its presence in the pinned SDK version.
If a set is absent from the pinned response model, that pair ships as
`not_collected` in `tagcap.go` (no extra tag call in Phase 2) and the table
keeps `tags = '{}'` with `tags_observed_at` NULL. Fixtures distinguish a
missing tag set (no evidence: `tags_observed_at` NULL) from a present empty
set (`{}` with evidence). Rows without evidence are `unknown` and are
excluded from the governance `tag_op=missing|empty` filters
(`query/repo.go:226-230`), as for every unknown row (m2).

### Migration 00033_create_gcp_network_edge_assets.sql

```sql
-- +goose Up
CREATE TABLE gcp_addresses (
  id               BIGSERIAL   PRIMARY KEY,
  cloud_account_id BIGINT      NOT NULL REFERENCES cloud_accounts(id),
  address_id       TEXT        NOT NULL,
  name             TEXT        NOT NULL DEFAULT '',
  region           TEXT        NOT NULL,
  address          INET        NOT NULL,
  prefix_length    INTEGER     NULL,       -- external IPv6 ranges; NULL for single IPv4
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
  eip_refs           TEXT[]      NOT NULL DEFAULT '{}' CHECK (aap_valid_text_array(eip_refs, 512, true)),       -- active natIps
  drain_eip_refs     TEXT[]      NOT NULL DEFAULT '{}' CHECK (aap_valid_text_array(drain_eip_refs, 512, true)), -- drainNatIps
  rules              JSONB       NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(rules) = 'array'),                     -- per-rule active/drain IP refs
  source_subnet_mode TEXT        NOT NULL DEFAULT '',
  subnets            JSONB       NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(subnets) = 'array'),                   -- LIST_OF_SUBNETWORKS entries with their range options
  rules_digest       TEXT        NOT NULL DEFAULT '' CHECK (rules_digest ~ '^([0-9a-f]{64})?$'),               -- resource.NATRulesDigest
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
SELECT assets_refuse_populated_edge_down('gcp');   -- refuses a populated Down
DROP TABLE IF EXISTS gcp_route_tables;
DROP TABLE IF EXISTS gcp_nat_gateways;
DROP TABLE IF EXISTS gcp_addresses;
```

GCP NAT and route tables have no `tags_observed_at` (capability
`not_applicable`; projections emit `NULL`, like GCP networks). Counts: **50
tables incl. Goose (49 business)**; head 33 — **51 / 50** with the plan
table.

### GCP collection (PR 7)

Compute v1 (`google.golang.org/api/compute/v1`) through the existing
`computeClient` with fixed endpoints; `MaxResults(500)`, the existing `pages`
guard and `partialWarning` handling. `canonicalRef` is extended by
resource path **and location**: zonal (`instances`), regional (`addresses`,
`routers`, `forwardingRules`, `targetVpnGateways`, `vpnGateways`,
`vpnTunnels`, `interconnectAttachments`, `subnetworks`) and global
(`networks`, `globalForwardingRules`, `routes`) kinds each validate their
segment count, location shape and project; any other valid
`projects/…` path is accepted as kind `other` (validated generally, never
dropped); malformed refs are `43210`. IAM: all three list permissions are in
**Compute Viewer** (already required); the checklist also lists them for
custom roles: `compute.addresses.list`, `compute.routers.list`,
`compute.routes.list`. No new role, no new API enablement, no router-status
requests.

| Unit | Call | Mapping |
|---|---|---|
| `network_edge/<region>` | `client.Addresses.List(project, region)` | rows only for `addressType = EXTERNAL` (internal reservations are not EIPs and are skipped after the full listing; the listing stays authoritative); `Id` (numeric, required), `Name`, `Address` (valid, required), `PrefixLength` (kept for external IPv6 ranges), `Status`, `NetworkTier`, `Users[]` canonical and sorted; one user → `bound_kind` from its kind (`instances` instance, `routers` router, `forwardingRules`/`globalForwardingRules` load_balancer, any other valid kind other) with `bound_ref` the canonical ref; several → `multiple`; `Labels` → tags (`TagsObserved = true`). Search and the list `ip`/`cidr` filters (one rule for both, m2): `ip` matches an address equal to, or for an IPv6 range contained in, `address/prefix_length`; `cidr` matches when that whole block is within the query |
| `network_edge/<region>` | `client.Routers.List(project, region)` | one row per `Router.Nats[]`: `nat_gateway_id = <router Id>/<nat Name>` (nat names are unique per router), `router_ref`, `network_ref` (router `Network`), `Type` (`PUBLIC`/`PRIVATE`) → `nat_type`, `NatIpAllocateOption`, active `NatIps[]` → `eip_refs`, `DrainNatIps[]` → `drain_eip_refs`, `Rules[]` → `rules` (`{rule_number, match, active_ip_refs, drain_ip_refs}` from `Action.SourceNatActiveIps/SourceNatDrainIps`), `SourceSubnetworkIpRangesToNat` → `source_subnet_mode` (all three modes kept distinct: `ALL_SUBNETWORKS_ALL_IP_RANGES`, `ALL_SUBNETWORKS_ALL_PRIMARY_IP_RANGES`, `LIST_OF_SUBNETWORKS`), `Subnetworks[]` → `subnets` (`{ref, source_ip_ranges_to_nat, secondary_range_names}`) and `subnet_refs`; native details `{min_ports_per_vm, enable_endpoint_independent_mapping, log_filter}`. Routers without NATs produce no row. With `AUTO_ONLY` the NAT's IPs are automatic and not collected (would need `routers.getRouterStatus`); the UI says "Automatically allocated (not collected)", never "no IPs" |
| `route/global` | `client.Routes.List(project)` | routes grouped by canonical `Network`; one row per network: `name` = network name, `routes[]` with `destination = DestRange`, next hop by fixed precedence over the `NextHop*` fields (`NextHopInstance` instance with canonical ref, `NextHopIlb` internal_load_balancer (IP or forwarding-rule ref), `NextHopVpnTunnel` vpn_tunnel, `NextHopInterconnectAttachment` interconnect_attachment, `NextHopPeering` vpc_peering, `NextHopHub` ncc_hub, `NextHopGateway` internet_gateway, `NextHopIp` ip, `NextHopNetwork` or subnet routes local, none → none, unknown → other); `RouteStatus` → state, `RouteType` → origin, `Priority`, `Name`, `Id` → `entry_id`, `Tags` → `instance_tags` (sorted). A network whose routes all vanish loses its route-set row through `missing_sweep` (M3) |

Dynamic routes learned by Cloud Router (`routers.getRouterStatus`) and
peering routes (`networks.listPeeringRoutes`) are not returned by
`routes.list` and are not collected; the route table detail says "Static and
subnet routes only".

### Projection v1 extension

`projection_version` stays 1 (D8). Only these fields are compared:

| Family | Fields |
|---|---|
| eip | `public_ip` (canonical); `bound_kind`; `bound_ref` (`""` when unbound) |
| nat_gateway | `status` (raw native: AWS `state`, Aliyun `native_status`, GCP `""`); `eip_refs` (sorted); `drain_eip_refs` (sorted; `[]` for AWS/Aliyun); `subnet_mode` (GCP `source_subnet_mode`; `null` elsewhere); `rules_digest` (GCP, stored; `null` elsewhere) |
| route_table | `subnet_refs` (sorted; `[]` for GCP); `is_main` (AWS boolean; `null` for Aliyun and GCP, distinct from `false`); `route_count`; `routes_digest` |

EIP `native_status` (`Associating`, `InUse`, …) is excluded as transitional
noise; the binding fields carry the meaningful change. Route sets are
tracked by digest (I13): an `updated` row states *that* the routing set
changed — any change to a digest field, including GCP priority or instance
tags and Aliyun weight — with `route_count` before/after; the History
renderer says "Routes changed (N → M); current routes on the detail page" and
never claims which route changed. The full route list is never copied into
change rows. `changes.Raw` gains the fields above, and the change is wired
end to end, not only in `rawColumnsFor`: the pre-read scanner destinations
per family (`changes/capture.go`), the post-live projection, `Diff`, the
history `field` filter list and the localized renderers.
`rawColumnsFor` adds per (provider, family):

| Provider | eip | nat_gateway | route_table |
|---|---|---|---|
| aws | `host(public_ip), bound_kind, bound_ref` | `state, eip_refs, '{}'::text[], NULL, NULL` | `subnet_refs, is_main, route_count, routes_digest` |
| aliyun | `host(ip_address), bound_kind, bound_ref` | `native_status, eip_refs, '{}'::text[], NULL, NULL` | `subnet_refs, NULL::boolean, route_count, routes_digest` |
| gcp | `host(address), bound_kind, bound_ref` | `''::text, eip_refs, drain_eip_refs, source_subnet_mode, rules_digest` | `'{}'::text[], NULL::boolean, route_count, routes_digest` |

**Change gates (I13)** through the real publish path for each provider:
reordered-equivalent routes (no change), priority-only, instance-tag-only
and weight-only edits (one `updated`), EIP binding-only change, NAT drain
change, unchanged second sweep (no row), empty-array round trips, `null`
versus `false`; region removal versus GCP global route sets, disabled
cascades, gap recovery and pruning; golden bytes of the existing families'
projections are unchanged.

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
rebind, NAT EIP swap, one route added — empty round, populated again). The
GCP route-set lifecycle (M3) is tested for final-route removal (exit),
recreation of a same-named network (same logical key, `reappeared` or a new
row, described as the route set's lifecycle) and an incomplete listing (no
publish).

### Tag capability and data policies

| | eip | nat_gateway | route_table |
|---|---|---|---|
| aws | supported | supported | supported |
| aliyun | supported (or `not_collected`, see PR 6) | supported (idem) | supported (idem) |
| gcp | supported (labels) | not_applicable | not_applicable |

For grant derivation no pair requires evidence (no rows existed before
collection); governance filters still treat rows without evidence as
unknown. Each new
family is its own policy family ([Edge policy
families](#edge-policy-families-pr-5-00031)), takes no conditions, and its
predicate is account-only. Tag filters (`tag_key`, `tag_op`, `tag_value`)
work on the three new lists exactly as on VPCs. Capability rows are added by
the provider's PR.

### Lists, details, search

- **APIs** (`assets:resource:read`, shared `ListQuery` and `query.Filter`):
  `GET /assets/eips`, `/assets/eips/:asset_key`, `/assets/nat-gateways`,
  `/assets/nat-gateways/:asset_key`, `/assets/route-tables`,
  `/assets/route-tables/:asset_key`, each with `/related` and `/changes`.
  Filters: provider, account, project, region, `q`, tags, `include_deleted`,
  plus `related_to`/`relation` drill-downs, `bound_kind` and `unbound=true`
  (EIP), `state` (NAT; raw native status equality). References in facts
  follow the [public reference contract](#public-reference-contract).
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
  gateways, Routes) render for scopes containing `eip`, `nat_gateway` and
  `route_table` respectively; an uninstalled provider is reported as not
  collected ([Available sources](#available-sources-and-intermediate-heads)).
  `searchFamilies` gains the narrow relations; no index change.

### Network edge relationships

| ID | Edge (forward / reverse group) | AWS | Aliyun | GCP |
|---|---|---|---|---|
| R4 | instance → eip / eip → instance | `e.bound_kind = 'instance' AND e.bound_ref = i.instance_id` | `e.bound_kind = 'instance' AND e.bound_ref = i.instance_id AND e.bound_region = i.region` | `a.bound_kind = 'instance' AND a.bound_ref = 'projects/'‖project_id‖'/zones/'‖i.zone‖'/instances/'‖i.name` |
| R10 | nat_gateway → vpc / vpc ← nat gateways | `n.vpc_id = v.vpc_id` | `n.network_ref = v.native_ref` | `n.network_ref = v.native_ref` |
| R11 | nat_gateway → subnet / subnet ← nat gateways | `n.subnet_id = s.subnet_id` | `n.subnet_ref = vs.subnet_id` | `subnet ref ∈ n.subnet_refs` for `LIST_OF_SUBNETWORKS`; for the two "all subnetworks" modes the group shows the mode ("All subnetworks in region", "Primary ranges only") and no list |
| R12 | nat_gateway → eip / eip → nat gateway | `e.allocation_id ∈ n.eip_refs` | `e.allocation_id ∈ n.eip_refs` | address ref ∈ `n.eip_refs` (active), `drain_eip_refs` (shown as "Draining") or a rule's IP refs (shown per rule) |
| R13 | route_table → vpc / vpc ← route tables | `rt.vpc_id = v.vpc_id` | `rt.network_ref = v.native_ref` | `rt.network_ref = n.native_ref` |
| R14 | route_table → subnet / subnet ← route tables | `s.subnet_id ∈ rt.subnet_refs` (the main table additionally reads "Main: applies to subnets without an explicit association", never a derived list) | `vs.subnet_id ∈ rt.subnet_refs` | not_applicable |
| R15 | route_table → next hops (nat_gateway, instance) / nat gateway ← route tables | `routes[].next_hop_kind = 'nat_gateway'` joined on `nat_gateway_id`; `instance` on `instance_id` | `nat_gateway` on `nat_gateway_id`; `instance` on `instance_id` | `instance` on the canonical instance ref |

Reverse R15 uses `routes @> '[{"next_hop_kind":"nat_gateway","next_hop_ref":"…"}]'`
on the account's route tables of the region. Each family's groups exist only
once its policy family is in scope; otherwise `out_of_scope` with no SQL. The
VPC and subnet Related cards add NAT gateways and route tables; the instance
card adds EIPs.

### Migration safety

(I9, N6) Applies to 00029–00033.

- **Drained-writer upgrade.** Every Phase 2 migration is applied with no old
  binary running: stop every `optimus` process (API, workers and any account
  editor), run `migrate`, then start the new binary. The upgrade guide and
  release notes state this; the smoke path already does it.
- **Lock duration.** Inside the single Goose transaction a `NOT VALID` +
  `VALIDATE` pair still holds `ACCESS EXCLUSIVE` until commit, so no online
  path is claimed. PR 4 measures 00030 (CHECK swaps plus, if triggered, the
  plan backfill) at the 1B rounds model (≈ 3.5 M run rows) and change
  volume, timed over the whole transaction including backfill; **10 s** is
  the reporting threshold. Because writers are already drained, a breach
  does not move the work to another file (which would neither remove the
  scan nor fit the fixed numbering): the measured duration is recorded and
  the release notes state the expected maintenance window instead.
- **Refused populated downgrades.** 00029 Down (drop added columns and
  indexes) is allowed. 00030–00033 Down first run a check that raises
  `populated edge schema: restore from backup` when any of these exists:
  - 00031/00032/00033, for heads and rows of that migration's provider: a
    row in its new tables, a change row of a new family, an
    `assets_sync_units` or `assets_sync_runs` row of type `network_edge` or
    `route`, or an **effective-plan** element starting with `network_edge/`
    or `route/` on a head of an account of that provider (plan-ID and inline
    heads, including open heads before first admission);
  - 00031 additionally: any policy listing `eip`, `nat_gateway` or
    `route_table` — a fresh install's seven-family admin policy alone
    triggers it;
  - 00030: any `network_edge`/`route` run, unit or effective-plan element
    of any provider.
  Otherwise Down drops that migration's tables and restores its CHECKs;
  00030 additionally re-inlines plans and removes the FK, column, table and
  index replacement. Deleting rows during Down would leave `final_*` counts,
  coverage, fences and baselines inconsistent, so it is never done; the
  documented rollback for a populated system is a restore from the
  pre-upgrade backup.
- **Tests, split:** (1) populated refusal — after a successful, a failed and
  an open round with edge units, and with only the seed admin policy —
  leaves every row intact and a later Up is a no-op; (2) empty-edge rollback
  and re-upgrade from 33 to 28 and back. The all-tables acceptance test
  (`cmd/optimus/migrate_multicloud_acceptance_test.go`), which populates
  every business table and expects Down to zero, is split accordingly: it
  asserts the refusal at the highest populated edge head, then runs the
  empty-edge path to zero.

## PR 8 design: host lookup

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

(I1, D9.) **NIC-only**: Phase 2 reads only instance rows; EIP rows are
never consulted, so PR 8 depends on no edge PR. An address that exists only
as an unassociated or EIP-row binding is `not_found`.

- **Tiers, first applicable decides:**
  1. A non-empty provider ID is used **alone**. Parseable → match by ID;
     malformed → terminal `not_applicable` (no IP fallback, because private
     IPs repeat across networks and a fallback could link a different
     instance).
  2. Else, when any private address is given, the private tier decides
     (matched, ambiguous or not_found); public addresses are not consulted.
  3. Else, public addresses only.
  4. No provider ID and no IP literal → `not_applicable`.
  Several distinct readable instances in the deciding tier → `ambiguous`
  with no instance.
- **Address classes.** Private hints match only private NIC fields (AWS
  `private_ip`; Aliyun/GCP NIC `private_ipv4`/`private_ipv6`); public hints
  only public fields (AWS `public_ip`; NIC `public_ipv4`/`public_ipv6`).
  A private literal never matches a public field and vice versa.
- **Provider IDs:** AWS `aws:///<zone>/<instance-id>` (also
  `aws:///<instance-id>`) → `aws_instances.instance_id` (+ zone when
  given); GCP `gce://<project>/<zone>/<name>` → `gcp_instances` by zone and
  name, only on accounts whose `project_id` equals the project **and that
  the caller `ReadsAccountDetail`** (I3; otherwise the hint is `not_found`,
  never a project probe); Aliyun ACK `<region>.<instance-id>` →
  `aliyun_instances` by region and instance ID.
- **Scope:** every tier runs over the instance projection with
  `Grants.Predicate(instance)` and the live-account join; hidden instances
  never count toward ambiguity. **Hidden equals absent**: fixtures compare
  complete responses for a hidden, a soft-deleted and a nonexistent
  instance, including cross-account duplicates.
- **Indexed paths:** IDs by `= ANY(…)` per provider; AWS `private_ip =
  ANY(?::inet[])` (existing btree), `public_ip` (no index; batches ≤ 100 Docker
  or ≤ 500 K8s hints, measured). Aliyun/GCP **IPv4** by
  `network_interfaces @> '[{"private_ipv4": ["…"]}]'` (existing GIN), verified
  in Go; a stored-form parity test asserts every collector writes IPv4 in
  `netip.Addr.String()` form. **IPv6** is not prefiltered by text
  containment, because stored spellings from earlier releases are not
  guaranteed canonical: it compares `inet` values extracted from the account's
  NIC arrays, with its own budget.
- Logs `assets.consumer.match` (debug: purpose, hint count, matched count,
  duration). No audit rows. The existing four methods keep their contract.

### Docker and Kubernetes routes

(I14) The composition root passes the assets module's `Consumer` and its
`ScopeMiddleware()` to the Docker and Kubernetes constructors as an optional
`CloudInstanceMatcher`; when nil the routes are not mounted. Both modules
import only `internal/modules/assets` (Consumer types) and `assets/scope`.

| Route | Gates (nested groups) | Behaviour |
|---|---|---|
| `GET /docker/host-instance-matches?ids=1,2,…` (≤ 100 ids) | `docker:environment:read` → `assets:resource:read` → asset scope middleware | Reads the host rows; an IP-literal `host` becomes a private (RFC 1918/ULA/CGNAT) or public hint; hostnames → `not_applicable` (never resolved); unknown ids are omitted |
| `POST /k8s/clusters/:id/node-instance-matches` with `{"names": […]}` (1–500 names, the size of one node page) | `k8s:cluster_resource:read` → `assets:resource:read` → asset scope middleware | A read with a body (the name list does not fit a URL; the read group already has a POST transport precedent): no cluster write and no additional match or mutation event, while actor propagation and the normal kubeconfig credential-consumption audit are preserved. **One** live node list per request (fresh client, read-only, `k8s/apierr`), `limit=500`, following `continue` up to 20 pages; matches only the requested names. A name absent from a **complete** scan → `node_not_found`; a name not seen when the cap stopped the scan → `unknown` ("Not checked: cluster larger than the scan limit"), never `node_not_found`. Each item carries node `name` and `uid` |

The paths are new static segments that cannot collide with
`/clusters/:id/nodes/:name` (a node named `cloud-instances`) or Docker
`/hosts/:id`. **Node UID (N10):** the existing node list and node detail
DTOs gain `uid` (Swagger and `web/src/types/api.ts` updated in PR 8).
Response: `{items: [{key, uid, status, matched_by, instance:
{asset_key, provider, name, native_id, state, region, zone,
cloud_account_id, cloud_account_name}}], truncated?}`; `instance` is null
unless `matched`; account identity trimmed with `hideAccountIdentity`
semantics (no `project_id`).

### UI

- **Docker › Hosts:** a "Cloud instance" column rendered only with
  `v-permission="'assets:resource:read'"`, and the calling code itself also
  checks the auth store before requesting (hidden is not enough); one batch
  per page load after the host list resolves; late responses dropped on
  reload, permission change or unmount. Cells: link to
  `/assets/instances/:key`, "Ambiguous", not found (wording below), "Hostname
  (not resolved)". The host detail drawer shows the same row.
- **Kubernetes › Nodes:** the same column for all names of the loaded page
  in **one** request (no per-chunk rescans) and the node-detail row; a match
  renders only when cluster, name **and** UID equal the displayed node, so a
  recreated same-name node never shows the old link; late responses dropped
  after cluster or page change.
- `not_found` reads "No matching readable instance in collected NIC data"
  (judgment call 3 wording) in both Docker and Kubernetes cells.
- No auto-selection, no background polling.
- **Tests:** a node named `cloud-instances`; UID replacement; cap
  exhaustion (`unknown`); a match on a later list page; upstream sees only
  node LIST calls and the existing consume event is retained; stale cluster
  responses; callers missing either code make no request and see no column.

## Scope rules (summary)

| Read | Function codes | Row rule |
|---|---|---|
| Change list, timeline | `assets:resource:read` | Phase 2 read rule (current asset row via family detail with `include_deleted`; live account; deleted assets only under the deleted-read test of the family) |
| Change `sync` facts (sync-sourced rows only), `UnitCoverage` | + both sync codes | unit-facts test of the row's unit (legacy units: today's whole-account read) |
| `HistoryFacts`, `earliest_retained_at` | `assets:resource:read` | configuration facts; oldest row of an asset already readable |
| Overview counts, tag gaps | `assets:resource:read` | own policy-family predicate per family, live rows of live accounts, installed sources |
| Overview `accounts.in_read_scope` | `assets:resource:read` | live accounts covered by `resource_read` grants |
| Overview sync | + both sync codes | `WholeAccountReadPredicate`, named denominator |
| Related, drill-downs, detail links | `assets:resource:read` | source: family detail (live only); target: target policy family predicate first, same snapshot; hidden = absent; references and matching per public contract |
| EIP / NAT / route lists, details, search | `assets:resource:read` | live-read test of the family; `include_deleted` under its deleted-read test; matching on viewer-safe values only |
| Edge unit item counts and ok/empty in runs, rounds, health | both sync codes | unit-facts test, else redacted before filtering, totals and paging |
| Run focus (`focus_run`) | both sync codes | the runs list's own scope; inaccessible = purged |
| Host lookup | Docker/K8s read code + `assets:resource:read` | `Predicate(instance)`; GCP provider IDs only on detail-readable accounts; hidden instances never count |

The zero `Grants` value denies every read above and issues no asset query.
`scope.System()` is used only for the Goose-version read behind
`schema_installed_on`.

## Permissions, menus and i18n

- **No new permission codes** (D6); `codes.go`, `make dump-perms` and
  `make perm-check` unchanged. `docs/architecture/inventory.md` states that
  `assets:resource:read` covers every inventory family, change history,
  relationships and the overview, while the data policy decides which
  families.
- **Menu matrix gate** (PR 2, extended in PR 5 for network types and edge
  families): none; account only (Sync Center › Accounts; Dashboard account
  card links there); resource only (Overview, Inventory, no sync tile, no run
  links, no coverage); sync only (nothing); sync + resource (Overview with
  sync tile, run links and coverage for whole-account rows); account + sync
  without resource; all. Each asserts sidebar, Inventory root → `compute`,
  network type landing per scope, active menu, Dashboard links, and no
  unauthorised request, in both locales.
- **i18n keys** (zh-CN/en-US parity, `bun run i18n:check`, plus rendered-label
  tests): `menu.assets.overview`, `menu.assets.compute`,
  `menu.assets.network`, `menu.assets.changes`, `menu.assets.eips`,
  `menu.assets.nat_gateways`, `menu.assets.routes`; `assets.changes.kind.*`
  (5 offered + `account_deleted` for rendering), `assets.changes.evidence.*`,
  `assets.changes.source.*`, `assets.changes.field.*`,
  `assets.changes.window.*`, `assets.changes.empty.*`,
  `assets.changes.paging.*` (newer, older), `assets.changes.run_pruned`,
  `assets.changes.coverage.*` (schema_installed, recording_note, baseline,
  baseline_pending, unit_unknown, gap_open, gap_ended, retention,
  retention_disabled, oldest, hidden, recording_disabled, caveat);
  `assets.overview.*` (tiles, `accounts_in_scope`, `whole_account_none`,
  `read_separately`, empty states, `provider_not_collected`);
  `assets.subnet.*` (detail, `parent_unavailable`); `assets.related.*`
  (group names, statuses incl. `partial_at_least`, `not_visible`,
  `not_collected_yet`, `more`, `targets_service_accounts`,
  `status_unavailable` (PR 3 implementer copy "Status unavailable" /
  "状态不可用", pending operator sign-off),
  `main_table_hint`, `all_subnetworks`, `primary_ranges_only`, `draining`);
  `assets.eip.*`, `assets.nat_gateway.*` (incl. `auto_allocated`),
  `assets.route_table.*` (incl. `next_hop_kind.*` for every normalized kind,
  `static_only`, `routes_changed`); **`assets.sync.resource_types.network_edge`,
  `.route`** (the plural namespace the dashboard and Sync Center use, M2);
  `assets.host_lookup.*`; `docker.hosts.cloud_instance`,
  `k8s.nodes.cloud_instance`; `data_policy.family.eip`, `.nat_gateway`,
  `.route_table`, `data_policy.family_group.*` and the "no family implies
  another" help text.
- `make swag` and `make swagger-diff` in every PR that adds or changes routes
  (1, 2, 3, 4, 5, 6, 7).

## Performance budgets and measurement method

**Method (all PRs).** The opt-in harness `tests/perf` (`-tags dbtest`,
`OPTIMUS_PERF=1`, results and `EXPLAIN (ANALYZE, BUFFERS)` plans to
`OPTIMUS_PERF_OUT`), PostgreSQL `17-alpine` defaults, 4 CPU / 6 GiB Colima,
warm buffers, each seed vacuumed, analysed and checkpointed before timing,
30 iterations, p50 = 16th and p95 = 29th of 30 sorted samples, client time of
the repository/service call. The instrumentation-free run decides every
budget; `-race` runs report only. Each read asserts a **populated** result
(totals, page occupancy, edge counts) before timing; denial and empty cases
are timed separately and never stand in for a positive case. Every read runs
under `System()`, an all-accounts unconditional grant, and a one-account
conditional instance grant (region + tag exact) combined with one-account
network and edge-family grants. Results go into
`docs/architecture/inventory.md` beside the 1A/1B tables.

**Models.**

- *History model:* 20 AWS accounts × 5 regions; 50,000 live rows in each of
  the five existing AWS families; 180 days × 6,250 change rows per day (the
  1B churn model) = 1,125,000 rows; 1,000 cascade exits on one account; the
  deleted assets of `missing_sweep` rows stay soft-deleted so a
  whole-account reader's deep page is populated.
- *Inventory model:* the 1A model at N = 5,000 and 50,000 rows per AWS
  family table; **edge tables at the same N = 5,000 / 50,000** for search
  and list gates, route tables at 5,000 × 20 routes for related and publish.
- *Combined overview model:* inventory model plus the history model's change
  rows and the 1B rounds model, so the one-transaction overview is measured
  with every tile populated.
- *Host model:* 50,000 instances per provider table (AWS, Aliyun, GCP),
  Aliyun/GCP with 1–2 NICs and 2–4 addresses each, IPv4 and IPv6.

| PR | Read / write | Budget (p95, instrumentation-free) |
|---|---|---|
| 1 | `GET /changes`, 7-day window, first page (50), each scope | ≤ 300 ms |
| 1 | `GET /changes`, 31-day window, `kind=missing_sweep`, deep cursor (page 20), whole-account reader; conditional reader with `kind=updated` | ≤ 500 ms |
| 1 | `GET /changes`, `direction=newer` from page 20 | ≤ 500 ms |
| 1 | Asset timeline, first page (20), asset with 500 rows | ≤ 50 ms |
| 1 | `UnitCoverage` + `earliest_retained_at`, for a sync reader and a resource-only reader | ≤ 20 ms |
| 2 | `GET /overview`, combined model N = 5,000 | ≤ 300 ms |
| 2 | `GET /overview`, combined model N = 50,000 | ≤ 1.5 s (gate); a breach triggers the per-family fallback, not a relaxed budget |
| 3 | `/related` instance (all groups) and VPC with 1,000 instances, incl. unknown-candidate counts | ≤ 150 ms each, at N = 50,000 |
| 3 | Instance and database publish and change capture with the new columns vs PR 2 baseline, 50k zero-change; overhead = p95 publish wall time with the columns written minus without, same dataset and scope | ≤ max(40 % of off p95, 100 ms). **Deviation (2026-12-31, pending operator sign-off):** the original budget was max(10 % of off p95, 100 ms), which none of the tested variants passed for both families; measured +207 ms (instances, allowed 994 ms) and +474 ms (databases, allowed 734 ms) with the shipped 00029 ([Migration 00029](#migration-00029_add_asset_relation_refssql)) |
| 4 | Rounds storage, both variants | decision rule in [PR 4](#rounds-storage-decision) |
| 4 | 00030 migration (CHECK swaps, plan backfill if triggered) at the 1B rounds model | 10 s reporting threshold (not a release gate; exceeding it sets the published maintenance window) |
| 4 | Admission, closure, reaper, prune with plan IDs vs the 1B inline baselines (if triggered) | ≤ 1B budgets |
| 5 | AWS `network_edge` publish, recording on, 1,000 / 5,000 rows, zero-change and mass change | 5k mass change ≤ 2 s; heap ≤ 32 MiB above off |
| 5 | 50k legacy-family capture heap **after** the shared projection extension | 1B 50k heap budget |
| 5 | Search EIP `ip`, NAT text, at N = 50,000 | ≤ 1.5 s |
| 5 | `/related` on an EIP, a NAT gateway, a route table (20 routes) and a VPC with all edge groups populated, N = 50,000 | ≤ 150 ms each |
| 5 | Account deletion and region-removal cascade incl. edge tables, 1B cascade model | 1B cascade budgets |
| 6 | Aliyun `network_edge` publish, search and the four PR 5 `/related` cases, cascades, installed families only | PR 5 budgets |
| 5–7 | Edge family lists (first page, each scope) at N = 50,000, installed families and eligible positive scopes per head only | inherited list budget: the 1A/1B read trigger, p95 ≤ 1.5 s at 50k |
| 7 | GCP `network_edge` publish, `route` global unit with 50 networks × 200 routes, search incl. IPv6 ranges, the four PR 5 `/related` cases, cascades | PR 5 budgets; `route` publish ≤ 2 s |
| 8 | `MatchInstances`, 500 K8s hints (provider IDs), 100 Docker hints (IPv4), 500 IP-only hints, 100 IPv6 hints | ≤ 300 ms each |

## IP search index decision

The 1B decision named Phase 2 as owner. **Resolved: still deferred.** Phase 2
edges join by native ID, not address; host lookup uses the existing AWS
btree and NIC GIN containment for IPv4 (with a stored-form parity gate) and a
bounded `inet` comparison for IPv6. EIP/NAT IP search is measured at
N = 50,000. The pull-forward triggers stay (> 50k rows in one family in a
real installation, or IP search p95 > 1.5 s).

## Rollout and upgrade

- **PR 1, 2, 8:** no migration. PR 2 needs `optimus seed` (adds
  `assets.overview`, idempotent, IDs preserved).
- **PR 3 (00029):** additive nullable columns and indexes on instance and
  database tables; drained-writer upgrade ([Migration safety](#migration-safety)).
  Existing rows read `not_collected` until their unit's next successful
  sweep. No IAM change.
- **PR 4 (00030):** no user-visible change; the drained upgrade's window
  is measured (CHECK swaps, plan backfill if triggered). Measured
  (triggered, final 00030 with the covering live-heads index): 13.63 s for
  the whole transaction and 1.25 s for the CHECK swaps alone, one warm
  sample on the 25-unit model; published as a
  drained window of at least 20 s on that host, an operator release-sizing
  item (`docs/operations/recovery.md`).
- **PR 5–7 (00031–00033):** fixed order AWS → Aliyun → GCP. New units are
  planned after legacy units and start in baseline mode. **Operators update
  IAM/RAM before upgrading** (AWS three EC2 actions, Aliyun four VPC actions;
  GCP none for Compute Viewer). Without them the `network_edge` unit fails
  with the provider's typed denial code and the round is `partial`; existing
  units are unaffected. **Release notes state that no existing data policy
  gains the new families** and how to add them (D1), and that downgrading a
  populated edge schema requires a backup restore.
- **Release arithmetic (table counts incl. Goose / business, head):**

| Head | Migration | Without plan table | With plan table (if triggered in PR 4) |
|---|---|---|---|
| 28 (today) | — | 41 / 40 | — |
| 29 | 00029 (columns only) | 41 / 40 | — |
| 30 | 00030 (shared CHECKs; plan table if triggered) | 41 / 40 | 42 / 41 |
| 31 | 00031 (3 AWS tables, policy families) | 44 / 43 | 45 / 44 |
| 32 | 00032 (3 Aliyun tables) | 47 / 46 | 48 / 47 |
| 33 | 00033 (3 GCP tables) | 50 / 49 | 51 / 50 |

  The policy-family change adds no table. PR 8 inherits whatever head is
  current when it merges. Updated per migration: `scripts/release/smoke.py`,
  `scripts/release/test_release.py`, `cmd/optimus/migrate_test.go`,
  `migrations/embed_test.go`, the multicloud acceptance tests.

## Test strategy

- **Unit:** relcap and tagcap tables; route canonicalization and digest
  (stable across input order, sensitive to each frozen field, `null` vs
  `false`, multiplicity); next-hop precedence per provider and native type;
  EIP binding classification; GCP `canonicalRef` per kind and location;
  provider-ID parser (AWS both forms, GCP, ACK, malformed); IP class
  classification; bidirectional cursor; window validation;
  `unitspec.UnitFor` inverse of every descriptor; family set and canonical
  order of the seven policy families.
- **dbtest:** read-rule gate (all grant shapes incl. edge families, tied
  timestamps, both directions); coverage facts (disabled before first write,
  reset with earlier events, recovery, overlapping open/previous gap,
  retention 0, missing unit row); overview equalities (A/B grants, zero
  grants, no sync code, expiry boundary, named denominator); related
  equality per edge class, drill-down totals for 21+ rows, evidence
  `partial`, reference contract (conditional reader, manager without
  resource read, Shared VPC, prefix-only differences in matching); edge
  group IDs and subgroup drill-downs; subnet list totals incl. orphaned
  subnets; three family tests (split vs superset grants, GCP regional vs
  global); unit-facts redaction pairs (rounds, drawer, health filters and
  totals, previous success, runs); run focus (page two, purge, access loss);
  effective-plan contract (mixed heads, in-flight upgrade, reuse vs prune);
  upgrade comparison gate; intermediate heads 31 and 32; Migration safety
  refusals and empty-edge rollback; round outcomes (all-failed,
  all-omitted, mixed, planning failure); unit isolation and error codes;
  neighbour-seeded binding tests and cascades for every new unit; Consumer
  tiers (hidden vs absent, malformed ID, address classes, IPv6).
- **SDK fixtures:** per provider, every new call (pagination, repeated or
  continuing tokens at the cap, Aliyun `TotalCount` drift and duplicate entry
  IDs, missing vs empty hops and tags, malformed refs/IPs → `43210`,
  denial with the typed code), `TestChangesSDKRecording` for the new units.
- **changematrix:** every new provider × unit through the real engine,
  including the I13 change gates.
- **Web (Vitest):** Changes URL state (frozen window, both cursors, Back,
  reload, filter change drops cursors, late responses), run focus and its
  unavailable state, redacted counts ("Succeeded", "—"), node UID matching, History states and coverage wording in both locales,
  subnet detail, Overview tiles per permission combination and fallback
  states, network type landing per scope, redirects, Dashboard links,
  Related states, data-policy family picker, Docker and Kubernetes columns
  (no request without either code), menu matrix.
- **Manual (`docs/testing/inventory.md`):** real-provider acceptance per new
  family, a Docker host on an EC2 instance, an EKS/GKE/ACK node, the
  drained-writer upgrade on a copy of a populated database; recorded
  separately from CI evidence.

## Acceptance criteria

| Scenario | Must hold |
|---|---|
| Region-limited instance reader opens Changes | Only changes of instances in the granted regions, evaluated on current rows; no VPC changes without `network`; deleted instances absent |
| Whole-account reader | Sees deleted assets' history of legacy families; with sync codes, run links (focused on the right page) and coverage |
| Account deleted | Its change rows disappear for everyone; the UI offers no `account_deleted` filter |
| Tag condition changes after the change happened | The change follows the current row's visibility |
| Kill switch off | "Recording is disabled"; no gap claimed until the first disabled publish |
| Fresh install | `schema_installed_on` shown as a date of schema installation, never as recording start |
| Overview with resource read only | No sync tile; counts equal list totals; accounts counted only with read grants |
| Upgrade from head 30 with existing policies | Stable legacy fields unchanged, only the listed deltas; EIPs, NAT gateways, routes `out_of_scope` until a family is added |
| Policy gains `eip` only | EIP lists and EIP related groups open for that policy's accounts only; NAT and routes stay closed |
| Legacy whole-account reader, edge unit in a round | Unit state (`succeeded`) and error visible; item counts, round `ok`/`empty` `null`; responses identical for 0 and N edge rows |
| Grants legacy + eip and legacy + nat on one AWS account | AWS `network_edge` unit facts stay redacted (grants never pooled) |
| Instance reader without `network` | Related VPC group `out_of_scope`; NIC refs on the instance unchanged |
| Instance referencing a hidden firewall | Placeholder identical to a deleted firewall |
| Pre-sweep rows after 00029 | "Not collected yet"; reverse groups `partial` while candidates are uncollected |
| GCP instance read by a conditional reader | New reference fields carry no `projects/<id>/` prefix |
| New unit denied by IAM | `network_edge` failed with the provider's denial code, round `partial`, other units success, nothing soft-deleted |
| Head 31 (AWS only), Aliyun filter on EIPs | Empty page with "Not collected for Aliyun in this version" |
| Populated edge schema (or only the fresh seven-family admin policy), `migrate down` | Refused with the restore-from-backup message; data intact |
| GCP route sets for two projects differing only in project ID, conditional reader | Same native IDs, totals and cursor presence |
| AWS route hop changes only `IpAddress` | One `updated` row |
| AWS NAT gateway deleted | Leaves via `missing_sweep` on the next complete sweep |
| GCP route priority changed | One `updated` row ("Routes changed"), `route_count` unchanged |
| K8s node with malformed provider ID | `not_applicable`, no IP fallback |
| K8s node with provider ID of a hidden instance | `not_found`, identical to a nonexistent instance |
| Docker host whose address is only an EIP-row binding | `not_found`, "No matching readable instance in collected NIC data" |
| Node named `cloud-instances` | Node detail and match route both work |
| Node recreated under the same name | Old match not shown (UID differs) |
| Cluster larger than the scan cap | Unscanned names `unknown`, never `node_not_found` |
| User without `assets:resource:read` on Docker/Kubernetes pages | No column, no lookup request |

## Constraints kept

Read-only cloud access (list/describe only); only authoritative, complete,
successful, fenced sweeps soft-delete (filtered listings such as GCP
EXTERNAL addresses and AWS non-deleted NAT gateways are complete over the
whole listing); cron writes runs, fences and change rows, never audit rows;
credentials only through `credentials.Consumer` with the sync purpose; no raw
SDK payload logged or stored; append-only migrations 00029–00033; every new
read takes `scope.Grants`, zero denies, grants evaluated one at a time;
deleted accounts hidden; no grant widened on upgrade; envelope and `apperr`;
permissions only in `codes.go` (unchanged); menu, API and UI ship together;
locale parity; lowercase kebab-case paths; only approved list state
retained; Kubernetes endpoints stay read-only with a fresh client per
request.

## Resolved decisions

| Question | Decision |
|---|---|
| Policy family for EIP/NAT/routes | Own families `eip`, `nat_gateway`, `route_table`, never implied; admins opt in (D1, revised) |
| Whole-account definition | Unchanged (fixed four legacy families); edge data uses three single-grant tests: live read, deleted read, unit facts |
| Restricted edge units | State, typed error and coverage visible; counts and ok/empty redacted before filters and totals (judgment call 1, accepted) |
| One unit per family or one shared unit | One `network_edge` per region, GCP `route` global, scheduled after legacy units (D2) |
| Relationship table | No: stored refs + read-time joins, with evidence status (D3) |
| Hidden related assets | Same as missing; placeholders only for source-owned refs (D4) |
| Change list totals | No total; 31-day absolute window; bidirectional keyset (D5) |
| Change permission code | None (D6) |
| GCP route tables | One synthesized row per non-empty network (D7) |
| Projection for new families | v1 extended; frozen route digest; old bytes pinned (D8) |
| Host lookup | NIC-only; provider ID alone; malformed → not_applicable; private before public; node UID matching; scan-cap names `unknown` (D9) |
| History start date | "Change-record schema installed" plus coverage facts (D10) |
| PR sequence and migrations | 00029 relationships → 00030 plan storage and shared CHECKs → 00031 AWS + policy families → 00032 Aliyun → 00033 GCP; renumbered once after review 2 (N4) |
| Plan storage | Deduplicated plan table in 00030 if the PR 4 measurement exceeds 200,000,000 bytes, behind one effective-plan contract |
| CHECK-swap lock breach | Recorded maintenance window; no extra migration (N6) |
| Populated downgrade | Refused; restore from backup |
| IP search index | Still deferred |
| Relationship fields in change records | Not in Phase 2 |
| Storage section, load balancers | Phase 3 |

## Open decisions

None. Two measured outcomes pick between named variants without changing
numbering: the rounds-storage decision (plan table in 00030 or not) and the
overview breach fallback (per-family requests). The three judgment calls of
revision 2 were accepted in review 2.

## Left to the builder

- Exact SQL shape of the change-list merge within the binding rules.
- Projection SQL for the new families and related-group statements.
- Native-details allowlists beyond the fields named here.
- Docker host private/public classification helper (`netip.Addr.IsPrivate`
  plus CGNAT, or an explicit table).
- Seed sort values and component file names.

## Review resolution

Round 1: Codex review `tmp/specs/codex-p2-spec-review.md`; round 2:
`tmp/specs/codex-p2-spec-review-r2.md`; round 3:
`tmp/specs/codex-p2-spec-review-r3.md`; coordinator rulings in
`.superpowers/sdd/2026-12-29-assets-phase-2/decisions.md`.

| Finding | Resolution | Section |
|---|---|---|
| C1 (D1 rejected) | Own policy families, policy CHECK in 00031, resolver, preview, effective grants, scope summary, UI, seed, notes, upgrade gate, unit metadata, whole-account compatibility | [Edge policy families](#edge-policy-families-pr-5-00031), [Decisions](#decisions-with-rationale), [Scope rules](#scope-rules-summary) |
| I1 | NIC-only, no PR 5–7 dependency; hidden = absent; malformed → not_applicable; address classes; IPv6 comparison | [PR 8](#pr-8-design-host-lookup), [Delivery](#delivery-eight-pull-requests-ruled) |
| I2 | Edge classes; out_of_scope precedence; complete-response equality; inferred groups bounded | [Edge classes](#edge-classes) |
| I3 | Public reference contract; drill-downs by asset key; GCP provider-ID tier guarded | [Public reference contract](#public-reference-contract) |
| I4 | One-snapshot helpers; `in_read_scope`; named sync denominator; provider narrowing; fallback states | [PR 2 API](#pr-2-design-overview-and-inventory-restructure) |
| I5 | Standalone subnet surface; exact `related_to` drill-down | [Subnet surface](#subnet-surface), [PR 3 API](#api-2) |
| I6 | Bidirectional cursor, frozen window, PR 1 allowlist and return path | [PR 1 API and UI](#pr-1-design-history-reads) |
| I7 | Installation date, recording wording, independent oldest probe, sync-only trigger | [PR 1 API](#pr-1-design-history-reads) |
| I8 | Fixed order and numbers; per-PR registration; installed-source iteration; unavailable vs empty | [Available sources](#available-sources-and-intermediate-heads), [Delivery](#delivery-eight-pull-requests-ruled) |
| I9 | Drained-writer upgrade, measured lock, refused populated Down | [Migration safety](#migration-safety) |
| I10 | Evidence status incl. `partial` and unknown candidates | [Evidence completeness](#evidence-completeness) |
| I11 | Edge units after legacy units; bounded calls; typed codes; tests | [Unit isolation](#unit-isolation-scheduling-and-error-codes) |
| I12 | Aliyun paging/hops/origin/type/weight/runtime options/tags; GCP NAT drain/rules/subnet modes, IPv6 prefix, `canonicalRef`; AWS target precedence | PR 5–7 collection sections |
| I13 | Frozen digest fields; end-to-end capture wiring; change gates | [Projection v1 extension](#projection-v1-extension) |
| I14 | Non-colliding routes; guarded calls | [Docker and Kubernetes routes](#docker-and-kubernetes-routes) |
| I15 | Early two-variant measurement, decimal threshold, counts | [Rounds storage decision](#rounds-storage-decision) |
| I16 | Per-provider budgets, edge N = 50k, populated positive cases, combined overview, IPv6/IP-only hints | [Performance](#performance-budgets-and-measurement-method) |
| I17 | Dashboard account link, explicit compute default, scope-based network landing, matrix in both locales | [Menus](#menus-sections-and-routes), [Permissions](#permissions-menus-and-i18n) |
| M1 | Scope inside a qualified derived projection; full join keys; predicates before limits | [Read rule implementation](#read-rule-implementation) |
| M2 | Plural `resource_types` namespace; rendered-label tests; swag per API PR | [Permissions](#permissions-menus-and-i18n) |
| M3 | Route-set lifecycle wording and tests | [GCP collection](#gcp-collection-pr-7), [Fencing](#fencing-rounds-baselines-cascades) |
| M4 | D6 reworded; `account_deleted` not offered in the UI | [Decisions](#decisions-with-rationale), [PR 1 API](#pr-1-design-history-reads) |
| N1 | Redaction of restricted units: nullable round `ok`/`empty` plus `succeeded`; health collapsed before filters, totals and paging; runs, previous success, DTOs, Swagger, UI; cardinality-pair gate | [Edge policy families](#edge-policy-families-pr-5-00031) |
| N2 | Fixed legacy set; three single-grant tests (live, deleted, unit facts) with descriptor-derived unit families; uniform use; stable-field upgrade gate with listed deltas | [Edge policy families](#edge-policy-families-pr-5-00031), [Scope rules](#scope-rules-summary) |
| N3 | Typed recursive reference policy incl. ARNs; matching on viewer-safe values only; prefix-only equality gate | [Public reference contract](#public-reference-contract) |
| N4 | Plan storage split into PR 4 / 00030 (sequence renumbered once); effective-plan contract for every reader and writer, FK, hash verification, index, write/prune race, backfill, costs, tests | [PR 4](#pr-4-design-plan-storage-and-shared-edge-checks), [Delivery](#delivery-eight-pull-requests-ruled) |
| N5 | Group IDs per direction and subgroup; R4/R15 classified; independent link resolution; subnet list; live recheck in drill-downs | [Edge classes](#edge-classes), [Subnet surface](#subnet-surface), [PR 3 API](#api-2) |
| N6 | Lock breach → recorded window, no extra file; Down checks on effective plans by provider; seed policy triggers refusal; split refusal and empty-rollback tests | [Migration safety](#migration-safety) |
| N7 | 1B partial rule kept (zero successes can be partial); outcome tests | [Unit isolation](#unit-isolation-scheduling-and-error-codes) |
| N8 | `IpAddress` and `OdbNetworkArn` in the AWS precedence; struct-enumerating fixture; target-only change fixtures | [AWS collection](#aws-collection-pr-5) |
| N9 | `focus_run` positions the run's page under scope; neutral unavailable state | [PR 1 UI](#ui) |
| N10 | Node UID in DTOs and matches; one scan per page via a POST read of ≤ 500 names; `unknown` after the cap | [Docker and Kubernetes routes](#docker-and-kubernetes-routes) |
| m1 | Installation date only (timezone-free Goose stamp); eligible-writes wording; `sync: null` for non-sync exits | [PR 1 API](#pr-1-design-history-reads) |
| m2 | Frozen NAT rules digest; one IPv6 range rule for search and lists; evidence wording; unknown tags excluded from governance filters | [Projection v1 extension](#projection-v1-extension), PR 6–7 collection sections |
| m3 | Named PR 5 related budgets reused by PR 6/7; installed families per head; legacy heap after the extension; PR 3 overhead defined | [Performance](#performance-budgets-and-measurement-method) |
| m4 | Frozen clock and fixed scope in equality tests; placeholder vs out-of-scope example | [Edge classes](#edge-classes) |
| R3-1 | Plan reuse under `FOR KEY SHARE` inside the pin transaction, missing-row retry, lock held through attachment, head-status and expiry guard kept, planner savepoint or whole-transaction retry, revisitable cleanup; two-session barrier gate | [Effective-plan contract](#effective-plan-contract-if-triggered) |
| Round 3 notes | Inclusive `succeeded` kept (N1); GCP regional split grants (N2); focus position in the single read transaction (N9); inherited list budget and per-head scopes (m3); isolated 25-unit fixture and whole-transaction window (PR 4); K8s POST audit meaning and LIST-only upstream test (N10) | [Edge policy families](#edge-policy-families-pr-5-00031), [PR 1 UI](#ui), [Performance](#performance-budgets-and-measurement-method), [PR 4](#pr-4-design-plan-storage-and-shared-edge-checks), [Docker and Kubernetes routes](#docker-and-kubernetes-routes) |
| Release arithmetic | Recomputed for the eight-PR sequence, policy families (no table) and the optional plan table | [Rollout](#rollout-and-upgrade) |

## Self-review notes

- Migration numbers and table counts per the release table; shared run and
  change CHECKs and the optional plan table only in 00030; policy families
  only in 00031; populated Downs refuse.
- Every new family is in: unitspec matrix and descriptors (per PR), CHECKs,
  policy families, asset key parser, `FamilyOf`, `familySources`, projector
  `rawColumnsFor` and capture wiring, tagcap, relcap, search, sync-run
  filters, Sync Center labels, webui allowlist, data-policy UI, i18n,
  release counts.
- Every new read names its scope rule in [Scope rules](#scope-rules-summary)
  and a budget in [Performance](#performance-budgets-and-measurement-method).
- No new permission code; `make swag` and `make swagger-diff` per API PR.
