package search

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/modules/assets/query"
)

func TestHandlerSearch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &fakeRepo{rows: []query.SearchRow{{Base: query.Base{AssetKey: "gcp:subnet:3", Name: "sub-a", Tags: map[string]string{}}, Family: "subnet", NetworkRef: "projects/p/global/networks/n"}}}
	router := gin.New()
	router.GET("/assets/search", NewHandler(NewService(repo)).Search)

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/assets/search?family=subnet&q=10.0.0.0/24&provider=gcp&account_id=4&region=us-east1&page=2&size=5", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var env struct {
		Code int `json:"code"`
		Data struct {
			Items []map[string]any `json:"items"`
			Total int64            `json:"total"`
			Match string           `json:"match"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	require.Equal(t, "cidr", env.Data.Match)
	require.EqualValues(t, 1, env.Data.Total)
	require.Equal(t, "subnet", env.Data.Items[0]["family"])
	require.Equal(t, "projects/p/global/networks/n", env.Data.Items[0]["network_ref"])
	require.Equal(t, query.Filter{Provider: "gcp", AccountID: 4, Region: "us-east1", Page: 2, Size: 5}, repo.got.Filter)

	for _, path := range []string{
		"/assets/search?q=a",
		"/assets/search?family=instance",
		"/assets/search?family=instance&q=a&size=51",
		"/assets/search?family=instance&q=a&page=x",
		"/assets/search?family=instance&q=a&account_id=-1",
		"/assets/search?family=instance&ip=10.0.0.1&q_mode=text",
		"/assets/search?family=vpc&q=10.0.0.1/8",
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusBadRequest, w.Code, path)
	}
}
