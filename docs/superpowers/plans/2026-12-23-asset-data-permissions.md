# Asset Data Permissions Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Restrict which cloud accounts and assets a user can see or operate through data policies granted to users, user groups or roles.

**Architecture:** A new `assets/scope` package resolves a user's grants per request (no cache) and compiles resource read grants into one SQL predicate that every asset read path takes as an explicit argument; account action grants (operate/manage) are checked separately. New `usergroup` and `datapolicy` modules manage subjects and policies under the System menu. Existing function permissions (`RequirePermission`) stay as the first gate.

**Tech Stack:** Go 1.25, Gin, GORM, PostgreSQL 17, Goose; Vue 3 + Ant Design Vue, Vitest, Bun.

**Spec:** `docs/superpowers/specs/2026-12-23-asset-data-permissions-design.md` (read it first; this plan does not repeat its rationale).

## Global Constraints

- Migrations are append-only: new files `00024_create_user_groups.sql`, `00025_create_asset_access_policies.sql`; never edit 00001–00023.
- Release smoke (`scripts/release/smoke.py:207`): business table count 36 → 39 (wording 35 → 38 business tables), Goose head 23 → 25.
- Permission codes are added only in `internal/infra/permissions/codes.go`: `system:user_group:read|write|delete`, `system:data_policy:read|write|delete`; then `make dump-perms` and `make perm-check`.
- New error codes use the free `46xxx` range in `internal/infra/errors/codes.go`; field validation keeps `CodeValidation` (40002).
- Policy families: `instance`, `network` (VPC + subnet), `firewall` (security group + firewall), `database`. Public family → policy family: `instance→instance`, `vpc→network`, `subnet→network`, `firewall→firewall`, `database→database`.
- Conditions (`regions`, `name_pattern`, `tag_exact`, `tag_present`) only when families ⊆ {instance, database}; region conditions require `account_mode = 'one'`.
- Limits: `name_pattern` ≤ 128 chars, `regions` ≤ 50, `tag_exact` ≤ 10 pairs, `tag_present` ≤ 10 keys, tag key/value ≤ 128 chars.
- Grants are never merged across policies; no policy, a zero `scope.Grants`, or a malformed policy row means deny.
- Every mutation records through the shared audit recorder; cron/sync use `scope.System()` and write no audit rows.
- Routes use nested `Group("", RequirePermission(...))`; business JSON uses the existing envelope and `apperr`.
- zh-CN/en-US key parity (`bun run i18n:check`); seed menu changes update `web/src/test/fixtures/menu-contract.json`.
- Go tests: `-race -count=1`; DB tests carry `//go:build dbtest` and run on Colima Docker (`make test-int`).
- Do not commit, push or release without explicit operator authorization; each "Commit" step below means "stage and commit once the operator has authorized commits for this branch".

## Review Focus

1. A name pattern containing literal `%`, `_` or `\` (e.g. `db_prod%`) matches those characters literally, not as wildcards — pinned in Task 3.
2. A policy on an account that is deleted and then recreated with the same name does not apply to the new account — pinned in Task 6.
3. A user whose only grant comes from a group loses access on the very next request after the group is soft-deleted or the user removed from it — pinned in Task 8.
4. Removing all of a policy's regions from the account makes the policy match nothing (never "all regions") — pinned in Task 3.
5. A user holding only an `account_action` grant plus `assets:resource:read` sees no resource rows and no account detail — pinned in Task 4.

---

### Task 1: Schema and models

**Files:**
- Create: `migrations/00024_create_user_groups.sql`, `migrations/00025_create_asset_access_policies.sql`
- Create: `internal/models/access.go`
- Modify: `scripts/release/smoke.py:207-208`
- Test: `internal/models/access_dbtest_test.go` (`//go:build dbtest`)

**Interfaces:**
- Produces: `models.UserGroup{ID, Code, Name, Description, CreatedAt, UpdatedAt, DeletedAt gorm.DeletedAt}`, `models.UserGroupMember{GroupID, UserID, CreatedAt}`, `models.AssetAccessPolicy{ID, Name, Description, UserID, GroupID, RoleID *uint64, Kind, AccountMode string, CloudAccountID *uint64, Families, Regions, TagPresent pq.StringArray (or the repo's existing text[] type), NamePattern *string, TagExact datatypes.JSON, Action *string, CreatedBy *uint64, CreatedAt, UpdatedAt}` with table names `user_groups`, `user_group_members`, `asset_access_policies`.

Schema decisions (00025): subject FKs `user_id`→users, `group_id`→user_groups, `role_id`→roles, all `ON DELETE CASCADE` (services delete policies explicitly on soft delete; the cascade only covers hard deletes); `cloud_account_id`→cloud_accounts `ON DELETE RESTRICT`. CHECKs: exactly one subject (`num_nonnulls(user_id, group_id, role_id) = 1`); `kind IN ('resource_read','account_action')`; `account_mode IN ('one','all')` and `(account_mode = 'one') = (cloud_account_id IS NOT NULL)`; resource_read ⇒ `cardinality(families) BETWEEN 1 AND 4`, `families <@ ARRAY['instance','network','firewall','database']`, `action IS NULL`; account_action ⇒ `action IN ('operate','manage')`, `families = '{}'`, `regions = '{}'`, `name_pattern IS NULL`, `tag_exact = '{}'`, `tag_present = '{}'`; conditions present ⇒ `families <@ ARRAY['instance','database']`; `regions <> '{}'` ⇒ `account_mode = 'one'`; `jsonb_typeof(tag_exact) = 'object'`; length limits from Global Constraints. Indexes on each subject column and `cloud_account_id`. `user_groups.code` unique among live rows (partial index like `roles_code_uniq`).

- [ ] **Step 1: Write failing dbtest `TestAccessSchemaConstraints`** — table-driven inserts asserting rejection for: two subjects set; no subject; `account_mode='one'` with NULL account; `'all'` with an account; resource_read with `families={}`; families containing `vpc`; conditions with families `{network}`; regions with `account_mode='all'`; account_action with families set; `tag_exact='[]'`. Assert acceptance for: role + resource_read + one account + `{database}` + regions + name pattern; group + account_action + all + manage.
- [ ] **Step 2: Run `go test -tags dbtest ./internal/models/ -run TestAccessSchemaConstraints -race -count=1`** — expect FAIL (relations missing).
- [ ] **Step 3: Write both migrations (Up and Down) and `internal/models/access.go`.**
- [ ] **Step 4: Update smoke expectations to 39 tables / head 25 and run the test again** — expect PASS; also `make migrate-up && make migrate-down && make migrate-up` on a disposable DB succeeds.
- [ ] **Step 5: Commit** `feat(access): add user group and asset access policy schema`.

### Task 2: Permission cache generation and active-user gate

**Files:**
- Modify: `internal/modules/rbac/cache.go`
- Modify: `internal/infra/middleware/rbac.go` (add `RequireActiveUser`)
- Modify: `cmd/optimus/server.go:170-173` (protected group uses `JWTAuth` then `RequireActiveUser(permCache)`)
- Modify: `internal/modules/user/service.go:187-205` (`SetStatus` invalidates)
- Test: `internal/modules/rbac/cache_test.go`, `internal/infra/middleware/rbac_test.go`, `internal/modules/user/service_test.go`

**Interfaces:**
- Produces: `(*PermissionCache).Active(ctx context.Context, userID uint64) (bool, error)` — true only for `status = 'enabled'` and not deleted; `Get` returns no codes for inactive users; `InvalidateUser` and `InvalidateAll` bump a global generation; an entry loaded under an older generation is neither stored nor served.
- Produces: `middleware.RequireActiveUser(cache *rbac.PermissionCache) gin.HandlerFunc` — inactive → `CodeAccountDisabled` (40105), lookup error → `CodeInternal`.

- [ ] **Step 1: Write failing tests** — `TestPermissionCache_StaleLoadDoesNotRefill` (block the loader with a hook/channel, call `InvalidateAll` mid-load, assert the next `Get` reloads and returns the new codes); `TestPermissionCache_DisabledUserHasNoCodes`; `TestRequireActiveUser_RejectsDisabled` (expects 40105); `TestService_SetStatusInvalidatesCache`.
- [ ] **Step 2: Run** `go test ./internal/modules/rbac/... ./internal/infra/middleware/... ./internal/modules/user/... -race -count=1` — expect FAIL.
- [ ] **Step 3: Implement** — store `{codes, active, generation}` per entry; read the generation before `load` and store only if unchanged. A loader seam (unexported func field) is fine for the test.
- [ ] **Step 4: Run the same command** — expect PASS.
- [ ] **Step 5: Commit** `fix(rbac): prevent stale permission refills and reject disabled users`.

### Task 3: `assets/scope` package

**Files:**
- Create: `internal/modules/assets/scope/grants.go` (types, predicate, checks)
- Create: `internal/modules/assets/scope/resolve.go` (DB loading, middleware, context helpers)
- Test: `internal/modules/assets/scope/grants_test.go` (unit), `internal/modules/assets/scope/resolve_dbtest_test.go` (`dbtest`)

**Interfaces:**
- Produces:
  ```go
  type Family string // FamilyInstance, FamilyNetwork, FamilyFirewall, FamilyDatabase
  func FamilyOf(public string) (Family, bool) // instance, vpc, subnet, firewall, database
  type Action string // ActionOperate, ActionManage
  type ReadGrant struct { PolicyID uint64; AllAccounts bool; AccountID uint64; Families []Family; Regions []string; NamePattern string; TagExact map[string]string; TagPresent []string }
  type ActionGrant struct { PolicyID uint64; AllAccounts bool; AccountID uint64; Action Action }
  type Grants struct { Read []ReadGrant; Actions []ActionGrant; system bool }
  type Columns struct { Account, Region, Name, Tags, Provider string }
  var DefaultColumns = Columns{"cloud_account_id", "region", "name", "tags", "provider"}
  func System() Grants
  func (g Grants) Predicate(f Family) (string, []any)            // DefaultColumns
  func (g Grants) PredicateCols(f Family, c Columns) (string, []any)
  func (g Grants) AccountVisiblePredicate(col string) (string, []any)    // any read or action grant
  func (g Grants) WholeAccountReadPredicate(col string) (string, []any)
  func (g Grants) WholeAccountRead(accountID uint64) bool
  func (g Grants) CanSeeAccount(accountID uint64) bool
  func (g Grants) Can(a Action, accountID uint64) bool             // manage implies operate
  func (g Grants) CanCreateAccount() bool                          // manage on all accounts
  func (g Grants) HasRead() bool
  func (g Grants) ReadFamilies() []Family
  type Resolver struct{ /* db */ }
  func NewResolver(db *gorm.DB) *Resolver
  func (r *Resolver) Resolve(ctx context.Context, db *gorm.DB, userID uint64) (Grants, error)
  func WithGrants(ctx context.Context, g Grants) context.Context
  func FromContext(ctx context.Context) Grants                     // absent → zero (deny)
  func Middleware(r *Resolver) gin.HandlerFunc                     // reads middleware.CtxKeyUserID
  ```
- Predicate rules (spec "SQL compilation"): `FALSE` when no grant has the family; `TRUE` for `System()` or an all-accounts grant without conditions; otherwise `( g1 OR g2 … )`, each grant an `AND` of `account = ?`, `region = ANY(?::text[])`, `name ILIKE ? ESCAPE '\'`, `tags @> ?::jsonb`, `jsonb_exists(tags, ?)` per present key. Glob escaping: `\`→`\\`, `%`→`\%`, `_`→`\_`, then `*`→`%`. Region-limited grants never match `region = ''`.
- `Resolve` selects policies where `user_id = userID`, or `group_id` in the user's memberships whose group is not soft-deleted, or `role_id` in the user's `user_roles` whose role is not soft-deleted; returns zero grants if the user is disabled or deleted. Regions not in the target account's current `enabled_regions` are dropped from the grant; a grant whose region list becomes empty this way is dropped entirely. Rows that fail to decode cause an error (middleware returns `CodeInternal`, never an unrestricted scope).
- Tag conditions never match rows whose provider does not collect tags for that family. A static map in `grants.go` lists them (today `FamilyDatabase: {"aliyun"}`); a grant with tag conditions adds `<Provider> NOT IN (...)` for that family. Update the map when Phase 1A fills the gap.

- [ ] **Step 1: Write failing unit tests in `grants_test.go`:**
  - `TestPredicate_NoGrantIsFalse` → `"FALSE"`, no args.
  - `TestPredicate_SystemIsTrue` → `"TRUE"`.
  - `TestPredicate_AllAccountsUnconditionedIsTrue`.
  - `TestPredicate_EscapesGlob` → pattern `db_prod%\*` yields arg `db\_prod\%\\%`.
  - `TestPredicate_GrantsAreNotMerged` → read{A,database,region r1} + read{B,database} gives SQL with two parenthesised branches and args `[A, {r1}, B]`.
  - `TestCan_ActionsDoNotImplyRead` → `Can(ActionManage, A)` true, `WholeAccountRead(A)` false, `Predicate(FamilyDatabase)` = `FALSE`.
  - `TestCan_ReadOnANDManageOnBNeverManageA`.
  - `TestWholeAccountRead_RequiresFourFamiliesNoConditions`.
  - `TestFromContext_AbsentDenies`.
- [ ] **Step 2: Run** `go test ./internal/modules/assets/scope/ -race -count=1` — expect FAIL.
- [ ] **Step 3: Implement `grants.go`.**
- [ ] **Step 4: Write failing dbtest `TestResolve_TruthTable`** covering direct, group and role subjects; soft-deleted group and role contribute nothing; disabled user gets zero grants; a policy whose regions were all removed from the account is dropped (Review Focus 4); executing `Predicate` against a seeded projection with literal `%`/`_` names returns only the literal match (Review Focus 1).
- [ ] **Step 5: Implement `resolve.go`; run** `go test -tags dbtest ./internal/modules/assets/scope/ -race -count=1` — expect PASS together with the unit tests.
- [ ] **Step 6: Commit** `feat(assets): add data scope resolution and SQL predicate`.

### Task 4: Scoped projection reads

**Files:**
- Modify: `internal/modules/assets/query/repo.go:178-214` (`page`, `find`), `instances.go`, `databases.go`, `vpcs.go`, `subnets.go`, `firewalls.go`
- Modify: `internal/modules/assets/{instance,database,vpc,firewall}/{repo,service}.go`
- Modify: `internal/modules/assets/module/wire.go:152-164` (mount `scope.Middleware` on the `/assets` group)
- Test: `internal/modules/assets/query/scope_dbtest_test.go` (`dbtest`), existing handler/service tests updated

**Interfaces:**
- Consumes: `scope.Grants`, `scope.Family`, `scope.FromContext` (Task 3).
- Produces: every exported `query.Repo` read takes `g scope.Grants` right after `ctx`, e.g. `ListInstances(ctx, g, f)`, `FindInstance(ctx, g, key, includeDeleted)`, `ListSubnetsByVPC(ctx, g, key, f)`; `page(ctx, g, fam scope.Family, sources, f, extra, extraArgs)` and `find(ctx, g, fam, sources, key, family, includeDeleted)` AND the predicate outside client filters. Family services call `scope.FromContext(ctx)` and pass it down; repo interfaces in each service gain the parameter.
- Produces: `func (r *Repo) Count(ctx context.Context, fam scope.Family, gs ...scope.Grants) (int64, error)` — active rows of the family matching **every** given grant set's predicate (ANDed); used by the policy preview.
- Rules: `include_deleted=true` is honoured only for rows whose account the caller has `WholeAccountRead` (add `AND (deleted_at IS NULL OR <WholeAccountReadPredicate>)`); rows whose account is soft-deleted are excluded for everyone (`a.deleted_at IS NULL` added to the projection join filter). Subnets by VPC: parent must pass the network predicate, else not-found; children use the same predicate. Short-circuit: predicate `FALSE` → return empty page/total 0 without querying.

- [ ] **Step 1: Write failing dbtest `TestScopedReads`** — seed two accounts × all families × two regions; table of grants → expected visible keys per family, asserting `total == len(items)` and that detail of an invisible key returns `gorm.ErrRecordNotFound`. Include: a database-only grant with region + name pattern; an all-accounts unconditioned grant; an action-only grant (Review Focus 5: zero rows); `include_deleted` under partial vs whole-account read; a soft-deleted account's rows hidden even under `System()`.
- [ ] **Step 2: Run** `go test -tags dbtest ./internal/modules/assets/query/ -run TestScopedReads -race -count=1` — expect FAIL (compile errors count as fail).
- [ ] **Step 3: Thread `scope.Grants` through query, family repos and services; mount the middleware.**
- [ ] **Step 4: Run** `go test ./internal/modules/assets/... -race -count=1 && go test -tags dbtest ./internal/modules/assets/... -race -count=1` — expect PASS.
- [ ] **Step 5: Commit** `feat(assets): apply data scope to projection reads`.

### Task 5: Bypass read paths

**Files:**
- Modify: `internal/modules/assets/securitygroup/{repo,service}.go` (list and `Get` at `repo.go:20-58`)
- Modify: `internal/modules/assets/vpc/{repo,service}.go` (`FindByID` at `repo.go:68`, `ListSubnetsByVPCRowID` at `service.go:48`)
- Modify: `internal/modules/assets/consume.go` (all four methods)
- Test: `internal/modules/assets/securitygroup/scope_dbtest_test.go`, `internal/modules/assets/vpc/scope_dbtest_test.go`, `internal/modules/assets/consume_scope_dbtest_test.go`

**Interfaces:**
- Consumes: `scope.Grants.PredicateCols` with `Columns{Account: "sg.cloud_account_id", Region: "sg.region", Name: "sg.group_name", Tags: "sg.tags"}` (adjust aliases to the actual SQL) for legacy security groups; the numeric VPC path uses `aws_vpcs` columns.
- Produces: `Consumer` methods take `g scope.Grants` after `ctx` (`LookupInstanceByPrivateIP(ctx, g, ip)`, etc.); filtering happens before ambiguity detection. Legacy SG `Get` drops `Unscoped` for partial grants (deleted rows only with `WholeAccountRead`).

- [ ] **Step 1: Write failing dbtests** — `TestLegacySecurityGroups_Scoped` (list total and detail match the firewall grant), `TestVPCNumericParent_Scoped` (hidden parent → not-found, same as missing), `TestConsumer_HiddenInstanceDoesNotCauseAmbiguity` (two instances share an IP, one hidden → the visible one is returned, not an ambiguity error).
- [ ] **Step 2: Run** `go test -tags dbtest ./internal/modules/assets/securitygroup/ ./internal/modules/assets/vpc/ ./internal/modules/assets/ -run 'Scoped|Ambiguity' -race -count=1` — expect FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Re-run the command plus `go test ./internal/modules/assets/... -race -count=1`** — expect PASS.
- [ ] **Step 5: Commit** `feat(assets): scope legacy security group, numeric VPC and consumer reads`.

### Task 6: Accounts — visibility, actions, deletion

**Files:**
- Modify: `internal/modules/assets/account/{dto,repo,service,handler,region_options}.go`
- Modify: `internal/modules/assets/module/wire.go:176-228` (manual sync trigger)
- Modify: `internal/modules/credentials/cloudkey/service.go:238-256,363-381` (generic in-use message)
- Test: `internal/modules/assets/account/scope_dbtest_test.go`, `internal/modules/assets/module/wire_test.go`, `internal/modules/credentials/cloudkey/service_test.go`

**Interfaces:**
- Consumes: `scope.FromContext`, `Grants.AccountVisiblePredicate`, `WholeAccountRead`, `Can`, `CanCreateAccount` (Task 3).
- Produces:
  - `account.Summary` gains `Limited bool json:"limited"`, `CanSync bool json:"can_sync"`, `CanManage bool json:"can_manage"`. When `Limited`, `ProjectID`, `ExternalAccountID`, `CloudKeyID`, `CloudKeyName`, `RegionsCount`, `LastSyncAt`, `LastSyncStatus`, `ScopeRevision` are zeroed before serialisation.
  - `Service.List(ctx, q)` filters with `AccountVisiblePredicate`; `Service.Get(ctx, id)` requires `WholeAccountRead(id) || Can(ActionManage, id)`, else not-found (`CodeAssetsCloudAccountNotFound` or the existing account-not-found code).
  - Write checks run before any name, key or state lookup: invisible → not-found; visible without the needed grant → `CodePermissionDenied`. Create and region options without `account_id` need `CanCreateAccount()`; region options for an existing account need `Can(ActionManage, id)` and take cloud key, provider and project from the stored row, ignoring request values. Manual sync needs `Can(ActionOperate, id)` before `Get`, disabled and busy checks, and before recording the trigger audit.
  - `Service.Delete` runs account lock, resource cascade, `DELETE FROM asset_access_policies WHERE cloud_account_id = ?`, soft delete and the audit event (via `audit.Recorder.WithTx(tx)`, error returned, not ignored) in one transaction. The audit payload lists deleted policy IDs.
  - Write responses return the full `Detail` only if the caller may read it; otherwise `{id}`.
  - Cloud-key in-use errors keep code 43001 and say "cloud key is referenced by cloud accounts" without a count; the counter keeps counting all accounts.

- [ ] **Step 1: Write failing tests** — `TestAccountList_LimitedSummary` (database-only grant → `limited=true`, zeroed fields, `can_sync=false`); `TestAccountGet_RequiresWholeAccountRead`; `TestAccountWrite_InvisibleIsNotFound_VisibleIsDenied`; `TestManualSync_DeniedBeforeAuditAndLock` (no audit row, lock not taken); `TestRegionOptions_IgnoresRequestCloudKeyForExistingAccount`; `TestAccountDelete_RemovesPoliciesAtomically` (inject audit failure → account, resources and policies unchanged); `TestAccountRecreatedSameName_DoesNotInheritPolicies` (Review Focus 2); `TestCloudKeyInUse_MessageHasNoCount`.
- [ ] **Step 2: Run** `go test ./internal/modules/assets/account/... ./internal/modules/assets/module/... ./internal/modules/credentials/cloudkey/... -race -count=1 && go test -tags dbtest ./internal/modules/assets/account/... -race -count=1` — expect FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Re-run** — expect PASS.
- [ ] **Step 5: Commit** `feat(assets): enforce data scope on cloud accounts`.

### Task 7: Sync runs

**Files:**
- Modify: `internal/modules/assets/sync/runs/{repo,service,handler}.go`, `internal/modules/assets/account/repo.go:296-316` (`latestSyncRuns`)
- Test: `internal/modules/assets/sync/runs/scope_dbtest_test.go`

**Interfaces:**
- Consumes: `Grants.WholeAccountReadPredicate("r.cloud_account_id")`.
- Produces: `Repo.List(ctx, g, filter)` applies the predicate to both the count and the page query (explicit table alias); the runs route additionally requires `assets:resource:read` (nested group). `latestSyncRuns` is only called for non-limited accounts.

- [ ] **Step 1: Write failing dbtest `TestSyncRuns_WholeAccountReadOnly`** — single-database grant sees zero runs and total 0; whole-account read sees that account's runs only; `System()` sees all.
- [ ] **Step 2: Run** `go test -tags dbtest ./internal/modules/assets/sync/runs/ -race -count=1` — expect FAIL.
- [ ] **Step 3: Implement; update the handler mount to `read := group.Group("", requirePermission(PermAssetsSyncRead)); read = read.Group("", requirePermission(PermAssetsResourceRead))`.**
- [ ] **Step 4: Re-run plus unit tests of the package** — expect PASS.
- [ ] **Step 5: Commit** `feat(assets): restrict sync runs to whole-account readers`.

### Task 8: User groups module and subject cleanup

**Files:**
- Create: `internal/modules/usergroup/{dto,repo,service,handler}.go`
- Modify: `internal/infra/permissions/codes.go` (six new codes), `internal/infra/errors/codes.go` (`CodeUserGroupAlreadyExists = 46001`)
- Modify: `internal/modules/user/service.go:142` (`Delete`), `internal/modules/role/service.go:99` (`Delete`) — delete the subject's policies (and the user's memberships) in the same transaction, with audit
- Modify: `cmd/optimus/server.go` (compose and mount)
- Test: `internal/modules/usergroup/service_test.go`, `internal/modules/usergroup/scope_dbtest_test.go`, user/role service tests

**Interfaces:**
- Produces: routes under `/api/v1/system/user-groups`: `GET ""` (read, list with member counts), `GET /:id` (read, includes members `{id, username, display_name}`), `POST ""` (write), `PUT /:id` (write), `PUT /:id/members` body `{user_ids: []uint64}` (write, replaces the set), `DELETE /:id` (delete: soft-deletes the group, deletes its memberships and policies in one transaction). Every mutation audits through the shared recorder. Groups never affect `PermissionCache`.

- [ ] **Step 1: Write failing tests** — `TestUserGroup_CRUDAudited`; `TestUserGroup_DeleteRemovesMembershipsAndPolicies`; dbtest `TestGroupRevocation_NextRequest` (user with a group-only grant: resolve → visible; remove from group or soft-delete group → next `Resolve` yields no grant) (Review Focus 3); `TestUserDelete_RemovesUserPolicies`; `TestRoleDelete_RemovesRolePolicies`.
- [ ] **Step 2: Run** `go test ./internal/modules/usergroup/... ./internal/modules/user/... ./internal/modules/role/... -race -count=1 && go test -tags dbtest ./internal/modules/usergroup/... -race -count=1` — expect FAIL.
- [ ] **Step 3: Implement; add codes; run `make dump-perms && make perm-check`.**
- [ ] **Step 4: Re-run** — expect PASS.
- [ ] **Step 5: Commit** `feat(system): add user groups`.

### Task 9: Data policy module

**Files:**
- Create: `internal/modules/datapolicy/{dto,validate,repo,service,handler}.go`
- Modify: `internal/infra/errors/codes.go` (`CodeDataPolicyTargetInvalid = 46101`, `CodeDataPolicySubjectInvalid = 46102`)
- Modify: `cmd/optimus/server.go`
- Test: `internal/modules/datapolicy/validate_test.go`, `internal/modules/datapolicy/service_dbtest_test.go`

**Interfaces:**
- Consumes: `scope.Resolver`, `scope.Grants`, `query.Repo` scoped counts (Tasks 3–4).
- Produces: routes under `/api/v1/system/data-policies`:
  - `GET ""` (read; filters `subject_type`, `subject_id`, `account_id`, `kind`), `GET /:id` (read)
  - `POST ""`, `PUT /:id` (write), `DELETE /:id` (delete)
  - `GET /options/accounts` (read) → `[{id, name, provider, enabled_regions}]`, active accounts only, unscoped
  - `GET /options/subjects?type=user|group|role&q=` (read) → `[{id, name}]`
  - `POST /preview` (write) body = policy input → `{counts: {instance?, network?, firewall?, database?: int64}}`, counted with `query.Repo.Count(ctx, fam, candidate, editorGrants)` where `candidate` is the input evaluated as a one-policy `scope.Grants`
  - `GET /effective?user_id=` (read) → `[{policy: PolicyView, source: "direct" | "group" | "role", source_name: string}]`
- `PolicyInput{Name, Description string; SubjectType string; SubjectID uint64; Kind string; AccountMode string; CloudAccountID *uint64; Families, Regions []string; NamePattern string; TagExact map[string]string; TagPresent []string; Action string; ConfirmAllAccounts bool}`.
- Validation mirrors the schema CHECKs and limits; `account_mode='all'` requires `ConfirmAllAccounts=true`; a missing or zero account with `account_mode='one'` is a validation error; regions must be in the account's `enabled_regions`; families are deduplicated and sorted; subject must exist and be live.
- Create and retarget lock the target account row (`account.FindByIDForUpdate` in the same tx, ascending ID order when old and new differ) and re-check it is active; audit payload = policy ID, kind, subject, target, never the condition values.

- [ ] **Step 1: Write failing tests** — `validate_test.go` table: every Global Constraints limit and CHECK rule, `ConfirmAllAccounts` required, zero account rejected; dbtest `TestPolicy_CreateRacesAccountDelete` (concurrent delete and create serialise; no policy survives on a deleted account); `TestPreview_IntersectsEditorScope` (editor sees only account A; candidate on all accounts → counts only A's rows); `TestEffective_ListsSources`.
- [ ] **Step 2: Run** `go test ./internal/modules/datapolicy/... -race -count=1 && go test -tags dbtest ./internal/modules/datapolicy/... -race -count=1` — expect FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Re-run** — expect PASS.
- [ ] **Step 5: Commit** `feat(system): add asset data policy management`.

### Task 10: Seed, menus and scope summary

**Files:**
- Modify: `internal/seed/seed.go` (`ensureBuiltinRoles` reports whether admin was created; new `ensureInitialAdminPolicies`; System menus `system.user_groups` → `/system/user-groups`, `system/user-groups/List`, `system:user_group:read` and `system.data_policies` → `/system/data-policies`, `system/data-policies/List`, `system:data_policy:read`)
- Modify: `internal/modules/assets/module/wire.go` (route `GET /assets/scope`)
- Modify: `web/src/test/fixtures/menu-contract.json`
- Test: `internal/seed/seed_test.go`, `internal/modules/assets/module/wire_test.go`

**Interfaces:**
- Produces: on the run that creates the admin role, seed inserts two policies for that role — resource_read/all/all four families and account_action/all/manage — plus an audit event `seed.initial_data_policies`; existing roles never receive policies. Viewer/editor bindings exclude the new `system:*` codes as they already exclude `system`.
- Produces: `GET /api/v1/assets/scope` (authenticated, no extra code) → `{has_read_grant: bool, families: []string, can_create_account: bool}` from `scope.FromContext`.

- [ ] **Step 1: Write failing tests** — `TestSeed_FreshInstallCreatesAdminPolicies`; `TestSeed_RerunDoesNotRestoreDeletedPolicies`; `TestSeed_ExistingAdminRoleGetsNoPolicies`; `TestScopeSummary`.
- [ ] **Step 2: Run** `go test ./internal/seed/... ./internal/modules/assets/module/... -race -count=1 && go test -tags dbtest ./internal/seed/... -race -count=1` — expect FAIL.
- [ ] **Step 3: Implement; update the menu fixture.**
- [ ] **Step 4: Re-run plus `cd web && bun x vitest run src/router`** — expect PASS.
- [ ] **Step 5: Commit** `feat(seed): register access menus and initial admin data policies`.

### Task 11: Frontend — user groups and data policies pages

**Files:**
- Create: `web/src/api/user-group.ts`, `web/src/api/data-policy.ts`
- Create: `web/src/views/system/user-groups/List.vue`, `web/src/views/system/data-policies/List.vue`, `web/src/views/system/data-policies/PolicyForm.vue`
- Modify: `web/src/views/system/users/List.vue` (effective grants drawer section with source, gated by `system:data_policy:read`); the user group detail and the role page link to the data policy list filtered by that subject
- Modify: `web/src/locales/zh-CN*`, `web/src/locales/en-US*` (match existing locale file layout)
- Test: `web/src/views/system/data-policies/PolicyForm.test.ts`, `web/src/views/system/user-groups/List.test.ts`

**Interfaces:**
- Consumes: Task 8 and Task 9 routes.
- Behaviour pinned: the form hides condition fields unless families ⊆ {instance, database}; region select lists only the chosen account's `enabled_regions` and is disabled for "全部账号 (含未来账号)"; choosing that option opens a confirmation and sends `confirm_all_accounts: true`; name/tag fields show the warning "名称和标签条件跟随云上的值，云上有权限的人可以修改它们" / "Name and tag conditions follow cloud-side values that cloud users can change"; preview shows per-family counts. Buttons use `v-permission` with the new codes.

- [ ] **Step 1: Write failing Vitest specs** — `PolicyForm`: conditions hidden for `{network}`; all-accounts requires confirmation and sends the flag; regions come from the selected account; preview renders counts. `user-groups/List`: member editing calls `PUT /:id/members` with the selected IDs.
- [ ] **Step 2: Run** `cd web && bun x vitest run src/views/system` — expect FAIL.
- [ ] **Step 3: Implement pages, API clients and locale keys.**
- [ ] **Step 4: Run** `cd web && bun x vitest run src/views/system && bun run typecheck && bun run lint && bun run i18n:check` — expect PASS.
- [ ] **Step 5: Commit** `feat(web): add user group and data policy pages`.

### Task 12: Frontend — assets under data scope

**Files:**
- Modify: `web/src/views/assets/cloud-accounts/*` (limited rows show "—" for zeroed fields; edit/delete/sync buttons require the function code **and** `can_manage`/`can_sync`; create requires `can_create_account` from `/assets/scope`)
- Modify: `web/src/views/assets/Inventory.vue` (fetch `/assets/scope`; when `has_read_grant` is false show "尚未授予资产范围，已有资产未被删除" / "No asset scope has been granted yet; existing assets are not deleted", with a "配置数据权限" link only for `system:data_policy:write`)
- Modify: `web/src/api/assets*` types (`limited`, `can_sync`, `can_manage`; scope summary)
- Modify: locale files
- Test: `web/src/views/assets/__tests__/scope.test.ts`

- [ ] **Step 1: Write failing specs** — no-scope empty state and admin link visibility; limited account row hides sensitive columns and action buttons; create button follows `can_create_account`; a 404 on a detail clears the stale detail state.
- [ ] **Step 2: Run** `cd web && bun x vitest run src/views/assets` — expect FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `cd web && bun run test && bun run typecheck && bun run lint && bun run i18n:check` — expect PASS.
- [ ] **Step 5: Commit** `feat(web): respect asset data scope in inventory`.

### Task 13: Contracts, docs and full verification

**Files:**
- Modify: handler annotations from Tasks 6–10, then `make swag` (updates `api/docs/`, `docs/api/swagger.json`)
- Modify: `docs/architecture/inventory.md` (data scope rules, the three exceptions, sync-run visibility), `docs/architecture/platform.md` (user groups, data policies, active-user gate, cache generation), `docs/testing/inventory.md` (manual checks incl. the production upgrade procedure: verify admin still holds the admin role, upgrade, create the two admin policies by hand)
- Modify: `AGENTS.md` Status (schema head `00025_create_asset_access_policies.sql`, next migration 00026) and the inventory invariants line for data scope

- [ ] **Step 1: Run** `make swag && make swagger-diff && make dump-perms && make perm-check` — expect clean diffs after regeneration.
- [ ] **Step 2: Update the docs listed above.**
- [ ] **Step 3: Run the full gate** `make lint && make test && make test-int && make web-check` (use `GOTOOLCHAIN=go1.25.0 make lint` if local Go ≥ 1.27) — expect all PASS.
- [ ] **Step 4: Manual smoke on Colima** — `docker compose up -d --build`; as admin on a fresh DB confirm full access; create a `dba` role with a database-only, region-limited policy; log in as a dba user and confirm accounts show limited summaries, only matching databases appear, other families and sync runs are empty, and the dashboard counts match.
- [ ] **Step 5: Commit** `docs: document asset data permissions`.
