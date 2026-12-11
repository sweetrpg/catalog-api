package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-data.go/data"
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

// submitTitle submits a title edit of a published volume and returns its version.
func submitTitle(t *testing.T, volumeID, title, by string) int {
	t.Helper()
	proposed, err := data.GetVolume(t.Context(), volumeID)
	if err != nil {
		t.Fatal(err)
	}
	proposed.Title = title
	version, err := data.CreateSubmittedVolumeEdit(t.Context(), volumeID, proposed, by, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return version.Version
}

func viewReview(t *testing.T, r *gin.Engine, volumeID string) combinedViewResponse {
	t.Helper()
	rec := doGet(t, r, "/volumes/"+volumeID+"/review")
	if rec.Code != http.StatusOK {
		t.Fatalf("view = %d, body: %s", rec.Code, rec.Body.String())
	}
	var view combinedViewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	return view
}

func TestCombinedViewTokenFollowsWhatTheReviewerSees(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	seed := seedVolume(t, "Combined view")
	submitTitle(t, seed.ID, "Combined view B", "bob")

	first := viewReview(t, editor, seed.ID)
	if len(first.Submissions) != 1 || len(first.Slots) != 1 || first.Slots[0].Field != "title" || first.Token == "" {
		t.Fatalf("view = %+v", first)
	}
	if again := viewReview(t, editor, seed.ID); again.Token != first.Token {
		t.Fatalf("token changed with nothing new: %s != %s", again.Token, first.Token)
	}
	submitTitle(t, seed.ID, "Combined view C", "cora")
	if second := viewReview(t, editor, seed.ID); second.Token == first.Token || len(second.Slots[0].Proposals) != 2 {
		t.Fatalf("view after a new submission = %+v", second)
	}
}

func TestCombinedViewIsForReviewersOfPublishedRecords(t *testing.T) {
	seed := seedVolume(t, "Combined view roles")
	submitter := newTestRouter(t, []string{authz.RoleSubmitter})
	if rec := doGet(t, submitter, "/volumes/"+seed.ID+"/review"); rec.Code != http.StatusForbidden {
		t.Fatalf("submitter view = %d, want 403", rec.Code)
	}
	editor := newTestRouter(t, []string{authz.RoleEditor})
	if rec := doGet(t, editor, "/volumes/no-such-volume/review"); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown volume view = %d, want 404", rec.Code)
	}
}

func TestSubmissionOutcomeIsForItsSubmitter(t *testing.T) {
	seed := seedVolume(t, "Combined outcome")
	const me = "auth0|test-reviewer"
	mine := submitTitle(t, seed.ID, "Mine", me)
	theirs := submitTitle(t, seed.ID, "Theirs", "cora")
	submitter := newTestRouter(t, []string{authz.RoleSubmitter})
	path := func(v int) string { return "/volumes/" + seed.ID + "/versions/" + strconv.Itoa(v) + "/outcome" }

	if rec := doGet(t, submitter, path(mine)); rec.Code != http.StatusNotFound {
		t.Fatalf("outcome before the review = %d, want 404", rec.Code)
	}
	none := []catalogmodels.Credit{}
	// Mine is applied, so theirs is replaced and takes no reject mode.
	if _, err := data.ApplyCombinedReview(t.Context(), recordTypeVolume, seed.ID, data.CombinedRequest{
		Reviewer: "rita", ExpectedCurrent: 1, ExpectedSubmitted: []int{mine, theirs},
		Picks: []data.Pick{{Field: "title", Option: 0}}, CurrentCredits: &none, ExpectedCredits: &none,
	}); err != nil {
		t.Fatal(err)
	}

	rec := doGet(t, submitter, path(mine))
	var got outcomeResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || len(got.Changes) != 1 {
		t.Fatalf("own outcome = %d, body: %s", rec.Code, rec.Body.String())
	}
	if rec := doGet(t, submitter, path(theirs)); rec.Code != http.StatusNotFound {
		t.Fatalf("another's outcome = %d, want 404", rec.Code)
	}
	if rec := doGet(t, newTestRouter(t, []string{authz.RoleEditor}), path(theirs)); rec.Code != http.StatusOK {
		t.Fatalf("editor reading another's outcome = %d, want 200", rec.Code)
	}
}

func TestReviewTokenCoversUntouchedCredits(t *testing.T) {
	token := func(credits ...catalogmodels.Credit) string {
		got, err := reviewToken(&combinedState{credits: credits})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if token(catalogmodels.Credit{PersonID: "p", Role: "Author"}) == token() {
		t.Fatal("token ignores credits")
	}
}

func TestCombinedViewListsUnpublishedEntriesPrivately(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	seed := seedVolume(t, "Combined entries")
	pub, err := data.AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: "Combined Press"}, "bob")
	if err != nil {
		t.Fatal(err)
	}
	proposed, err := data.GetVolume(t.Context(), seed.ID)
	if err != nil {
		t.Fatal(err)
	}
	proposed.Publishers = []*vo.PublisherVO{{ID: *pub}}
	version, err := data.CreateSubmittedVolumeEdit(t.Context(), seed.ID, proposed, "bob", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	view := viewReview(t, editor, seed.ID)
	if len(view.Entries) != 1 || view.Entries[0].ID != *pub || view.Entries[0].State != stateSubmitted {
		t.Fatalf("entries = %+v", view.Entries)
	}
	for _, path := range []string{"/review", "/versions/" + strconv.Itoa(version.Version) + "/outcome"} {
		rec := doGet(t, editor, "/volumes/"+seed.ID+path)
		if got := rec.Header().Get("Cache-Control"); got != "private, no-store" {
			t.Fatalf("%s Cache-Control = %q", path, got)
		}
	}
}
