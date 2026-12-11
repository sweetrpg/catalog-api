package server

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/assets"
	"github.com/sweetrpg/catalog-data.go/data"
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

func decisionFor(view combinedViewResponse, option int) combinedDecisionRequest {
	req := combinedDecisionRequest{Token: view.Token}
	for _, s := range view.Slots {
		req.Choices = append(req.Choices, combinedChoice{Field: s.Field, Key: s.Key, Option: option})
	}
	return req
}

func TestCombinedDecisionPublishesTheChosenValueOnce(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	seed := seedVolume(t, "Decide")
	submitTitle(t, seed.ID, "Decide B", "bob")
	view := viewReview(t, editor, seed.ID)
	path := "/volumes/" + seed.ID + "/review"

	submitTitle(t, seed.ID, "Decide C", "cora")
	if rec := doRequest(t, editor, http.MethodPost, path, decisionFor(view, 0)); rec.Code != http.StatusConflict {
		t.Fatalf("stale decision = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	view = viewReview(t, editor, seed.ID)
	if rec := doRequest(t, editor, http.MethodPost, path, combinedDecisionRequest{Token: view.Token}); rec.Code != http.StatusBadRequest {
		t.Fatalf("decision without choices = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, editor, http.MethodPost, path, decisionFor(view, 0)); rec.Code != http.StatusOK {
		t.Fatalf("decision = %d: %s", rec.Code, rec.Body.String())
	}
	got, err := data.GetVolume(t.Context(), seed.ID)
	if err != nil || got.Title != "Decide B" {
		t.Fatalf("volume = %+v, err = %v", got, err)
	}
}

func TestCombinedDecisionResumesAfterAFailureAtEachStep(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	for _, step := range []string{"claim", "publish_entries", "publish", "reject_entries", "release", "finish"} {
		seed := seedVolume(t, "Resume "+step)
		submitTitle(t, seed.ID, "After "+step, "bob")
		path := "/volumes/" + seed.ID + "/review"
		req := decisionFor(viewReview(t, editor, seed.ID), 0)
		afterBundleStep = func(name string) error {
			if name == step {
				return errors.New("stop")
			}
			return nil
		}
		rec := doRequest(t, editor, http.MethodPost, path, req)
		afterBundleStep = func(string) error { return nil }
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("%s: first = %d: %s", step, rec.Code, rec.Body.String())
		}
		// "finish" fails after the plan is gone, so there is nothing left to resume.
		if step != "finish" {
			if rec := doRequest(t, editor, http.MethodPost, path, req); rec.Code != http.StatusOK {
				t.Fatalf("%s: resume = %d: %s", step, rec.Code, rec.Body.String())
			}
		}
		if got, err := data.GetVolume(t.Context(), seed.ID); err != nil || got.Title != "After "+step {
			t.Fatalf("%s: volume = %+v, err = %v", step, got, err)
		}
		if _, err := data.GetCombinedPlan(t.Context(), recordTypeVolume, seed.ID); !errors.Is(err, data.ErrNoCombinedPlan) {
			t.Fatalf("%s: plan left behind: %v", step, err)
		}
	}
}

func TestCombinedReviewCancelOnlyBeforePublication(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	seed := seedVolume(t, "Cancel")
	submitTitle(t, seed.ID, "Cancel B", "bob")
	path := "/volumes/" + seed.ID + "/review"
	req := decisionFor(viewReview(t, editor, seed.ID), 0)
	for _, tc := range []struct {
		step string
		want int
	}{{"claim", http.StatusNoContent}, {"publish", http.StatusConflict}} {
		afterBundleStep = func(name string) error {
			if name == tc.step {
				return errors.New("stop")
			}
			return nil
		}
		doRequest(t, editor, http.MethodPost, path, req)
		afterBundleStep = func(string) error { return nil }
		if rec := doRequest(t, editor, http.MethodDelete, path, nil); rec.Code != tc.want {
			t.Fatalf("cancel after %s = %d, want %d: %s", tc.step, rec.Code, tc.want, rec.Body.String())
		}
	}
}

func TestListsEntryMatchesFieldTypeAndWholeID(t *testing.T) {
	publisher := catalogmodels.AcceptDecision{EntryType: "publisher", EntryID: "abc"}
	person := catalogmodels.AcceptDecision{EntryType: "person", EntryID: "abc"}
	for _, tc := range []struct {
		field, key string
		decision   catalogmodels.AcceptDecision
		want       bool
	}{
		{"publisher_ids", "abc", publisher, true},
		{"studio_ids", "abc", publisher, false},
		{"publisher_ids", "abcd", publisher, false},
		{"tags", "abc", publisher, false},
		{"credits", "abc\x00Author", person, true},
		{"credits", "abcd\x00Author", person, false},
	} {
		if got := listsEntry(combinedChoice{Field: tc.field, Key: tc.key}, tc.decision); got != tc.want {
			t.Errorf("listsEntry(%s %q, %s) = %v, want %v", tc.field, tc.key, tc.decision.EntryType, got, tc.want)
		}
	}
}

func TestCombinedDecisionAndCancelAreForReviewers(t *testing.T) {
	submitter := newTestRouter(t, []string{authz.RoleSubmitter})
	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		if rec := doRequest(t, submitter, method, "/volumes/any/review", combinedDecisionRequest{}); rec.Code != http.StatusForbidden {
			t.Fatalf("submitter %s = %d, want 403", method, rec.Code)
		}
	}
}

// TestCombinedDecisionPublishesAListedEntry covers entry decisions and a credit change.
func TestCombinedDecisionPublishesAListedEntry(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	seed := seedVolume(t, "Combined entry decision")
	who, err := data.AddPendingPerson(t.Context(), &vo.PersonVO{Name: "Combined Author"}, "bob")
	if err != nil {
		t.Fatal(err)
	}
	proposed, err := data.GetVolume(t.Context(), seed.ID)
	if err != nil {
		t.Fatal(err)
	}
	credits := []catalogmodels.Credit{{PersonID: *who, Role: "Author"}}
	if _, err := data.CreateSubmittedVolumeEdit(t.Context(), seed.ID, proposed, "bob", nil, nil, &credits); err != nil {
		t.Fatal(err)
	}
	path := "/volumes/" + seed.ID + "/review"
	req := decisionFor(viewReview(t, editor, seed.ID), 0)
	decided := func(decision string) combinedDecisionRequest {
		req.Decisions = []entryDecision{{Type: "person", ID: *who, Decision: decision}}
		return req
	}

	rec := doRequest(t, editor, http.MethodPost, path, decided(catalogmodels.AcceptDecisionLeaveOut))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "entry_must_publish") {
		t.Fatalf("listed but left out = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, editor, http.MethodPost, path, decided(catalogmodels.AcceptDecisionPublish)); rec.Code != http.StatusOK {
		t.Fatalf("publish = %d: %s", rec.Code, rec.Body.String())
	}
	if p, err := data.GetPerson(t.Context(), *who); err != nil || p == nil {
		t.Fatalf("person not published: %v", err)
	}
	if n := contributionCount(t, seed.ID); n != 1 {
		t.Fatalf("contributions = %d, want 1", n)
	}
}

func TestUnfinishedCombinedReviewRefusesCreditEditsAndSecondRunners(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	seed := seedVolume(t, "Combined unfinished")
	submitTitle(t, seed.ID, "Unfinished B", "bob")
	path := "/volumes/" + seed.ID + "/review"
	req := decisionFor(viewReview(t, editor, seed.ID), 0)
	afterBundleStep = func(string) error { return errors.New("stop") }
	doRequest(t, editor, http.MethodPost, path, req)
	afterBundleStep = func(string) error { return nil }

	rec := doPatch(t, editor, "/volumes/"+seed.ID, map[string]any{"credits": []creditRequest{}})
	if rec.Code != http.StatusConflict {
		t.Fatalf("credit edit = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	release, err := data.LeaseCombinedReview(t.Context(), recordTypeVolume, seed.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer release(t.Context())
	if rec := doRequest(t, editor, http.MethodPost, path, req); rec.Code != http.StatusConflict {
		t.Fatalf("second runner = %d, want 409: %s", rec.Code, rec.Body.String())
	}
}

func TestCombinedDecisionPublishesAStagedCover(t *testing.T) {
	deps := newTestDeps(t, []string{authz.RoleEditor})
	seed := seedVolume(t, "Combined cover")
	staged := "bob-" + seed.ID
	seedStagedAsset(t, deps, stagedCoverKind, staged, []byte("new cover"))
	proposed, err := data.GetVolume(t.Context(), seed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := data.CreateSubmittedVolumeEdit(t.Context(), seed.ID, proposed, "bob", &staged, nil, nil); err != nil {
		t.Fatal(err)
	}
	req := decisionFor(viewReview(t, deps.Router, seed.ID), 0)
	if rec := doRequest(t, deps.Router, http.MethodPost, "/volumes/"+seed.ID+"/review", req); rec.Code != http.StatusOK {
		t.Fatalf("decision = %d: %s", rec.Code, rec.Body.String())
	}
	client := assets.NewClient(deps.AssetsURL)
	if got, _, err := client.Get(t.Context(), "token", "cover", seed.ID); err != nil || string(got) != "new cover" {
		t.Fatalf("live cover = %q, err = %v", got, err)
	}
	if _, _, err := client.Get(t.Context(), "token", stagedCoverKind, staged); err == nil {
		t.Fatal("staged cover left behind")
	}
}

func TestCombinedStagedCleanupKeepsAFileALaterSubmissionNames(t *testing.T) {
	deps := newTestDeps(t, []string{authz.RoleEditor})
	seed := seedVolume(t, "Combined shared cover")
	staged := "bob-" + seed.ID
	seedStagedAsset(t, deps, stagedCoverKind, staged, []byte("new cover"))
	proposed, err := data.GetVolume(t.Context(), seed.ID)
	if err != nil {
		t.Fatal(err)
	}
	submit := func() {
		if _, err := data.CreateSubmittedVolumeEdit(t.Context(), seed.ID, proposed, "bob", &staged, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	submit()
	req := decisionFor(viewReview(t, deps.Router, seed.ID), 0)
	// A submission arriving after the claim names the same file.
	afterBundleStep = func(name string) error {
		if name == "claim" {
			submit()
		}
		return nil
	}
	defer func() { afterBundleStep = func(string) error { return nil } }()
	if rec := doRequest(t, deps.Router, http.MethodPost, "/volumes/"+seed.ID+"/review", req); rec.Code != http.StatusOK {
		t.Fatalf("decision = %d: %s", rec.Code, rec.Body.String())
	}
	if _, _, err := assets.NewClient(deps.AssetsURL).Get(t.Context(), "token", stagedCoverKind, staged); err != nil {
		t.Fatalf("shared staged cover deleted: %v", err)
	}
}

func TestCombinedRetryAfterPublicationDoesNotCopyAgain(t *testing.T) {
	deps := newTestDeps(t, []string{authz.RoleEditor})
	seed := seedVolume(t, "Combined recopy")
	staged := "bob-" + seed.ID
	seedStagedAsset(t, deps, stagedCoverKind, staged, []byte("reviewed"))
	proposed, err := data.GetVolume(t.Context(), seed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := data.CreateSubmittedVolumeEdit(t.Context(), seed.ID, proposed, "bob", &staged, nil, nil); err != nil {
		t.Fatal(err)
	}
	path := "/volumes/" + seed.ID + "/review"
	req := decisionFor(viewReview(t, deps.Router, seed.ID), 0)
	afterBundleStep = func(name string) error {
		if name == "publish" {
			return errors.New("stop")
		}
		return nil
	}
	defer func() { afterBundleStep = func(string) error { return nil } }()
	doRequest(t, deps.Router, http.MethodPost, path, req)
	afterBundleStep = func(string) error { return nil }
	seedStagedAsset(t, deps, stagedCoverKind, staged, []byte("unreviewed"))

	if rec := doRequest(t, deps.Router, http.MethodPost, path, req); rec.Code != http.StatusOK {
		t.Fatalf("retry = %d: %s", rec.Code, rec.Body.String())
	}
	got, _, err := assets.NewClient(deps.AssetsURL).Get(t.Context(), "token", "cover", seed.ID)
	if err != nil || string(got) != "reviewed" {
		t.Fatalf("live cover = %q, err = %v", got, err)
	}
}
