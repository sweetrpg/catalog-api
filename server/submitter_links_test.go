package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-api/editsession"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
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

// The live volume moves on after the submission, so the accept derives a new version, which has
// no base credits of its own. The removal must still apply.
func TestRemovingAllCreditsSurvivesADerivedAccept(t *testing.T) {
	seed := seedVolume(t, "Derived removal")
	person := seedPerson(t, "Removed author")
	submitter := newTestRouter(t, []string{authz.RoleSubmitter})
	editor := newTestRouter(t, []string{authz.RoleEditor})
	rec := doPatch(t, editor, "/volumes/"+seed.ID, map[string]any{
		"credits": []map[string]string{{"personId": person, "contributionType": "Author"}},
	})
	if rec.Code != http.StatusOK || contributionCount(t, seed.ID) != 1 {
		t.Fatalf("credit status = %d, body: %s", rec.Code, rec.Body.String())
	}
	rec = doPatch(t, submitter, "/volumes/"+seed.ID, map[string]any{"credits": []map[string]string{}})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("removal status = %d, body: %s", rec.Code, rec.Body.String())
	}
	var submitted struct{ Version int }
	if err := json.Unmarshal(rec.Body.Bytes(), &submitted); err != nil {
		t.Fatal(err)
	}
	rec = doPatch(t, editor, "/volumes/"+seed.ID, map[string]any{"title": "Moved on"})
	if rec.Code != http.StatusOK {
		t.Fatalf("edit status = %d, body: %s", rec.Code, rec.Body.String())
	}

	acceptEdit(t, editor, seed.ID, submitted.Version)

	if n := contributionCount(t, seed.ID); n != 0 {
		t.Fatalf("contributions after derived accept = %d, want 0", n)
	}
}

func TestSubmitterEditCreditingTheirPendingPersonNeedsADecision(t *testing.T) {
	submitter := newTestRouter(t, []string{authz.RoleSubmitter})
	editor := newTestRouter(t, []string{authz.RoleEditor})
	for decision, want := range map[string]int{"publish": 1, "leave_out": 0} {
		t.Run(decision, func(t *testing.T) {
			seed := seedVolume(t, "Pending credit "+decision)
			person, err := data.AddPendingPerson(t.Context(), &vo.PersonVO{Name: "New author " + decision}, "auth0|test-reviewer")
			if err != nil {
				t.Fatal(err)
			}
			// The title keeps something to accept when the credit is left out.
			rec := doPatch(t, submitter, "/volumes/"+seed.ID, map[string]any{
				"title":   "Retitled " + decision,
				"credits": []map[string]string{{"personId": *person, "contributionType": "Author"}},
			})
			if rec.Code != http.StatusAccepted {
				t.Fatalf("patch status = %d, body: %s", rec.Code, rec.Body.String())
			}
			path := "/volumes/" + seed.ID + "/versions/2/accept"

			rec = doPost(t, editor, path, nil)
			if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "decisions_required") {
				t.Fatalf("accept without decisions = %d, body: %s", rec.Code, rec.Body.String())
			}
			rec = doPost(t, editor, path, map[string]any{"decisions": []map[string]string{
				{"type": "person", "id": *person, "decision": decision},
			}})

			if rec.Code != http.StatusOK {
				t.Fatalf("accept status = %d, body: %s", rec.Code, rec.Body.String())
			}
			if n := contributionCount(t, seed.ID); n != want {
				t.Fatalf("contributions = %d, want %d", n, want)
			}
		})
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

// An edit's entries are decided in a combined review, so rejecting one leaves them in review.
func TestRejectingAnEditLeavesItsPendingCreditedPersonInReview(t *testing.T) {
	t.Setenv(constants.SUBMISSION_GATING, gatingOn)
	submitter := newTestRouter(t, []string{authz.RoleSubmitter})
	editor := newTestRouter(t, []string{authz.RoleEditor})
	seed := seedVolume(t, "Rejected pending credit")
	person, err := data.AddPendingPerson(t.Context(), &vo.PersonVO{Name: "Rejected author"}, "auth0|test-reviewer")
	if err != nil {
		t.Fatal(err)
	}
	rec := doPatch(t, submitter, "/volumes/"+seed.ID, map[string]any{
		"credits": []map[string]string{{"personId": *person, "contributionType": "Author"}},
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("patch status = %d, body: %s", rec.Code, rec.Body.String())
	}
	path := "/volumes/" + seed.ID + "/versions/2/reject"

	rec = doPost(t, editor, path, map[string]any{"mode": rejectRemove, "decisions": []map[string]string{
		{"type": "person", "id": *person, "decision": "reject_remove"},
	}})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "stale_review") {
		t.Fatalf("reject with decisions = %d, body: %s", rec.Code, rec.Body.String())
	}
	rec = doPost(t, editor, path, map[string]any{"mode": rejectRemove})

	if rec.Code != http.StatusOK {
		t.Fatalf("reject status = %d, body: %s", rec.Code, rec.Body.String())
	}
	if state := entryState(t, "person", *person); state != stateSubmitted {
		t.Errorf("person = %s, want submitted", state)
	}
	if n := contributionCount(t, seed.ID); n != 0 {
		t.Errorf("contributions = %d, want 0", n)
	}
}
