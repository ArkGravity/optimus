//go:build dbtest

package module_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/ArkGravity/optimus/internal/infra/crypto"
	"github.com/ArkGravity/optimus/internal/infra/middleware"
	"github.com/ArkGravity/optimus/internal/infra/permissions"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/assets/assetstest/relworld"
	"github.com/ArkGravity/optimus/internal/modules/assets/module"
	"github.com/ArkGravity/optimus/internal/modules/assets/resource"
	"github.com/ArkGravity/optimus/internal/modules/rbac"
)

const drillJWT = "drill-down-route-test-secret-at-least-32-bytes"

type drillAnswer struct {
	Status int
	Code   int    `json:"code"`
	Key    string `json:"message_key"`
	Data   struct {
		Items []struct {
			AssetKey string `json:"asset_key"`
		} `json:"items"`
		Total int64 `json:"total"`
	} `json:"data"`
}

func (a drillAnswer) keys() []string {
	out := []string{}
	for _, it := range a.Data.Items {
		out = append(out, it.AssetKey)
	}
	return out
}

// TestDrillDownListRoutes drives the drill-down through the mounted list
// routes of module.Wire: exact keys and totals on the four target lists,
// with unrelated rows, cross-provider ID collisions, deleted matches and a
// gone source in the world; explicit empty parameters are 40002; the VPC
// lists never bind the fields.
func TestDrillDownListRoutes(t *testing.T) {
	w := relworld.New(t)
	_, err := permissions.Register(context.Background(), w.DB, permissions.All)
	require.NoError(t, err)
	// Deleted matches and a gone source.
	delI := w.Add(t, "instance", relworld.R{Acct: "A", Region: relworld.AWSR1, Name: "aw-v21-idel", Net: relworld.NetRef("aws", "aw-v21"), Deleted: true})
	gone := w.Add(t, "vpc", relworld.R{Acct: "A", Region: relworld.AWSR1, Name: "aw-gone-vpc", Ref: "vpc-gone", Deleted: true})
	w.Add(t, "instance", relworld.R{Acct: "A", Region: relworld.AWSR1, Name: "aw-gone-i1", Net: "vpc-gone"})

	user := models.User{Username: "drill", Email: "drill@example.test", PasswordHash: "unused", Status: "enabled"}
	require.NoError(t, w.DB.Create(&user).Error)
	role := models.Role{Code: "drill", Name: "drill"}
	require.NoError(t, w.DB.Create(&role).Error)
	require.NoError(t, w.DB.Create(&models.UserRole{UserID: user.ID, RoleID: role.ID}).Error)
	var perm models.Permission
	require.NoError(t, w.DB.Where("code = ?", permissions.PermAssetsResourceRead).First(&perm).Error)
	require.NoError(t, w.DB.Create(&models.RolePermission{RoleID: role.ID, PermissionID: perm.ID}).Error)
	require.NoError(t, w.DB.Create(&models.AssetAccessPolicy{
		Name: "all", UserID: &user.ID, Kind: "resource_read", AccountMode: "all",
		Families: models.StringArray{"database", "firewall", "instance", "network"}, Regions: models.StringArray{},
		TagPresent: models.StringArray{}, TagExact: datatypes.JSON(`{}`),
	}).Error)
	signer := crypto.NewJWTSigner(drillJWT)
	token, err := signer.Sign(crypto.JWTClaims{UserID: user.ID}, time.Hour)
	require.NoError(t, err)

	gin.SetMode(gin.TestMode)
	m := module.Wire(context.Background(), module.Input{DB: w.DB})
	t.Cleanup(func() { require.NoError(t, m.Shutdown(context.Background())) })
	router := gin.New()
	m.MountRoutes(router.Group("/api/v1", middleware.JWTAuth(signer)), rbac.NewPermissionCache(w.DB, time.Minute))
	get := func(t *testing.T, path string) drillAnswer {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/assets"+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		router.ServeHTTP(rec, req)
		var a drillAnswer
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &a), rec.Body.String())
		a.Status = rec.Code
		return a
	}
	drill := func(list, source, relation string, extra url.Values) string {
		v := url.Values{"related_to": {source}, "relation": {relation}, "size": {"200"}}
		for k, vs := range extra {
			v[k] = vs
		}
		return "/" + list + "?" + v.Encode()
	}
	all := w.Grants("all")

	// collides reports whether another provider's table of the family holds
	// a row with the same provider-local ID as one of keys.
	collides := func(t *testing.T, family string, keys []string) bool {
		t.Helper()
		for _, k := range keys {
			parsed, err := resource.ParseAssetKey(k, family)
			require.NoError(t, err)
			for _, p := range []string{"aws", "aliyun", "gcp"} {
				if p == parsed.Provider {
					continue
				}
				var n int64
				require.NoError(t, w.DB.Raw("SELECT count(*) FROM "+relworld.TableOf(p, family)+" WHERE id = ?", parsed.ID).Scan(&n).Error)
				if n > 0 {
					return true
				}
			}
		}
		return false
	}

	collided := map[string]bool{}
	for _, c := range []struct{ list, family, source, relation string }{
		{"instances", "instance", "aw-v21", "R1.rev"},
		{"instances", "instance", "gc-s21", "R2.rev"},
		{"instances", "instance", "al-f21", "R3.rev"},
		{"databases", "database", "al-v21", "R5.rev"},
		{"databases", "database", "aw-s21", "R6.rev"},
		{"databases", "database", "aw-f21", "R7.rev"},
		{"subnets", "subnet", "gc-v21", "R9.rev"},
		{"subnets", "subnet", "aw-v20", "R9.rev"},
		{"firewalls", "firewall", "al-v21", "R8.rev"},
		{"firewalls", "firewall", "gc-gi21", "R3.declared"},
		{"firewalls", "firewall", "gc-gi21", "R3.service_accounts"},
	} {
		t.Run(c.list+"/"+c.relation+"/"+c.source, func(t *testing.T) {
			key := w.Key(t, c.source)
			want := w.Members(t, c.relation, key, all)
			require.NotEmpty(t, want)
			if collides(t, c.family, want) {
				collided[c.list] = true
			}
			a := get(t, drill(c.list, key, c.relation, nil))
			require.Equal(t, http.StatusOK, a.Status, "%+v", a)
			got := a.keys()
			slices.Sort(got)
			slices.Sort(want)
			require.Equal(t, want, got, w.Names(got))
			require.EqualValues(t, len(want), a.Data.Total)
			// The unfiltered list holds more rows.
			plain := get(t, "/"+c.list+"?size=1")
			require.Greater(t, plain.Data.Total, a.Data.Total)
		})
	}
	// Each list is exercised with members whose provider-local IDs exist
	// in another provider's table.
	require.Equal(t, map[string]bool{"instances": true, "databases": true, "subnets": true, "firewalls": true}, collided)

	t.Run("numeric AWS source key", func(t *testing.T) {
		k, err := resource.ParseAssetKey(w.Key(t, "aw-v21"), "vpc")
		require.NoError(t, err)
		a := get(t, drill("instances", k.String()[len("aws:vpc:"):], "R1.rev", nil))
		require.Equal(t, http.StatusOK, a.Status)
		require.EqualValues(t, 21, a.Data.Total)
	})

	t.Run("deleted matches", func(t *testing.T) {
		a := get(t, drill("instances", w.Key(t, "aw-v21"), "R1.rev", url.Values{"include_deleted": {"true"}}))
		require.Equal(t, http.StatusOK, a.Status)
		require.NotContains(t, a.keys(), delI)
		require.EqualValues(t, 21, a.Data.Total)
		// Without the drill-down the whole-account reader sees the row.
		plain := get(t, "/instances?include_deleted=true&q=aw-v21-idel")
		require.Equal(t, []string{delI}, plain.keys())
	})

	t.Run("gone source", func(t *testing.T) {
		for _, path := range []string{
			drill("instances", gone, "R1.rev", nil),
			drill("databases", "aws:vpc:9223372036854775807", "R5.rev", nil),
			drill("subnets", gone, "R9.rev", nil),
			drill("firewalls", gone, "R8.rev", nil),
			drill("firewalls", "gcp:instance:9223372036854775807", "R3.declared", nil),
		} {
			a := get(t, path)
			require.Equal(t, http.StatusOK, a.Status, path)
			require.Empty(t, a.keys(), path)
			require.Zero(t, a.Data.Total, path)
		}
	})

	t.Run("invalid parameters", func(t *testing.T) {
		v21 := w.Key(t, "aw-v21")
		for _, path := range []string{
			"/instances?related_to=" + url.QueryEscape(v21) + "&relation=",
			"/instances?related_to=&relation=R1.rev",
			"/instances?relation=R1.rev",
			"/databases?related_to=" + url.QueryEscape(v21),
			"/subnets?related_to=" + url.QueryEscape(v21) + "&relation=",
			"/firewalls?related_to=" + url.QueryEscape(v21) + "&relation=R1.rev",
			"/instances?related_to=aws:vpc:9223372036854775808&relation=R1.rev",
			"/databases?related_to=" + url.QueryEscape(w.Key(t, "gc-s21")) + "&relation=R6.rev",
			// R3.declared is gcp-only: an AWS instance source is 40002.
			"/firewalls?related_to=" + url.QueryEscape(w.Key(t, "aw-del-src")) + "&relation=R3.declared",
		} {
			a := get(t, path)
			require.Equal(t, http.StatusBadRequest, a.Status, path)
			require.Equal(t, 40002, a.Code, path)
			require.Equal(t, "common.validation", a.Key, path)
		}
	})

	t.Run("VPC lists ignore the fields", func(t *testing.T) {
		v21 := w.Key(t, "aw-v21")
		for _, base := range []string{"/vpcs", "/vpcs/" + v21 + "/subnets"} {
			plain := get(t, base+"?size=200")
			require.Equal(t, http.StatusOK, plain.Status, base)
			for _, q := range []string{"related_to=" + url.QueryEscape(v21) + "&relation=R9.rev", "related_to=&relation=", "relation=R1.rev"} {
				a := get(t, base+"?size=200&"+q)
				require.Equal(t, http.StatusOK, a.Status, base+"?"+q)
				require.Equal(t, plain.keys(), a.keys(), base+"?"+q)
				require.Equal(t, plain.Data.Total, a.Data.Total, base+"?"+q)
			}
		}
	})
}
