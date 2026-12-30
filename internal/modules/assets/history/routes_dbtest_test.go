//go:build dbtest

package history_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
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
	"github.com/ArkGravity/optimus/internal/modules/assets/module"
	"github.com/ArkGravity/optimus/internal/modules/assets/scope"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
)

// routeEnv drives the production-mounted history routes (module.Wire and
// MountRoutes) with JWT auth, the active-user check and a real permission
// cache over the Task 2 world. Every statement of the module runs through
// the capture logger.
type routeEnv struct {
	t      *testing.T
	w      *historyworld.World
	router *gin.Engine
	signer *crypto.JWTSigner
	sql    *captureLogger
}

// routeUser is one caller: its ID, bearer token and resolved grants.
type routeUser struct {
	id     uint64
	token  string
	grants scope.Grants
	sync   bool // holds assets:sync:read
}

func newRouteEnv(t *testing.T) *routeEnv {
	t.Helper()
	w := historyworld.Build(t)
	_, err := permissions.Register(context.Background(), w.DB, permissions.All)
	require.NoError(t, err)
	logged, capture := captured(w.DB)
	m := module.Wire(context.Background(), module.Input{DB: logged, Config: config.AssetsConfig{ChangeRecordsEnabled: true, ChangeRetentionDays: 180}})
	t.Cleanup(func() { require.NoError(t, m.Shutdown(context.Background())) })
	signer := crypto.NewJWTSigner("history-routes-test-secret-at-least-32-bytes")
	cache := rbac.NewPermissionCache(w.DB, time.Minute)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	m.MountRoutes(router.Group("/api/v1", middleware.JWTAuth(signer), middleware.RequireActiveUser(cache)), cache)
	return &routeEnv{t: t, w: w, router: router, signer: signer, sql: capture}
}

// user creates an enabled user with a fresh role holding codes and the
// given resource_read policies, then resolves its grants.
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
	for i := range policies {
		p := policies[i]
		p.Name, p.UserID, p.Kind = fmt.Sprintf("%s-%d", name, i), &u.ID, "resource_read"
		if p.Regions == nil {
			p.Regions = models.StringArray{}
		}
		p.TagPresent, p.TagExact = models.StringArray{}, datatypes.JSON(`{}`)
		require.NoError(e.t, gdb.Create(&p).Error)
	}
	token, err := e.signer.Sign(crypto.JWTClaims{UserID: u.ID}, time.Hour)
	require.NoError(e.t, err)
	g, err := scope.NewResolver(gdb).Resolve(context.Background(), nil, u.ID)
	require.NoError(e.t, err)
	return routeUser{id: u.ID, token: token, grants: g, sync: slices.Contains(codes, permissions.PermAssetsSyncRead)}
}

var policyFamilies = models.StringArray{"database", "firewall", "instance", "network"}

// wholeA is a whole-account read of A; partialB reads B's instances in
// us-east-1 only.
func (e *routeEnv) wholeA() models.AssetAccessPolicy {
	return models.AssetAccessPolicy{AccountMode: "one", CloudAccountID: &e.w.A.ID, Families: policyFamilies}
}

func (e *routeEnv) partialB() models.AssetAccessPolicy {
	return models.AssetAccessPolicy{AccountMode: "one", CloudAccountID: &e.w.B.ID, Families: models.StringArray{"instance"}, Regions: models.StringArray{"us-east-1"}}
}

// reply is one decoded envelope plus the raw body.
type reply struct {
	Status     int
	Body       []byte
	Code       int             `json:"code"`
	MessageKey string          `json:"message_key"`
	Data       json.RawMessage `json:"data"`
}

func (e *routeEnv) get(u routeUser, path string) reply {
	e.t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/assets"+path, nil)
	req.Header.Set("Authorization", "Bearer "+u.token)
	e.router.ServeHTTP(rec, req)
	var r reply
	require.NoError(e.t, json.Unmarshal(rec.Body.Bytes(), &r), rec.Body.String())
	r.Status, r.Body = rec.Code, rec.Body.Bytes()
	return r
}

// page is the decoded data of a list or timeline response.
type page struct {
	Items       []map[string]any `json:"items"`
	OlderCursor *string          `json:"older_cursor"`
	NewerCursor *string          `json:"newer_cursor"`
	History     map[string]any   `json:"history"`
	Window      map[string]any   `json:"window"`
	Coverage    map[string]any   `json:"coverage"`
	Raw         map[string]any   `json:"-"`
}

func (e *routeEnv) page(u routeUser, path string) page {
	e.t.Helper()
	r := e.get(u, path)
	require.Equal(e.t, http.StatusOK, r.Status, "%s: %s", path, r.Body)
	var p page
	require.NoError(e.t, json.Unmarshal(r.Data, &p))
	require.NoError(e.t, json.Unmarshal(r.Data, &p.Raw))
	require.NotNil(e.t, p.Items, "items is never null")
	return p
}

func requireValidation400(t *testing.T, r reply, label string) {
	t.Helper()
	require.Equal(t, http.StatusBadRequest, r.Status, "%s: %s", label, r.Body)
	require.Equal(t, 40002, r.Code, label)
	require.Equal(t, "common.validation", r.MessageKey, label)
}

func itemIDs(items []map[string]any) []uint64 {
	out := make([]uint64, len(items))
	for i, it := range items {
		out[i] = uint64(it["id"].(float64))
	}
	return out
}

// windowQuery is the explicit W window of the world.
func (e *routeEnv) windowQuery(extra url.Values) string {
	q := url.Values{"since": {e.w.Since.Format(time.RFC3339Nano)}, "until": {e.w.Until.Format(time.RFC3339Nano)}}
	for k, v := range extra {
		q[k] = v
	}
	return q.Encode()
}

// walkList follows older_cursor from the first page and returns every ID.
func (e *routeEnv) walkList(u routeUser, extra url.Values) ([]uint64, []map[string]any) {
	e.t.Helper()
	var ids []uint64
	var items []map[string]any
	q := url.Values{"size": {"100"}}
	for k, v := range extra {
		q[k] = v
	}
	for i := 0; ; i++ {
		require.Less(e.t, i, 20, "runaway walk")
		p := e.page(u, "/changes?"+e.windowQuery(q))
		ids = append(ids, itemIDs(p.Items)...)
		items = append(items, p.Items...)
		if p.OlderCursor == nil {
			return ids, items
		}
		q.Set("cursor", *p.OlderCursor)
	}
}

// assetChanges is every change row of one asset, newest first.
func (e *routeEnv) assetChanges(a historyworld.Asset) []uint64 {
	var rows []models.AssetsChange
	for _, c := range e.w.Changes {
		if c.CloudAccountID == a.AccountID && c.Provider == a.Provider && c.Family == a.Family && c.AssetRowID == a.ID {
			rows = append(rows, c)
		}
	}
	slices.SortFunc(rows, func(x, y models.AssetsChange) int {
		if c := y.ObservedAt.Compare(x.ObservedAt); c != 0 {
			return c
		}
		return int(int64(y.ID) - int64(x.ID))
	})
	out := make([]uint64, len(rows))
	for i, r := range rows {
		out[i] = r.ID
	}
	return out
}

// addRecent inserts n updated rows on asset a inside the last hour.
func (e *routeEnv) addRecent(a historyworld.Asset, n int) {
	e.t.Helper()
	for k := range n {
		at := e.w.Until.Add(-time.Hour + time.Duration(k)*time.Second).UTC()
		prev := at.Add(-time.Minute)
		run, round, trigger := uint64(9000+k), uint64(8000), "manual"
		c := e.w.InsertChange(e.t, models.AssetsChange{CloudAccountID: a.AccountID, Provider: a.Provider, Family: a.Family, AssetRowID: a.ID,
			NativeID: a.Name, Region: a.Region, Kind: "updated", Evidence: "sweep", Source: "sync", ProjectionVersion: 1,
			ObservedAt: at, PreviousObservedAt: &prev, ScopeRevision: 1, ChangedFields: models.StringArray{"status"},
			Before: datatypes.JSON(`{"status":"a"}`), After: datatypes.JSON(`{"status":"b"}`), RunID: &run, RoundID: &round, Trigger: &trigger})
		e.w.Changes[c.ID] = c
	}
}

var plurals = map[string]string{"instance": "instances", "vpc": "vpcs", "subnet": "subnets", "firewall": "firewalls", "database": "databases"}

func timelinePath(a historyworld.Asset, query string) string {
	p := "/" + plurals[a.Family] + "/" + a.Key() + "/changes"
	if query != "" {
		p += "?" + query
	}
	return p
}

func TestRoutesParameterPresence(t *testing.T) {
	e := newRouteEnv(t)
	u := e.user("presence", []string{permissions.PermAssetsResourceRead}, e.wholeA(), e.partialB())
	busy := e.w.Asset(t, e.w.A.ID, "web-a-instance-1")
	e.addRecent(busy, 25)

	t.Run("list size", func(t *testing.T) {
		require.Len(t, e.page(u, "/changes").Items, 50, "omitted size is 50 in the default window")
		requireValidation400(t, e.get(u, "/changes?size=0"), "size=0")
		require.Len(t, e.page(u, "/changes?size=100").Items, historyworld.RecentReadable+25)
		requireValidation400(t, e.get(u, "/changes?size=101"), "size=101")
		requireValidation400(t, e.get(u, "/changes?size="), "size=")
	})
	t.Run("list account_id", func(t *testing.T) {
		all, _ := e.walkList(u, nil)
		onlyA, _ := e.walkList(u, url.Values{"account_id": {strconv.FormatUint(e.w.A.ID, 10)}})
		var accounts []uint64
		for _, id := range all {
			if c := e.w.Changes[id]; !slices.Contains(accounts, c.CloudAccountID) {
				accounts = append(accounts, c.CloudAccountID)
			}
		}
		require.ElementsMatch(t, []uint64{e.w.A.ID, e.w.B.ID}, accounts, "an omitted account_id means no filter")
		require.Less(t, len(onlyA), len(all))
		for _, id := range onlyA {
			require.Equal(t, e.w.A.ID, e.w.Changes[id].CloudAccountID)
		}
		requireValidation400(t, e.get(u, "/changes?account_id=0"), "account_id=0")
		requireValidation400(t, e.get(u, "/changes?account_id="), "account_id=")
	})
	t.Run("list newer without cursor is the first page", func(t *testing.T) {
		first := e.page(u, "/changes?size=7")
		newer := e.page(u, "/changes?size=7&direction=newer")
		require.Equal(t, itemIDs(first.Items), itemIDs(newer.Items))
		require.Nil(t, newer.NewerCursor, "the first page claims no newer page")
		require.NotNil(t, newer.OlderCursor)
	})
	t.Run("timeline size", func(t *testing.T) {
		all := e.assetChanges(busy)
		require.Greater(t, len(all), 21)
		p := e.page(u, timelinePath(busy, ""))
		require.Equal(t, all[:20], itemIDs(p.Items), "omitted size is 20")
		require.NotNil(t, p.OlderCursor)
		require.Nil(t, p.NewerCursor)
		requireValidation400(t, e.get(u, timelinePath(busy, "size=0")), "timeline size=0")
		require.Equal(t, all, itemIDs(e.page(u, timelinePath(busy, "size=100")).Items))
		requireValidation400(t, e.get(u, timelinePath(busy, "size=101")), "timeline size=101")
		requireValidation400(t, e.get(u, timelinePath(busy, "direction=")), "timeline direction=")
	})
	t.Run("timelines read only cursor, direction and size", func(t *testing.T) {
		want := itemIDs(e.page(u, timelinePath(busy, "")).Items)
		for _, q := range []string{"account_id=0", "since=garbage", "kind=nope", "region="} {
			require.Equal(t, want, itemIDs(e.page(u, timelinePath(busy, q)).Items), q)
		}
	})
}

func TestRoutesPreEpochCursorEmpty(t *testing.T) {
	e := newRouteEnv(t)
	u := e.user("epoch", []string{permissions.PermAssetsResourceRead}, e.wholeA())
	cursor := base64.RawURLEncoding.EncodeToString([]byte("-1.5"))
	for _, dir := range []string{"older", "newer"} {
		p := e.page(u, "/changes?cursor="+cursor+"&direction="+dir)
		require.Empty(t, p.Items, dir)
		require.Contains(t, p.Raw, "older_cursor")
		require.Contains(t, p.Raw, "newer_cursor")
		require.Nil(t, p.OlderCursor, dir)
		require.Nil(t, p.NewerCursor, dir)
	}
}

func TestRoutesRequireResourceRead(t *testing.T) {
	e := newRouteEnv(t)
	denied := e.user("denied", []string{permissions.PermAssetsSyncRead, permissions.PermAssetsAccountRead}, e.wholeA())
	reader := e.user("reader", []string{permissions.PermAssetsResourceRead}, e.wholeA())
	paths := []string{"/changes"}
	for _, fam := range historyworld.Families {
		paths = append(paths, timelinePath(e.w.Asset(t, e.w.A.ID, "web-a-"+fam+"-1"), ""))
	}
	historyTables := []string{"assets_changes", "goose_db_version", "assets_sync_units"}
	e.sql.take()
	for _, path := range paths {
		r := e.get(denied, path)
		require.Equal(t, http.StatusForbidden, r.Status, "%s: %s", path, r.Body)
		require.Empty(t, naming(e.sql.take(), historyTables...), "%s: no history statement runs", path)
	}
	// Positive control: the same paths read history for a resource reader.
	for _, path := range paths {
		require.Equal(t, http.StatusOK, e.get(reader, path).Status, path)
		require.NotEmpty(t, naming(e.sql.take(), "assets_changes"), path)
	}
}

func TestRoutesScopeAndCodes(t *testing.T) {
	e := newRouteEnv(t)
	var auditBefore int64
	require.NoError(t, e.w.DB.Model(&models.AuditLog{}).Count(&auditBefore).Error)
	users := map[string]routeUser{
		"resource read":     e.user("res", []string{permissions.PermAssetsResourceRead}, e.wholeA(), e.partialB()),
		"sync and resource": e.user("both", []string{permissions.PermAssetsResourceRead, permissions.PermAssetsSyncRead}, e.wholeA(), e.partialB()),
	}
	requireNullable := func(t *testing.T, item map[string]any, label string) {
		for _, key := range []string{"sync", "previous_observed_at", "asset_deleted_at", "before", "after"} {
			require.Contains(t, item, key, "%s: %s is always present", label, key)
		}
	}
	for name, u := range users {
		t.Run(name, func(t *testing.T) {
			ids, items := e.walkList(u, nil)
			want := historyworld.Oracle(t, e.w, u.grants, e.w.Window(100), time.Now())
			require.Equal(t, want, ids, "the list equals the read rule")
			var sawA, sawB bool
			for i, item := range items {
				c := e.w.Changes[ids[i]]
				sawA = sawA || c.CloudAccountID == e.w.A.ID
				sawB = sawB || c.CloudAccountID == e.w.B.ID
				requireNullable(t, item, "list")
				if c.Kind != "updated" {
					require.Nil(t, item["previous_observed_at"])
				}
				wantSync := u.sync && c.Source == "sync" && c.CloudAccountID == e.w.A.ID
				require.Equal(t, wantSync, item["sync"] != nil, "change %d", c.ID)
			}
			require.True(t, sawA && sawB, "both the whole and the partial account contribute")
			// A hidden row of B (eu-west-1) never appears.
			hidden := e.w.Asset(t, e.w.B.ID, "web-b-instance-1")
			for _, id := range ids {
				c := e.w.Changes[id]
				require.False(t, c.CloudAccountID == hidden.AccountID && c.Family == "instance" && c.AssetRowID == hidden.ID)
			}

			for _, fam := range historyworld.Families {
				a := e.w.Asset(t, e.w.A.ID, "web-a-"+fam+"-1")
				p := e.page(u, timelinePath(a, "size=100"))
				require.Equal(t, e.assetChanges(a), itemIDs(p.Items), fam)
				require.Contains(t, p.Raw, "coverage")
				require.Equal(t, u.sync, p.Coverage != nil, "%s: coverage only with both codes on a whole account", fam)
				require.NotNil(t, p.Raw["earliest_retained_at"], fam)
				for _, item := range p.Items {
					requireNullable(t, item, fam)
					require.Equal(t, u.sync && item["source"] == "sync", item["sync"] != nil, fam)
				}
				// B: only its us-east-1 instances are readable, without facts.
				if fam == "instance" {
					visible := e.w.Asset(t, e.w.B.ID, "db-b-instance-2")
					bp := e.page(u, timelinePath(visible, "size=100"))
					require.Equal(t, e.assetChanges(visible), itemIDs(bp.Items))
					require.Contains(t, bp.Raw, "coverage")
					require.Nil(t, bp.Coverage, "a partial grant sees no coverage")
					for _, item := range bp.Items {
						require.Nil(t, item["sync"])
					}
				}
				hiddenB := e.w.Asset(t, e.w.B.ID, "web-b-"+fam+"-1")
				r := e.get(u, timelinePath(hiddenB, ""))
				require.Equal(t, http.StatusNotFound, r.Status, fam)
				require.Equal(t, 40401, r.Code, fam)
			}
		})
	}
	var auditAfter int64
	require.NoError(t, e.w.DB.Model(&models.AuditLog{}).Count(&auditAfter).Error)
	require.Equal(t, auditBefore, auditAfter, "history reads write no audit rows")
}

// TestTimelineKeyParityWithDetail: each timeline resolves keys exactly as
// its family detail with include_deleted=true. Subnets are covered with the
// subnet detail in Task 5 (ruling X2).
func TestTimelineKeyParityWithDetail(t *testing.T) {
	e := newRouteEnv(t)
	u := e.user("parity", []string{permissions.PermAssetsResourceRead}, e.wholeA(), e.partialB())
	const missing = "922337203685477"
	var notFound []reply
	// The subnet detail answers hidden and missing keys with the same 40401
	// envelope as the timelines (Task 5, ruling X2).
	for _, fam := range []string{"instance", "vpc", "subnet", "firewall", "database"} {
		t.Run(fam, func(t *testing.T) {
			plural := plurals[fam]
			detail := func(key string) reply { return e.get(u, "/"+plural+"/"+key+"?include_deleted=true") }
			timeline := func(key string) reply { return e.get(u, "/"+plural+"/"+key+"/changes?size=100") }
			assets := []historyworld.Asset{
				e.w.Asset(t, e.w.A.ID, "web-a-"+fam+"-1"),    // live, whole account
				e.w.Asset(t, e.w.A.ID, "web-a-"+fam+"-gone"), // deleted, whole account
				e.w.Asset(t, e.w.B.ID, "db-b-"+fam+"-2"),     // us-east-1 on B: visible for instances only
				e.w.Asset(t, e.w.B.ID, "web-b-"+fam+"-1"),    // eu-west-1 on B: hidden
				e.w.Asset(t, e.w.L.ID, "web-l-"+fam+"-1"),    // ungranted Aliyun account: hidden
			}
			for _, a := range assets {
				numeric := strconv.FormatUint(a.ID, 10)
				d, tl := detail(a.Key()), timeline(a.Key())
				require.Equal(t, d.Status, tl.Status, "%s: timeline resolves like the detail", a.Name)
				if a.Provider == "aws" {
					require.Equal(t, d.Status, detail(numeric).Status, "%s numeric detail", a.Name)
					tn := timeline(numeric)
					require.Equal(t, tl.Status, tn.Status, "%s numeric timeline", a.Name)
					if tl.Status == http.StatusOK {
						var canon, num map[string]any
						require.NoError(t, json.Unmarshal(tl.Data, &canon))
						require.NoError(t, json.Unmarshal(tn.Data, &num))
						// as_of and the horizon derived from it are per request.
						for _, k := range []string{"as_of", "history"} {
							delete(canon, k)
							delete(num, k)
						}
						require.Equal(t, canon, num, "%s: numeric and canonical keys give the same page", a.Name)
					}
				}
				if tl.Status == http.StatusOK {
					var p page
					require.NoError(t, json.Unmarshal(tl.Data, &p))
					require.Equal(t, e.assetChanges(a), itemIDs(p.Items), a.Name)
				} else {
					require.Equal(t, http.StatusNotFound, tl.Status, "%s: %s", a.Name, tl.Body)
					notFound = append(notFound, tl)
					if fam == "subnet" {
						notFound = append(notFound, d)
					}
				}
			}
			require.Equal(t, http.StatusOK, timeline(assets[0].Key()).Status)
			require.Equal(t, http.StatusOK, timeline(assets[1].Key()).Status, "a whole-account reader resolves the deleted asset")
			require.Equal(t, fam == "instance", timeline(assets[2].Key()).Status == http.StatusOK)

			// Missing keys, canonical and numeric.
			for _, key := range []string{"aws:" + fam + ":" + missing, missing} {
				d := detail(key)
				require.Equal(t, http.StatusNotFound, d.Status, key)
				notFound = append(notFound, timeline(key))
				if fam == "subnet" {
					notFound = append(notFound, d)
				}
			}

			// Malformed and wrong-family keys are 40002.
			other := "aws:instance:1"
			if fam == "instance" {
				other = "aws:vpc:1"
			}
			for _, key := range []string{other, "aws:" + fam + ":0", "0", "-1", "abc", "aws:" + fam + ":x", "azure:" + fam + ":1"} {
				requireValidation400(t, timeline(url.PathEscape(key)), fam+" "+key)
				if fam == "subnet" {
					requireValidation400(t, detail(url.PathEscape(key)), "subnet detail "+key)
				}
			}
		})
	}
	// Hidden and missing keys give byte-identical 40401 envelopes on every
	// timeline, the VPC timeline included (the VPC detail keeps 43009).
	require.NotEmpty(t, notFound)
	for _, r := range notFound {
		require.Equal(t, 40401, r.Code)
		require.Equal(t, string(notFound[0].Body), string(r.Body))
	}
	vpc := e.w.Asset(t, e.w.B.ID, "web-b-vpc-1")
	r := e.get(u, "/vpcs/"+vpc.Key()+"/changes")
	require.Equal(t, http.StatusNotFound, r.Status)
	require.Equal(t, 40401, r.Code)
	require.NotEqual(t, 40401, e.get(u, "/vpcs/"+vpc.Key()).Code, "the VPC detail keeps its own code")
}
