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
	profile := map[string]string{"user_id": userID, "name": name}
	return newRouterWithProfile(t, role, userID, func(w http.ResponseWriter) { _ = json.NewEncoder(w).Encode(profile) })
}

// newRouterWithProfile is newNamedRouter with the /profile answer under the test's control.
func newRouterWithProfile(t *testing.T, role, userID string, profile func(http.ResponseWriter)) *gin.Engine {
	t.Helper()
	authAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/profile" {
			profile(w)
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

	switch other.Code {
	case http.StatusOK:
		if strings.Contains(other.Body.String(), "Ada Lovelace") || strings.Contains(other.Body.String(), "submittedByName") {
			t.Fatalf("another submitter was shown the name: %s", other.Body.String())
		}
	case http.StatusNotFound, http.StatusForbidden:
	default:
		t.Fatalf("another submitter's version read = %d, want 200 without the name, 403 or 404: %s", other.Code, other.Body.String())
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
	got := doPost(t, other, version+"/pull-back", nil)
	if got.Code != http.StatusNotFound && got.Code != http.StatusForbidden {
		t.Errorf("another submitter pulling back = %d, want 403 or 404: %s", got.Code, got.Body.String())
	}
	if _, listed := pendingName(t, submitter, created.ID); !listed {
		t.Error("the submission is no longer pending after another submitter's pull-back")
	}
}

func TestAProfileWithoutANameStillSubmitsAndOmitsIt(t *testing.T) {
	t.Setenv("SUBMISSION_GATING", "on")
	t.Setenv("SUBMISSION_CAP_DEFAULT_PUBLISHER", "100000")
	const owner = "auth0|name-api-noname"
	router := newRouterWithProfile(t, authz.RoleSubmitter, owner, func(w http.ResponseWriter) {
		_ = json.NewEncoder(w).Encode(map[string]string{"user_id": owner})
	})

	rec := doPost(t, router, "/publishers", map[string]any{"name": "No Name Press"})

	var created pendingCreateResponse
	decodeBody(t, rec, &created)
	reviewer := newNamedRouter(t, authz.RoleEditor, "auth0|name-api-reviewer-2", "Reviewer")
	if name, listed := pendingName(t, reviewer, created.ID); !listed || name != "" {
		t.Fatalf("listed = %v, name = %q; want listed with no name", listed, name)
	}
}

func TestAFailingProfileLookupStillRefusesTheWrite(t *testing.T) {
	t.Setenv("SUBMISSION_GATING", "on")
	router := newRouterWithProfile(t, authz.RoleSubmitter, "auth0|name-api-down", func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusInternalServerError)
	})

	rec := doPost(t, router, "/publishers", map[string]any{"name": "Never Created"})

	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "user_resolution_unavailable") {
		t.Fatalf("status = %d, body = %s; want 503 user_resolution_unavailable", rec.Code, rec.Body.String())
	}
}

func TestDecidedSubmissionsShowTheirNameToTheOwnerOnly(t *testing.T) {
	t.Setenv("SUBMISSION_GATING", "on")
	t.Setenv("SUBMISSION_CAP_DEFAULT_PUBLISHER", "100000")
	const owner = "auth0|name-api-decided-owner"
	submitter := newNamedRouter(t, authz.RoleSubmitter, owner, "Ada Lovelace")
	rec := doPost(t, submitter, "/publishers", map[string]any{"name": "Decided Press"})
	var created pendingCreateResponse
	decodeBody(t, rec, &created)
	editor := newNamedRouter(t, authz.RoleEditor, "auth0|name-api-reviewer-3", "Reviewer")
	if got := doPost(t, editor, "/publishers/"+created.ID+"/versions/1/reject", map[string]any{"mode": "return", "note": "more please"}); got.Code != http.StatusOK {
		t.Fatalf("return = %d %s", got.Code, got.Body.String())
	}

	own := doGet(t, submitter, "/my-submissions/decided?type=publisher&limit=200")
	other := doGet(t, newNamedRouter(t, authz.RoleSubmitter, "auth0|name-api-decided-other", "Mallory"), "/my-submissions/decided?type=publisher&limit=200")

	if own.Code != http.StatusOK || !strings.Contains(own.Body.String(), created.ID) || !strings.Contains(own.Body.String(), "Ada Lovelace") {
		t.Fatalf("owner decided list = %d %s; want the record with their name", own.Code, own.Body.String())
	}
	if other.Code != http.StatusOK || strings.Contains(other.Body.String(), created.ID) || strings.Contains(other.Body.String(), "Ada Lovelace") {
		t.Fatalf("another submitter's decided list = %d %s; want none of it", other.Code, other.Body.String())
	}
}
