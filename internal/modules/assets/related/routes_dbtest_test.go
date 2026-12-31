//go:build dbtest

package related_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ArkGravity/optimus/internal/infra/crypto"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest/relworld"
	"github.com/ArkGravity/optimus/internal/modules/assets/module"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
)

// sqlCapture keeps the interpolated SQL of every statement of the module.
type sqlCapture struct {
	logger.Interface
	mu   sync.Mutex
	sqls []string
}

func (c *sqlCapture) LogMode(logger.LogLevel) logger.Interface { return c }
func (c *sqlCapture) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	s, _ := fc()
	c.mu.Lock()
	c.sqls = append(c.sqls, s)
	c.mu.Unlock()
}
func (c *sqlCapture) take() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.sqls
	c.sqls = nil
	return out
}

// assetStatements returns the statements that name an asset table.
func assetStatements(sqls []string) []string {
	var out []string
	for _, s := range sqls {
		if namesAssetTable(s) {
			out = append(out, s)
		}
	}
	return out
}

func namesAssetTable(s string) bool {
	for _, f := range []string{"instance", "vpc", "subnet", "firewall", "database"} {
		for _, p := range []string{"aws", "aliyun", "gcp"} {
			if strings.Contains(s, relworld.TableOf(p, f)) {
				return true
			}
		}
	}
	return false
}

type relatedReply struct {
	Status     int
	Body       []byte
	Code       int    `json:"code"`
	MessageKey string `json:"message_key"`
	Data       *struct {
		AsOf     string `json:"as_of"`
		AssetKey string `json:"asset_key"`
		Groups   []struct {
			Group string `json:"group"`
		} `json:"groups"`
	} `json:"data"`
}

// TestRelatedRoutes drives the five related routes through module.Wire and
// MountRoutes with JWT auth, the active-user check, the permission cache
// and the data scope middleware.
func TestRelatedRoutes(t *testing.T) {
	w := relworld.New(t)
	_, err := permissions.Register(context.Background(), w.DB, permissions.All)
	require.NoError(t, err)
	// Soft-deleted sources in A, one per family.
	deleted := map[string]string{
		"instance": w.Add(t, "instance", relworld.R{Acct: "A", Region: relworld.AWSR1, Name: "del-i", Net: "vpc-x", Refs: []string{}, Deleted: true}),
		"vpc":      w.Add(t, "vpc", relworld.R{Acct: "A", Region: relworld.AWSR1, Name: "del-v", Ref: "vpc-del", Deleted: true}),
		"subnet":   w.Add(t, "subnet", relworld.R{Acct: "A", Region: relworld.AWSR1, Name: "del-s", Native: "sn-del", Net: "vpc-del", Deleted: true}),
		"firewall": w.Add(t, "firewall", relworld.R{Acct: "A", Region: relworld.AWSR1, Name: "del-f", Native: "sg-del", Net: "vpc-del", Deleted: true}),
		"database": w.Add(t, "database", relworld.R{Acct: "A", Region: relworld.AWSR1, Name: "del-d", Net: "vpc-del", Deleted: true}),
	}

	logged, capture := func() (*gorm.DB, *sqlCapture) {
		c := &sqlCapture{Interface: logger.Discard}
		return w.DB.Session(&gorm.Session{Logger: c}), c
	}()
	gin.SetMode(gin.TestMode)
	m := module.Wire(context.Background(), module.Input{DB: logged})
	t.Cleanup(func() { require.NoError(t, m.Shutdown(context.Background())) })
	signer := crypto.NewJWTSigner("related-routes-test-secret-at-least-32-bytes")
	cache := rbac.NewPermissionCache(w.DB, time.Minute)
	router := gin.New()
	m.MountRoutes(router.Group("/api/v1", middleware.JWTAuth(signer), middleware.RequireActiveUser(cache)), cache)

	// user creates an enabled user holding codes and, when wholeA, a
	// whole-account read of A.
	user := func(name string, codes []string, wholeA bool) string {
		u := models.User{Username: name, Email: name + "@example.test", PasswordHash: "unused", Status: "enabled"}
		require.NoError(t, w.DB.Create(&u).Error)
		role := models.Role{Code: "r-" + name, Name: name}
		require.NoError(t, w.DB.Create(&role).Error)
		require.NoError(t, w.DB.Create(&models.UserRole{UserID: u.ID, RoleID: role.ID}).Error)
		for _, code := range codes {
			var p models.Permission
			require.NoError(t, w.DB.Where("code = ?", code).First(&p).Error)
			require.NoError(t, w.DB.Create(&models.RolePermission{RoleID: role.ID, PermissionID: p.ID}).Error)
		}
		if wholeA {
			a := w.Accounts["A"]
			require.NoError(t, w.DB.Create(&models.AssetAccessPolicy{
				Name: name + "-a", UserID: &u.ID, Kind: "resource_read", AccountMode: "one", CloudAccountID: &a,
				Families: models.StringArray{"database", "firewall", "instance", "network"}, Regions: models.StringArray{},
				TagPresent: models.StringArray{}, TagExact: datatypes.JSON(`{}`),
			}).Error)
		}
		token, err := signer.Sign(crypto.JWTClaims{UserID: u.ID}, time.Hour)
		require.NoError(t, err)
		return token
	}
	reader := user("reader", []string{permissions.PermAssetsResourceRead}, true)
	noPerm := user("noperm", nil, true)
	zero := user("zero", []string{permissions.PermAssetsResourceRead}, false)

	get := func(t *testing.T, token, path string) relatedReply {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/assets"+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		router.ServeHTTP(rec, req)
		var r relatedReply
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &r), rec.Body.String())
		r.Status, r.Body = rec.Code, rec.Body.Bytes()
		return r
	}
	dbClock := func() time.Time {
		var now time.Time
		require.NoError(t, w.DB.Raw("SELECT clock_timestamp()").Scan(&now).Error)
		return now
	}
	var auditBefore int64
	require.NoError(t, w.DB.Raw("SELECT count(*) FROM audit_logs").Scan(&auditBefore).Error)

	routes := []struct {
		plural, family, source, hidden string
		groups                         []string
	}{
		{"instances", "instance", "aw-v21-i01", "al-v21-i01", []string{"R1", "R2", "R3"}},
		{"vpcs", "vpc", "aw-v21", "al-v21", []string{"R9.rev", "R1.rev", "R5.rev", "R8.rev"}},
		{"subnets", "subnet", "aw-s21", "al-s21", []string{"R9", "R2.rev", "R6.rev"}},
		{"firewalls", "firewall", "aw-f21", "al-f21", []string{"R8", "R3.rev", "R7.rev"}},
		{"databases", "database", "aw-v21-d01", "al-v21-d01", []string{"R5", "R6", "R7"}},
	}
	var notFound []byte
	for _, rt := range routes {
		t.Run(rt.plural, func(t *testing.T) {
			path := func(key string) string { return "/" + rt.plural + "/" + key + "/related" }
			key := w.Key(t, rt.source)
			before := dbClock()
			r := get(t, reader, path(key))
			after := dbClock()
			require.Equal(t, http.StatusOK, r.Status, string(r.Body))
			require.Zero(t, r.Code)
			require.Equal(t, key, r.Data.AssetKey)
			ids := []string{}
			for _, g := range r.Data.Groups {
				ids = append(ids, g.Group)
			}
			require.Equal(t, rt.groups, ids, "registry group order")
			asOf, err := time.Parse(time.RFC3339Nano, r.Data.AsOf)
			require.NoError(t, err)
			require.False(t, asOf.Before(before.Truncate(time.Microsecond)), "as_of %s after %s", asOf, before)
			require.False(t, asOf.After(after), "as_of %s before %s", asOf, after)

			// Hidden, absent and soft-deleted sources: one 40401 body.
			for label, k := range map[string]string{
				"hidden":  w.Key(t, rt.hidden),
				"absent":  fmt.Sprintf("aws:%s:987654321", rt.family),
				"deleted": deleted[rt.family],
			} {
				nf := get(t, reader, path(k))
				require.Equal(t, http.StatusNotFound, nf.Status, "%s: %s", label, nf.Body)
				require.Equal(t, 40401, nf.Code, label)
				require.Equal(t, "common.not_found", nf.MessageKey, label)
				if notFound == nil {
					notFound = nf.Body
				}
				require.Equal(t, string(notFound), string(nf.Body), "%s %s: identical 40401 body", rt.plural, label)
			}

			// A user without assets:resource:read is refused before the scope read.
			require.Equal(t, http.StatusForbidden, get(t, noPerm, path(key)).Status)

			// A zero-grant user gets 40401 and runs no asset statement.
			capture.take()
			z := get(t, zero, path(key))
			require.Equal(t, http.StatusNotFound, z.Status, string(z.Body))
			require.Equal(t, string(notFound), string(z.Body))
			require.Empty(t, assetStatements(capture.take()), "zero grants run no asset statement")
		})
	}

	t.Run("wrong family key", func(t *testing.T) {
		r := get(t, reader, "/instances/aws:vpc:1/related")
		require.Equal(t, http.StatusBadRequest, r.Status, string(r.Body))
		require.Equal(t, 40002, r.Code)
		require.Equal(t, "common.validation", r.MessageKey)
	})

	var auditAfter int64
	require.NoError(t, w.DB.Raw("SELECT count(*) FROM audit_logs").Scan(&auditAfter).Error)
	require.Equal(t, auditBefore, auditAfter, "related reads write no audit rows")
}
