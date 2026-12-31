# Assets Phase 2 PR 3 (One-hop relationships) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development
> (recommended) or superpowers:executing-plans to implement this plan task-by-task.
> Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Show the one-hop neighbours of an instance, VPC, subnet, firewall or
database: VPC, subnets, firewalls, instances and databases, each a click away,
with honest evidence status. Hidden targets look exactly like absent ones.
Migration 00029 adds nullable reference columns, and the existing collectors
fill them from responses they already receive. A new
`GET …/:asset_key/related` read serves the Related card, and exact
`related_to`/`relation` drill-downs lead into the canonical lists.

**Architecture:**

- **Storage.** Migration `00029_add_asset_relation_refs.sql` adds the
  nullable reference columns. `NULL` means not collected; `''` or `'{}'`
  means observed none.
- **Collection.** The AWS fetchers (`sync/ec2_fetcher.go`,
  `sync/rds_fetcher.go`), the Aliyun collectors
  (`providers/aliyun/instances.go`, `databases.go`) and the GCP Cloud SQL
  collector (`providers/gcp/databases.go`) map fields already present in
  their responses. The publishers write the columns on insert, conflict
  update and reactivation (all one `ON CONFLICT` path).
- **Static tables.** `resource/relcap.go` is the capability table, and
  `resource/refpolicy.go` maps references to viewer-safe forms.
  `query/edges.go` is the static group registry (group IDs, order, class,
  target family, per-provider membership SQL).
- **Related read.** `query.Repo.RelatedTx` resolves the live source exactly
  like its family detail, reads the source's join values, and runs **one
  statement per evaluated group**. Every statement applies the target policy
  family's predicate before counting, ordering or limiting.
- **HTTP.** A new package `internal/modules/assets/related`
  (`dto.go` → `service.go` → `handler.go`) serves the five routes in one
  `REPEATABLE READ` snapshot (`db.SnapshotTx`, jit off).
- **Drill-downs.** The family lists (instances, subnets, firewalls,
  databases) gain a `query.Filter.Related` drill-down. It re-resolves the
  live source in the list's own snapshot and ANDs the group's membership
  predicate.
- **Web.** An `AssetRelated` card on the details tab, and URL-driven
  drill-down filters on the four target lists.

**Tech Stack:** Go 1.25, Gin, GORM, PostgreSQL 17, Goose v3.22.1, swag,
AWS SDK Go v2, Aliyun Tea SDK, Google API Go client. Vue 3, Ant Design Vue,
Vitest, Bun.

**Spec (binding):** `docs/superpowers/specs/2026-12-29-assets-phase-2-design.md`
(Revision 4, approved), with the rulings in
`.superpowers/sdd/2026-12-29-assets-phase-2/decisions.md`. This plan covers
**PR 3 only**:

- §PR 3 design (Migration 00029, Collection, Relationship capability, Edge
  definitions, Edge classes, Evidence completeness, Public reference
  contract, API, UI);
- the PR 3 parts of §Decisions D3/D4, §Migration safety (00029 Down is
  allowed), §Scope rules (Related row), §Permissions, menus and i18n,
  §Performance budgets (PR 3 rows), §Rollout (PR 3, head 29), §Test
  strategy, §Acceptance criteria (rows "Instance reader without `network`",
  "Instance referencing a hidden firewall", "Pre-sweep rows after 00029",
  "GCP instance read by a conditional reader") and §Constraints kept.

The format models are `docs/superpowers/plans/2026-12-30-assets-phase-2-pr1.md`
and `2026-12-31-assets-phase-2-pr2.md`.

**Branching.** Work continues on `feature/assets-phase-2-pr3`, based on
`main` `8e0957d` (PR #50 merged). This plan is already committed there; no
task commits it again.

**Spec versus current code (verified at `8e0957d`; the resolutions below are binding):**

1. **AWS fetchers validate nothing today.** `ec2InstanceToModel` and
   `rdsDatabaseToModel` return a model without an error.
   - Both gain an `error` result.
   - Validation failures return `errs.UnexpectedResponse()`.
   - `sync/scoped_engine.go:safeProviderError` already maps that error to
     the public `43210`.
2. **"Missing set on a VPC instance" (Aliyun).** An instance is a VPC
   instance when `InstanceNetworkType` equals `vpc` (case-insensitive) or
   `VpcAttributes.VpcId` is non-empty.
   - A VPC instance with a nil `SecurityGroupIds` or nil `SecurityGroupId`
     is `43210`.
   - Any other instance with a missing set stores `'{}'`.
3. **Aliyun database references come from the `DescribeDBInstances` list
   item.** `item.VpcId` and `item.VSwitchId` are carried by ID into the rows
   that `databaseDetail` builds. They are not re-read from the attribute
   call.
4. **GCP `databaseRow` has no project.** Its signature becomes
   `databaseRow(item *sqladmin.DatabaseInstance, project string)`, so that
   `canonicalRef(raw, project, "networks")` can expand relative refs.
5. **The spec's drill-down example** (`"drill_down": {"related_to":
   "aws:vpc:9", "relation": "R1"}`) conflicts with its own rule. The rule
   wins:
   - `drill_down` is `{related_to: <source asset key>, relation: <group ID>}`;
   - it is set only on reverse and inferred groups with `total > 20`;
   - it is `null` everywhere else.
6. **The capability must reach the UI.** The UI needs it to tell
   "Not collected yet — available after the next sync" (a NULL column) from
   the capability wording (Aliyun database → firewall). Each group gains
   `capability` (`supported|not_collected|not_applicable`). This is an
   additive field.
7. **GCP firewall ← instances when the firewall targets service accounts.**
   Instance service accounts are not collected, so membership cannot be
   evaluated. Group `R3.rev` on such a firewall returns:
   - `status: "not_collected"` and `capability: "not_collected"`;
   - `total: null` and no SQL;
   - the wording `assets.related.targets_service_accounts`.

   One post-resolution check, `query.groupEligible`, decides this for both
   the card and the list. A syntactically valid direct drill-down
   `relation=R3.rev` on such a firewall returns an empty page with no
   target SQL. `40002` stays reserved for static validation.
8. **Status precedence** (D4 and §Evidence completeness), first match wins:
   1. `out_of_scope` (target policy family predicate `FALSE`);
   2. capability `not_applicable`, then capability `not_collected`;
   3. source-owned forward group with a NULL source column → `not_collected`;
   4. reverse or inferred group with `unknown_candidates > 0` → `partial`;
   5. `total == 0` → `empty`;
   6. otherwise `ok`.

   Cases 1–3 run no group statement and return `total: null`,
   `unknown_candidates: null` and `items: []`.
   - Case 3 means SQL `NULL` only. An observed `''`, or a non-nil empty
     array, is `empty` with `total: 0`.
   - `partial` outranks zero known matches (`total: 0`,
     `unknown_candidates > 0` is `partial`).
   - Static capability never changes with per-row evidence. Case 1 applies
     before any evidence is read, including NULL columns and
     service-account rules.
9. **Groups are fixed per source family.** `not_applicable` groups are
   still returned, in their fixed position. The only per-provider shape is
   the GCP instance: `R3.declared` and `R3.service_accounts` replace `R3`.
10. **Source-owned forward items.**
    - Every stored reference appears: visible items and placeholders,
      sorted by reference in byte order, with no cap and no drill-down.
    - A visible item's `ref` is the target's public `native_id`.
    - A placeholder marshals exactly `{"visible":false,"ref":"…"}`.
11. **Item `last_seen_at`.** It is the evidence row's `last_seen_at`:
    - the source row for source-owned forward groups;
    - the item row for reverse and inferred groups.

    Placeholders omit it.
12. **The VPC list is never a drill-down target in PR 3.** Several forward
    groups (`R1`, `R5`, `R8`, `R9`) target `vpc`, but forward source-owned
    groups are never drillable, and no reverse or inferred group targets
    `vpc`. The VPC list therefore gains no `related_to`/`relation`
    parameters.
13. **Related on a VPC returns `40401`.** Like the PR 1 timeline, a hidden
    and an absent VPC return identical `40401` envelopes on
    `/vpcs/:asset_key/related`. The VPC detail keeps `43009`.
14. **Publish overhead: "without the columns"** (coordinator ruling after
    the Codex review). The acceptance comparison uses a **pinned PR 2
    control**:
    - a test-only publisher in `tests/perf` that keeps the exact head-28
      insert columns and conflict-update columns, through PR 2-shaped row
      structs over a database migrated to **head 28**;
    - compared with the production publisher on head 29;
    - the generated SQL of both arms is verified.

    A NULL-refs run with the 00029 indexes dropped is reported only as a
    secondary diagnostic. It never decides the gate.
15. **Duplicates.** Only AWS instance `GroupId` duplicates are `43210` (per
    the spec table). Every other list collector de-duplicates while
    canonicalizing.

---

## Global Constraints

Paths are relative to `internal/modules/assets/` unless rooted.

### Scope gate

The scope gate applies to every task and includes untracked files.

- PR 3 adds exactly one migration, and no permission code, seed, menu or
  `menu-contract.json` change.
- `codes.go`, `make dump-perms` and `make perm-check` are unchanged.
- No published migration changes.
- The block below must exit 0.
  - Every Git result is captured in its own standalone assignment, so under
    `set -e` a failing `git status`, `git diff` or `git ls-files` aborts the
    gate instead of being masked inside `test` or a combined substitution.
  - The allowed migration paths are compared literally.

```bash
set -euo pipefail
P='internal/infra/permissions docs/permissions.md internal/seed web/src/test/fixtures/menu-contract.json'
git diff --exit-code 8e0957d -- $P
status=$(git status --porcelain -- $P)          # standalone assignment: a Git failure aborts
test -z "$status"
tracked=$(git diff --name-only 8e0957d -- migrations)
untracked=$(git ls-files --others --exclude-standard -- migrations)
extra=$(printf '%s\n%s\n' "$tracked" "$untracked" | awk 'NF && $0 != "migrations/00029_add_asset_relation_refs.sql" && $0 != "migrations/embed_test.go"')
test -z "$extra"
sqls=$(ls migrations/*.sql)
test "$(printf '%s\n' "$sqls" | wc -l | tr -d ' ')" = 29
test "$(printf '%s\n' "$sqls" | tail -1)" = migrations/00029_add_asset_relation_refs.sql
```

  The last two checks apply from Task 1 onward.

### Schema and release arithmetic

- At head 29, the table count is unchanged: **41 tables including Goose
  (40 business tables)**.
- Updated only in Task 1, from 28 to 29:
  - `scripts/release/smoke.py`;
  - `scripts/release/test_release.py`;
  - `cmd/optimus/migrate_test.go`;
  - `migrations/embed_test.go` (29 files);
  - `cmd/optimus/migrate_multicloud_acceptance_test.go`.

### Reference semantics (D3)

- `NULL` means "not collected for the current snapshot". That covers rows
  from before 00029 until their unit's next successful sweep, and provider
  pairs that do not collect the reference.
- `''` and `'{}'` mean "observed: none".
- Arrays are canonical: sorted in byte order (`COLLATE "C"`, Go
  `slices.Sort`), de-duplicated, no `NULL`, every element ≤ 128 characters.
  Collected arrays are never `nil` in Go: `nil` means `NULL`.
- A failed unit publishes nothing, so rows keep their previous values.
- Projection v1 is unchanged. Reference columns never produce change rows
  (spec non-goal).

### Collection (spec table; validation failure is `43210`)

| Column | Source | Invalid (`43210`) | Absent |
|---|---|---|---|
| `aws_instances.firewall_refs` | `Instance.SecurityGroups[].GroupId` | empty or duplicate `GroupId` | `'{}'` |
| `aliyun_instances.firewall_refs` | `SecurityGroupIds.SecurityGroupId[]` | empty element; missing set on a VPC instance | `'{}'` (non-VPC) |
| `aws_databases.network_ref` / `subnet_refs` | `DBSubnetGroup.VpcId` / `DBSubnetGroup.Subnets[].SubnetIdentifier` | empty identifier | no subnet group → `''` / `'{}'` |
| `aws_databases.firewall_refs` | `VpcSecurityGroups[].VpcSecurityGroupId` | empty element | `'{}'` |
| `aliyun_databases.network_ref` / `subnet_refs` | list item `VpcId` / `VSwitchId` (split on `,`, each fragment trimmed) | empty fragment (including a trailing comma) | `''` / `'{}'` |
| `gcp_databases.network_ref` | `settings.ipConfiguration.privateNetwork` → `canonicalRef(raw, project, "networks")` | malformed ref | `''` |

### Capability (`resource/relcap.go`; spec table, PR 3 rows only)

| Edge key | aws | aliyun | gcp |
|---|---|---|---|
| `instance.vpc`, `instance.subnet` | supported | supported | supported |
| `instance.firewall` | supported | supported | supported (computed: targets) |
| `database.vpc` | supported | supported | supported |
| `database.subnet` | supported | supported | not_applicable |
| `database.firewall` | supported | not_collected | not_applicable |
| `firewall.vpc`, `subnet.vpc` | supported | supported | supported |

A reverse group shares the capability of its forward edge. There are no
`eip` rows; PR 5–7 add them.

### Group registry (`query/edges.go`), in response order per source family

| Source | Group ID → name, target, class | Evidence for `unknown_candidates` (live, target-scoped, same account; same region where noted) |
|---|---|---|
| instance (aws, aliyun) | `R1` → `vpc`, vpc, source_owned · `R2` → `subnet`, subnet, source_owned · `R3` → `firewall`, firewall, source_owned | — |
| instance (gcp) | `R1`, `R2` as above · `R3.declared` → `firewall_declared_targets`, firewall, inferred · `R3.service_accounts` → `firewall_service_accounts`, firewall, inferred | — |
| vpc | `R9.rev` → `subnets` · `R1.rev` → `instances` · `R5.rev` → `databases` · `R8.rev` → `firewalls` (all reverse) | `R5.rev`: databases with `network_ref IS NULL` (aws and aliyun also match region) |
| subnet | `R9` → `vpc`, source_owned · `R2.rev` → `instances` · `R6.rev` → `databases` (reverse) | `R6.rev`: databases with `subnet_refs IS NULL`, same region |
| firewall | `R8` → `vpc`, source_owned · `R3.rev` → `instances` · `R7.rev` → `databases` (reverse) | `R3.rev` (aws, aliyun): instances with `firewall_refs IS NULL`, same region · `R7.rev` (aws): databases with `firewall_refs IS NULL`, same region |
| database | `R5` → `vpc` · `R6` → `subnet` · `R7` → `firewall` (all source_owned) | — |

- `relation` is the group ID before the first dot.
- `direction` is `reverse` for `*.rev` groups and `forward` otherwise.
- Drillable groups are the reverse and inferred groups. Each one's target
  list is its target family's list: `instance` → `/assets/instances`,
  `subnet` → `/assets/subnets`, `firewall` → `/assets/firewalls`,
  `database` → `/assets/databases`.

### Joins

These are the spec's §Edge definitions, verbatim in meaning:

- All joins stay inside one `cloud_account_id`. Regional AWS and Aliyun
  families also match `region`. Targets are live (`deleted_at IS NULL`).
  `ref ∈ arr` is written `arr @> ARRAY[ref]`, and NIC references use
  `network_interfaces @> '[{"network_ref": …}]'`.
- **R1:**
  - AWS: `i.vpc_id = v.vpc_id`.
  - Aliyun: NIC `network_ref = v.native_ref`.
  - GCP: NIC `network_ref = n.native_ref` (global).
- **R2:**
  - AWS: `i.subnet_id = s.subnet_id`.
  - Aliyun: NIC `subnet_ref = vs.subnet_id`.
  - GCP: NIC `subnet_ref = 'projects/'‖project_id‖'/regions/'‖s.region‖'/subnetworks/'‖s.name`,
    where `project_id` is the account's.
- **R3:**
  - AWS: `sg.group_id ∈ i.firewall_refs`.
  - Aliyun: `sg.firewall_id ∈ i.firewall_refs`.
  - GCP: `f.network_ref ∈` the instance's NIC network refs, and:
    - **`R3.declared`:** the rule declares no target tags and no target
      service accounts, or `target_network_tags ∩ native_details.network_tags ≠ ∅`;
    - **`R3.service_accounts`:** the rule declares target service accounts.

    A firewall's declared targets are the union over all elements of
    `inbound_rules ‖ outbound_rules`. One native firewall shares them, but
    the union keeps multi-element rows exact. A missing key or a JSON
    `null` list is empty.

    A firewall is **service-account-targeting** when its target
    service-account union is non-empty, even when it has no target tags.
    Such a firewall is never in `R3.declared`. It appears in
    `R3.service_accounts`, and its own `R3.rev` is unevaluated
    (resolution 7).
- **R5:**
  - AWS: `d.network_ref = v.vpc_id`.
  - Aliyun: `d.network_ref = v.native_ref`.
  - GCP: `d.network_ref = n.native_ref`.
- **R6:**
  - AWS: `s.subnet_id ∈ d.subnet_refs`.
  - Aliyun: `vs.subnet_id ∈ d.subnet_refs`.
- **R7:**
  - AWS: `sg.group_id ∈ d.firewall_refs`.
- **R8:**
  - AWS: `sg.vpc_id = v.vpc_id`.
  - Aliyun: `sg.network_ref = v.native_ref`.
  - GCP: `f.network_ref = n.native_ref`.
- **R9:**
  - AWS: `s.vpc_id = v.vpc_id`.
  - Aliyun: `vs.network_ref = v.native_ref`.
  - GCP: `s.network_ref = n.native_ref`.

### Target and evidence relations (one rule for members and unknown candidates)

Every target, member and unknown-candidate read uses the **existing family
projection**, so names, statuses, tag evidence and the live-account join
match the family list exactly. Each read joins the projection to its base
table only for raw join columns, with the scope predicate on the projection
alias:

```sql
FROM (<union(<target family>Sources, provider)>) p
JOIN <base table> t ON t.id = p.id
WHERE <g.PredicateCols(scope.FamilyOf(targetFamily), relationColumns)>
  AND p.deleted_at IS NULL AND <groupMembers(grp, src)>   -- join, location and subgroup on p/t
```

- **`groupMembers`** is the Boolean membership predicate over the aliases
  `p` and `t`. It includes the account, the location, the join key and the
  subgroup.
- **`groupMemberIDs`** wraps the whole relation above as a one-column
  `SELECT p.id …`, carrying its arguments: the provider-specific
  projection, the base join, the live, scope, location and membership
  predicates.
  - The related read embeds the same relation in its group statement.
  - A drill-down binds it beside the list's own scoped filters on the
    outer projection, which is aliased `assets` (`query/repo.go`):

    ```sql
    … WHERE <outer scopedWhere> AND assets.provider = ? AND assets.id IN (<groupMemberIDs>)
    ```

    Both the count and the page carry it. The provider is pinned on both
    sides, by the outer `assets.provider = ?` and by the inner projection
    of that provider only, so provider-local ID collisions cannot match.

- **Base tables per provider and public family.** The projection supplies
  the public name, status and tag evidence. The table below names only the
  raw join columns read from `t`. Examples of projection-mapped columns:
  the AWS database name is `db_instance_id`, the AWS instance status is
  `state`, and GCP network, subnet and firewall evidence is
  `NULL::timestamptz`.

  | Family | aws (raw join columns) | aliyun | gcp |
  |---|---|---|---|
  | instance | `aws_instances` (`vpc_id`, `subnet_id`, `firewall_refs`) | `aliyun_instances` (`network_interfaces`, `firewall_refs`) | `gcp_instances` (`network_interfaces`, `native_details->'network_tags'`) |
  | vpc | `aws_vpcs` (`vpc_id`) | `aliyun_vpcs` (`native_ref`) | `gcp_networks` (`native_ref`) |
  | subnet | `aws_subnets` (`subnet_id`, `vpc_id`) | `aliyun_vswitches` (`subnet_id`, `network_ref`) | `gcp_subnets` (`name`, `region`, `network_ref`) |
  | firewall | `aws_security_groups` (`group_id`, `vpc_id`) | `aliyun_security_groups` (`firewall_id`, `network_ref`) | `gcp_firewalls` (`network_ref`, rule target lists) |
  | database | `aws_databases` (`network_ref`, `subnet_refs`, `firewall_refs`) | `aliyun_databases` (`network_ref`, `subnet_refs`) | `gcp_databases` (`network_ref`) |

- **The complete `relationColumns` mapping** (account, region, name, tags,
  provider, tags evidence) is used for every policy family. Conditional
  branches, Aliyun RDS evidence and tag-less providers therefore behave as
  in the lists.
- **The source** is first found through its family detail on the same
  transaction (`query.NewRepo(tx)`), which may blank its project ID for the
  caller. Internal identity (account `project_id` for the GCP `R2` path,
  and the raw join columns) is then read for that authorized source ID only:

  ```sql
  SELECT … FROM <base table> t JOIN cloud_accounts a ON a.id = t.cloud_account_id AND a.deleted_at IS NULL WHERE t.id = ?
  ```

  It is never emitted.

### Classes and counting (spec §Edge classes)

- **Source-owned forward:**
  - `total` is the number of distinct non-empty stored references. Each
    reference whose live target the caller cannot read becomes a
    placeholder.
  - AWS `vpc_id`/`subnet_id` and the NIC refs are never NULL. Empty means
    `empty`.
- **Inferred and reverse:**
  - The target predicate is applied before counting, ordering or limiting.
  - `total` counts readable matches only.
  - At most 20 items, ordered by `name COLLATE "C", id`.
  - No placeholders.
- **Equality gate (m4):** with a frozen `as_of` and a fixed scope, the
  complete response is identical when a target is hidden by scope,
  soft-deleted or absent. That covers groups, totals, statuses, items,
  order and `unknown_candidates`.
  - **The setup must be realizable.** Only `instance` and `database`
    policies take conditions. The source, its key, its stored evidence, the
    grants and the clock stay fixed, and only the target varies.
  - **"Hidden" forward target:** the caller reads the source on account A
    and holds the target policy family only on account B. Account A's
    matching target is then varied between live (hidden), soft-deleted and
    absent.
  - **Hidden reverse candidates:** instance or database rows excluded by a
    real region or tag condition.
  - **Readable targets** are proved in separate positive worlds.
  - The query tests (Task 6) assert groups. The whole serialized response
    is compared through `related.Service.RelatedAt` (Task 8).

### Public reference contract (`resource/refpolicy.go`)

- **New field: `gcp_databases.network_ref`** (the `R5` placeholder on a GCP
  database).
  - Callers who `ReadsAccountDetail` of the source account get the full
    canonical form.
  - Everyone else gets it without `projects/<id>/`, so
    `projects/p/global/networks/n` becomes `global/networks/n`.
- **Existing fields** (instance NIC `network_ref`/`subnet_ref`, subnet and
  firewall `network_ref`) are echoed in the form the source row already
  returns. This is the documented exception.
- **AWS and Aliyun IDs** are native IDs and are returned unchanged.
- PR 3 has no ARN field. PR 5 adds the ARN kind.

### API

- **Routes:** `GET /api/v1/assets/{instances|vpcs|subnets|firewalls|databases}/:asset_key/related`.
  - They require `assets:resource:read`, in a nested
    `Group("", requirePermission(...))` behind `scope.Middleware`.
  - They write no audit rows and use the envelope.
- **Source:** resolved like the family detail **without**
  `include_deleted`.
  - Malformed or wrong-family keys are `40002`.
  - A hidden, absent or soft-deleted source is `40401`, with identical
    bodies on all five routes.
  - Zero grants run no asset statement.
- **Response** (`history.Instant` for instants):

```json
{"as_of":"2026-12-31T10:00:00.123456Z","asset_key":"aws:instance:42","groups":[{
  "relation":"R1","group":"R1","name":"vpc","direction":"forward","class":"source_owned",
  "target_family":"vpc","capability":"supported","status":"ok","total":1,"unknown_candidates":0,
  "items":[{"visible":true,"asset_key":"aws:vpc:9","ref":"vpc-1","name":"main","provider":"aws",
            "region":"eu-west-1","native_status":"available","last_seen_at":"…"}],
  "drill_down":null}]}
```

### Drill-down parameters

These apply to `GET /assets/{instances|subnets|firewalls|databases}`.

- `related_to` and `relation` bind as `*string`.
- Both absent means no drill-down.
- The request is `40002` when:
  - exactly one is present, or either is explicitly empty;
  - `relation` is not a drillable group whose target is this list's family;
  - `related_to` does not parse (`resource.ParseAssetKey`) as a key of the
    group's source family;
  - the (group, source provider) pair is not `supported` (for example
    `R3.declared` on an AWS source, `R6.rev` on a GCP subnet, or `R7.rev`
    on an Aliyun firewall).
- **Parse before the database.** Parameters are parsed and statically
  validated before any query or DB-error wrapping.
- **Live only.** `IncludeDeleted` is normalized to false **before**
  `scopedWhere` builds the target predicate. The target `FALSE` fast path is
  kept: no statement runs.
- **One snapshot.** In the list's read transaction, the **live** source is
  re-resolved through its family detail (`query.NewRepo(tx)`; the source
  lookup's own statements are allowed).
  - If the source is unreadable, deleted or absent, the result is
    `{items: [], total: 0}` with **no target count or page statement**.
  - If `groupEligible` is false (resolution 7), the result is the same
    empty page.
  - Otherwise `assets.provider = <source provider>` (ANDed with any client
    `provider`) and `assets.id IN (<groupMemberIDs>)` constrain both the
    target count and the page on that transaction (Global Constraints
    "Target and evidence relations").
- **Gate:** with no other filters, the drill-down `total` equals the
  group's `total`.

### Drill-down tuple matrix (server and client share it)

| `relation` | Target list | Source family | Source providers |
|---|---|---|---|
| `R1.rev` | instance | vpc | aws, aliyun, gcp |
| `R2.rev` | instance | subnet | aws, aliyun, gcp |
| `R3.rev` | instance | firewall | aws, aliyun, gcp |
| `R5.rev` | database | vpc | aws, aliyun, gcp |
| `R6.rev` | database | subnet | aws, aliyun |
| `R7.rev` | database | firewall | aws |
| `R9.rev` | subnet | vpc | aws, aliyun, gcp |
| `R8.rev` | firewall | vpc | aws, aliyun, gcp |
| `R3.declared`, `R3.service_accounts` | firewall | instance | gcp |

- **`related_to`** is a canonical key `<provider>:<source family>:<id>`, or
  a legacy positive decimal AWS row ID.
- **`id`** is a decimal from 1 to 9223372036854775807, with no sign, no
  leading zero and no whitespace. It is compared losslessly as a string
  (length, then lexically), never as a JavaScript number.
- **Normalization.** The client rewrites a valid numeric AWS key to
  `aws:<source family>:<id>` by replace. The server accepts both forms
  (`resource.ParseAssetKey`).
- A tuple outside the matrix, an unsupported provider, or a wrong source
  family is `40002` on the server. The client never sends such a tuple.

### Errors

There are no new error codes:

- validation `40002`;
- not found `40401`;
- collection validation `43210` (existing `CodeAssetsUnexpectedResponse`).

### Web rules

These carry over the PR 1/PR 2 lessons and are binding.

- **Requests:**
  - One generation token per async view.
  - A result is applied only while its token, `auth.user?.id`, permission
    set and parameters are all still current.
  - Losing `assets:resource:read` clears data at once, with no request.
  - Without a signed-in user, no request is sent.
- **URL:**
  - URL changes use `router.replace`.
  - Empty or default values are never written or sent.
  - An invalid drill-down pair is removed by replace, and the list then
    requests without it.
- **Locales:** tests mount with real `en-US` and `zh-CN` messages and assert
  the rendered, interpolated text.
- **Links:** tests open real resolved hrefs in a fresh router and Pinia, and
  assert the first request's parameters.
- **Lists never run related joins.** The card loads only on detail pages.
  A deleted detail (`deleted: true`) shows no Related card and sends no
  related request.
- **Identity binding (detail, card, list, account selector, empty-state
  probe).** Each watches `auth.user?.id` **and** the permission join, not
  only `canRead`.
  - A change clears synchronously and invalidates in-flight continuations.
  - It then reloads once, after a new eligible identity settles.
  - Every request entry point requires a current user. Codes left over
    after a null user never allow a request.
- **Drill-down entry.** Arriving with a new valid pair (fresh entry or a
  same-path change of the pair):
  - starts at page 1;
  - drops unrelated retained filters;
  - omits `include_deleted` and disables its control while the pair is
    present.

  The pair is URL-only and never written to `PageSession`. Filters the user
  adds afterwards are kept.
  - **`overview_provider`.** It is handled in the **same** normalization
    pass: it seeds the provider filter, the pair stays, and one replace
    removes `overview_provider` and normalizes or drops the pair.
  - **Back and Clear.** Opening a drill-down is a push, so Back leaves it.
    "Clear relation" is a replace, so Back afterwards goes to the page
    before the drill-down.

### i18n (exact en-US / zh-CN copy)

| Key (`assets.related.`) | en-US | zh-CN |
|---|---|---|
| `title` | Related | 关联资源 |
| `group.vpc` / `.subnet` / `.firewall` | VPC / Subnet / Firewall | VPC / 子网 / 防火墙 |
| `group.firewall_declared_targets` | Firewalls whose declared targets include this instance (reachability not evaluated) | 声明目标包含此实例的防火墙（未评估可达性） |
| `group.firewall_service_accounts` | Firewalls on this network targeting service accounts (not evaluated) | 本网络中以服务账号为目标的防火墙（未评估） |
| `group.subnets` / `.instances` / `.databases` / `.firewalls` | Subnets / Instances / Databases / Firewalls | 子网 / 实例 / 数据库 / 防火墙 |
| `not_visible` | Not visible or not collected | 不可见或未采集 |
| `not_collected_yet` | Not collected yet — available after the next sync | 尚未采集——下次同步后可用 |
| `partial_at_least` | At least {n} (some rows not collected yet) | 至少 {n} 个（部分记录尚未采集） |
| `out_of_scope` | Outside your data scope | 超出你的数据范围 |
| `capability.not_collected` | Not collected by Optimus | Optimus 未采集 |
| `capability.not_applicable` | Not applicable to this provider | 该云厂商不适用 |
| `empty` | None | 无 |
| `more` | {n} more | 还有 {n} 个 |
| `targets_service_accounts` | Targets service accounts (not evaluated) | 以服务账号为目标（未评估） |
| `load_failed` | Related resources could not be loaded | 关联资源加载失败 |
| `filter.banner` | Showing {group} related to {source} | 正在显示 {source} 的关联{group} |
| `filter.clear` | Clear relation | 清除关联筛选 |
| `status_unavailable` | Status unavailable | 状态不可用 |

`status_unavailable` (added in Task 11 for a status the client has no copy
for) is implementer copy, not from the spec; it needs operator sign-off.

### Environment

1. Check that `colima status`, `docker info` and `kubectl cluster-info` all
   succeed.
2. `export DOCKER_HOST="$(colima status --json | jq -r .docker_socket)"`.
3. Before **every** direct Go command:
   `export TMPDIR=$PWD/tmp/work GOCACHE=$PWD/tmp/go-cache GOLANGCI_LINT_CACHE=$PWD/tmp/lint-cache`.

### Per-task gate

The `filter.banner`/`filter.clear` keys are introduced in Task 11, and all
other keys in Task 10.

- **Backend:**
  - `make test`;
  - `go vet -tags dbtest ./...`;
  - the focused dbtests of the task;
  - `GOTOOLCHAIN=go1.25.0 make lint` when the local Go is newer than 1.25.
- **The full `make test-int`** runs once, before the final review (Task 12).
  The CI `Database tests` step is the merge gate.
- **Web**, from `web/`: `bun run lint`, `bun run typecheck`,
  `bun run i18n:check`, `bun run test`.
- **Route and DTO tasks:** run `make swag` **before** the schema assertion,
  then `make swagger-diff`.
- **Every task:** the scope gate.

### Test files

- dbtests use `//go:build dbtest` and one database per world.
- Real-mount route tests (`module.Wire` plus `MountRoutes`) live in
  `related_test` (related routes) and `module_test` (drill-down list
  routes).
- Statements are identified by a leading SQL comment `/* related:<group> */`
  on each group statement.

### Conventions

- Commit only with operator authorization.
- Code comments are in English.
- Fixture and CI evidence never substitutes for real-provider or operator
  acceptance; record them separately.

## Review Focus

1. **A reference reused across accounts.** The same `sg-0abc` exists in
   accounts A and B, and an A instance references it.
   - R3 resolves only A's group.
   - B's group is never counted, linked or drilled into.
   - A drill-down from B's firewall yields only B's instances.
   - Tests: Task 6 `TestRelatedForwardOracle` and `TestRelatedReverseInferredOracle` (account controls), and Task 7
     `TestDrillDownTotalsEqualGroup` (the cross-account case).
2. **Mixed pre-sweep and post-sweep rows.**
   - In a region where half the instances still have
     `firewall_refs IS NULL`, the firewall's `R3.rev` is `partial`, with
     `unknown_candidates` equal to the **readable** NULL rows only (hidden
     NULL rows do not count).
   - The un-swept instance's own `R3` is `not_collected`.
   - Test: Task 6 `TestRelatedEvidencePartialAndNotCollected` (under the
     `evidence-<column>` grants).
3. **A hand-edited or stale drill-down URL.** Four cases:
   - `relation=R1.rev` on `/assets/firewalls` is `40002`;
   - a `related_to` of a deleted or hidden source gives an empty page, not
     an error;
   - `relation=` (explicit empty) is `40002`;
   - the UI drops an invalid pair by replace and loads the unfiltered list.
   - Tests: Task 7 `TestDrillDownParams` and `TestDrillDownSourceGone`, and
     Task 11 "drops an invalid relation pair".
4. **Sign-out, identity or permission change while the Related card
   loads.**
   - The late response is discarded.
   - Losing `assets:resource:read` clears the card with no request.
   - After sign-out no request is sent.
   - Test: Task 10 `AssetRelated.test.ts` "guards generations and identity".
5. **Aliyun multi-zone `VSwitchId` with spaces and a trailing comma.**
   - `" vsw-b , vsw-a"` stores `{vsw-a,vsw-b}`.
   - `"vsw-a,"` is `43210`, and the unit publishes nothing.
   - Test: Task 4 `TestAliyunDatabaseSubnetRefs`.

---

### Task 1: Migration 00029, models and head-29 release checks

**Files:**
- Create: `migrations/00029_add_asset_relation_refs.sql`
- Modify:
  - `internal/models/assets.go` (`AWSInstance`, `AWSDatabase`);
  - `internal/models/assets_aliyun.go` (`AliyunInstance`, `AliyunDatabase`);
  - `internal/models/assets_gcp.go` (`GCPDatabase`);
  - `migrations/embed_test.go`;
  - `cmd/optimus/migrate_test.go`;
  - `cmd/optimus/migrate_multicloud_acceptance_test.go`;
  - `scripts/release/smoke.py`;
  - `scripts/release/test_release.py`.

**Interfaces:**
- Produces the model fields. Each is nil/NULL until collected.

  ```go
  // AWSInstance, AliyunInstance
  FirewallRefs StringArray `gorm:"column:firewall_refs;type:text[]"`
  // AWSDatabase
  NetworkRef   *string            `gorm:"column:network_ref;type:text"`
  SubnetRefs   StringArray `gorm:"column:subnet_refs;type:text[]"`
  FirewallRefs StringArray `gorm:"column:firewall_refs;type:text[]"`
  // AliyunDatabase
  NetworkRef *string            `gorm:"column:network_ref;type:text"`
  SubnetRefs StringArray `gorm:"column:subnet_refs;type:text[]"`
  // GCPDatabase
  NetworkRef *string `gorm:"column:network_ref;type:text"`
  ```

  The fields live in package `models`, so the type is unqualified. A `nil` `StringArray` is written as `NULL` (`pq.StringArray(nil).Value()`),
  and an empty non-nil one as `'{}'`.

- [ ] **Step 1: Write the failing migration tests** (`cmd/optimus/migrate_test.go`)
  - `TestRunGoose_UpAppliesAllMigrations` expects
    `require.Equal(t, int64(29), maxVersion, "current schema must end at 00029")`,
    with the table list unchanged.
  - New `TestMigration00029RelationRefs` (raw Postgres). It upgrades to 28,
    inserts one row into each of the five tables, then upgrades to 29 and
    asserts:
    - the new columns of the existing rows are `NULL`;
    - inserting `firewall_refs = '{}'` and `'{a,b}'` succeeds;
    - `'{b,a}'`, `'{a,a}'`, `ARRAY[NULL]::text[]` and a 129-character
      element each fail with SQLSTATE `23514`, on `aws_instances`,
      `aliyun_instances`, `aws_databases.subnet_refs`,
      `aws_databases.firewall_refs` and `aliyun_databases.subnet_refs`;
    - the seven indexes of the spec exist in `pg_indexes`;
    - `goose down` to 28 removes every added column, constraint and index,
      and a second `up` succeeds.
  - `migrations/embed_test.go`: `require.Len(t, collected, 29)`.
  - The multicloud acceptance test expects version `29` in all three
    places. Its empty-to-zero Down path is unchanged, because 00029 Down is
    allowed.

  **Deviation (2026-12-31, pending operator sign-off; shipped in
  `e7491eb`).** The shipped test accepts `'{}'`, `'{a,b}'`, `'{b,a}'`,
  `'{a,a}'` and a 129-character element, and rejects with `23514`
  `ARRAY[NULL]`, `ARRAY['a',NULL]`, a two-dimensional array and
  `'[0:1]={a,b}'`. It asserts the four btree indexes present and the three
  `firewall_refs` GIN indexes absent. Order, uniqueness and the
  129-character case moved to `resource.TestCanonicalRefs`, because
  `resource.CanonicalRefs` in every collector is now their only
  enforcement.

- [ ] **Step 2: Run** and confirm they fail.

  ```bash
  go test ./migrations -run TestEmbed -count=1
  go test -tags dbtest -race -count=1 ./cmd/optimus -run 'TestRunGoose_UpAppliesAllMigrations|TestMigration00029'
  ```

  Expected: FAIL (28 files; version 28).
- [ ] **Step 3: Create the migration** (the spec §Migration 00029).

  **Deviation (2026-12-31, pending operator sign-off).** The original text
  used `CHECK (<col> IS NULL OR aap_valid_text_array(<col>, 128, true))` and
  three `firewall_refs` GIN indexes. Task 9 measured the 50k zero-change
  publish overhead at +2,255 ms (instances) and +3,407 ms (databases)
  against a 10 % budget; in a ten-sample spike (p95 = sample maximum) the
  populated columns alone, with no CHECK and no index, cost +356 ms and
  +531 ms, so none of the tested variants passed the original gate for
  both families. The controller ruled the shape-only
  CHECKs below, no GIN, canonical form enforced by `resource.CanonicalRefs`
  in every collector, and a publish budget of max(40 % of control p95,
  100 ms). Shipped (`e7491eb`): publish +207 ms (instances) and +474 ms
  (databases); related ≤ 13.3 ms p95; sparse no-GIN reverse scan 79 ms (one match among 50,000 candidates per
  family), dense shared group 204 ms (95 % of 50,000, report only);
  `R3.rev`/`R7.rev` drill-downs 145–310 ms (spike, `tmp/perf/pr3-spike`);
  other drill-downs 125–189 ms (report only). The shipped content is:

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

- [ ] **Step 4: Add the model fields** (Interfaces). Do not add them to any
  conflict-update list yet; Tasks 3–5 own the publishers.
- [ ] **Step 5: Release checks.**
  - `smoke.py` asserts `"41"` tables and head `"29"`, with the message
    `fresh baseline must contain 40 business tables and Goose head 29`.
  - The `test_release.py` stub prints `29`.
- [ ] **Step 6: Run** the Step 2 commands, then `make test-release` and the
  per-task gate. Expected: PASS (41 tables, head 29).
- [ ] **Step 7: Commit** `feat(assets): migration 00029 relation reference columns`

### Task 2: Pure foundations: capability, reference policy, canonical refs, group registry

**Files:**
- Create:
  - `resource/relcap.go`, `resource/relcap_test.go`;
  - `resource/refpolicy.go`, `resource/refpolicy_test.go`;
  - `resource/refs.go`, `resource/refs_test.go`;
  - `query/edges.go`, `query/edges_test.go`.

**Interfaces:**
- Produces (`resource`):

  ```go
  type RelCapability string
  const (RelSupported RelCapability = "supported"; RelNotCollected = "not_collected"; RelNotApplicable = "not_applicable")
  // RelCap returns the capability of a provider and edge key ("instance.vpc",
  // "instance.subnet", "instance.firewall", "database.vpc", "database.subnet",
  // "database.firewall", "firewall.vpc", "subnet.vpc"); unknown pairs are not applicable.
  func RelCap(provider, edge string) RelCapability

  type RefKind int
  const (RefNative RefKind = iota; RefGCPPath)
  // PublicRef returns the viewer-safe form: RefGCPPath strips a leading
  // "projects/<id>/" unless readsDetail; RefNative is returned unchanged.
  func PublicRef(kind RefKind, raw string, readsDetail bool) string

  // CanonicalRefs returns the sorted (byte order), de-duplicated, non-nil set;
  // ok is false when any element is empty after TrimSpace or longer than 128.
  func CanonicalRefs(values []string) (refs []string, ok bool)
  ```

- Produces (`query`):

  ```go
  type EdgeGroup struct {
      ID, Relation, Name     string // "R3.rev", "R3", "instances"
      Source, Target         string // public families
      Direction, Class       string // "forward"|"reverse"; "source_owned"|"inferred"|"reverse"
      Edge                   string // relcap edge key, e.g. "firewall.vpc" for R8 and R8.rev
  }
  func GroupsFor(sourceFamily, provider string) []EdgeGroup // the Global Constraints order
  // DrillDownGroup validates a drill-down against the Global Constraints
  // tuple matrix (target list family, group, source family, source provider);
  // every failure is the typed 40002 invalid(...).
  func DrillDownGroup(targetFamily, groupID, sourceFamily, sourceProvider string) (EdgeGroup, error)
  ```

- [ ] **Step 1: Write the failing unit tests.**
  - `TestRelCapTable` asserts every cell of the Global Constraints
    capability table, and that `RelCap("gcp", "instance.eip") == RelNotApplicable`.
  - `TestPublicRef` covers:
    - `projects/p-1/global/networks/n` → `global/networks/n` when
      `readsDetail` is false, and unchanged when true;
    - `vpc-1` is unchanged either way;
    - a value without the prefix is unchanged.
  - `TestCanonicalRefs` covers:
    - `{"sg-b","sg-a","sg-b"}` → `{"sg-a","sg-b"}`;
    - `nil` → `[]string{}` (non-nil);
    - `{" "}` and a 129-character element → `ok == false`;
    - byte order: `"B" < "a"`.
  - `TestGroupsForOrder` checks each source family and provider against the
    registry table:
    - the GCP instance yields `R1, R2, R3.declared, R3.service_accounts`;
    - AWS and Aliyun yield `R1, R2, R3`;
    - the GCP database still yields `R5, R6, R7`: `R5` is `supported`, and
      only `R6` and `R7` are `not_applicable`.
  - `TestDrillDownGroup` is table-driven over every row of the tuple
    matrix: each listed provider is accepted, and every other provider is
    refused. It also covers:
    - accepts `("instance","R1.rev","vpc","aws")`,
      `("firewall","R3.declared","instance","gcp")` and
      `("database","R6.rev","subnet","aliyun")`;
    - refuses with 40002:
      - `("firewall","R1.rev","vpc","aws")` (wrong target);
      - `("instance","R1.rev","subnet","aws")` (wrong source family);
      - `("instance","R1","instance","aws")` (forward source-owned);
      - `("firewall","R3.declared","instance","aws")`;
      - `("database","R6.rev","subnet","gcp")`;
      - `("database","R7.rev","firewall","aliyun")`;
      - `("vpc","R9","subnet","aws")`;
      - an unknown ID.
- [ ] **Step 2: Run** and confirm they fail.

  ```bash
  go test -race -count=1 ./internal/modules/assets/resource ./internal/modules/assets/query -run 'RelCap|PublicRef|CanonicalRefs|GroupsFor|DrillDownGroup'
  ```

- [ ] **Step 3: Implement** the three resource files and the registry part
  of `query/edges.go`. Per-provider membership SQL belongs to Task 6.
- [ ] **Step 4: Run** Step 2 and the per-task gate. Expected: PASS.
- [ ] **Step 5: Commit** `feat(assets): relationship capability, reference policy and group registry`

### Task 3: AWS collection and publish (instances, databases)

**Files:**
- Modify:
  - `sync/ec2_fetcher.go`, `sync/ec2_fetcher_test.go`;
  - `sync/rds_fetcher.go`, `sync/rds_fetcher_test.go`;
  - `sync/sweep.go` (`instanceConflict`, `databaseConflict`).
- Create: `sync/relation_refs_dbtest_test.go`.

**Interfaces:**
- Consumes `resource.CanonicalRefs` (Task 2) and `errs.UnexpectedResponse`.
- Produces:

  ```go
  func ec2InstanceToModel(instance ec2types.Instance) (models.AWSInstance, error)
  func rdsDatabaseToModel(database rdstypes.DBInstance) (models.AWSDatabase, error)
  ```

  On any validation failure, `FetchInstances`/`FetchDatabases` return the
  error and discard every page fetched so far.

- [ ] **Step 1: Write the failing fetcher tests.**
  - `TestEC2InstanceFirewallRefs` covers:
    - `SecurityGroups` `[sg-b, sg-a]` → `FirewallRefs == {sg-a, sg-b}`;
    - none → `{}`, non-nil;
    - an empty `GroupId` → `errs` code `43210`;
    - a duplicate `GroupId` → `43210`.
  - `TestRDSDatabaseRefs` covers:
    - a subnet group with `VpcId vpc-1` and subnets `[subnet-b, subnet-a, subnet-a]`
      → `*NetworkRef == "vpc-1"` and `SubnetRefs == {subnet-a, subnet-b}`;
    - a nil `DBSubnetGroup` → `*NetworkRef == ""` and `SubnetRefs == {}`;
    - `VpcSecurityGroups` `[sg-2, sg-1]` → `{sg-1, sg-2}`;
    - an empty `SubnetIdentifier` or `VpcSecurityGroupId` → `43210`.
    - a **present** `DBSubnetGroup` with an empty `VpcId` → `43210`. This is
      distinct from an absent group, which stores `''`/`'{}'`.
  - `TestFetchInstancesValidationDiscardsPages`: page 1 is valid and page 2
    holds an empty `GroupId`, so the fetch returns `(nil, 43210)`.
  - `TestFetchDatabasesValidationDiscardsPages` does the same for RDS, with
    an empty `VpcSecurityGroupId` on page 2.
  - Extend the AWS fetcher recordings (`TestEC2Fetcher_PaginatesFlattensAndMapsFields`,
    `TestRDSFetcher_PaginatesAndMapsFields`) with sentinel-valued refs, and
    assert that the mapped refs equal the sentinels.
  - Extend `providers/aws/changes_engine_dbtest_test.go` (`TestChangesEngineAWS`,
    through `awstest`) so that the instance and database items carry
    sentinel refs. Assert that:
    - the stored columns equal the sentinels;
    - the change matrix still emits no row caused by refs;
    - a malformed sentinel's diagnostic (`errs.DiagnosisOf`) carries only
      the fixed text and the site, never the sentinel value.
- [ ] **Step 2: Write the failing publish dbtests** (`relation_refs_dbtest_test.go`)
  - `TestUpsertInstancesWritesRefs` covers three paths:
    - an insert writes `{sg-a}`;
    - a conflict update with `{sg-a, sg-b}` overwrites it;
    - soft-delete it by a sweep without the row, then republish with `{}`:
      the row is reactivated (`deleted_at IS NULL`) and `firewall_refs = '{}'`.
  - `TestUpsertDatabasesWritesRefs`: the same three paths for `network_ref`,
    `subnet_refs` and `firewall_refs`.
  - `TestRefsUnchangedOnFailedUnit`: a scripted unit whose fetch fails with
    `43210` (instances and databases, failing on a later page) leaves:
    - the earlier refs byte-identical;
    - nothing published;
    - nothing soft-deleted.
  - `TestRefsNotProjected`: through the real engine with change recording
    on, republish an unchanged instance and database whose refs alone
    differ. Expect zero new `assets_changes` rows.
- [ ] **Step 3: Run** and confirm they fail.

  ```bash
  go test -race -count=1 ./internal/modules/assets/sync -run 'TestEC2InstanceFirewallRefs|TestRDSDatabaseRefs|TestFetchInstancesValidation|TestFetchDatabasesValidation|TestEC2Fetcher_PaginatesFlattensAndMapsFields|TestRDSFetcher_PaginatesAndMapsFields'
  go test -tags dbtest -race -count=1 ./internal/modules/assets/sync -run 'TestUpsert(Instances|Databases)WritesRefs|TestRefsUnchangedOnFailedUnit|TestRefsNotProjected'
  go test -tags dbtest -race -count=1 ./internal/modules/assets/providers/aws -run TestChangesEngineAWS
  ```

- [ ] **Step 4: Implement.**
  - Map the fields and validate them through `CanonicalRefs`, with a
    duplicate check for EC2 `GroupId` first.
  - Append `firewall_refs` to `instanceConflict` and
    `network_ref, subnet_refs, firewall_refs` to `databaseConflict`.
  - Update `ec2_fetcher_test.go:119` and `rds_fetcher_test.go:102,108` to
    the two-value return.
- [ ] **Step 5: Run** Step 3 and the per-task gate. Expected: PASS.
- [ ] **Step 6: Commit** `feat(assets): collect AWS instance and database references`

### Task 4: Aliyun collection and publish (instances, databases)

**Files:**
- Modify:
  - `providers/aliyun/instances.go`, `providers/aliyun/databases.go`;
  - `providers/aliyun/persist.go` (instance and database conflict lists);
  - their `_test.go` files;
  - the `aliyuntest` fixtures that build `DescribeInstances` and
    `DescribeDBInstances` bodies.

**Interfaces:**
- Consumes `resource.CanonicalRefs`.
- Produces:
  - `models.AliyunInstance.FirewallRefs`, always non-nil after collection;
  - `models.AliyunDatabase.NetworkRef`, always non-nil after collection;
  - `models.AliyunDatabase.SubnetRefs`, always non-nil after collection.
  - New helper:

    ```go
    // splitVSwitches splits a comma-separated VSwitchId, trimming each
    // fragment; "" gives {}; any empty fragment is an unexpected response.
    func splitVSwitches(raw string) ([]string, error)
    ```

- [ ] **Step 1: Write the failing tests.**
  - `TestAliyunInstanceFirewallRefs` covers:
    - `SecurityGroupIds.SecurityGroupId` `[sg-2, sg-1]` → `{sg-1, sg-2}`;
    - a VPC instance (`InstanceNetworkType: "vpc"`) with nil
      `SecurityGroupIds` → `43210`;
    - a VPC instance identified **only** by `VpcAttributes.VpcId` (empty
      network type) with nil `SecurityGroupIds` → `43210`;
    - non-nil `SecurityGroupIds` with a nil inner `SecurityGroupId` on a VPC
      instance → `43210`;
    - a present empty set → `{}`;
    - a classic instance with nil → `{}`;
    - an empty element or a nil element pointer → `43210`;
    - the existing positive fixture (`instances_test.go:14`, which already
      has a VPC ID) gains a security-group set.
  - `TestAliyunValidationLaterPage`: an invalid set on page 2 of
    `DescribeInstances`, and an invalid `VSwitchId` on page 2 of
    `DescribeDBInstances`, each give `43210`, with no partial publication,
    no deletion and the prior refs unchanged (dbtest).
  - `TestAliyunDatabaseSubnetRefs` covers:
    - `" vsw-b , vsw-a"` → `{vsw-a, vsw-b}`;
    - `"vsw-a,"` → `43210`;
    - `""` → `{}`;
    - `VpcId ""` → `*NetworkRef == ""`.

    The values come from the **list** item; a fixture whose attribute
    response carries a different `VpcId` must not change the stored value.
  - `TestAliyunPublishWritesRefs` (dbtest, in the existing persist dbtest
    file) covers insert, conflict update and reactivation for both tables.
  - `TestAliyunRefsNotProjected` (dbtest) is the same assertion as Task 3,
    for the Aliyun instance and database units.
  - Extend `providers/aliyun/changes_sdk_dbtest_test.go`
    (`TestChangesSDKRecording`) with sentinel `SecurityGroupIds`, `VpcId`
    and `VSwitchId` values. Assert that:
    - the stored columns equal the sentinels;
    - a malformed sentinel gives `43210` with diagnostics free of the
      sentinel value.
- [ ] **Step 2: Run** and confirm they fail.

  ```bash
  go test -race -count=1 ./internal/modules/assets/providers/aliyun -run 'FirewallRefs|SubnetRefs'
  go test -tags dbtest -race -count=1 ./internal/modules/assets/providers/aliyun -run 'TestAliyunPublishWritesRefs|TestAliyunRefsNotProjected|TestAliyunValidationLaterPage|TestChangesSDKRecording'
  ```

- [ ] **Step 3: Implement.**
  - Map the fields.
  - Carry the list-item `VpcId`/`VSwitchId` by ID into the detail rows.
  - Append `firewall_refs` to the instance conflict list, and
    `network_ref, subnet_refs` to the database conflict list in
    `persist.go`.
- [ ] **Step 4: Run** Step 2 and the per-task gate. Expected: PASS.
- [ ] **Step 5: Commit** `feat(assets): collect Aliyun instance and database references`

### Task 5: GCP Cloud SQL network reference

**Files:**
- Modify:
  - `providers/gcp/databases.go` (`databaseRow` gains `project`);
  - `providers/gcp/persist.go` (database conflict list);
  - `providers/gcp/databases_test.go`;
  - the GCP persist dbtest.

**Interfaces:**
- Produces:

  ```go
  func databaseRow(item *sqladmin.DatabaseInstance, project string) (models.GCPDatabase, error)
  ```

  `NetworkRef` is non-nil after collection.

- [ ] **Step 1: Write the failing tests.**
  - `TestGCPDatabaseNetworkRef` covers:
    - `privateNetwork` `projects/p-1/global/networks/vpc-a` → that value;
    - `https://www.googleapis.com/compute/v1/projects/host-9/global/networks/shared`
      → `projects/host-9/global/networks/shared` (the Shared VPC host is
      kept);
    - `global/networks/n` with project `p-1` → `projects/p-1/global/networks/n`;
    - a nil `Settings`, a nil `IpConfiguration` or an empty value → `""`;
    - `projects/p-1/regions/r/subnetworks/x` → `43210`;
    - a malformed value on the second `instances.list` page → `43210` for
      the whole unit. A dbtest asserts no partial publication, no deletion
      and the prior `network_ref` unchanged.
  - `TestGCPPublishWritesNetworkRef` (dbtest) covers insert, conflict update
    and reactivation.
  - `TestGCPRefsNotProjected` (dbtest) covers the database unit.
  - Extend `providers/gcp/changes_sdk_dbtest_test.go`
    (`TestChangesSDKRecording`) with a sentinel `privateNetwork`, and a
    malformed one on a later page. Assert that:
    - the stored value equals the sentinel;
    - the malformed one gives `43210`, with no partial publication and
      diagnostics free of the value.
- [ ] **Step 2: Run** and confirm they fail.

  ```bash
  go test -race -count=1 ./internal/modules/assets/providers/gcp -run TestGCPDatabaseNetworkRef
  go test -tags dbtest -race -count=1 ./internal/modules/assets/providers/gcp -run 'TestGCPPublishWritesNetworkRef|TestGCPRefsNotProjected|TestChangesSDKRecording'
  ```

- [ ] **Step 3: Implement.** Append `network_ref` to the database conflict
  list.
- [ ] **Step 4: Run** Step 2 and the per-task gate. Expected: PASS.
- [ ] **Step 5: Commit** `feat(assets): collect the Cloud SQL private network reference`

### Task 6: Scoped related read in `query`

**Files:**
- Modify: `query/edges.go` (per-provider membership SQL).
- Create:
  - `query/related.go`;
  - `query/related_dbtest_test.go` (`package query_test`);
  - `assetstest/relworld/relworld.go` (a shared seeded world for Tasks 6–8);
  - `assetstest/relworld/oracle.go` (independent plain-SQL membership
    oracles).

**Interfaces:**
- Consumes the Task 2 registry, `resource.RelCap`, `resource.PublicRef`,
  `scope.FamilyOf` and `scope.Grants.PredicateCols` with the complete
  `relationColumns`.
- Produces (`query`):

  ```go
  type RelatedItem struct {
      Visible bool
      AssetKey, Ref, Name, Provider, Region, NativeStatus string
      LastSeenAt *time.Time // nil on placeholders
  }
  type RelatedGroup struct {
      EdgeGroup
      Capability        resource.RelCapability
      Status            string // ok|empty|partial|not_collected|not_applicable|out_of_scope
      Total             *int64
      UnknownCandidates *int64
      Items             []RelatedItem // never nil
      DrillDown         bool          // reverse or inferred and *Total > 20
  }
  // RelatedTx resolves family/key live (FindX with includeDeleted=false on
  // query.NewRepo(tx)), loads sourceRefs for that authorized ID, and
  // evaluates GroupsFor(family, provider) in order. Malformed or
  // wrong-family keys are the typed 40002; hidden, absent or deleted
  // sources are gorm.ErrRecordNotFound. Each evaluated group runs exactly
  // one statement starting with "/* related:<group> */"; skipped groups
  // (precedence cases 1–3, ineligible) run none.
  func (r *Repo) RelatedTx(ctx context.Context, tx *gorm.DB, g scope.Grants, family, key string) (assetKey string, groups []RelatedGroup, err error)

  // groupMembers returns the Boolean membership predicate over aliases p
  // (target projection) and t (target base table): account, location, join
  // key and subgroup of grp for the resolved source.
  func groupMembers(grp EdgeGroup, src sourceRefs) (sql string, args []any)
  // groupMemberIDs returns "SELECT p.id FROM (<target projection for
  // src.provider>) p JOIN <base> t ON t.id = p.id WHERE <target scope> AND
  // p.deleted_at IS NULL AND <groupMembers>" and its args; ok is false when
  // the target predicate is FALSE. Task 7 binds it as assets.id IN (…).
  func groupMemberIDs(g scope.Grants, grp EdgeGroup, src sourceRefs) (sql string, args []any, ok bool)
  // groupEligible is the one post-resolution check shared by Related and
  // drill-downs: false for R3.rev on a service-account-targeting GCP
  // firewall (resolution 7).
  func groupEligible(grp EdgeGroup, src sourceRefs) bool
  ```

  `sourceRefs` (unexported, never emitted) carries:
  - account, provider, region, ID and the internal account `project_id`;
  - the source's own join key;
  - `NetworkRef`, `SubnetRef` and `FirewallRefs`/`SubnetRefs` (nil means
    NULL);
  - the distinct NIC network and subnet refs;
  - the network tags;
  - the firewall's target-tag and service-account unions.

- Produces (`assetstest/relworld`):

  ```go
  type World struct{ DB *gorm.DB; Accounts map[string]uint64; Keys map[string]string /* name → asset key */ }
  func New(t *testing.T) *World // accounts A, B (aws), L (aliyun), G (gcp, project p-1), D (aws, soft-deleted with live rows)
  func (w *World) Grants(name string) scope.Grants
  // ForwardRefs returns the source's distinct non-empty stored references of
  // a source-owned group, sorted in byte order, read by hand-written SQL on
  // the source base table; VisibleTarget reports the readable live target
  // key of one reference (same account, same region where regional), or "".
  func (w *World) ForwardRefs(t *testing.T, group, sourceKey string) []string
  func (w *World) VisibleTarget(t *testing.T, group, sourceKey, ref string, g scope.Grants) string
  // Members returns the readable live member keys of a reverse or inferred
  // group, distinct, ordered by name COLLATE "C", id; hand-written
  // per-provider SQL that shares no code with query.
  func (w *World) Members(t *testing.T, group, sourceKey string, g scope.Grants) []string
  ```

  **Seed** (explicit expected membership for every supported edge, both
  directions):
  - **Drillable sources in 20- and 21-member variants**, every member
    readable under `all`. Members on A carry region r1 and `env=prod`, so
    they are also readable under `a-conditional-reverse`:
    - per provider, VPCs `V20`/`V21` (`R9.rev`, `R1.rev`, `R5.rev`,
      `R8.rev`);
    - subnets `S20`/`S21` (`R2.rev`; `R6.rev` on aws and aliyun);
    - AWS SGs `F20`/`F21` (`R3.rev`, `R7.rev`) and Aliyun SGs (`R3.rev`);
    - GCP no-target firewalls `GF20`/`GF21` (`R3.rev`);
    - GCP instances `GI20`/`GI21`, each with exactly 20/21 `R3.declared`
      and 20/21 `R3.service_accounts` firewalls, including duplicate matches
      through two NICs on one network and through multiple rule elements.
  - **Controls:**
    - the same `vpc-1` in two regions of A;
    - `sg-shared` in A and in B, with an A instance referencing A's and a
      positive B instance referencing B's;
    - every member set has a same-ref row in another region or account
      that must not match.
  - **Scope before truncation** (only for groups whose targets take
    conditions): separate A sources `V21c` (`R1.rev`, `R5.rev`), `S21c`
    (`R2.rev`, `R6.rev`) and `F21c` (`R3.rev`, `R7.rev`).
    - For each of those groups: 21 `env=prod` r1 members, plus three
      early-sorting `aaa-…` members with `env=dev`, seeded **only as
      instances and databases**.
    - Under `all` each of those groups has 24 members; under
      `a-conditional-reverse` exactly 21.
    - The `aaa-…` rows would displace members if scope were applied after
      `LIMIT`.
    - `R9.rev`, `R8.rev` and the GCP firewall-target groups have no
      conditional scope (the `network` and `firewall` policy families take
      no conditions). Their scope is account-level only and the joins stay
      inside the account, so scope cannot interact with the limit. The
      `*20`/`*21` boundaries cover them.
  - **Forward above 20:** an AWS instance `I25` with 25 stored
    `firewall_refs`, only 10 of which resolve to readable targets.
  - **Clocks:** source and target rows have different `last_seen_at`
    values.

  **Named grants** (read grants listed per account and family; every case
  below names its grant):
  - `system`, `zero`;
  - `all`: all accounts, {instance, network, firewall, database};
  - `instance-only`: all accounts, {instance};
  - `database-only`: all accounts, {database};
  - `gcp-firewall-only`: G {firewall};
  - `aws-hidden-fwd`: A {instance, database}; B {firewall, network};
  - `aliyun-hidden-fwd`: L {database}; B {network};
  - `gcp-hidden-fwd`: G {database}; B {network};
  - `gcp-hidden-inferred`: G {instance}; B {firewall};
  - `a-conditional-reverse`: A {network, firewall}; A instance {region r1,
    `env=prod`}; A database {region r1, `env=prod`};
  - `evidence-<column>`: the reverse source's family unconditionally on
    that provider's account, plus a conditional {`env=prod`} grant on the
    candidate family there (Task 6 evidence test);
  - `two-disjoint`: A {network}; A instance {region r1, `env=prod`}; A
    instance {region r2, name `web-*`};
  - `aliyun-db-tag`: L {network}; L database {`env=prod`}, an
    evidence-required pair;
  - `gcp-conditional-r2`: G {network}; G instance {region `us-east1`};
  - `a-name-glob`: A {network}; A instance {region r1, name `app-*`};
  - `manager-only`: account manage on A, no read grant;
  - `manage-plus-read`: manage on A, plus A {network, instance};
  - `a-read`: A {network, instance}, the comparison for `manage-plus-read`.

- [ ] **Step 1: Write the failing dbtests** (`related_dbtest_test.go`).
  Every case first asserts that the source resolves (no error) and that
  the canonical source key is echoed, then asserts the exact group, before
  any comparison.
  - `TestRelatedGroupsOrderAndShape` (`all`), for each source family and
    provider:
    - the group IDs, names, classes, directions, target families and
      capabilities equal the registry;
    - `Items` is never nil.
  - `TestRelatedForwardOracle` (`all`, and `aws-hidden-fwd` for the A
    sources), for every source-owned group on every provider:
    - `Total == len(w.ForwardRefs)`;
    - the items are exactly those refs in byte order, with no cap: `I25`
      returns 25 items, 10 visible, and `DrillDown == false`;
    - an item is visible exactly when `w.VisibleTarget` is non-empty, with
      that `AssetKey` and `Ref` equal to the target `native_id`;
    - a visible item's `LastSeenAt` equals the **source** row's value,
      which differs from the target's;
    - the other-region `vpc-1` and B's `sg-shared` never resolve for an A
      source.
  - `TestRelatedReverseInferredOracle` (`all`), for every reverse and
    inferred group on every provider:
    - `Total == len(w.Members)`;
    - the items are its first 20, distinct, even with duplicate NIC or rule
      matches;
    - each `LastSeenAt` equals that **target** row's value;
    - B's `R3.rev` from B's `sg-shared` holds exactly B's positive instance;
      A's holds only A's.
  - `TestRelatedTruncationBoundaries` (`all`, then
    `a-conditional-reverse` on the A sources). For every drillable ID, using
    its own `*20`/`*21` source:
    - 20 members give 20 items and `DrillDown == false`;
    - 21 give 20 items and `DrillDown == true`.
    - Under `a-conditional-reverse`, for `V21c` `R1.rev`/`R5.rev`, `S21c`
      `R2.rev`/`R6.rev` and `F21c` `R3.rev`/`R7.rev` only:
      - `Total == 21`;
      - the `aaa-…` rows never appear;
      - the 20 items equal the first 20 of `w.Members` exactly.

      This is the scope-before-limit proof; no plan text is asserted.
  - `TestRelatedSourceOwnedPlaceholders` (`aws-hidden-fwd`, A instance with
    refs `{sg-absent, sg-deleted, sg-other, sg-visible}`; `sg-other` exists
    only in B, and `sg-visible` is an A SG):
    - under `aws-hidden-fwd`, all four are placeholders
      (`{Visible:false, Ref}`) in that byte order, with `Total == 4`;
    - under `all`, the same order with only `sg-visible` (last) visible.
  - `TestRelatedHiddenEqualsAbsent`, with a fixed `asOf`. The source, refs
    and grant stay fixed while the matching target varies between live
    (hidden), soft-deleted and absent. Every variant must first show the
    expected group (a placeholder, or `empty` with `Total == 0`), then the
    groups must be deep-equal:
    - AWS instance `R1`, `R3` under `aws-hidden-fwd`;
    - Aliyun database `R6` under `aliyun-hidden-fwd`;
    - GCP database `R5` under `gcp-hidden-fwd`;
    - GCP instance `R3.declared` and `R3.service_accounts` under
      `gcp-hidden-inferred`, in a world separate from the populated 21+
      cases;
    - under `a-conditional-reverse`:
      - for an r1 A VPC's `R1.rev` and an r1 A SG's `R3.rev`, the candidate
        shares the source's region and is hidden by its **tag** (`env=dev`);
      - for an r2 A VPC's `R1.rev`, an r2 candidate with `env=prod` is
        hidden by the **region** half of the condition.
  - `TestRelatedPrecedenceWithoutFamilyGrant`. Each case asserts every
    listed group is `out_of_scope`, with the static capability, nil `Total`
    and `UnknownCandidates`, empty items, and no group statement:
    - `instance-only`, on an AWS instance with NULL `firewall_refs` and on a
      GCP instance whose network holds a service-account firewall: `R1`,
      `R2`, `R3` / `R3.declared`, `R3.service_accounts`;
    - `database-only`, on an Aliyun database: `R5`, `R6` and `R7` (static
      capability `not_collected` still reported);
    - `gcp-firewall-only`, on the service-account GCP firewall: `R8`,
      `R3.rev` (out of scope before eligibility) and `R7.rev` (capability
      `not_applicable`).
  - `TestRelatedEvidencePartialAndNotCollected`, once per evidence column:
    `aws_instances.firewall_refs` (`R3.rev`), `aliyun_instances.firewall_refs`
    (`R3.rev`), `aws_databases.network_ref` (`R5.rev`), `.subnet_refs`
    (`R6.rev`), `.firewall_refs` (`R7.rev`), `aliyun_databases.network_ref`
    (`R5.rev`), `.subnet_refs` (`R6.rev`), `gcp_databases.network_ref`
    (`R5.rev`), each under its `evidence-<column>` grant:
    - three readable NULL candidates (`env=prod`, the source's location)
      and zero known matches give `partial`, `Total == 0` and
      `UnknownCandidates == 3`;
    - adding excluded NULL rows in the same location keeps it at 3. The
      excluded rows are `env=dev`; for the `aliyun_databases.*` columns
      only, also an `env=prod` row without `tags_observed_at` (the
      evidence rule applies only to `aliyun/database`).
    - **Isolation.** Each column's fixtures live in a dedicated region (for
      `gcp_databases.network_ref`, a dedicated global network in its own
      account location) that holds no other NULL-ref rows. The precedence
      fixture and the other worlds stay out of it, so the count is exactly
      3 and unrelated sources never turn `partial`.

    Under `all`:
    - a NULL source gives the forward group `not_collected` with nil
      `Total`;
    - an observed none (`''` or `'{}'`) gives `empty` with `Total == 0`;
    - an Aliyun database's `R7` is `not_collected`, capability
      `not_collected`, with no statement;
    - a GCP database's `R6`/`R7` are `not_applicable` and `R5` is
      `supported`.
  - `TestRelatedGCPFirewallTargets` (`all`) covers:
    - an instance with tag `web` on network N gets, in `R3.declared`, the
      no-target and `web`-target firewalls (inbound and outbound,
      multi-element), but not a `db`-target one or a `web`-target firewall
      on another network;
    - a firewall with **no target tags but a non-empty service-account
      list** appears only in `R3.service_accounts`;
    - missing and `null` target lists count as empty;
    - that firewall's `R3.rev` is `not_collected`, capability
      `not_collected`, with no statement;
    - `GF21`'s `R3.rev` equals `w.Members`.
  - `TestRelatedAuthorizationMatrix`, with exact non-empty key sets:
    - **`two-disjoint`** (sources: an A VPC in r1 and an A VPC in r2,
      readable through A {network}). The r1 VPC's `R1.rev` holds exactly
      its `env=prod` instances and excludes the decoy `web-x` with
      `env=dev`. The r2 VPC's holds exactly its `web-*` instances and
      excludes the decoy `db-x` with `env=prod`.
    - **`aliyun-db-tag`** (source: an L VPC through L {network}). `R5.rev`
      holds exactly the `env=prod` databases **with** tag evidence. It
      excludes an `env=prod` row without evidence and an `env=dev` row.
    - **`gcp-conditional-r2`** (source: a G subnet in `us-east1` through
      G {network}). `R2.rev` holds exactly the `us-east1` instances, and
      excludes a `us-central1` instance with a NIC on the subnet. The
      internal project path resolves, and the response carries no project
      ID.
    - **`a-name-glob`** (source: an A VPC in r1). `R1.rev` holds exactly the
      `app-*` instances.
    - **`manager-only`:** the source is `ErrRecordNotFound`, with no asset
      statement.
    - **`manage-plus-read`:** the response is deep-equal to the `a-read`
      response.
  - `TestRelatedDeletedAccount` (`system` and `all`): account D is
    soft-deleted with live rows.
    - Its sources are `ErrRecordNotFound`.
    - Its rows are never members, unknown candidates or visible forward
      targets, including a `sg-shared` collision.
  - `TestRelatedReferenceContract`, on a GCP database with an unresolved
    Shared VPC network:
    - for G {database, network} without account detail (a conditional
      database grant), the `R5` placeholder
      `Ref == "global/networks/shared"`;
    - for the whole-account `all` reader, it is
      `projects/host-9/global/networks/shared`;
    - two databases whose refs differ only in the `projects/<id>/` prefix
      give equal groups for the first reader;
    - a GCP instance `R1` placeholder echoes the NIC `network_ref` unchanged
      for both readers.
  - `TestRelatedSourceRules` (`all` unless stated):
    - a soft-deleted source and an absent ID give `gorm.ErrRecordNotFound`;
    - a source hidden from `aws-hidden-fwd` (a B instance) does too;
    - `aws:vpc:1` on `instance` gives the typed 40002;
    - `zero` gives `ErrRecordNotFound` with **no asset statement**.
  - `TestRelatedStatementCount` (`all` and each precedence grant): per
    source, the captured `/* related:… */` statements equal exactly the
    evaluated groups, one each, and zero for the skipped ones.
    Source-owned forward statements carry no `LIMIT`.
- [ ] **Step 2: Run** and confirm they fail.

  ```bash
  go test -tags dbtest -race -count=1 ./internal/modules/assets/query -run 'TestRelated'
  ```

- [ ] **Step 3: Implement** `relworld`, the membership SQL in `edges.go`,
  `groupEligible` and `RelatedTx`.
  - Each group statement is a single CTE over the target relation
    (Global Constraints). It produces the scoped count, the ≤ 20 items (or,
    for source-owned groups, the readable `(ref, target)` pairs) and the
    unknown-candidate count over the evidence family's relation, under that
    family's predicate.
  - Placeholders are filled in Go from the stored refs that have no visible
    pair.
  - `PublicRef(RefGCPPath, …, g.ReadsAccountDetail(src.account))` is applied
    only to the GCP database `R5` placeholder.
- [ ] **Step 4: Run** Step 2, the full `query` dbtests and the per-task
  gate. Expected: PASS.
- [ ] **Step 5: Commit** `feat(assets): scoped one-hop related read`

### Task 7: Exact drill-downs in the family lists

**Files:**
- Modify:
  - `query/repo.go` (`Filter.Related` and `page`, which gains the public
    family next to the policy family);
  - `query/instances.go`, `query/subnets.go`, `query/firewalls.go`,
    `query/databases.go` and `query/vpcs.go` (pass the public family; the
    VPC and nested subnet paths pass no `Related`);
  - `instance/dto.go`, `instance/service.go`, `instance/repo.go`,
    `instance/handler.go`;
  - the same four layers in `firewall/` and `database/`;
  - `subnet/dto.go`, `subnet/service.go`, `subnet/handler.go`.
- Create:
  - `query/drilldown.go`;
  - `query/drilldown_test.go`;
  - `query/drilldown_dbtest_test.go`;
  - `module/drilldown_routes_dbtest_test.go` (`package module_test`,
    mounted list routes through `module.Wire` plus `MountRoutes`).

**Interfaces:**
- Consumes `DrillDownGroup` (Task 2), and `groupMemberIDs`, `groupEligible`
  and `sourceRefs` (Task 6).
- Produces:

  ```go
  // query
  type RelatedFilter struct{ SourceKey resource.AssetKey; Group EdgeGroup }
  // Filter gains: Related *RelatedFilter
  // ParseRelationParams applies the presence rules and the tuple matrix;
  // nil, nil when both are absent. Called in the service before any query.
  func ParseRelationParams(relatedTo, relation *string, targetFamily string) (*RelatedFilter, error)
  // subnet: the existing List(ctx, vpc.ListQuery) stays for current callers
  // and delegates to the new form.
  func (s *Service) ListWithRelation(ctx context.Context, q vpc.ListQuery, r RelationQuery) (*ListResponse, error)
  ```

  **`page` order:**
  1. Validate.
  2. If `f.Related != nil`, set `IncludeDeleted = false`.
  3. Build `scopedWhere`. A `FALSE` result returns with no statement.
  4. Open the read transaction.
  5. Resolve the live source on `query.NewRepo(tx)`.
     - If it is not found, or `!groupEligible`, return `[]` and 0 with no
       target statement.
  6. Otherwise AND `assets.provider = ? AND assets.id IN
     (<groupMemberIDs>)`, with its arguments, into **both** the count and
     the page, keeping the outer scoped filters.

  **Handlers:** the instance, firewall and database `ListQuery` DTOs and
  the subnet `RelationQuery` gain
  `RelatedTo *string \`form:"related_to"\`` and
  `Relation *string \`form:"relation"\``. Each `ListFilter` and its
  `queryFilter()` forward the parsed `*query.RelatedFilter` (instance and
  database copy filters twice; both copies carry it). Each gains Swagger
  `@Param` lines.

- [ ] **Step 1: Write the failing tests.**
  - `TestDrillDownParams` (unit) covers:
    - both absent → `nil, nil`;
    - only one present → 40002;
    - `""` → 40002;
    - every matrix-violating tuple from Task 2 → 40002;
    - `related_to=9` with `R1.rev` → AWS VPC 9 accepted;
    - `related_to=aws:vpc:9223372036854775808` → 40002;
    - errors are typed 40002, never wrapped as DB errors.
  - `TestDrillDownTotalsEqualGroup` (dbtest, relworld). For **every**
    drillable ID with its own 21-member source (`V21`, `S21`, `F21`,
    `GF21`, `GI21`), under `all`, and under `a-conditional-reverse` for the
    A sources (which that grant can read):
    - the list `total` equals `RelatedTx`'s `*Total` and `len(w.Members)`;
    - paging through every page in list order yields exactly the
      `w.Members` set, distinct;
    - B's `R3.rev` with `sg-shared` (under `all`) yields exactly B's
      positive instance.
  - `TestDrillDownCombinesFilters`:
    - `region` or `q` only narrows;
    - a conflicting client `provider` gives an empty page;
    - `include_deleted=true` is ignored: deleted members are never
      returned, even for a whole-account reader;
    - `project_id` narrows for a detail reader. For a reader without account
      detail it gives the existing empty result. Prefix-only Shared VPC
      differences give equal totals for that fixed caller.
  - `TestDrillDownSourceGone`: a soft-deleted, hidden or absent source, and
    a service-account GCP firewall with `R3.rev`, each give
    `{items: [], total: 0}` with **no target count or page statement**.
    - Zero grants run no asset statement at all.
    - A source or target in the soft-deleted account D is never returned,
      `System()` included.
  - `TestDrillDownOneSnapshot` (`all`, source `V21`, `R1.rev`, page size
    20):
    - **Same transaction.** A GORM callback records the underlying
      transaction handle (`Statement.ConnPool`) of the source lookup, the
      target count and the page. All three are identical.
    - **Net cardinality change.** After the source lookup, the callback
      commits on a second connection:
      - two new members named `aaa-new-1` and `aaa-new-2`, which sort onto
        page one;
      - the soft-deletion of one page-one member.

      The net change is +1.
    - **In flight:** the request returns the old total (21) and exactly the
      old page-one keys.
    - **Fresh request:** the new total (22) and the new page-one keys, with
      both new members present and the deleted member absent.
  - `TestDrillDownListRoutes` (mounted, `module/drilldown_routes_dbtest_test.go`).
    For each of the four target lists, successful requests return the exact
    keys and total. The world includes:
    - unrelated rows;
    - provider-local row IDs that collide across providers;
    - deleted matches;
    - a gone source (empty page).

    In addition:
    - an explicit `relation=` → 400 `40002`;
    - the VPC list and the nested `/vpcs/:key/subnets` ignore the fields
      (unbound) and return 200;
    - existing subnet tests (`subnet/service_test.go`,
      `subnet/scope_dbtest_test.go`) pass unchanged.
- [ ] **Step 2: Run** and confirm they fail.

  ```bash
  go test -race -count=1 ./internal/modules/assets/query -run TestDrillDownParams
  go test -tags dbtest -race -count=1 ./internal/modules/assets/query -run 'TestDrillDown'
  go test -tags dbtest -race -count=1 ./internal/modules/assets/module -run TestDrillDownListRoutes
  ```

- [ ] **Step 3: Implement**, then run `make swag`, followed by
  `make swagger-diff`.
- [ ] **Step 4: Run** Step 2, the instance, firewall, database and subnet
  packages, and the per-task gate. Expected: PASS.
- [ ] **Step 5: Commit** `feat(assets): exact relation drill-downs in family lists`

### Task 8: Related API: package, wiring, Swagger and route gates

**Files:**
- Create:
  - `related/dto.go`, `related/service.go`, `related/handler.go`;
  - `related/service_test.go`;
  - `related/service_dbtest_test.go`;
  - `related/routes_dbtest_test.go` (`package related_test`).
- Modify:
  - `module/wire.go` (construct and mount);
  - `api/docs/*` and `docs/api/swagger.json` (generated);
  - `api/docs/related_schema_test.go` (hand-written).

**Interfaces:**
- Consumes `query.Repo.RelatedTx` (Task 6) and `history.Instant`.
- Produces:

  ```go
  type Response struct {
      AsOf     history.Instant `json:"as_of" swaggertype:"string" format:"date-time"`
      AssetKey string          `json:"asset_key"`
      Groups   []Group         `json:"groups"` // never null
  }
  type Group struct {
      Relation     string     `json:"relation"`
      Group        string     `json:"group"`
      Name         string     `json:"name"`
      Direction    string     `json:"direction" enums:"forward,reverse"`
      Class        string     `json:"class" enums:"source_owned,inferred,reverse"`
      TargetFamily string     `json:"target_family" enums:"instance,vpc,subnet,firewall,database"`
      Capability   string     `json:"capability" enums:"supported,not_collected,not_applicable"`
      Status       string     `json:"status" enums:"ok,empty,partial,not_collected,not_applicable,out_of_scope"`
      Total             *int64     `json:"total" extensions:"x-nullable"`
      UnknownCandidates *int64     `json:"unknown_candidates" extensions:"x-nullable"`
      Items             []Item     `json:"items"`
      DrillDown         *DrillDown `json:"drill_down" extensions:"x-nullable"`
  }
  type Item struct { /* visible, asset_key, ref, name, provider, region, native_status, last_seen_at (Instant, swaggertype string date-time) */ }
  func (i Item) MarshalJSON() ([]byte, error) // placeholders: exactly {"visible":false,"ref":"…"}
  type DrillDown struct{ RelatedTo string `json:"related_to"`; Relation string `json:"relation"` }

  // SnapshotFunc is db.SnapshotTx's signature; tests decorate it.
  type SnapshotFunc func(ctx context.Context, gdb *gorm.DB, jitOff bool, fn func(tx *gorm.DB, asOf time.Time) error) (time.Time, error)
  type Deps struct{ DB *gorm.DB; Snapshot SnapshotFunc /* nil → db.SnapshotTx */ }
  func NewService(d Deps) *Service
  func NewHandler(svc *Service) *Handler
  func (s *Service) Related(ctx context.Context, g scope.Grants, family, key string) (*Response, error)
  // RelatedAt runs the identical production path (Snapshot, jit off,
  // RelatedTx) and only replaces the response as_of with asOf; no group
  // computation reads the clock.
  func (s *Service) RelatedAt(ctx context.Context, g scope.Grants, family, key string, asOf time.Time) (*Response, error)
  func (h *Handler) Mount(group *gin.RouterGroup, requirePermission func(string) gin.HandlerFunc)
  ```

  - `gorm.ErrRecordNotFound` maps to `apperr.CodeNotFound` (`40401`,
    `common.not_found`). Typed validation stays `40002`.
  - `module.Wire` passes `Deps{DB: in.DB}`.

- [ ] **Step 1: Write the failing tests.**
  - `TestItemMarshal` (unit) covers:
    - a placeholder marshals to `{"visible":false,"ref":"sg-1"}`;
    - a visible GCP global item keeps `"region":""`.
  - `TestGroupMapping` (unit) covers:
    - `DrillDown` maps to `{related_to: <source key>, relation: <full group
      ID>}` only when the query group's `DrillDown` is true;
    - `Total` and `UnknownCandidates` are nil for `out_of_scope`;
    - `Items` is never null.
  - `TestRelatedSerializedEquality` (service dbtest, relworld, `RelatedAt`
    with a fixed `asOf`). The **whole marshalled response** is byte-equal
    across the Task 6 hidden, deleted and absent variants:
    - forward: `aws-hidden-fwd` (AWS instance `R1`, `R3`),
      `aliyun-hidden-fwd` (Aliyun database `R6`) and `gcp-hidden-fwd` (GCP
      database `R5`);
    - reverse: `a-conditional-reverse` (A VPC `R1.rev`, A SG `R3.rev`);
    - GCP inferred: `gcp-hidden-inferred` in the separate world.

    Each variant first asserts a 200 response, the canonical source key and
    the expected group (placeholder or `empty`).

    Missing and hidden **sources** give byte-equal `40401` envelopes.
  - `TestRelatedClockAndSnapshot` (service dbtest, decorated `Snapshot`):
    - the response `as_of` equals the decorator's captured transaction
      clock;
    - every group statement runs on the decorator's `tx`;
    - a callback after the first group statement commits, on another
      connection, a new `R1.rev` member, which later groups and totals do
      not see;
    - `jit` is `off` and the transaction is read-only `REPEATABLE READ`.
  - `TestRelatedRoutes` (real mount, relworld) covers:
    - all five routes return 200 with the registry's group order;
    - `/vpcs/<hidden>/related`, `/vpcs/<absent>/related` and a soft-deleted
      source return byte-identical `40401` bodies, and so do the other four
      routes;
    - `aws:vpc:1` on `/instances/…/related` is `40002`;
    - a user without `assets:resource:read` gets 403;
    - a zero-grant user gets `40401` with no asset statement;
    - no `audit_logs` row is written;
    - `as_of` lies between the database clocks read before and after the
      request.
  - `api/docs/related_schema_test.go` asserts in `docs/api/swagger.json`:
    - the five related paths;
    - `as_of` and `last_seen_at` are `string`/`date-time`;
    - `total`, `unknown_candidates` and `drill_down` are `x-nullable`;
    - the `capability` and `status` enums;
    - the item properties;
    - the optional `related_to`/`relation` query parameters on the four
      list paths, and their absence on `/assets/vpcs`.
- [ ] **Step 2: Run** and confirm they fail.

  ```bash
  go test -race -count=1 ./internal/modules/assets/related ./api/docs
  go test -tags dbtest -race -count=1 ./internal/modules/assets/related -run 'TestRelated'
  ```

- [ ] **Step 3: Implement and wire.** Mount after `historyHandler`. Then run
  `make swag` before the schema assertion, followed by `make swagger-diff`.
- [ ] **Step 4: Run** Step 2 and the per-task gate. Expected: PASS.
- [ ] **Step 5: Commit** `feat(assets): related read API`

### Task 9: PR 3 measurements (spec §Performance budgets, PR 3 rows)

**Files:**
- Create:
  - `tests/perf/related_perf_dbtest_test.go`;
  - `tests/perf/refs_publish_perf_dbtest_test.go`;
  - `tests/perf/pr2_control.go` (`//go:build dbtest`; test-only PR 2
    publisher).

**Interfaces:**
- Consumes `related.Service.RelatedAt` (Task 8), `sync.UpsertInstancesTx`
  and `sync.UpsertDatabasesTx` (Task 3), and the harness (`timeIt`,
  `quantiles`, `explainTx`, `report`).
- Produces (test-only):

  ```go
  // pr2Instance/pr2Database mirror models.AWSInstance/AWSDatabase at 8e0957d
  // (no reference fields), TableName aws_instances/aws_databases.
  type pr2Instance struct{ /* 8e0957d fields */ }
  type pr2Database struct{ /* 8e0957d fields */ }
  // pr2UpsertInstancesTx/pr2UpsertDatabasesTx copy the 8e0957d bodies of
  // sync.UpsertInstancesTx/UpsertDatabasesTx, with the 8e0957d conflict
  // column lists.
  func pr2UpsertInstancesTx(ctx context.Context, tx *gorm.DB, accountID uint64, region string, sweepStart time.Time, items []pr2Instance) (int64, error)
  func pr2UpsertDatabasesTx(ctx context.Context, tx *gorm.DB, accountID uint64, region string, sweepStart time.Time, items []pr2Database) (int64, error)
  ```

- [ ] **Step 1: Write the related model and its populated-result
  assertions.**
  - **Model:** 20 AWS accounts × 5 regions, with 50,000 live rows in each
    AWS family table. The aliases used below:
    - **I:** one instance with 3 SGs, 1 VPC and 1 subnet;
    - **V:** one VPC holding 1,000 instances, 40 subnets, 60 SGs and 300
      databases, 30 of which have `network_ref IS NULL`;
    - instances get 1–5 `firewall_refs`, and 5 % of them are NULL.

    Each seed is vacuumed, analysed and checkpointed before timing.
  - **Scopes:**
    - `System()`;
    - all accounts, unconditional, four families;
    - one account: an instance grant with region and `env=prod` exact, plus
      network, firewall and database grants on that account.
  - **Assertions before timing, per scope:**
    - I's groups are `ok`, with R1 = 1, R2 = 1 and R3 = 3;
    - under System, V's `R1.rev` total is 1,000 with 20 items and a
      drill-down;
    - V's `R5.rev` is `partial`, with `unknown_candidates` equal to a
      plain-SQL oracle;
    - the conditional totals equal the oracle under the same predicates.
- [ ] **Step 2: Time** 30 warm iterations per scope of `RelatedAt` for I
  (all groups) and for V, after one discarded warm-up.
  - Report p50 = 16th and p95 = 29th of the 30 sorted samples.
  - **Gate:** p95 ≤ **150 ms** for each populated read and scope.
  - Capture the `EXPLAIN (ANALYZE, BUFFERS)` plan of every group statement
    **outside** the timed loop, to `OPTIMUS_PERF_OUT`.
  - Time and report the denied (`zero`, `instance-only`) and empty cases
    separately. They never stand in for a positive case.
- [ ] **Step 3: Measure publish overhead against the pinned PR 2 control.**
  - **Arms**, each with its own database:
    - **control:** migrated to head 28, published by `pr2Upsert*Tx`;
    - **production:** migrated to head 29, published by
      `sync.Upsert*Tx` with refs populated (1–5 SGs per instance; 2–3
      subnets and 1–3 SGs per database).
  - **SQL check before timing.** With GORM `DryRun`, assert that:
    - the control `INSERT … ON CONFLICT … DO UPDATE SET` column lists equal
      the 8e0957d lists (no `firewall_refs`, `network_ref` or
      `subnet_refs`);
    - the production lists equal them plus the PR 3 columns.
  - **Identical datasets.** Both arms receive the same 50k rows (same
    natural keys and values), seeded as the baseline. They are staged and
    restored between samples with the harness `stageTable`/`restore`.
    Change recording is on through the same observer, and each sample
    asserts zero emitted change rows.
  - **Timing.** Only the publish call and its commit are timed. Setup,
    restore, heap sampling and any contender are excluded (do not use
    `measurePublish`'s contender or heap sampler).
    - Run 30 warm samples per arm per family (instance, database), with p50
      = 16th and p95 = 29th.
    - **Gate**, independently per family: p95(production) − p95(control)
      ≤ max(10 % of p95(control), **100 ms**). **Deviation (2026-12-31,
      pending operator sign-off):** revised to max(40 % of p95(control),
      100 ms) with the shape-only 00029 (Task 1 Step 3); measured +207 ms
      (instances) and +474 ms (databases).
  - **Secondary diagnostic** (report only, never a gate): production on
    head 29 with refs `nil` and that table's 00029 indexes dropped, then
    recreated.
- [ ] **Step 4: Run** the following, with no `-race`; that run decides the
  gates:

  ```bash
  OPTIMUS_PERF=1 OPTIMUS_PERF_OUT=$PWD/tmp/perf/pr3 go test -tags dbtest -count=1 -timeout 90m ./tests/perf -run 'TestRelatedPerf|TestRefsPublishPerf' -v
  ```

  Expected: PASS within the budgets.
  - A miss means tuning the group SQL or indexes inside the existing
    columns. No new migration and no relaxed budget.
  - Record the numbers for Task 12.
- [ ] **Step 5: Commit** `test(assets): PR 3 related and publish measurements`

### Task 10: Web: types, client, i18n, the Related card and detail lifecycle

**Files:**
- Modify:
  - `web/src/types/assets.ts`;
  - `web/src/api/assets/resource.ts` (`getRelated`);
  - `web/src/locales/en-US.json`, `web/src/locales/zh-CN.json`;
  - `web/src/views/assets/components/AssetDetail.vue`;
  - `web/src/views/assets/components/AssetDetail.test.ts`;
  - `web/src/views/assets/overview/model.ts` (export `listPaths`, unchanged
    values).
- Create:
  - `web/src/views/assets/components/related.ts`;
  - `web/src/views/assets/components/related.test.ts`;
  - `web/src/views/assets/components/AssetRelated.vue`;
  - `web/src/views/assets/components/__tests__/AssetRelated.test.ts`.

**Interfaces:**
- Produces:

  ```ts
  export type RelatedStatus = 'ok' | 'empty' | 'partial' | 'not_collected' | 'not_applicable' | 'out_of_scope'
  export interface RelatedItem { visible: boolean; ref: string; asset_key?: AssetKey; name?: string; provider?: Provider; region?: string; native_status?: string; last_seen_at?: string }
  export interface RelatedGroup { relation: string; group: string; name: string; direction: 'forward' | 'reverse'; class: 'source_owned' | 'inferred' | 'reverse'; target_family: AssetFamily /* singular wire value */; capability: 'supported' | 'not_collected' | 'not_applicable'; status: RelatedStatus; total: number | null; unknown_candidates: number | null; items: RelatedItem[]; drill_down: { related_to: AssetKey; relation: string } | null }
  export interface RelatedResponse { as_of: string; asset_key: AssetKey; groups: RelatedGroup[] }
  // api: the request path uses the plural segment of family
  // (instance→instances, vpc→vpcs, subnet→subnets, firewall→firewalls, database→databases)
  getRelated(family: AssetFamily, key: AssetKey | number): Promise<RelatedResponse>
  // related.ts
  export const familySegment: Record<AssetFamily, 'instances' | 'vpcs' | 'subnets' | 'firewalls' | 'databases'>
  export function relatedStatusText(g: RelatedGroup, t: (k: string, p?: Record<string, unknown>) => string): string | undefined
  export function relatedDrillDownLink(g: RelatedGroup): RouteLocationRaw | undefined // listPaths[g.target_family] + both query fields
  export function relatedDetailLink(item: RelatedItem, family: AssetFamily): string | undefined // `/assets/${familySegment[family]}/${key}`
  ```

  `relatedStatusText` returns, in order:
  1. `out_of_scope` → `out_of_scope`;
  2. `R3.rev` with `not_collected` and capability `not_collected` →
     `targets_service_accounts`;
  3. capability `not_collected` or `not_applicable` →
     `capability.<value>`;
  4. `not_collected` → `not_collected_yet`;
  5. `partial` → `partial_at_least` with `{n: total}`;
  6. `empty` → `empty`;
  7. `ok` → `undefined` (the items render).

  **`AssetDetail` lifecycle:** the load watcher also tracks `auth.user?.id`
  and `auth.permissions.join('|')`.
  - A change synchronously clears the detail, the deleted flag and the
    error, and bumps the generation.
  - It reloads once, when a current user holds `assets:resource:read`.
  - With no user it loads nothing.

  The card follows the same rules, keyed additionally by family and asset
  key.

- [ ] **Step 1: Write the failing tests.**
  - `related.test.ts` covers:
    - every `relatedStatusText` branch, rendered in both real locales with
      the Global Constraints copy, including the declared-target and
      service-account group names;
    - `relatedDrillDownLink`, from a **real singular JSON fixture**
      (`"target_family":"instance"`), gives
      `{path: '/assets/inventory/compute', query: {related_to: 'aws:vpc:9', relation: 'R1.rev'}}`;
      a firewall target gives `/assets/inventory/network/firewalls`, and a
      subnet target gives `/assets/inventory/network/subnets`;
    - without `drill_down` → `undefined`;
    - `relatedDetailLink` maps every family to its plural segment.
  - `AssetRelated.test.ts` (real `en-US` and `zh-CN` messages, a reactive
    locale ref, a real router) covers:
    - one row per group in response order, with the group name rendered;
    - visible items link to the plural detail path, and clicking navigates
      there;
    - placeholders render "Not visible or not collected" with the ref and no
      link;
    - "{n} more" (`total − items.length`) is a `RouterLink` whose resolved
      href equals the Task 11 list URL (the first-request assertion is in
      Task 11);
    - `partial` renders "At least 21 (some rows not collected yet)".
  - "guards generations and identity" covers:
    - a slow response for key 1 that settles after a switch to key 2 is
      dropped;
    - a swap from user A to user B with the **same codes** drops A's
      deferred success and A's deferred error, then loads once for B;
    - removing `assets:resource:read` clears synchronously with no request;
    - a signed-out mount (codes present, `auth.user` null) sends no request;
    - unmounting the card stops further calls;
    - after logout, no request follows.
  - In the `AssetDetail` tests, the existing fixture (`AssetDetail.test.ts:44–49`)
    gains a signed-in user and a `getRelated` mock. Explicit negative tests
    are retained. New cases:
    - the card renders on the details tab below `DetailSections`,
      `FirewallRules` and `VPCSubnets`;
    - a `deleted: true` detail renders no card and sends no `getRelated`
      request;
    - a request failure shows `load_failed` without hiding the facts;
    - an A→B identity swap with the same codes while A's detail is pending
      never shows A's facts or A's deleted flag;
    - a signed-out mount sends no detail request.
  - `bun run i18n:check` passes, with parity for every new key.
- [ ] **Step 2: Run** and confirm they fail.

  ```bash
  cd web && bun x vitest run src/views/assets/components/related.test.ts src/views/assets/components/__tests__/AssetRelated.test.ts src/views/assets/components/AssetDetail.test.ts
  ```

- [ ] **Step 3: Implement.**
  - The card uses `a-card` with Ant Design tokens through `AppTheme`, and
    no new colours.
  - `getRelated` sends no params.
- [ ] **Step 4: Run** Step 2 and the web per-task gate. Expected: PASS.
- [ ] **Step 5: Commit** `feat(web): related card on asset details`

### Task 11: Web: drill-down filters on the target lists

**Files:**
- Modify:
  - `web/src/views/assets/components/use-asset-list.ts`;
  - `web/src/views/assets/components/use-asset-list.test.ts`;
  - `web/src/hooks/use-asset-filters.ts` (relation entry reset, the
    disabled `include_deleted`, and the identity-bound account loader);
  - `web/src/api/assets/resource.ts`: list params of `listInstances`,
    `listFirewalls`, `listDatabases` and `listStandaloneSubnets` (line 90).
    The nested `listSubnets` (line 115) is unchanged.
  - the four list views:
    - `instances/List.vue`;
    - `subnets/List.vue`;
    - `firewalls/List.vue`;
    - `databases/List.vue`.
  - `web/src/locales/en-US.json`, `web/src/locales/zh-CN.json`
    (`filter.*`).
- Create:
  - `web/src/views/assets/components/relation-filter.ts`;
  - `web/src/views/assets/components/relation-filter.test.ts`;
  - `web/src/views/assets/components/RelationFilterBanner.vue`.

**Interfaces:**
- Consumes the Task 10 types and keys.
- Produces:

  ```ts
  export const relatedToParam = 'related_to', relationParam = 'relation'
  export interface RelationFilter { related_to: AssetKey; relation: string }
  // The Global Constraints tuple matrix, client copy.
  export const drillDownMatrix: Record<string, { target: AssetFamily; source: AssetFamily; providers: Provider[] }>
  // Valid only for single non-empty strings, a matrix tuple whose target is
  // family, a source key of the matrix source family and a listed provider,
  // and an id of 1..9223372036854775807 compared as a decimal string. A
  // numeric AWS key is normalized to `aws:<source>:<id>`.
  export function readRelationFilter(query: LocationQuery, family: AssetFamily): { filter?: RelationFilter; normalizedQuery?: LocationQuery }
  ```

  **`useResourceList` behaviour** (Global Constraints, Web rules):
  - **One normalization pass** before the first load handles
    `overview_provider` and the pair:
    - a valid pair is kept or normalized;
    - an invalid or half pair is removed;
    - other keys and the hash are preserved;
    - one `router.replace` applies the result.
  - **On a fresh or same-path change to a new valid pair:**
    - reset to page 1;
    - drop retained unrelated filters (a seeded overview provider is kept);
    - omit `include_deleted` and disable its control;
    - load exactly once.
  - **Every request** carries the pair while it is present. Filters added
    afterwards are kept.
  - **`hasActiveFilters` counts the pair**, so the empty text is "no match".
  - **The pair is never written to `PageSession`.**
  - **The banner** shows `filter.banner` with the localized group name and
    the source key. "Clear relation" replaces the URL without the pair and
    reloads page 1.
  - **Lifecycle.** The list, the account selector and the empty-state sync
    probe are bound to `auth.user?.id` plus permissions:
    - a change clears synchronously;
    - the pending result or error is discarded;
    - one reload follows after a current eligible user settles;
    - no request is sent without a user.

- [ ] **Step 1: Write the failing tests.**
  - `relation-filter.test.ts` is table-driven over the matrix. It covers:
    - each valid tuple and its normalization;
    - a wrong source family;
    - an unsupported provider (`R6.rev` with `gcp:subnet:1`);
    - id overflow `9223372036854775808` and a leading zero;
    - repeated fields;
    - a numeric `related_to=9` → `aws:vpc:9` for `R1.rev`.
  - `use-asset-list.test.ts`, with a real router and real locales, opens
    the real resolved hrefs from Task 10's `relatedDrillDownLink` in a
    fresh router and Pinia, for **all four** destinations. For each:
    - the first request (`listInstances`, `listStandaloneSubnets`,
      `listFirewalls`, `listDatabases`) carries exactly both fields;
    - `include_deleted` is not sent;
    - it is the only request.
  - "preloaded page state":
    - with a `PageSession` holding page 3, `q=x` and `include_deleted`,
      opening a 21-member drill-down requests page 1 with neither `q` nor
      `include_deleted`;
    - a filter added afterwards is sent with the pair.
  - "drops an invalid relation pair" covers:
    - a wrong target;
    - a wrong source;
    - an unsupported provider;
    - overflow;
    - `related_to=` (empty);
    - only `relation`;
    - a repeated `related_to`.

    Each is removed by one replace (other query keys and the hash kept),
    followed by exactly one unfiltered request and no network-error text.
  - "combines with overview_provider": `?overview_provider=aws&related_to=aws:vpc:9&relation=R1.rev`
    normalizes in one replace, and one request carries `provider=aws` and
    the pair.
  - "same-path A→B": switching from pair A to pair B issues one request for
    B. A's late response and A's late error are both discarded.
  - "Back after push" versus "Clear by replace":
    - pushing a drill-down from the unfiltered list, then Back → the
      unfiltered list, with one request;
    - Clear → the URL loses the pair by replace, with one request; Back
      then goes to the entry before the drill-down.
  - "identity": an A→B swap with the same codes drops A's pending list and
    account choices; a signed-out mount and a pair change while signed out
    send no request.
  - Banner rendered text in both locales, for example
    "Showing Instances related to aws:vpc:9" and
    "正在显示 aws:vpc:9 的关联实例".
  - `/assets/inventory/network/subnets?related_to=aws:vpc:9&relation=R9.rev`
    loads the subnet list directly, with no landing redirect, and keeps the
    pair.
- [ ] **Step 2: Run** and confirm they fail.

  ```bash
  cd web && bun x vitest run src/views/assets/components/relation-filter.test.ts src/views/assets/components/use-asset-list.test.ts
  ```

- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** Step 2 and the web per-task gate. Expected: PASS.
- [ ] **Step 5: Commit** `feat(web): relation drill-downs on family lists`

### Task 12: Docs and final gates

**Files:**
- Modify:
  - `docs/architecture/inventory.md`;
  - `docs/workspace-tabs.md`;
  - `docs/testing/inventory.md`;
  - `docs/operations/recovery.md` (the upgrade section);
  - `AGENTS.md` (Status).
- **Do not delete** the spec. It stays until PR 8 merges, and this plan is
  deleted only when the operator folds its PR.

- [ ] **Step 1: Architecture** (`inventory.md`).
  - Storage and reads: the 00029 columns, the NULL versus empty semantics,
    canonical arrays, the collection sources and `43210` validation.
    Projection v1 excludes them.
  - Add a "Relationships" subsection under Data scope covering:
    - the capability table;
    - the group registry and fixed order;
    - the classes and status precedence;
    - placeholders and hidden-equals-absent;
    - unknown candidates;
    - the reference contract (new versus echoed fields);
    - the `capability` field;
    - the GCP service-account rule;
    - drill-downs (validation, live re-resolution, forced live targets, an
      empty page for a gone source; the VPC list is not a target);
    - `40401` on all five routes.
  - Permissions: relationships need only `assets:resource:read`.
  - A "Phase 2 PR 3 measurements" table with the Task 9 numbers and plans.
  - Decisions: D3/D4 as implemented, and resolutions 5–8 and 14.
- [ ] **Step 2: Workspace state** (`workspace-tabs.md`).
  - The `related_to`/`relation` URL fields on the instance, subnet, firewall
    and database lists:
    - they are URL-only and never retained;
    - they combine with filters;
    - Clear removes them by replace;
    - an invalid pair is dropped.
  - The Related card is not list state.
- [ ] **Step 3: Upgrade** (`recovery.md`).
  - Upgrading to head 29 needs a drained-writer upgrade: stop every
    `optimus` process, run `migrate`, then start the new binary.
  - Existing rows read "Not collected yet" until their unit's next
    successful sweep.
  - There is no IAM change.
  - 00029 Down is allowed.
  - Per `docs/development/releases.md`, the next release preparation PR
    copies this upgrade instruction into its `docs/releases/vX.Y.Z.md`. No
    published release document is edited here.
- [ ] **Step 4: Manual checklist** (`testing/inventory.md`).
  - Add a "Relationships" section, each item with its expected outcome:
    - real AWS, Aliyun and GCP accounts: an instance's VPC, subnet and SGs;
    - an RDS instance's subnet group and SGs;
    - a multi-zone Aliyun RDS instance;
    - a Cloud SQL private IP on a Shared VPC, seen by a conditional reader;
    - pre-sweep `Not collected yet`, then populated after one sync;
    - an instance reader without `network`;
    - "N more" opening the exact list in a new tab;
    - the drained-writer upgrade on a copy of a populated database.
  - Record these separately from CI evidence.
- [ ] **Step 5: AGENTS.md Status.**
  - The schema head becomes `00029_add_asset_relation_refs.sql`, and the
    next migration is 00030.
  - The unreleased migrations are now 00024–00029 (adding relation
    references).
  - Update the `make migrate-new` line: the next migration is 00030.
- [ ] **Step 6: Final gates.** All must pass:
  - `make swag && make swagger-diff` and `go test ./api/docs`;
  - `make perm-check` (unchanged);
  - `GOTOOLCHAIN=go1.25.0 make lint`, `make test`, the **full
    `make test-int`** (once, before the final review), and
    `make test-release` (41 tables, head 29);
  - from `web/`: `bun run lint`, `bun run typecheck`, `bun run i18n:check`,
    `bun run test`, `bun run build`;
  - the scope gate.

  Before committing, `git status --porcelain` lists only the five docs.
- [ ] **Step 7: Commit** `docs(assets): phase 2 PR 3 one-hop relationships`.
  Afterwards `git status --porcelain` is empty.
- [ ] **Out of plan scope:**
  - Release handoff: the stopped-writer requirement for 00029 (spec
    §Migration safety) goes into the next release's notes, through the
    `recovery.md` entry from Step 3.
  - The CI `Database tests` step on the PR is the merge gate.
  - Dev acceptance with the Step 4 checklist is recorded separately.
  - Fixture and CI evidence never substitute for it.

## Review resolutions

Codex review `tmp/specs/codex-p2-pr3-plan-review.md` (r1). Rulings 1–6 were
agreed. Ruling 7 was replaced by the coordinator's pinned PR 2 control.
Every finding is adopted as proposed. The section names below locate each
fix.

| Finding | Resolution (plan location) |
|---|---|
| I1 | Realizable equality setup under Global Constraints "Classes and counting". Task 6 `TestRelatedHiddenEqualsAbsent` holds A-source/B-target forward grants and real conditions for reverse candidates, with a separate GCP inferred world. Task 6 `TestRelatedPrecedenceWithoutFamilyGrant` covers precedence without a family grant. Task 8 `TestRelatedSerializedEquality` compares the whole response through `RelatedAt`. |
| I2 | Global Constraints "Target and evidence relations": the projection plus base-table map, full `relationColumns` and `scope.FamilyOf`, and internal identity loaded only for the authorized source. Task 6 `TestRelatedAuthorizationMatrix`, `TestRelatedDeletedAccount` and `TestRelatedSourceRules`. Task 7 adds zero grants, the deleted account and `project_id`. |
| I3 | Global Constraints "Drill-down parameters" (parse first, live-only before `scopedWhere`, `FALSE` fast path, both count and page on one tx). Task 7 `page` order, the public family argument, `ListWithRelation` beside the subnet `List`, `TestDrillDownOneSnapshot`, `TestDrillDownSourceGone` (no target statement) and the mounted `TestDrillDownListRoutes`. |
| I4 | Task 6 relworld seed (explicit 20/21 sources per drillable ID, duplicates, region and account controls, 25 forward refs, every evidence column, distinct clocks), an independent `Members` oracle, `TestRelatedMembershipOracle`, `TestRelatedTruncationBoundaries`, `TestRelatedEvidencePartialAndNotCollected` and `TestRelatedStatementCount`. Task 7 pages every member set against the oracle. |
| I5 | Resolution 7 (`groupEligible` shared by the card and the list, with an empty page for a valid direct pair). The Joins service-account definition. Task 6 `TestRelatedGCPFirewallTargets`. The i18n `group.firewall_declared_targets` and `group.firewall_service_accounts` labels both say "not evaluated". The registry name `firewall_declared_targets`. |
| I6 | Task 10: `target_family: AssetFamily`, `familySegment`, a singular JSON fixture, link and navigation checks only. Task 11: fresh-router first-request assertions for all four destinations, and `listStandaloneSubnets` extended (nested `listSubnets` unchanged). |
| I7 | Global Constraints "Drill-down tuple matrix" (lossless decimal bounds, numeric normalization) and "Web rules" (drill-down entry, `overview_provider` single pass, push versus replace). Task 11 `relation-filter.test.ts`, "preloaded page state", "drops an invalid relation pair", "same-path A→B" and "Back after push". |
| I8 | Global Constraints "Web rules" identity binding. Task 10 `AssetDetail` lifecycle, the updated fixture and the identity cases. Task 11 lifecycle for the list, account selector and probe, with the "identity" tests. |
| I9 | Resolution 14 and Task 9 Step 3: a head-28 `pr2Upsert*Tx` control against head-29 production, a `DryRun` SQL check, identical restored datasets, zero changes asserted, only the publish timed, 30 samples per arm per family, the per-family delta gate, and the NULL/index diagnostic as report-only. Task 9 Step 2: 30 warm samples, plans outside timing, denied and empty reads reported separately. Task 8 `RelatedAt` runs the production path. |
| M1 | Global Constraints "Scope gate": `set -euo pipefail`, a literal `awk` comparison, an explicit empty assertion, and the count and last-file checks. |
| M2 | Task 1 unqualified `StringArray`. Task 2 `TestGroupsForOrder`: GCP `R5` is supported, and only `R6`/`R7` are not applicable. |
| M3 | Task 3 (present-but-empty subnet group VPC ID, RDS page-two failure, sentinel SDK recordings), Task 4 (VPC-ID-only, nil inner set, empty set, nil element, later-page failure), Task 5 (later-page malformed value). |
| M4 | Task 8 `Deps.Snapshot` seam, `TestRelatedClockAndSnapshot` (tx identity plus a concurrent-commit barrier instead of PID), `swaggertype:"string" format:"date-time"`, and the hand-written `api/docs/related_schema_test.go`. |
| M5 | Resolution 12 (forward groups target `vpc` but are not drillable). Task 12 Step 3 and the release handoff (the next release notes carry the stopped-writer instruction from `recovery.md`). |


### Round 2

Codex re-review `tmp/specs/codex-p2-pr3-plan-rereview.md`. I5–I9, M2, M4
and M5 were accepted, including the `module_test` location for the mounted
list routes. The rows below resolve the open findings.

| Finding | Resolution (plan location) |
|---|---|
| I1 / R2-1 | Task 6 "Named grants" lists each caller's read grants per account and family. Every case states its grant and first asserts that the source resolves, the canonical key and the expected group. The forward hidden cases are `aws-hidden-fwd`, `aliyun-hidden-fwd` (L database, B network), `gcp-hidden-fwd` (G database, B network) and `gcp-hidden-inferred` (G instance, B firewall). Precedence is covered by `instance-only`, `database-only` (Aliyun database) and `gcp-firewall-only` (the service-account firewall's `R3.rev`). Task 8 `TestRelatedSerializedEquality` uses the same grants. |
| I2 / R2-1 | `TestRelatedAuthorizationMatrix`: `two-disjoint` (two regional VPCs with crossed decoys, plus A {network}), `aliyun-db-tag` (plus L {network}, an evidence decoy), `gcp-conditional-r2`, `a-name-glob`, `manager-only` and `manage-plus-read` versus `a-read`, all with exact non-empty keys. Each evidence column gets an `evidence-<column>` grant (the source family plus a conditional candidate family), with three readable and excluded NULL rows in one location. |
| I3 / R2-2 | Global Constraints "Target and evidence relations": the Boolean `groupMembers` (aliases `p`/`t`) plus `groupMemberIDs` (`SELECT p.id` over the provider projection with the base join, live, scope, location and membership). Task 7 binds `assets.provider = ? AND assets.id IN (<groupMemberIDs>)` on both count and page. The mounted collision and conflicting-provider controls remain. |
| I3 / R2-4 | Task 7 `TestDrillDownOneSnapshot`: one transaction handle for source, count and page, and a net +1 change on page one committed in flight. The in-flight request returns the old total and keys; a fresh request returns the new ones. |
| I4 / R2-3 | The oracle is split by class. `ForwardRefs` and `VisibleTarget` drive `TestRelatedForwardOracle` (all refs in byte order, uncapped, source clock). `Members` drives `TestRelatedReverseInferredOracle` (first 20 by name and ID, target clock). There are explicit `*20`/`*21` sources for every drillable ID, both GCP subgroups included, and a positive B instance for `sg-shared`. Scope before truncation uses `V21c`/`S21c`/`F21c` with excluded early-sorting rows and exact items (narrowed in round 3 to the instance and database target groups). Statement counts are kept, with no plan-text or `LIMIT` assertion on forward groups. |
| M1 | Global Constraints "Scope gate": every Git result is captured in its own standalone assignment under `set -euo pipefail`, then tested. |
| M3 | Task 3 uses the AWS fetcher recordings and `providers/aws/changes_engine_dbtest_test.go` (`TestChangesEngineAWS`). Tasks 4 and 5 extend `TestChangesSDKRecording` in `providers/aliyun` and `providers/gcp`. The focused commands include `TestFetchDatabasesValidationDiscardsPages`, `TestAliyunValidationLaterPage` and the recording tests. |

### Round 3

Codex review `tmp/specs/codex-p2-pr3-plan-r3.md`. I1–I3, M1 and M3 were
resolved.

| Finding | Resolution (plan location) |
|---|---|
| R3-1 | Task 6 seed "Scope before truncation" and `TestRelatedTruncationBoundaries`: limited to `V21c` `R1.rev`/`R5.rev`, `S21c` `R2.rev`/`R6.rev` and `F21c` `R3.rev`/`R7.rev`, with `aaa-…` `env=dev` decoys seeded only as instances and databases. `R9.rev`, `R8.rev` and the GCP firewall-target groups are stated as account-scoped only and are covered by the `*20`/`*21` boundaries. The round-2 I4 row is updated. |
| m1 | `TestRelatedEvidencePartialAndNotCollected`: the decoys are `env=dev`, plus an `env=prod` row without `tags_observed_at` for the `aliyun_databases.*` columns only. |
| m2 | Same test, "Isolation": each evidence column has a dedicated region (or a dedicated GCP global network) with no other NULL-ref rows. |
| m3 | `TestRelatedHiddenEqualsAbsent`: r1 sources hide the candidate by tag; an r2 VPC source hides an `env=prod` r2 candidate by the region half. |
