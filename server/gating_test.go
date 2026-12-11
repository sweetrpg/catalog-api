package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-contrib/cache/persistence"
	"github.com/gin-gonic/gin"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/assets"
	"github.com/sweetrpg/catalog-api/cachettl"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-api/editsession"
	"github.com/sweetrpg/catalog-data.go/data"
)

func TestSubmitterCreateFollowsGating(t *testing.T) {
	tests := []struct {
		gating string
		role   string
		status int
	}{
		{"on", authz.RoleSubmitter, http.StatusAccepted},
		{"off", authz.RoleSubmitter, http.StatusCreated},
		{"", authz.RoleSubmitter, http.StatusServiceUnavailable},
		{"yes", authz.RoleSubmitter, http.StatusServiceUnavailable},
		{"", authz.RoleEditor, http.StatusCreated},
		{"on", authz.RoleAdmin, http.StatusCreated},
	}
	bodies := map[string]map[string]any{
		"/volumes":    {"title": "Gated"},
		"/publishers": {"name": "Gated"},
		"/studios":    {"name": "Gated"},
		"/persons":    {"name": "Gated"},
		"/licenses":   {"title": "Gated"},
	}
	for _, tt := range tests {
		for path, body := range bodies {
			t.Run(tt.role+"/"+tt.gating+path, func(t *testing.T) {
				t.Setenv(constants.SUBMISSION_GATING, tt.gating)
				rec := doPost(t, newCreateRouter(t, tt.role), path, body)
				if rec.Code != tt.status {
					t.Fatalf("status = %d, want %d, body: %s", rec.Code, tt.status, rec.Body.String())
				}
			})
		}
	}
}

func TestPendingVolumeIsPublishedOnlyByAccept(t *testing.T) {
	t.Setenv(constants.SUBMISSION_GATING, "on")
	deps := newTestDeps(t, []string{authz.RoleSubmitter})
	rec := doPost(t, deps.Router, "/volumes", map[string]any{"title": "Pending"})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("create status = %d, body: %s", rec.Code, rec.Body.String())
	}
	var created pendingCreateResponse
	decodeBody(t, rec, &created)
	if got, err := data.GetVolume(t.Context(), created.ID); err != nil || got != nil {
		t.Fatalf("pending volume readable: %+v, err = %v", got, err)
	}

	editor := newTestDepsWithAssets(t, []string{authz.RoleEditor}, deps.AssetsURL)
	if accept := doPost(t, editor.Router, "/volumes/"+created.ID+"/versions/1/accept", nil); accept.Code != http.StatusOK {
		t.Fatalf("accept status = %d, body: %s", accept.Code, accept.Body.String())
	}
	if got, err := data.GetVolume(t.Context(), created.ID); err != nil || got == nil || got.Title != "Pending" {
		t.Fatalf("volume = %+v, err = %v, want published", got, err)
	}
}

func TestPendingVolumeRefusesAnotherUsersUpload(t *testing.T) {
	t.Setenv(constants.SUBMISSION_GATING, "on")
	rec := doPost(t, newTestRouter(t, []string{authz.RoleSubmitter}), "/volumes",
		map[string]any{"title": "Pending", "coverAssetId": "auth0-other-owner"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body: %s", rec.Code, rec.Body.String())
	}
}

func TestPublishAction(t *testing.T) {
	if publishAction(nil) != "created" || publishAction(new(int)) != "updated" {
		t.Error("publishAction is wrong")
	}
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder, v any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("unmarshal %q: %v", rec.Body.String(), err)
	}
}

// newCreateRouter serves the create routes of all five types.
func newCreateRouter(t *testing.T, role string) *gin.Engine {
	t.Helper()
	authAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/profile" {
			_ = json.NewEncoder(w).Encode(map[string]string{"user_id": "auth0|test-reviewer"})
			return
		}
		_ = json.NewEncoder(w).Encode(authz.CheckResponse{Allowed: true, Roles: []string{role}, Sub: "auth0|test-reviewer"})
	}))
	t.Cleanup(authAPI.Close)

	client := authz.NewClient(authAPI.URL, authAPI.URL)
	cache := persistence.NewInMemoryStore(0)
	r := gin.New()
	setupVolumeHandlers(r, cache, cachettl.Config{}, client, assets.NewClient(newFakeAssetsServer(t).URL), editsession.NewStore(newTestRedisPool(t)), nil)
	setupPublisherHandlers(r, cache, cachettl.Config{}, client, nil)
	setupStudioHandlers(r, cache, cachettl.Config{}, client, nil)
	setupPersonHandlers(r, cache, cachettl.Config{}, client, nil)
	setupLicenseHandlers(r, cache, cachettl.Config{}, client, nil)
	return r
}

func TestReturnedSubmissionKeepsItsSlot(t *testing.T) {
	t.Setenv(constants.SUBMISSION_GATING, "on")
	t.Setenv("SUBMISSION_CAP_DEFAULT_PUBLISHER", "100000")
	rec := doPost(t, newCreateRouter(t, authz.RoleSubmitter), "/publishers", map[string]any{"name": "Returned"})
	var created pendingCreateResponse
	decodeBody(t, rec, &created)
	before, err := data.CountSlots(t.Context(), "publisher", "auth0|test-reviewer")
	if err != nil {
		t.Fatalf("CountSlots() error = %v", err)
	}
	editor := newCreateRouter(t, authz.RoleEditor)
	path := "/publishers/" + created.ID + "/versions/1/reject"

	if missing := doPost(t, editor, path, nil); missing.Code != http.StatusBadRequest {
		t.Fatalf("no mode = %d %s", missing.Code, missing.Body.String())
	}
	got := doPost(t, editor, path, map[string]any{"mode": "return", "note": "more please"})

	var body reviewVersionResponse
	decodeBody(t, got, &body)
	if got.Code != http.StatusOK || body.State != "returned" {
		t.Fatalf("return = %d %s", got.Code, got.Body.String())
	}
	if after, _ := data.CountSlots(t.Context(), "publisher", "auth0|test-reviewer"); after != before {
		t.Errorf("slots = %d, want %d", after, before)
	}
}
