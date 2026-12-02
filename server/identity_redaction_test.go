package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-contrib/cache"
	"github.com/gin-contrib/cache/persistence"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/sweetrpg/authz-client.go/authz"
)

const jsonAPIType = "application/vnd.api+json"

const identityBody = `{"data":[{"type":"volume","id":"1","attributes":{"title":"T","created_by":"u1","updated_by":"u2","deleted_by":"u3"}}],` +
	`"included":[{"type":"person","id":"p","attributes":{"name":"N","created_by":"u1"}}]}`

func newRedactionRouter(t *testing.T) *gin.Engine {
	t.Helper()
	roles := map[string][]string{
		"admin": {authz.RoleAdmin}, "editor": {authz.RoleEditor}, "plain": {authz.RoleUser},
	}
	authAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		r2, ok := roles[token]
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(authz.CheckResponse{Allowed: true, Roles: r2, Sub: token})
	}))
	t.Cleanup(authAPI.Close)

	r := gin.New()
	r.Use(redactIdentity(authz.NewClient(authAPI.URL, authAPI.URL)))
	r.GET("/volumes", func(c *gin.Context) { c.Data(http.StatusOK, jsonAPIType, []byte(identityBody)) })
	r.GET("/cached", cache.CachePage(persistence.NewInMemoryStore(time.Minute), time.Minute, func(c *gin.Context) {
		c.Data(http.StatusOK, jsonAPIType, []byte(identityBody))
	}))
	r.GET("/plain", func(c *gin.Context) { c.String(http.StatusOK, "created_by stays") })
	r.GET("/missing", func(c *gin.Context) { c.Data(http.StatusNotFound, jsonAPIType, []byte(`{"errors":[]}`)) })
	return r
}

func getAs(r *gin.Engine, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestIdentityFieldsAreRedactedForEveryoneButAdmins(t *testing.T) {
	r := newRedactionRouter(t)
	for token, redacted := range map[string]bool{"": true, "plain": true, "editor": true, "bogus": true, "admin": false} {
		t.Run("token="+token, func(t *testing.T) {
			w := getAs(r, "/volumes", token)
			require.Equal(t, http.StatusOK, w.Code)
			body := w.Body.String()
			for _, field := range []string{"created_by", "updated_by", "deleted_by"} {
				assert.Equal(t, !redacted, strings.Contains(body, field), field)
			}
			assert.Contains(t, body, `"title":"T"`)
			assert.Contains(t, body, `"name":"N"`)
			assert.Equal(t, "Authorization", w.Header().Get("Vary"))
		})
	}
}

func TestRedactionLeavesOtherResponsesAlone(t *testing.T) {
	r := newRedactionRouter(t)
	assert.Equal(t, "created_by stays", getAs(r, "/plain", "").Body.String())
	w := getAs(r, "/missing", "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Equal(t, `{"errors":[]}`, w.Body.String())
}

func TestRedactedBodyKeepsAccurateContentLength(t *testing.T) {
	w := getAs(newRedactionRouter(t), "/volumes", "")
	cl, err := strconv.Atoi(w.Header().Get("Content-Length"))
	require.NoError(t, err)
	assert.Equal(t, w.Body.Len(), cl)
}

// The cache holds the full record; the next caller's view is decided on the way out.
func TestCachedFullRecordIsRedactedForTheNextCaller(t *testing.T) {
	r := newRedactionRouter(t)
	assert.Contains(t, getAs(r, "/cached", "admin").Body.String(), "created_by")
	for i := 0; i < 2; i++ {
		body := getAs(r, "/cached", "").Body.String()
		assert.NotContains(t, body, "created_by", "request %d", i)
		assert.Contains(t, body, `"title":"T"`)
	}
	assert.Contains(t, getAs(r, "/cached", "admin").Body.String(), "created_by")
}
