//go:build dbtest

package overview_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/ArkGravity/optimus/internal/infra/config"
	"github.com/ArkGravity/optimus/internal/infra/crypto"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest/historyworld"
	"github.com/ArkGravity/optimus/internal/modules/assets/history"
	"github.com/ArkGravity/optimus/internal/modules/assets/module"
	"github.com/ArkGravity/optimus/internal/modules/assets/overview"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
)

// routeEnv drives the production-mounted overview route (module.Wire and
// MountRoutes) with JWT auth, the active-user check and a real permission
// cache over historyworld plus a second Aliyun account M, rounds on A
// (complete) and B (partial) and change rows of the last 24 hours.
type routeEnv struct {
	t      *testing.T
	w      *historyworld.World
	m      *models.CloudAccount
	mShown historyworld.Asset // env=prod
	mHid   historyworld.Asset // env=dev
	cRow   models.AssetsChange
	router *gin.Engine
	signer *crypto.JWTSigner
	sql    *captureLogger
}

// routeUser is one real principal: its ID, token, resolved grants, codes
// and the accounts its read policies cover.
type routeUser struct {
	id       uint64
	token    string
	grants   scope.Grants
	codes    []string
	readIDs  []uint64 // accounts covered by a read policy (nil: all)
	wholeIDs []uint64 // accounts read whole by one policy (nil with all: all)
	all      bool
}

func (u routeUser) both() bool {
	return slices.Contains(u.codes, permissions.PermAssetsSyncRead) && slices.Contains(u.codes, permissions.PermAssetsResourceRead)
}

func newRouteEnv(t *testing.T) *routeEnv {
	t.Helper()
	w := historyworld.Build(t)
	_, err := permissions.Register(context.Background(), w.DB, permissions.All)
	require.NoError(t, err)
	e := &routeEnv{t: t, w: w}
	e.m = w.AddAccount(t, "aliyun", "cn-hangzhou")
	e.mShown = seedAsset(t, w, e.m, "instance", "web-m-instance-1", "cn-hangzhou", `{"env":"prod"}`)
	e.mHid = seedAsset(t, w, e.m, "instance", "web-m-instance-2", "cn-hangzhou", `{"env":"dev"}`)
	closedRound(t, w.DB, w.A.ID, "eu-west-1", true)
	closedRound(t, w.DB, w.B.ID, "eu-west-1", false)

	now := time.Now()
	at := func(minutes int) time.Time { return now.Add(-time.Duration(minutes) * time.Minute) }
	asset := func(acc *models.CloudAccount, name string) historyworld.Asset { return w.Asset(t, acc.ID, name) }
	addChange(t, w, e.mShown, "updated", at(30))
	addChange(t, w, e.mHid, "updated", at(45))
	addChange(t, w, asset(w.A, "web-a-instance-1"), "updated", at(60))
	e.cRow = addChange(t, w, asset(w.C, "web-c-instance-1"), "updated", at(70))
	addChange(t, w, asset(w.B, "db-b-instance-2"), "updated", at(90))
	addChange(t, w, asset(w.A, "db-a-database-1"), "updated", at(120))
	addChange(t, w, asset(w.B, "web-b-instance-1"), "updated", at(150))
	addChange(t, w, asset(w.A, "web-a-vpc-1"), "reappeared", at(180))
	addChange(t, w, asset(w.L, "web-l-instance-1"), "updated", at(210))
	addChange(t, w, asset(w.A, "web-a-firewall-gone"), "scope_removed", at(240))
	addChange(t, w, asset(w.A, "web-a-instance-gone"), "missing_sweep", at(300))
	addChange(t, w, asset(w.A, "db-a-instance-2"), "first_seen", at(360))
	addChange(t, w, asset(w.L, "web-l-database-1"), "first_seen", at(420))
	addChange(t, w, e.mShown, "reappeared", at(480))
	addChange(t, w, asset(w.G, "web-g-instance-1"), "updated", at(540))
	addChange(t, w, asset(w.A, "web-a-subnet-1"), "reappeared", at(600))
	addChange(t, w, asset(w.A, "db-a-firewall-1"), "reappeared", at(660))

	logged, capture := captured(w.DB)
	m := module.Wire(context.Background(), module.Input{DB: logged, Config: config.AssetsConfig{ChangeRecordsEnabled: true, ChangeRetentionDays: 180}})
	t.Cleanup(func() { require.NoError(t, m.Shutdown(context.Background())) })
	e.signer = crypto.NewJWTSigner("overview-routes-test-secret-at-least-32-bytes")
	cache := rbac.NewPermissionCache(w.DB, time.Minute)
	gin.SetMode(gin.TestMode)
	e.router = gin.New()
	m.MountRoutes(e.router.Group("/api/v1", middleware.JWTAuth(e.signer), middleware.RequireActiveUser(cache)), cache)
	e.sql = capture
	return e
}

func readPolicy(accountID *uint64, families models.StringArray) models.AssetAccessPolicy {
	mode := "all"
	if accountID != nil {
		mode = "one"
	}
	return models.AssetAccessPolicy{Kind: "resource_read", AccountMode: mode, CloudAccountID: accountID, Families: families}
}

var policyFamilies = models.StringArray{"database", "firewall", "instance", "network"}

func (e *routeEnv) wholeOf(id uint64) models.AssetAccessPolicy {
	return readPolicy(&id, policyFamilies)
}

func (e *routeEnv) allAccounts() models.AssetAccessPolicy { return readPolicy(nil, policyFamilies) }

func (e *routeEnv) splitA() []models.AssetAccessPolicy {
	return []models.AssetAccessPolicy{
		readPolicy(&e.w.A.ID, models.StringArray{"instance", "network"}),
		readPolicy(&e.w.A.ID, models.StringArray{"database", "firewall"}),
	}
}

func (e *routeEnv) conditionalM() models.AssetAccessPolicy {
	p := readPolicy(&e.m.ID, models.StringArray{"instance"})
	p.TagExact = datatypes.JSON(`{"env":"prod"}`)
	return p
}

func (e *routeEnv) actionOn(id uint64) models.AssetAccessPolicy {
	action := "manage"
	return models.AssetAccessPolicy{Kind: "account_action", AccountMode: "one", CloudAccountID: &id, Action: &action}
}

// insertPolicy stores p for userID, filling the array and JSON defaults.
func (e *routeEnv) insertPolicy(userID uint64, name string, p models.AssetAccessPolicy) {
	e.t.Helper()
	p.Name, p.UserID = name, &userID
	if p.Families == nil {
		p.Families = models.StringArray{}
	}
	if p.Regions == nil {
		p.Regions = models.StringArray{}
	}
	if p.TagPresent == nil {
		p.TagPresent = models.StringArray{}
	}
	if p.TagExact == nil {
		p.TagExact = datatypes.JSON(`{}`)
	}
	require.NoError(e.t, e.w.DB.Create(&p).Error)
}

// user creates an enabled user with a fresh role holding codes and the
// given policies, then resolves its grants.
func (e *routeEnv) user(name string, codes []string, policies ...models.AssetAccessPolicy) routeUser {
	e.t.Helper()
	gdb := e.w.DB
	u := models.User{Username: name, Email: name + "@example.test", PasswordHash: "unused", Status: "enabled"}
	require.NoError(e.t, gdb.Create(&u).Error)
	role := models.Role{Code: "r-" + name, Name: name}
	require.NoError(e.t, gdb.Create(&role).Error)
	require.NoError(e.t, gdb.Create(&models.UserRole{UserID: u.ID, RoleID: role.ID}).Error)
	for _, code := range codes {
		var p models.Permission
		require.NoError(e.t, gdb.Where("code = ?", code).First(&p).Error)
		require.NoError(e.t, gdb.Create(&models.RolePermission{RoleID: role.ID, PermissionID: p.ID}).Error)
	}
	ru := routeUser{id: u.ID, codes: codes, readIDs: []uint64{}, wholeIDs: []uint64{}}
	for i, p := range policies {
		e.insertPolicy(u.ID, fmt.Sprintf("%s-%d", name, i), p)
		if p.Kind != "resource_read" {
			continue
		}
		whole := len(p.Families) == 4 && len(p.TagExact) == 0
		if p.AccountMode == "all" {
			ru.all = true
			continue
		}
		if !slices.Contains(ru.readIDs, *p.CloudAccountID) {
			ru.readIDs = append(ru.readIDs, *p.CloudAccountID)
		}
		if whole {
			ru.wholeIDs = append(ru.wholeIDs, *p.CloudAccountID)
		}
	}
	token, err := e.signer.Sign(crypto.JWTClaims{UserID: u.ID}, time.Hour)
	require.NoError(e.t, err)
	ru.token = token
	ru.grants = e.resolve(u.ID)
	return ru
}

func (e *routeEnv) resolve(userID uint64) scope.Grants {
	e.t.Helper()
	g, err := scope.NewResolver(e.w.DB).Resolve(context.Background(), nil, userID)
	require.NoError(e.t, err)
	return g
}

// reply is one decoded envelope plus the raw body.
type reply struct {
	Status     int
	Body       []byte
	Code       int             `json:"code"`
	MessageKey string          `json:"message_key"`
	Data       json.RawMessage `json:"data"`
}

func (e *routeEnv) get(u routeUser, query string) reply {
	e.t.Helper()
	rec := httptest.NewRecorder()
	path := "/api/v1/assets/overview"
	if query != "" {
		path += "?" + query
	}
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+u.token)
	e.router.ServeHTTP(rec, req)
	var r reply
	require.NoError(e.t, json.Unmarshal(rec.Body.Bytes(), &r), rec.Body.String())
	r.Status, r.Body = rec.Code, rec.Body.Bytes()
	return r
}

// overview reads the route and decodes the response; it also checks that
// every top-level key is present and counts/tag_gaps are arrays.
func (e *routeEnv) overview(u routeUser, provider string) (overview.Response, map[string]json.RawMessage) {
	e.t.Helper()
	q := ""
	if provider != "" {
		q = "provider=" + provider
	}
	r := e.get(u, q)
	require.Equal(e.t, http.StatusOK, r.Status, "%s", r.Body)
	var resp overview.Response
	require.NoError(e.t, json.Unmarshal(r.Data, &resp))
	var raw map[string]json.RawMessage
	require.NoError(e.t, json.Unmarshal(r.Data, &raw))
	for _, key := range []string{"as_of", "counts_mode", "accounts", "counts", "tag_gaps", "sync", "recent_changes", "history"} {
		require.Contains(e.t, raw, key)
	}
	require.True(e.t, strings.HasPrefix(string(raw["counts"]), "["), "counts is an array inline")
	require.True(e.t, strings.HasPrefix(string(raw["tag_gaps"]), "["), "tag_gaps is an array inline")
	return resp, raw
}

// expectAccounts is in_read_scope from plain SQL over the user's read
// policies.
func (e *routeEnv) expectAccounts(u routeUser, provider string) int64 {
	e.t.Helper()
	if u.all {
		return liveAccounts(e.t, e.w.DB, nil, provider)
	}
	if len(u.readIDs) == 0 {
		return 0
	}
	return liveAccounts(e.t, e.w.DB, u.readIDs, provider)
}

// requireEqualities compares every tile of resp with the oracles.
func (e *routeEnv) requireEqualities(t *testing.T, u routeUser, provider string, resp overview.Response, wantSync map[string]int64) {
	t.Helper()
	counts, gaps := expectTiles(t, e.w.DB, u.grants, provider)
	require.Equal(t, counts, resp.Counts, "counts")
	require.Equal(t, gaps, resp.TagGaps, "tag_gaps")
	require.Equal(t, e.expectAccounts(u, provider), resp.Accounts.InReadScope, "in_read_scope")
	switch {
	case !u.both():
		require.Nil(t, resp.Sync, "sync needs both codes")
	case wantSync == nil:
		require.Equal(t, &overview.SyncTile{}, resp.Sync, "no whole-read account")
	default:
		require.NotNil(t, resp.Sync)
		require.NotNil(t, resp.Sync.Summary)
		require.Equal(t, wantBuckets(wantSync), buckets(resp.Sync.Summary))
		require.Equal(t, resp.Sync.Summary.Accounts, resp.Sync.WholeAccountAccounts)
	}
	ids, byKind := expectRecent(t, e.w, u.grants, provider, time.Time(resp.AsOf))
	require.Equal(t, ids, itemIDs(resp.RecentChanges.Items), "recent ids")
	require.Equal(t, byKind, resp.RecentChanges.ByKind, "by_kind")
	require.Equal(t, 24, resp.RecentChanges.WindowHours)
	require.Equal(t, "inline", resp.CountsMode)
}

var (
	resourceOnly = []string{permissions.PermAssetsResourceRead}
	bothCodeList = []string{permissions.PermAssetsResourceRead, permissions.PermAssetsSyncRead}
)

func TestOverviewRouteEqualities(t *testing.T) {
	e := newRouteEnv(t)
	type shape struct {
		name     string
		policies []models.AssetAccessPolicy
		// sync buckets for both codes per provider ("" and "aliyun"); nil
		// means {0, null}.
		sync map[string]map[string]int64
	}
	wholeASync := map[string]map[string]int64{"": {"accounts": 1, "complete": 1}}
	shapes := []shape{
		{"whole A", []models.AssetAccessPolicy{e.wholeOf(e.w.A.ID)}, wholeASync},
		{"split A", e.splitA(), nil},
		{"conditional M", []models.AssetAccessPolicy{e.conditionalM()}, nil},
		{"action L read A", []models.AssetAccessPolicy{e.actionOn(e.w.L.ID), e.wholeOf(e.w.A.ID)}, wholeASync},
		{"zero grants", nil, nil},
	}
	var auditBefore int64
	require.NoError(t, e.w.DB.Model(&models.AuditLog{}).Count(&auditBefore).Error)
	positive := map[string]bool{}
	for i, s := range shapes {
		for _, codes := range [][]string{resourceOnly, bothCodeList} {
			u := e.user(fmt.Sprintf("eq-%d-%d", i, len(codes)), codes, s.policies...)
			for _, provider := range []string{"", "aliyun"} {
				t.Run(fmt.Sprintf("%s/%d codes/%q", s.name, len(codes), provider), func(t *testing.T) {
					resp, _ := e.overview(u, provider)
					var want map[string]int64
					if s.sync != nil {
						want = s.sync[provider]
					}
					e.requireEqualities(t, u, provider, resp, want)
					if len(resp.Counts) > 0 {
						positive[s.name] = true
					}
					if provider == "aliyun" {
						for _, c := range resp.Counts {
							require.Equal(t, "aliyun", c.Provider)
						}
						for _, it := range resp.RecentChanges.Items {
							require.Equal(t, "aliyun", it.Provider)
						}
					}
				})
			}
		}
	}
	// Positive controls: every non-zero shape reads rows; the zero shape none.
	for _, s := range shapes[:4] {
		require.True(t, positive[s.name], s.name)
	}
	require.False(t, positive["zero grants"])
	var auditAfter int64
	require.NoError(t, e.w.DB.Model(&models.AuditLog{}).Count(&auditAfter).Error)
	require.Equal(t, auditBefore, auditAfter, "overview reads write no audit rows")
}

// requireClockFields checks every clock-derived field against the
// response's own as_of.
func requireClockFields(t *testing.T, resp overview.Response) {
	t.Helper()
	asOf := time.Time(resp.AsOf)
	require.False(t, asOf.IsZero())
	require.True(t, asOf.Equal(time.Time(resp.RecentChanges.Window.Until)), "window.until = as_of")
	require.True(t, asOf.Add(-24*time.Hour).Equal(time.Time(resp.RecentChanges.Window.Since)), "window.since = as_of - 24h")
	require.NotNil(t, resp.History.RetentionHorizon)
	require.True(t, asOf.Add(-180*24*time.Hour).Equal(time.Time(*resp.History.RetentionHorizon)), "retention_horizon = as_of - 180d")
	if resp.Sync != nil && resp.Sync.Summary != nil {
		require.True(t, asOf.Equal(resp.Sync.Summary.AsOf), "sync.summary.as_of = as_of")
	}
}

// stable drops every clock-derived field.
func stable(resp overview.Response) overview.Response {
	resp.AsOf = history.Instant{}
	resp.RecentChanges.Window = history.Window{}
	resp.History.RetentionHorizon = nil
	if resp.Sync != nil && resp.Sync.Summary != nil {
		s := *resp.Sync.Summary
		s.AsOf = time.Time{}
		tile := *resp.Sync
		tile.Summary = &s
		resp.Sync = &tile
	}
	return resp
}

func TestOverviewRouteHiddenRowsInvisible(t *testing.T) {
	e := newRouteEnv(t)
	users := []routeUser{
		e.user("hid-m", bothCodeList, e.conditionalM()),
		e.user("hid-a", bothCodeList, e.wholeOf(e.w.A.ID)),
		e.user("hid-split", bothCodeList, e.splitA()...),
		e.user("hid-zero", bothCodeList),
	}
	before := make([]overview.Response, len(users))
	for i, u := range users {
		before[i], _ = e.overview(u, "")
		requireClockFields(t, before[i])
	}
	require.NotNil(t, before[1].Sync.Summary, "the whole-A reader has a summary")
	require.Contains(t, before[0].Counts, overview.CountRow{Family: "instance", Provider: "aliyun", Region: "cn-hangzhou", Live: 1}, "positive control: M's prod row")
	require.NotEmpty(t, before[0].RecentChanges.Items)

	require.NoError(t, e.w.DB.Exec("DELETE FROM assets_changes WHERE cloud_account_id = ? AND family = 'instance' AND asset_row_id = ?", e.m.ID, e.mHid.ID).Error)
	require.NoError(t, e.w.DB.Exec("DELETE FROM aliyun_instances WHERE id = ?", e.mHid.ID).Error)

	for i, u := range users {
		after, _ := e.overview(u, "")
		requireClockFields(t, after)
		require.Equal(t, stable(before[i]), stable(after), "user %d: hidden rows never contributed", i)
	}
}

func TestOverviewRouteGrantReResolution(t *testing.T) {
	e := newRouteEnv(t)
	u := e.user("reresolve", resourceOnly, e.wholeOf(e.w.A.ID))
	first, _ := e.overview(u, "")
	require.EqualValues(t, 1, first.Accounts.InReadScope)
	e.requireEqualities(t, u, "", first, nil)
	for _, c := range first.Counts {
		require.Equal(t, "aws", c.Provider)
	}

	e.insertPolicy(u.id, "reresolve-l", e.wholeOf(e.w.L.ID))
	u.grants = e.resolve(u.id)
	u.readIDs = append(u.readIDs, e.w.L.ID)
	second, _ := e.overview(u, "")
	require.EqualValues(t, 2, second.Accounts.InReadScope)
	e.requireEqualities(t, u, "", second, nil)
	var aliyun int64
	for _, c := range second.Counts {
		if c.Provider == "aliyun" {
			aliyun += c.Live
		}
	}
	require.Positive(t, aliyun, "the second request reads L")
}

func TestOverviewRouteItemSync(t *testing.T) {
	e := newRouteEnv(t)
	users := []routeUser{
		e.user("sync-whole-a", bothCodeList, e.wholeOf(e.w.A.ID)),
		e.user("sync-res-a", resourceOnly, e.wholeOf(e.w.A.ID)),
		e.user("sync-split-a", bothCodeList, e.splitA()...),
		e.user("sync-all", bothCodeList, e.allAccounts()),
		e.user("sync-res-all", resourceOnly, e.allAccounts()),
		e.user("sync-m", bothCodeList, e.conditionalM()),
	}
	sawSync := 0
	for _, u := range users {
		resp, _ := e.overview(u, "")
		require.NotEmpty(t, resp.RecentChanges.Items, u.id)
		for _, it := range resp.RecentChanges.Items {
			whole := u.all || slices.Contains(u.wholeIDs, it.CloudAccountID)
			want := u.both() && it.Source == "sync" && whole
			require.Equal(t, want, it.Sync != nil, "user %d change %d", u.id, it.ID)
			if it.Sync != nil {
				sawSync++
			}
		}
	}
	require.Positive(t, sawSync, "positive control")
}

func TestOverviewRouteZeroGrants(t *testing.T) {
	e := newRouteEnv(t)
	u := e.user("zero", bothCodeList)
	// The module's reaper runs its first pass asynchronously at Wire; wait
	// for its last statement (the empty planning-head select) so its
	// statements cannot interleave with the request's.
	waitReaperPass(t, e.sql)
	e.sql.take()
	resp, _ := e.overview(u, "")
	sqls := e.sql.take()
	// Statements before the clock are the middleware's policy resolution;
	// the service's statements start at the clock.
	start := slices.IndexFunc(sqls, func(s string) bool { return strings.Contains(s, "clock_timestamp()") })
	require.GreaterOrEqual(t, start, 0, "%v", sqls)
	for _, s := range sqls[:start] {
		require.NotContains(t, s, "assets_", "no asset statement before the snapshot: %s", s)
	}
	service := sqls[start:]
	require.Len(t, service, 3, "%v", service)
	require.Contains(t, service[1], "SET LOCAL jit = off")
	require.Contains(t, service[2], "goose_db_version")
	require.Empty(t, resp.Counts)
	require.Empty(t, resp.TagGaps)
	require.Zero(t, resp.Accounts.InReadScope)
	require.Equal(t, &overview.SyncTile{}, resp.Sync)
	require.Empty(t, resp.RecentChanges.Items)
	require.Len(t, resp.RecentChanges.ByKind, 5)
	for k, v := range resp.RecentChanges.ByKind {
		require.Zero(t, v, k)
	}
}

func TestOverviewRouteDeletedAccountHidden(t *testing.T) {
	e := newRouteEnv(t)
	closedRound(t, e.w.DB, e.w.C.ID, "eu-west-1", true)
	u := e.user("deleted-all", bothCodeList, e.allAccounts())
	resp, _ := e.overview(u, "")
	e.requireEqualities(t, u, "", resp, map[string]int64{"accounts": 5, "complete": 1, "partial": 1, "missing": 3})
	require.EqualValues(t, 5, resp.Accounts.InReadScope, "A, B, L, G and M; never C")
	for _, it := range resp.RecentChanges.Items {
		require.NotEqual(t, e.w.C.ID, it.CloudAccountID)
	}
	require.NotContains(t, itemIDs(resp.RecentChanges.Items), e.cRow.ID)
	var cLive int64
	require.NoError(t, e.w.DB.Raw("SELECT count(*) FROM aws_instances WHERE cloud_account_id = ? AND deleted_at IS NULL", e.w.C.ID).Scan(&cLive).Error)
	require.Positive(t, cLive, "C keeps live rows that the counts leave out")
}

func TestOverviewRouteProviderBinding(t *testing.T) {
	e := newRouteEnv(t)
	u := e.user("binding", resourceOnly, e.wholeOf(e.w.A.ID))
	for _, q := range []string{"provider=", "provider=azure", "provider=AWS"} {
		r := e.get(u, q)
		require.Equal(t, http.StatusBadRequest, r.Status, "%s: %s", q, r.Body)
		require.Equal(t, 40002, r.Code, q)
		require.Equal(t, "common.validation", r.MessageKey, q)
	}
	for _, q := range []string{"", "provider=gcp"} {
		require.Equal(t, http.StatusOK, e.get(u, q).Status, q)
	}
	denied := e.user("binding-denied", []string{permissions.PermAssetsSyncRead}, e.wholeOf(e.w.A.ID))
	e.sql.take()
	r := e.get(denied, "")
	require.Equal(t, http.StatusForbidden, r.Status, "%s", r.Body)
	require.Zero(t, countContaining(e.sql.take(), "clock_timestamp()"), "no snapshot opens on a 403")
}

// waitReaperPass drains captured statements until the reaper's first pass
// has issued its final select, or fails after a timeout.
func waitReaperPass(t *testing.T, c *captureLogger) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		for _, s := range c.take() {
			if strings.Contains(s, "r.resource_type = 'planning'") && strings.Contains(s, "SKIP LOCKED") {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("reaper first pass not observed")
}
