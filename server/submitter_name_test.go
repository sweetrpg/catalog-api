package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-contrib/cache/persistence"
	"github.com/gin-gonic/gin"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/assets"
	"github.com/sweetrpg/catalog-api/cachettl"
	"github.com/sweetrpg/catalog-api/editsession"
)

// newNamedRouter serves the routes as a caller with the given role, user ID and profile name,
// with the same submitter-context middleware SetupHandlers installs.
func newNamedRouter(t *testing.T, role, userID, name string) *gin.Engine {
	t.Helper()
	authAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/profile" {
			_ = json.NewEncoder(w).Encode(map[string]string{"user_id": userID, "name": name})
			return
		}
		_ = json.NewEncoder(w).Encode(authz.CheckResponse{Allowed: true, Roles: []string{role}, Sub: userID})
	}))
	t.Cleanup(authAPI.Close)

	client := authz.NewClient(authAPI.URL, authAPI.URL)
	cache := persistence.NewInMemoryStore(0)
	r := gin.New()
	r.Use(submitterContext())
	setupVolumeHandlers(r, cache, cachettl.Config{}, client, assets.NewClient(newFakeAssetsServer(t).URL), editsession.NewStore(newTestRedisPool(t)), nil)
	setupPublisherHandlers(r, cache, cachettl.Config{}, client, nil)
	return r
}

// pendingName returns the submittedByName of a pending publisher as the router's caller sees it,
// and whether the record is listed at all.
func pendingName(t *testing.T, r *gin.Engine, id string) (name string, listed bool) {
	t.Helper()
	rec := doGet(t, r, "/review-queue/pending?type=publisher&limit=200")
	if rec.Code != http.StatusOK {
		t.Fatalf("pending list = %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Items []struct {
			Record map[string]any `json:"record"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	for _, item := range out.Items {
		if item.Record["recordId"] == id {
			name, _ = item.Record["submittedByName"].(string)
			return name, true
		}
	}
	return "", false
}

func TestSubmittedByNameIsShownToReviewersAndTheOwnerOnly(t *testing.T) {
	t.Setenv("SUBMISSION_GATING", "on")
	t.Setenv("SUBMISSION_CAP_DEFAULT_PUBLISHER", "100000")
	const owner, other = "auth0|name-api-owner", "auth0|name-api-other"
	rec := doPost(t, newNamedRouter(t, authz.RoleSubmitter, owner, "Ada Lovelace"), "/publishers", map[string]any{"name": "Named By Profile"})
	var created pendingCreateResponse
	decodeBody(t, rec, &created)

	cases := []struct {
		who        string
		router     *gin.Engine
		wantName   string
		wantListed bool
	}{
		{"reviewer", newNamedRouter(t, authz.RoleEditor, "auth0|name-api-reviewer", "Reviewer"), "Ada Lovelace", true},
		{"admin", newNamedRouter(t, authz.RoleAdmin, "auth0|name-api-admin", "Admin"), "Ada Lovelace", true},
		{"owner", newNamedRouter(t, authz.RoleSubmitter, owner, "Ada Lovelace"), "Ada Lovelace", true},
		{"another submitter", newNamedRouter(t, authz.RoleSubmitter, other, "Mallory"), "", false},
	}
	for _, tc := range cases {
		t.Run(tc.who, func(t *testing.T) {
			name, listed := pendingName(t, tc.router, created.ID)
			if listed != tc.wantListed || name != tc.wantName {
				t.Fatalf("listed = %v, name = %q; want %v, %q", listed, name, tc.wantListed, tc.wantName)
			}
		})
	}
}

func TestSubmittedByNameIsHiddenOnTheVersionReadsOfAnotherSubmitter(t *testing.T) {
	t.Setenv("SUBMISSION_GATING", "on")
	t.Setenv("SUBMISSION_CAP_DEFAULT_PUBLISHER", "100000")
	rec := doPost(t, newNamedRouter(t, authz.RoleSubmitter, "auth0|name-api-owner-2", "Ada Lovelace"), "/publishers", map[string]any{"name": "Versions Hide Name"})
	var created pendingCreateResponse
	decodeBody(t, rec, &created)

	other := doGet(t, newNamedRouter(t, authz.RoleSubmitter, "auth0|name-api-other-2", "Mallory"), "/publishers/"+created.ID+"/versions/1")
	owner := doGet(t, newNamedRouter(t, authz.RoleSubmitter, "auth0|name-api-owner-2", "Ada Lovelace"), "/publishers/"+created.ID+"/versions/1")

	if body := other.Body.String(); other.Code == http.StatusOK && strings.Contains(body, "Ada Lovelace") {
		t.Fatalf("another submitter was shown the name: %s", body)
	}
	if owner.Code != http.StatusOK || !strings.Contains(owner.Body.String(), "Ada Lovelace") {
		t.Fatalf("owner version read = %d %s; want their own name", owner.Code, owner.Body.String())
	}
}

func TestAnonymousCallersGetNoPendingQueue(t *testing.T) {
	r := newNamedRouter(t, authz.RoleSubmitter, "auth0|name-api-anon", "Anon")
	req := httptest.NewRequest(http.MethodGet, "/review-queue/pending?type=publisher", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
}

func TestOnlyReviewersCanDecideAndOnlyTheOwnerCanRetract(t *testing.T) {
	t.Setenv("SUBMISSION_GATING", "on")
	t.Setenv("SUBMISSION_CAP_DEFAULT_PUBLISHER", "100000")
	rec := doPost(t, newNamedRouter(t, authz.RoleSubmitter, "auth0|name-api-owner-3", "Ada Lovelace"), "/publishers", map[string]any{"name": "Decide Gate"})
	var created pendingCreateResponse
	decodeBody(t, rec, &created)
	submitter := newNamedRouter(t, authz.RoleSubmitter, "auth0|name-api-owner-3", "Ada Lovelace")
	other := newNamedRouter(t, authz.RoleSubmitter, "auth0|name-api-other-3", "Mallory")
	version := "/publishers/" + created.ID + "/versions/1"

	if got := doPost(t, submitter, version+"/accept", nil); got.Code != http.StatusForbidden {
		t.Errorf("a submitter accepting = %d, want %d", got.Code, http.StatusForbidden)
	}
	if got := doPost(t, submitter, version+"/reject", map[string]any{"mode": "return"}); got.Code != http.StatusForbidden {
		t.Errorf("a submitter rejecting = %d, want %d", got.Code, http.StatusForbidden)
	}
	if got := doPost(t, other, version+"/pull-back", nil); got.Code == http.StatusOK {
		t.Errorf("another submitter pulled back a submission that isn't theirs: %s", got.Body.String())
	}
}
