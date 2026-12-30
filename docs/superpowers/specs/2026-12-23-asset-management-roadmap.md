# Asset management roadmap

Date: 2026-12-23 · Baseline: ad189e2. Agreed direction from the multi-cloud
asset platform research and two design rounds (Claude × Codex). Each phase gets
its own spec and plan before implementation; merged phases are folded into the
architecture documents and their spec and plan are deleted (Git keeps them).

## Principle

Make the snapshot trustworthy and its scope explicit first, then add search,
relationships, history, ownership and cost on top. Only change recording is
pulled early, because unrecorded changes cannot be recovered later. All
inventory invariants in `AGENTS.md` stay: read-only cloud access, only
authoritative complete sweeps soft-delete, cron writes sync runs not audit rows,
credentials only through `credentials.Consumer`, append-only migrations.

## Phases

| Phase | Scope |
|---|---|
| 0 | Asset data permissions: user groups (carry data policies only); resource read grants (user/group/role → account + families, with optional region/name/tag conditions for instances and databases) compiled into one SQL predicate; separate account action grants (operate/manage). **Merged** (PR #41, `eb38da4`); rules in [inventory](../../architecture/inventory.md#data-scope) and [platform](../../architecture/platform.md#user-groups-and-data-policies); design and plan readable at `a1946b9:docs/superpowers/`. |
| 1A | Sync health summary from existing runs; cross-family search via a narrow `UNION ALL` view (no materialized index until measured); per-row `tags_observed_at` for governed families; missing/empty/exact tag filters; fill tag collection gaps (Aliyun RDS, GCP network/subnet/firewall). Search entry in the header tool area, results at `/assets/inventory/search`. **Merged** (PR #44, `3135d68`); rules in [inventory](../../architecture/inventory.md) (tag evidence, search, sync health, query measurements); design and plan readable at `7ca37ba:docs/superpowers/`. |
| 1B | Split in two PRs. **PR 1 (S + R, implemented in 00027):** unit fences, DB-time expiry, sync rounds (planning row as head, nullable `parent_run_id`, planned unit list), settlement of the run inside the publish transaction, reaper and round-aware retention; Sync Center menu (accounts, rounds, runs) shipped here. PR 1 **merged** (PR #47, `6d2f290`). **PR 2 (00028):** minimal change records (`assets_changes`, write-only) written in the publish transaction and in account cascades. PR 2 **merged** (PR #48, `0364977`). Rules in [inventory](../../architecture/inventory.md) (rounds and fencing under Synchronization, change records, Phase 1B measurements); design and plans readable at `113bccf:docs/superpowers/`. |
| 2 | Read-time one-hop relationships; change timeline and change list; overview page; EIP, NAT gateway, route table/route families; Docker host / Kubernetes node → instance lookup via `assets.Consumer`. Design in [2026-12-29-assets-phase-2-design.md](2026-12-29-assets-phase-2-design.md): eight PRs (history reads; overview and Inventory restructure; relationships, 00029; plan storage and shared edge CHECKs, 00030; edge policy families and AWS, 00031; Aliyun, 00032; GCP, 00033; host lookup). |
| 3 | Load balancers (units split per product), object storage buckets (public-access checks separately authorized, off by default, never list objects), business ownership mapping, tag policies and fixed checks, in-app then outbound notifications. |
| 4 | Billing import (FOCUS as input format) with reconciliation, cost allocation via ownership history, subscription expiry views. |

Deferred until measured or needed: advisory locks for multiple replicas,
Aliyun retries (collect failure data first), materialized search index,
relationship table, policy engine for tags.

## Target menu

```
资产管理 / Assets
├─ Overview      /assets/overview     (2)
├─ Inventory     /assets/inventory    search | compute | network | databases | storage | changes
│                network uses an in-page type switch: vpcs, firewalls, eips, nat-gateways, routes, load-balancers
├─ Sync Center   /assets/sync         accounts | rounds | runs   (1B)
├─ Governance    /assets/governance   tag-policies | checks      (3)
├─ Ownership     /assets/ownership    services | rules | unassigned (3)
└─ Cost          /assets/cost         overview | allocation | unmatched (4)
系统管理 / System gains User groups and Data policies (0).
```

Sections are shown by permission, not by data presence; a single visible
section hides the switcher. Old routes (`/assets/inventory/{vpcs,firewalls,
instances,accounts,sync-runs}`, `/assets/cloud-accounts`, …) keep redirecting
with query and hash.

Research reports and discussion transcripts are local (ignored `tmp/research/`).
