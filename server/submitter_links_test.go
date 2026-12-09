package server

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/editsession"
	"github.com/sweetrpg/catalog-data.go/data"
)

func TestSubmitterLinkEditChangesNothingUntilAccepted(t *testing.T) {
	seed := seedVolume(t, "Linked edit")
	publisher := seedPublisher(t, "Edit publisher")
	person := seedPerson(t, "Edit author")
	submitter := newTestRouter(t, []string{authz.RoleSubmitter})
	editor := newTestRouter(t, []string{authz.RoleEditor})

	rec := doPatch(t, submitter, "/volumes/"+seed.ID, map[string]any{
		"publisherIds": []string{publisher},
		"credits":      []map[string]string{{"personId": person, "contributionType": "Author"}},
	})

	if rec.Code != http.StatusAccepted {
		t.Fatalf("patch status = %d, body: %s", rec.Code, rec.Body.String())
	}
	if n := contributionCount(t, seed.ID); n != 0 {
		t.Fatalf("contributions before accept = %d, want 0", n)
	}
	acceptEdit(t, editor, seed.ID, 2)
	if n := contributionCount(t, seed.ID); n != 1 {
		t.Fatalf("contributions after accept = %d, want 1", n)
	}
	got, err := data.GetVolume(t.Context(), seed.ID)
	if err != nil || len(got.Publishers) != 1 || got.Publishers[0].ID != publisher {
		t.Fatalf("publishers = %+v, err = %v", got.Publishers, err)
	}

	// Removing every credit also waits for the accept.
	rec = doPatch(t, submitter, "/volumes/"+seed.ID, map[string]any{"credits": []map[string]string{}})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("removal status = %d, body: %s", rec.Code, rec.Body.String())
	}
	if n := contributionCount(t, seed.ID); n != 1 {
		t.Fatalf("contributions before removal accept = %d, want 1", n)
	}
	acceptEdit(t, editor, seed.ID, 3)
	if n := contributionCount(t, seed.ID); n != 0 {
		t.Fatalf("contributions after removal accept = %d, want 0", n)
	}
}

func acceptEdit(t *testing.T, editor *gin.Engine, volume string, version int) {
	t.Helper()
	rec := doPost(t, editor, fmt.Sprintf("/volumes/%s/versions/%d/accept", volume, version), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("accept status = %d, body: %s", rec.Code, rec.Body.String())
	}
}

func TestSubmitterFinalizeHoldsLinks(t *testing.T) {
	seed := seedVolume(t, "Linked session")
	publisher := seedPublisher(t, "Session publisher")
	person := seedPerson(t, "Session author")
	deps := newTestDeps(t, []string{authz.RoleSubmitter})
	seedEditSession(t, deps, "auth0|test-reviewer", "volume", editsession.Session{
		RecordID: seed.ID,
		Fields: map[string]any{
			"publisherIds": []string{publisher},
			"credits":      []map[string]string{{"personId": person, "contributionType": "Author"}},
		},
	})

	rec := doPost(t, deps.Router, "/volumes/"+seed.ID+"/finalize-session", nil)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("finalize status = %d, body: %s", rec.Code, rec.Body.String())
	}
	if n := contributionCount(t, seed.ID); n != 0 {
		t.Fatalf("contributions before accept = %d, want 0", n)
	}
	acceptEdit(t, newTestRouter(t, []string{authz.RoleEditor}), seed.ID, 2)
	if n := contributionCount(t, seed.ID); n != 1 {
		t.Fatalf("contributions after accept = %d, want 1", n)
	}
}
