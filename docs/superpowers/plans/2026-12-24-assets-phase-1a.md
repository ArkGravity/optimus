# Assets Phase 1A Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: use superpowers:subagent-driven-development
> (recommended) or superpowers:executing-plans to implement this plan task by task.
> Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Honest snapshot: per-unit sync health from `assets_sync_runs`, a
cross-family search page, and tag evidence (`tags_observed_at`, capability
matrix, explicit tag operators), including Aliyun RDS tag collection.

**Architecture:** One migration (00026) adds a nullable `tags_observed_at` to 12
tables; collectors pass an in-memory `TagsObserved` flag to publishers. A static
capability table (`resource/tagcap.go`) drives row `tag_status` and the scope
tag-branch derivation. Search is a static narrow `UNION ALL` in
`query/search.go` behind a new `assets/search` module, one paged request per
family, sharing `scopedWhere`, the transaction options and the identity-trimming
helper. Sync health is computed on read in `sync/runs`. No new tables,
permission codes, menus or seed changes.

**Tech Stack:** Go 1.25, Gin, GORM, PostgreSQL 17, Goose, Aliyun RDS SDK
v17.0.2; Vue 3, Ant Design Vue, Bun, Vitest.

**Spec:** `docs/superpowers/specs/2026-12-24-assets-phase-1a-design.md`
(binding; "spec §X" below refers to its sections).

---

## Global Constraints

Paths are relative to `internal/modules/assets/` unless rooted.

- Migration `migrations/00026_add_tags_observed_at.sql` is the only migration:
  `tags_observed_at TIMESTAMPTZ NULL`, no default, no backfill, no index, on
  `aws_{instances,vpcs,subnets,security_groups,databases}`,
  `aliyun_{instances,vpcs,vswitches,security_groups,databases}`,
  `gcp_{instances,databases}`. Down drops them. `gcp_{networks,subnets,firewalls}`
  get no column; projections emit `NULL::timestamptz`. Table count stays 39
  (38 business + `goose_db_version`); Goose head becomes 26.
- `TagsObserved` is in-memory only; publishers write `tags_observed_at` = the
  publish's `last_seen_at` when true, `NULL` when false, on insert, conflict
  update and reactivation. `updated_at` is never evidence.
- Capability (public family): aws all `supported`; aliyun all `supported`,
  database also `RequiresEvidence`; gcp instance/database `supported`,
  vpc/subnet/firewall `not_applicable`. Row `tag_status`: capability if not
  `supported`, else `observed` when `tags_observed_at` set, else `unknown`.
- Grant tag branch for `RequiresEvidence` pairs adds
  `(provider <> 'aliyun' OR tags_observed_at IS NOT NULL)`; AWS, GCP, Aliyun ECS
  branches unchanged. `scope.Columns.TagsObservedAt`, default `tags_observed_at`.
- `tag_op`: absent (legacy, unchanged) | `exists` (value empty) | `equals`
  (value non-empty after trim) | `empty` (`tags_observed_at IS NOT NULL AND tags
  @> {k:""}`, value empty) | `missing` (`tags_observed_at IS NOT NULL AND NOT
  jsonb_exists(tags,k)`, value empty). `tag_op`/`tag_value` require `tag_key`;
  unknown op → `apperr.CodeValidation`, key `common.validation`. Nested
  `GET /vpcs/:asset_key/subnets` rejects any of `tag_key|tag_op|tag_value`.
- Aliyun RDS: `ListTagResources` (`RegionId`, `ResourceType=INSTANCE`,
  `ResourceId` batches ≤ 50, `NextToken` with a page bound); empty ID list → no
  call; malformed/missing `TagResources`/foreign ID/repeated token → `43210`;
  any batch `43202` → whole unit `tags={}`, `TagsObserved=false`, one
  `SafeWarning{Code, NativeCode, Site}`; other errors fail the unit. Log
  `assets.sync.unit.tags_unavailable` ("tag read denied") once per warning with
  `run_id`, only after the publish commits. New RAM action `rds:ListTagResources`.
- Sync health `GET /api/v1/assets/sync-health`, behind `assets:sync:read` then
  `assets:resource:read`; scope `WholeAccountReadPredicate("a.id")`; params
  `account_id, provider, resource_type (no planning), state, page, size ≤ 200`;
  states `ok|empty|failed|running|interrupted` with bound `assets.sync_timeout`
  + 5 min on `transaction_timestamp()`; planning states
  `planned|failed|running|interrupted`; response `{items, total, planning}`;
  `REPEATABLE READ` read-only transaction; order account name, account id,
  resource_type, location_type, location.
- Search `GET /api/v1/assets/search` (`assets:resource:read`): `family` required
  (`instance|vpc|subnet|firewall|database`), `q` (trim, ≤ 128 runes), `q_mode`
  (`auto` default | `text`), `ip`, `cidr`, tag trio, `provider`, `account_id`,
  `project_id`, `region`, `page` (1), `size` (default 10, max 50). Echo `match`
  ∈ `text|ip|cidr|asset_key|tag_pair|filters`. LIKE escaping in Go: `\`→`\\`,
  `%`→`\%`, `_`→`\_`, SQL `ESCAPE '\'`. No `include_deleted`.
- `can_view_sync_history` only on the full account summary (= whole-account
  read); the limited row keeps exactly six fields.
- No new error codes, permission codes, menus, seed or `menu-contract.json`
  changes; `make perm-check` unchanged. zh-CN/en-US parity. Code comments in
  English. Conventional commit messages; commit only with operator authorization.
- Test commands (Makefile exports `TMPDIR`/`GOCACHE` under `tmp/`; when calling
  `go test` directly prefix `TMPDIR=$PWD/tmp/work GOCACHE=$PWD/tmp/go-cache`):
  unit `go test -race -count=1 <pkg> -run <re>`; dbtest
  `DOCKER_HOST=unix:///Users/logic/.colima/default/docker.sock go test -tags dbtest -race -count=1 <pkg> -run <re>`.
- Identity trimming: the security branch adds a helper in `query` (today
  `hideAccountIdentity` over `[]projectionRow`, using
  `scope.Grants.ReadsAccountDetail`). Task 6 reuses whatever helper exists on
  main at implementation time; behaviour: blank `project_id` (and AWS
  `owner_id`) for rows whose account the caller cannot read in detail.

## Review Focus

1. Evidence never inferred: no backfill, no `updated_at`, NULL written on degrade, untouched on failed units.
2. Grants: only Aliyun databases gain the evidence clause; no merged grants, no `TRUE` fallback, no SQL on `FALSE`.
3. Search: every user value bound, `commonWhere` never sees `facts`, `project_id` trimmed and filter-guarded like family lists.
4. Health/planning: whole-account read only, both codes, current `scope_revision`, `skipped` and `planning` excluded from units.
5. UI: only user choices in URL, out-of-scope groups never requested, stale responses dropped, limited account row unchanged.

---

## Task 1: Migration 00026 and head 25 → 26 (spec ①, schema half)

**Files:**
- Create: `migrations/00026_add_tags_observed_at.sql`, `cmd/optimus/migrate_tags_observed_test.go`
- Modify: `scripts/release/smoke.py:207-208`, `scripts/release/test_release.py:260-261`,
  `cmd/optimus/migrate_multicloud_acceptance_test.go:83,149,249`,
  `cmd/optimus/migrate_multicloud_test.go:106-112,138-169,168`, `AGENTS.md` (Status: head 00026, next 00027),
  `internal/models/*` (12 models gain `TagsObservedAt *time.Time \`gorm:"column:tags_observed_at"\``)

**Interfaces:** Produces column `tags_observed_at TIMESTAMPTZ NULL` on 12 tables; Go field `TagsObservedAt *time.Time` on `models.AWSInstance, AWSVPC, AWSSubnet, AWSSecurityGroup, AWSDatabase, AliyunInstance, AliyunVPC, AliyunVSwitch, AliyunSecurityGroup, AliyunDatabase, GCPInstance, GCPDatabase`.

- [ ] Failing test `TestMigrateTagsObservedAtUpDown` (dbtest): migrate to 25, insert one live and one soft-deleted row in each of the 12 target and 3 non-applicable tables; `up` to 26 → each target has `tags_observed_at` (`data_type='timestamp with time zone'`, `is_nullable='YES'`, `column_default IS NULL`), all values NULL, no index on it; the 3 GCP tables have no such column; `down` to 25 → column gone in all 12, row JSON equal to pre-up. Update `migrate_multicloud_test.go` v16 comparison: after `up` drop only key `tags_observed_at` before comparing and assert it exists and is NULL; after `down` compare full row. Head assertions `25`→`26`.
- [ ] Run `DOCKER_HOST=… go test -tags dbtest -race -count=1 ./cmd/optimus -run 'TestMigrate(TagsObservedAt|Multicloud)'` → fails (no migration / head 25).
- [ ] Implement 00026 (`-- +goose Up` 12 `ALTER TABLE … ADD COLUMN tags_observed_at TIMESTAMPTZ NULL;`, Down 12 `DROP COLUMN`), model fields, head 26 in `smoke.py` (check and message), `test_release.py`, acceptance tests; table count stays 39.
- [ ] Run same command plus `make test-release` → pass.
- [ ] Commit `feat(assets): add tags_observed_at evidence column (00026)`.

## Task 2: TagsObserved through all 12 upserts (spec ①, write half)

**Files:**
- Modify: `sync/sweep.go:174-200` (conflict clauses), `sync/security_group_sweep.go:39`,
  `providers/aliyun/persist.go:57,122,127,177,224`, `providers/gcp/persist.go:58,190`,
  inline-tag collectors in `sync/{ec2,rds,vpc,security_group}_fetcher.go`, `providers/aliyun/{instances,network,firewalls,databases}.go`, `providers/gcp/{instances,databases}.go`
- Test: `sync/tags_observed_dbtest_test.go`, `providers/aliyun/persist_test.go`, `providers/gcp/persist_test.go`

**Interfaces:**
- Consumes Task 1 model field `TagsObservedAt`.
- Produces in-memory flag on each of the 12 models: `TagsObserved bool \`gorm:"-" json:"-"\`` (or an equivalent wrapper; must not persist). Publisher rule: `row.TagsObservedAt = &sweepStart` iff `row.TagsObserved`, else `nil`; every `clause.OnConflict.DoUpdates` gains `"tags_observed_at"`; reactivation path sets it the same way.

- [ ] Failing tests (dbtest) `TestPublishTagsObservedInsertConflictReactivate` per publisher family: insert with `TagsObserved=true` → `tags_observed_at = sweepStart`; second publish `TagsObserved=false` → NULL; soft-deleted row reactivated with true → set and `deleted_at IS NULL`; `TestFailedUnitKeepsTagsObservedAt`: publish closure returns error → previous timestamp unchanged; unvisited/soft-deleted rows keep value. Unit `TestTagsObservedNotPersisted`: GORM schema parse of each model has no `tags_observed` field; round-trip load sets `TagsObserved=false`. Inline collector tests assert `TagsObserved=true` for EC2, AWS RDS `TagList`, AWS VPC/subnet/SG, ECS, Aliyun VPC/vSwitch/SG, GCP instance labels, Cloud SQL `userLabels`; Aliyun database stays false until Task 4.
- [ ] Run `DOCKER_HOST=… go test -tags dbtest -race -count=1 ./internal/modules/assets/sync/... ./internal/modules/assets/providers/... -run 'TagsObserved'` → fails (column never written).
- [ ] Implement flag, publisher assignment, `DoUpdates` additions at the listed lines.
- [ ] Run same command and `make test` → pass.
- [ ] Commit `feat(assets): record tag observation time on publish`.

## Task 3: Capability table, projection column and grant derivation (spec ②, scope half)

**Files:**
- Create: `resource/tagcap.go`, `resource/tagcap_test.go`
- Modify: `scope/grants.go:29-36,127-132,207-229`, `query/repo.go` (scan struct, `projection()`, `Base`), `query/{vpcs,subnets,firewalls}.go` (GCP sources emit `NULL::timestamptz`)
- Test: `scope/grants_test.go:81-89`, `scope/resolve_dbtest_test.go:237-269`, `query/scope_dbtest_test.go`

**Interfaces:**
```go
// resource/tagcap.go
type TagCapability string
const (TagSupported TagCapability = "supported"; TagNotCollected = "not_collected"; TagNotApplicable = "not_applicable")
type TagStatus string // "observed" | "unknown" | capability value
func Capability(provider, publicFamily string) TagCapability
func RequiresEvidence(provider, publicFamily string) bool
func RowTagStatus(provider, publicFamily string, observedAt *time.Time) TagStatus
// scope/grants.go
type Columns struct{ Account, Region, Name, Tags, Provider, TagsObservedAt string }
var DefaultColumns = Columns{"cloud_account_id", "region", "name", "tags", "provider", "tags_observed_at"}
// query.Base gains
TagsObservedAt *time.Time `json:"tags_observed_at"`; TagStatus string `json:"tag_status"`
```
Builder decides import direction (spec "Left to the builder"); if `scope` cannot import `resource`, pass derived `tagless`/`evidence` lists from a small table in `scope` kept in sync by `TestScopeTagListsMatchCapability`.

- [ ] Failing tests: `TestCapabilityMatrix` (15 cells exactly as Global Constraints; unknown provider → `not_applicable`); `TestRowTagStatus` (gcp vpc → `not_applicable`; aws instance nil → `unknown`, set → `observed`); grants unit: Aliyun database tag branch SQL contains `(provider <> 'aliyun' OR tags_observed_at IS NOT NULL)`, GCP vpc/subnet/firewall tag branch excludes gcp, AWS/Aliyun-ECS branch unchanged byte-for-byte; replace `grants_test.go:81-89` Aliyun-db exclusion. Dbtest (`resolve_dbtest_test.go:237-269` rewritten, plus `TestTagGrantEvidenceAliyunDatabase`): Aliyun db row with matching tags and NULL time never matches; with time set matches; AWS/GCP/ECS rows with NULL time still match; `Repo.Count` equals list `total` for the same grant.
- [ ] Run `go test -race -count=1 ./internal/modules/assets/resource/ ./internal/modules/assets/scope/ -run 'Capability|RowTagStatus|Grant'` and dbtest `./internal/modules/assets/scope/ ./internal/modules/assets/query/ -run 'Evidence|Resolve'` → fail.
- [ ] Implement `tagcap.go`; replace `taglessProviders` with derivation; evidence clause referencing `c.TagsObservedAt` (empty column → branch fails closed); `projection()` emits `r.tags_observed_at` (or `NULL::timestamptz` for the 3 GCP sources) for lists, `find` and `Count`; `base()` fills `TagsObservedAt` and `TagStatus`.
- [ ] Run both commands and `make test` → pass.
- [ ] Commit `feat(assets): derive tag grant coverage from capability table`.

## Task 4: Aliyun RDS ListTagResources and safe warnings (spec ②, collection half)

**Files:**
- Modify: `providers/aliyun/databases.go` (after ID list, `:58-100`), `providers/aliyun/provider.go:77-85`, `sync/contracts.go:36-40`, `sync/scoped_engine.go:118-140`, `errs/diagnosis.go` (reuse only)
- Test: `providers/aliyun/databases_test.go:26-48` (+ new cases), `sync/scoped_engine_test.go`, `providers/aliyun/tags_dbtest_test.go`

**Interfaces:**
```go
// sync/contracts.go
type SafeWarning struct{ Code, NativeCode, Site string }
type Snapshot struct { Complete bool; Publish func(context.Context, *gorm.DB) (Stats, error); Warnings []SafeWarning }
// providers/aliyun/databases.go
func (p *Provider) databaseTags(ctx context.Context, key *credentials.CloudKey, region string, ids []string) (map[string]map[string]string, *sync.SafeWarning, error)
const rdsTagBatch = 50 // ResourceId batch size
```
Page bound and `site` labels are builder's choice (payload-free constants).

- [ ] Failing SDK-fixture tests: `TestDatabaseTagsBatchesOf50` (120 IDs → 3 calls with 50/50/20 IDs, `ResourceType=INSTANCE`, `RegionId` set); `TestDatabaseTagsFollowsNextToken`; `TestDatabaseTagsEmptyIDsNoCall` (0 HTTP calls); `TestDatabaseTagsMalformed` (missing `TagResources`, foreign `ResourceId`, repeated token, malformed entry → `43210`); `TestDatabaseTagsDeniedDegradesUnit` (batch 2 → 403 mapped `43202` → every row `Tags={}`, `TagsObserved=false`, one warning `Code="43202"`); throttle → unit error, no snapshot. Update `databases_test.go:26-48` for tags and `TagsObserved=true`. Engine tests: warning logged once with the unit's `run_id` after commit; publish rollback → no `tags_unavailable` log; log record contains no tag keys/values or body. Dbtest `TestAliyunRDSTagsAcrossSyncs` through real Fetch → Publish: tagged success (time T1) → batch-2 denied (all rows `{}`+NULL, no first-batch tag leak, T1 overwritten) → empty success (time set; row equals degraded row except `tags_observed_at`) → throttled (no publish, no prune, values unchanged).
- [ ] Run `go test -race -count=1 ./internal/modules/assets/providers/aliyun/ ./internal/modules/assets/sync/ -run 'DatabaseTags|Warning'` and dbtest `-run TestAliyunRDSTagsAcrossSyncs` → fail.
- [ ] Implement `databaseTags`, merge into rows, `Snapshot.Warnings`; in `runUnit` log `assets.sync.unit.tags_unavailable` (message "tag read denied", fields `run_id, code, native_code, site`) only after the publish transaction commits. Docs `docs/testing/inventory.md` RAM list gains `rds:ListTagResources` (replacing `:169` wording).
- [ ] Run both commands and `make test` → pass.
- [ ] Commit `feat(assets): collect Aliyun RDS tags with degrade-on-deny`.

## Task 5: Tag operators and tag status in responses (spec ③)

**Files:**
- Modify: `query/repo.go` (`Filter.TagOp`, `Validate`, `commonWhere` tag block), `instance/{dto,service,repo}.go`, `database/{dto,service}.go`, `vpc/{dto,service}.go` (`:34-35,150-165`), `firewall/{dto,service}.go`, `securitygroup/dto.go`, handler Swagger `@Param tag_op`
- Modify web: `web/src/types/assets.ts`, `web/src/api/assets/resource.ts:34-35`, `web/src/hooks/use-asset-filters.ts:12-13`, `web/src/views/assets/components/AssetFilters.vue:108`, list tag cells, `web/src/locales/{zh-CN,en-US}` (`assets.tags.status.*`, `assets.tags.op.*`)
- Test: `query/tag_filter_dbtest_test.go`, `query/repo_test.go`, `vpc/service_test.go`, `AssetFilters.test.ts`

**Interfaces:**
```go
type Filter struct { /* … */ TagKey, TagOp, TagValue string } // TagOp ∈ "", "exists", "equals", "empty", "missing"
// each family ListQuery gains: TagOp string `form:"tag_op"`
```
```ts
export type TagOp = 'exists' | 'equals' | 'empty' | 'missing'
export type TagStatus = 'observed' | 'unknown' | 'not_collected' | 'not_applicable'
// Base row type gains: tags_observed_at: string | null; tag_status: TagStatus
```

- [ ] Failing tests: `TestFilterValidateTagOp` table — `tag_op=bogus` → 400 `common.validation`; `tag_op` without key → error; `exists|empty|missing` with value → error; `equals` with `"  "` → error. Dbtest `TestTagOperatorTruthTable` over rows {observed with k=v, observed with k="", observed without k, unknown (NULL) with k="", unknown without k, GCP vpc (not_applicable)}: `exists` and `equals` match observed+unknown having the key; `empty` matches only observed k=""; `missing` matches only observed-without-k; unknown and not-applicable never match `empty`/`missing`. `TestLegacyTagFilterUnchanged`: absent op with empty, whitespace, multibyte (`环境`), 512-rune value returns the same rows as pre-change SQL. `TestSubnetsByVPCRejectsTagParams`: `GET /vpcs/:key/subnets?tag_key=env` (and `tag_op`, `tag_value`) → `CodeValidation`. DTO tests: instance/database/vpc/subnet/firewall/securitygroup JSON carry `tags_observed_at` and `tag_status`. Vitest: tag op select appears on four lists, help text says unknown rows never match `empty`/`missing`; `unknown` cell renders "Tags not yet observed".
- [ ] Run dbtest `./internal/modules/assets/... -run 'TagOperator|LegacyTagFilter|SubnetsByVPCRejects'`, unit `-run TagOp`, and `cd web && bun x vitest run src/views/assets/components/AssetFilters.test.ts` → fail.
- [ ] Implement per Global Constraints table; service whitelists accept `tag_op` on instances, databases, VPCs, firewalls; nested subnet entry rejects the trio before shared validation.
- [ ] Run the same, then `make swag && make swagger-diff`, `cd web && bun run typecheck && bun run i18n:check` → pass.
- [ ] Commit `feat(assets): explicit tag filter operators and tag status`.

## Task 6: Cross-family search (spec ④)

**Files:**
- Create: `query/search.go`, `query/search_dbtest_test.go`, `query/search_test.go`, `search/{dto,service,handler}.go`, `search/{service,handler}_test.go`
- Modify: `query/repo.go` (extract shared identity helper if main still has the slice-only form), `module/wire.go` (mount), `cmd/optimus/server.go` only if composition requires; Swagger outputs
- Test: `cmd/optimus/search_routes_test.go`

**Interfaces:**
```go
// query/search.go
type SearchMatch string // "text"|"ip"|"cidr"|"asset_key"|"tag_pair"|"filters"
type SearchCriteria struct { Family string; Match SearchMatch; Text, IP, CIDR, TagPairKey, TagPairValue string; KeyProvider string; KeyID uint64; Filter Filter }
type SearchRow struct { Base; Family string; NetworkRef string `json:"network_ref,omitempty"` }
func (r *Repo) Search(ctx context.Context, g scope.Grants, c SearchCriteria) ([]SearchRow, int64, error)
func escapeLike(s string) string // `\`→`\\`, `%`→`\%`, `_`→`\_`
// shared identity helper (name per main): applied to both projectionRow and searchRow via
type accountIdentity interface{ accountID() uint64; hideIdentity() }
// search/service.go
func ResolveQuery(q, mode, family string) (SearchCriteria, error) // auto detection order: asset key → IP → canonical CIDR (host bits → CodeValidation) → single "k=v" → text
func (s *Service) Search(ctx context.Context, g scope.Grants, q SearchQuery) (*SearchResponse, error)
// search/dto.go
type SearchQuery struct { Family, Q, QMode, IP, CIDR, TagKey, TagOp, TagValue, Provider, ProjectID, Region string; AccountID uint64; Page, Size int } // form tags = param names
type SearchResponse struct { Items []SearchRow `json:"items"`; Total int64 `json:"total"`; Match SearchMatch `json:"match"` }
```
Search predicate compiled separately and passed as `extra/extraArgs` to `scopedWhere(g, FamilyOf(family), fCopy /* Q="" */, …)`; `vpc`/`subnet` use `network`. Narrow `searchRow` projection per family: identity, `tags`, `tags_observed_at`, `last_seen_at`, `deleted_at`, `addresses` jsonb (instances, databases, `pg_input_is_valid` guard) or `cidrs` (VPC, subnet), `network_ref` (subnets). Own count-plus-page in a `REPEATABLE READ` read-only transaction; order `stableOrder`.

- [ ] Failing tests (unit): `TestResolveQuery` table — `aws:instance:12` with family instance → `asset_key`; `aws:vpc:12` with family instance → `asset_key` + empty page; `10.0.0.5` → `ip`; `::ffff:10.0.0.5` → `ip` unmapped; `10.0.0.0/24` → `cidr`; `10.0.0.5/24` → `CodeValidation`; `env=prod` → `tag_pair`; `12345` → `text`; `a=b=c` → `text`; `q_mode=text` on each of the above → `text` (no host-bit error); whitespace `q` → absent; no primary and no `tag_key` → error; `tag_key` only → `filters`; two of `q`/`ip`/`cidr` → error; `q_mode` with `ip`/`cidr` or without `q` → error; 129-rune `q` → error; `size=51` → error, default 10. `TestEscapeLike` (`a\b%c_d` → `a\\b\%c\_d`).
- [ ] Failing dbtest `query/search_dbtest_test.go`: per family Phase 0 truth table (regional grant, name glob, tag condition, two grants not merged, action-only → empty, zero grants → empty with no SQL via counting callback); out-of-scope family runs no SQL; region removal through `account.Service` hides rows and `total` on next query while GCP global rows remain and a stale-revision publish cannot revive them; account deletion hides; `project_id` blank without detail access exactly as `ListInstances`, `project_id` filter without detail access → empty; literal `\`, `%`, `_` match only literally; tag key and value text match; bare number equal to an AWS row ID stays text; GCP decimal native ID found; IP equality incl. mapped IPv6; CIDR within incl. parent/child blocks; DB hostname endpoints skipped; firewalls never match IP/CIDR; totals across pages; existing list `q` behaviour unchanged.
- [ ] Failing route test `TestSearchRoutePermissions`: `assets:resource:read` + matching scope → 200 without `assets:sync:read`; without it → 403.
- [ ] Run `go test -race -count=1 ./internal/modules/assets/search/ ./internal/modules/assets/query/ -run 'ResolveQuery|EscapeLike'`, dbtest `./internal/modules/assets/query/ -run Search`, `./cmd/optimus -run TestSearchRoutePermissions` → fail.
- [ ] Implement; reuse main's identity helper (extract to shared form if still slice-only, keep behaviour identical for `projectionRow`); Swagger annotations list every param.
- [ ] Run the same, `make swag && make swagger-diff`, `make perm-check` (unchanged) → pass.
- [ ] Commit `feat(assets): cross-family search endpoint`.

## Task 7: Sync health endpoint (spec ⑤; independent of Tasks 1–6)

**Files:**
- Create: `sync/runs/health.go`, `sync/runs/health_dbtest_test.go`, `sync/runs/health_test.go`
- Modify: `sync/runs/{dto,service,handler}.go`, `module/wire.go` (pass `SyncTimeout`), Swagger outputs
- Test: `cmd/optimus/sync_health_routes_test.go`

**Interfaces:**
```go
type HealthQuery struct { AccountID uint64 `form:"account_id"`; Provider, ResourceType, State string; Page, Size int }
type HealthAttempt struct { RunID uint64 `json:"run_id"`; StartedAt time.Time; FinishedAt *time.Time; Status string; ErrorCode *string }
type HealthSuccess struct { RunID uint64; FinishedAt time.Time; ItemsSeen, ItemsSoftDeleted int64 }
type HealthItem struct { CloudAccountID uint64; CloudAccountName, Provider string; ScopeRevision int64; ResourceType, LocationType, Location, Region, State string; LastAttempt HealthAttempt; LastSuccess *HealthSuccess }
type PlanningItem struct { CloudAccountID uint64; CloudAccountName, Provider string; ScopeRevision int64; RunID uint64; StartedAt time.Time; FinishedAt *time.Time; Status, State string; ErrorCode *string }
type HealthResponse struct { Items []HealthItem `json:"items"`; Total int64 `json:"total"`; Planning []PlanningItem `json:"planning"` }
func (r *Repo) Health(ctx context.Context, g scope.Grants, f HealthFilter, runningBound time.Duration) ([]HealthItem, int64, []PlanningItem, error)
func (s *Service) Health(ctx context.Context, q HealthQuery) (*HealthResponse, error)
```
JSON names snake_case per spec §Sync health. `runningBound = cfg.Assets.SyncTimeout + 5*time.Minute`. Units: current `scope_revision`, `status <> 'skipped'`, `resource_type <> 'planning'`, last attempt and last success by `DISTINCT ON (cloud_account_id, resource_type, location_type, location) … ORDER BY started_at DESC, id DESC`. Planning in the same transaction, filtered only by `account_id`/`provider`. Mount: `read.GET("/sync-health", h.Health)` on the existing nested group.

- [ ] Failing unit `TestValidateHealthQuery`: `resource_type=planning` → 400; bad `state`/`provider` → 400; `size=201` → 400.
- [ ] Failing dbtest `TestSyncHealth*`: planning success then non-empty units → no `empty`; success with `items_seen=0` → `empty`; empty then failure → `failed` with `last_success` kept; first failure → `last_success` null; equal `started_at` tie broken by higher id; `running` at bound − 1s vs `interrupted` at bound + 1s (units and planning); `skipped` excluded; runs of older revision excluded after region add and region removal; pruned runs vanish; planning only for accounts with a current-revision attempt (new, re-scoped, pruned absent), filtered by `account_id`/`provider`, unchanged by `resource_type`/`state`/`page`, nullable `finished_at`/`error_code`, same snapshot as the page; planning failed with `total=0`; partial grant, action-only, manage-only, deleted account → `items=[]`, `planning=[]`, `total=0`; unreadable `account_id` → empty; `total` equals readable filtered units across pages; `FALSE` scope runs no SQL.
- [ ] Failing route test `TestSyncHealthRoutePermissions`: missing `assets:sync:read` → 403; missing `assets:resource:read` → 403; both missing → 403; both → 200; both without whole-account grant → empty, `total` 0.
- [ ] Run `go test -race -count=1 ./internal/modules/assets/sync/runs/ -run Health`, dbtest same pkg `-run TestSyncHealth`, `./cmd/optimus -run TestSyncHealthRoute` → fail.
- [ ] Implement repo → service → handler; no error text, no trigger user in items.
- [ ] Run the same, `make swag && make swagger-diff` → pass.
- [ ] Commit `feat(assets): per-unit sync health endpoint`.

## Task 8: Account flag, header box and search page (spec ⑥, part 1; needs Tasks 5–6)

**Files:**
- Modify: `account/dto.go:25-61` (full summary only), `account/service.go:70-74`, `account/scope_dbtest_test.go:115-131`
- Create web: `web/src/views/assets/search/List.vue`, `web/src/views/assets/search/__tests__/List.test.ts`, `web/src/api/assets/search.ts`, `web/src/components/__tests__/AppHeader.search.test.ts`
- Modify web: `web/src/components/AppHeader.vue:17-33`, `web/src/views/assets/sections.ts:6-17`, `web/src/router/static-routes.ts:105-110`, `web/src/types/assets.ts:106-141`, locales (`menu.assets.search`, `assets.search.*`)

**Interfaces:**
```go
// full AccountSummary only
CanViewSyncHistory bool `json:"can_view_sync_history"` // = g.WholeAccountRead(id), assigned once in service
```
```ts
export interface SearchParams { family: SearchFamily; q?: string; q_mode?: 'auto' | 'text'; ip?: string; cidr?: string; tag_key?: string; tag_op?: TagOp; tag_value?: string; provider?: string; account_id?: number; project_id?: string; region?: string; page?: number; size?: number }
export type SearchFamily = 'instance' | 'vpc' | 'subnet' | 'firewall' | 'database'
export function searchAssets(params: SearchParams): Promise<{ items: SearchRow[]; total: number; match: SearchMatch }>
// sections.ts: { key: 'search', label: 'menu.assets.search', permissions: ['assets:resource:read'] } after databases
```

- [ ] Failing backend dbtest: limited row JSON keys exactly the existing six; full row has `can_view_sync_history`, true only for whole-account read (false for partial, manage-only).
- [ ] Failing Vitest: header box hidden without `assets:resource:read`; Enter pushes `/assets/inventory/search?q=<trimmed>`; empty input no push; < 768 px collapses to icon. Search page: only in-scope groups render and request (`network` → VPCs + Subnets; no request for others); each group pages independently; stale responses dropped after filter edit, fast paging and Back (generation token covers q, q_mode, filters, scope, identity, page, size); `match` chip shown, never written to URL; rows link by named routes `assets.instances.detail|assets.databases.detail|assets.vpcs.detail|assets.firewalls.detail`; subnets show `network_ref`, no link; account selector numeric when `canReadAccounts` false; `/assets/inventory` default landing unchanged; route meta permission `assets:resource:read`.
- [ ] Run dbtest `./internal/modules/assets/account/ -run Scope` and `cd web && bun x vitest run src/views/assets/search src/components/__tests__/AppHeader.search.test.ts src/views/assets/Inventory.test.ts` → fail.
- [ ] Implement; `menu-contract.json` untouched.
- [ ] Run same, `make swag && make swagger-diff`, `cd web && bun run typecheck && bun run lint && bun run i18n:check` → pass.
- [ ] Commit `feat(web): header search box and inventory search page`.

## Task 9: Health view, docs and final release gates (spec ⑥, part 2; needs Tasks 7–8)

**Files:**
- Modify web: `web/src/views/assets/sync-runs/List.vue` (`Runs | Health` switch, `?view=health`), `web/src/api/assets/sync-runs.ts` (`getSyncHealth`), `web/src/views/assets/cloud-accounts/List.vue` (last-sync link), locales (`assets.sync_health.*`)
- Test: `web/src/views/assets/sync-runs/__tests__/Health.test.ts`, `web/src/views/assets/cloud-accounts/__tests__/List.test.ts`
- Docs: `docs/architecture/inventory.md` (matrix, evidence, search, health, account flag, RAM action; replace `:162-165`), `docs/architecture/platform.md` (header search), `docs/workspace-tabs.md` (search section, health view), `docs/testing/inventory.md` (verify Task 4 edit), release-notes draft line on Aliyun RDS tag policies

**Interfaces:**
```ts
export function getSyncHealth(params: { account_id?: number; provider?: string; resource_type?: string; state?: HealthState; page?: number; size?: number }): Promise<HealthResponse>
export type HealthState = 'ok' | 'empty' | 'failed' | 'running' | 'interrupted'
```

- [ ] Failing Vitest: `?view=health` renders health table with account/provider/resource type/state filters; failed or interrupted planning renders "Planning failed at …" banner; banner + `total=0` → empty state "No matching resource units"; both empty → "No visible sync records"; last-sync link shown only when `can_view_sync_history` and `canOpenSection(syncRunsSection)` — hidden for limited row, manage-only, whole read without codes; shown for whole read with both codes, linking `?view=health&account_id=<id>`.
- [ ] Run `cd web && bun x vitest run src/views/assets/sync-runs src/views/assets/cloud-accounts` → fail.
- [ ] Implement UI and docs; record EXPLAIN (ANALYZE, BUFFERS) results for search and health at 5k/50k rows in the inventory architecture doc (no index migration in 1A).
- [ ] Final gates: `make swag && make swagger-diff` (all new endpoints and DTO fields), `make perm-check`, `GOTOOLCHAIN=go1.25.0 make lint` if local Go > 1.25 else `make lint`, `make test`, `DOCKER_HOST=unix:///Users/logic/.colima/default/docker.sock make test-int`, `make test-release`, `cd web && bun run typecheck && bun run lint && bun run i18n:check && bun run test && bun run build` → all pass.
- [ ] Commit `feat(web): sync health view; docs for assets phase 1A`.
- [ ] Out of plan scope, recorded separately: real Aliyun acceptance with and without `rds:ListTagResources`.
