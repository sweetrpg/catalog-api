package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-data.go/data"
)

func previewOf(t *testing.T, body []byte) combinedPreviewResponse {
	t.Helper()
	var out combinedPreviewResponse
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPreviewShowsTheResultAndOutcomesAndStoresNothing(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	seed := seedVolume(t, "Preview")
	submitTitle(t, seed.ID, "Preview B", "bob")
	submitTitle(t, seed.ID, "Preview C", "cora")
	path := "/volumes/" + seed.ID + "/review"
	req := decisionFor(viewReview(t, editor, seed.ID), 0)

	rec := doRequest(t, editor, http.MethodPost, path+"/preview", req)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview = %d: %s", rec.Code, rec.Body.String())
	}
	p := previewOf(t, rec.Body.Bytes())
	if !p.ChangesCurrent || p.PromotedVersion != nil || len(p.Submissions) != 2 {
		t.Fatalf("preview = %+v", p)
	}
	var title any
	for _, r := range p.Result {
		if r.Field == "title" {
			title = r.Content
		}
	}
	if title != "Preview B" {
		t.Fatalf("result title = %v, want Preview B", title)
	}
	outcomes := map[int]string{}
	for _, s := range p.Submissions {
		for _, c := range s.Changes {
			if c.Field == "title" {
				outcomes[s.Version] = c.Outcome
			}
		}
	}
	if outcomes[2] != "applied" || outcomes[3] != "replaced" {
		t.Fatalf("outcomes = %v", outcomes)
	}

	if got, err := data.GetVolume(t.Context(), seed.ID); err != nil || got.Title != "Preview" {
		t.Fatalf("volume = %+v, err = %v", got, err)
	}
	if _, err := data.GetCombinedPlan(t.Context(), recordTypeVolume, seed.ID); !errors.Is(err, data.ErrNoCombinedPlan) {
		t.Fatalf("preview left a plan: %v", err)
	}
	if rec := doRequest(t, editor, http.MethodPost, path, req); rec.Code != http.StatusOK {
		t.Fatalf("decision after preview = %d: %s", rec.Code, rec.Body.String())
	}
	if got, err := data.GetVolume(t.Context(), seed.ID); err != nil || got.Title != "Preview B" {
		t.Fatalf("volume after decision = %+v, err = %v", got, err)
	}
}

func TestPreviewNamesTheVersionThatGoesLiveItself(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	seed := seedVolume(t, "Preview Lone")
	version := submitTitle(t, seed.ID, "Preview Lone B", "bob")
	rec := doRequest(t, editor, http.MethodPost, "/volumes/"+seed.ID+"/review/preview", decisionFor(viewReview(t, editor, seed.ID), 0))
	if rec.Code != http.StatusOK {
		t.Fatalf("preview = %d: %s", rec.Code, rec.Body.String())
	}
	if p := previewOf(t, rec.Body.Bytes()); p.PromotedVersion == nil || *p.PromotedVersion != version {
		t.Fatalf("promotedVersion = %v, want %d", p.PromotedVersion, version)
	}
}

func TestPreviewRefusesWhatTheDecisionRefuses(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	seed := seedVolume(t, "Preview Refuse")
	submitTitle(t, seed.ID, "Preview Refuse B", "bob")
	path := "/volumes/" + seed.ID + "/review/preview"
	view := viewReview(t, editor, seed.ID)

	if rec := doRequest(t, editor, http.MethodPost, path, combinedDecisionRequest{Token: view.Token}); rec.Code != http.StatusBadRequest {
		t.Fatalf("no choices = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, editor, http.MethodPost, path, combinedDecisionRequest{Token: "stale"}); rec.Code != http.StatusConflict {
		t.Fatalf("stale token = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	submitter := newTestRouter(t, []string{authz.RoleSubmitter})
	if rec := doRequest(t, submitter, http.MethodPost, path, decisionFor(view, 0)); rec.Code != http.StatusForbidden {
		t.Fatalf("submitter = %d, want 403", rec.Code)
	}
}

func TestPreviewRefusesWhileADecisionIsUnfinished(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	seed := seedVolume(t, "Preview Unfinished")
	submitTitle(t, seed.ID, "Preview Unfinished B", "bob")
	path := "/volumes/" + seed.ID + "/review"
	req := decisionFor(viewReview(t, editor, seed.ID), 0)
	afterBundleStep = func(name string) error {
		if name == "claim" {
			return errors.New("stop")
		}
		return nil
	}
	t.Cleanup(func() { afterBundleStep = func(string) error { return nil } })
	doRequest(t, editor, http.MethodPost, path, req)
	afterBundleStep = func(string) error { return nil }

	rec := doRequest(t, editor, http.MethodPost, path+"/preview", req)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "review_in_progress") {
		t.Fatalf("preview = %d, want 409 review_in_progress: %s", rec.Code, rec.Body.String())
	}
}

func TestPreviewIsForReviewersAndLeavesTheTokenAlone(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	seed := seedVolume(t, "Preview Token")
	submitTitle(t, seed.ID, "Preview Token B", "bob")
	view := viewReview(t, editor, seed.ID)
	path := "/volumes/" + seed.ID + "/review/preview"

	user := newTestRouter(t, []string{authz.RoleUser})
	if rec := doRequest(t, user, http.MethodPost, path, decisionFor(view, 0)); rec.Code != http.StatusForbidden {
		t.Fatalf("user = %d, want 403", rec.Code)
	}
	if rec := doRequest(t, editor, http.MethodPost, path, decisionFor(view, 0)); rec.Code != http.StatusOK {
		t.Fatalf("preview = %d: %s", rec.Code, rec.Body.String())
	}
	if after := viewReview(t, editor, seed.ID); after.Token != view.Token {
		t.Fatalf("token changed after a preview: %s -> %s", view.Token, after.Token)
	}
}

func TestDecisionBodiesAreBounded(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	seed := seedVolume(t, "Preview Bound")
	submitTitle(t, seed.ID, "Preview Bound B", "bob")
	req := decisionFor(viewReview(t, editor, seed.ID), 0)
	req.Notes = map[int]string{2: strings.Repeat("x", constants.MaxBodyBytes)}
	for _, path := range []string{"/review", "/review/preview"} {
		rec := doRequest(t, editor, http.MethodPost, "/volumes/"+seed.ID+path, req)
		if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), "body_too_large") {
			t.Fatalf("%s oversize = %d, want 413 body_too_large: %.200s", path, rec.Code, rec.Body.String())
		}
	}
	req.Notes = map[int]string{2: strings.Repeat("x", constants.MaxBodyBytes-4096)}
	if rec := doRequest(t, editor, http.MethodPost, "/volumes/"+seed.ID+"/review/preview", req); rec.Code != http.StatusOK {
		t.Fatalf("just under the limit = %d, want 200: %.200s", rec.Code, rec.Body.String())
	}
}

func TestPreviewMarksASubmissionThatNeedsAModeWhereTheDecisionRefuses(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	seed := seedVolume(t, "Preview Mode")
	submitTitle(t, seed.ID, "Preview Mode B", "bob")
	path := "/volumes/" + seed.ID + "/review"
	req := decisionFor(viewReview(t, editor, seed.ID), -1)

	rec := doRequest(t, editor, http.MethodPost, path+"/preview", req)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview = %d: %s", rec.Code, rec.Body.String())
	}
	p := previewOf(t, rec.Body.Bytes())
	if len(p.Submissions) != 1 || p.Submissions[0].State != "needs_mode" {
		t.Fatalf("submissions = %+v, want one needs_mode", p.Submissions)
	}
	rec = doRequest(t, editor, http.MethodPost, path, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_choice") {
		t.Fatalf("decision = %d, want 400 invalid_choice: %s", rec.Code, rec.Body.String())
	}
	if got, err := data.GetVolume(t.Context(), seed.ID); err != nil || got.Title != "Preview Mode" {
		t.Fatalf("volume = %+v, err = %v", got, err)
	}

	req.Modes = map[int]string{2: "return"}
	rec = doRequest(t, editor, http.MethodPost, path+"/preview", req)
	if p = previewOf(t, rec.Body.Bytes()); rec.Code != http.StatusOK || p.Submissions[0].State != "returned" {
		t.Fatalf("preview with a mode = %d: %s", rec.Code, rec.Body.String())
	}
}

func submitDescription(t *testing.T, volumeID, description, by string) int {
	t.Helper()
	proposed, err := data.GetVolume(t.Context(), volumeID)
	if err != nil {
		t.Fatal(err)
	}
	proposed.Description = description
	version, err := data.CreateSubmittedVolumeEdit(t.Context(), volumeID, proposed, by, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return version.Version
}

func TestPreviewSeparatesAWinnerFromASubmissionThatNeedsAMode(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	seed := seedVolume(t, "Preview Winner")
	winner := submitTitle(t, seed.ID, "Preview Winner B", "bob")
	loser := submitDescription(t, seed.ID, "Preview Winner notes", "cora")
	path := "/volumes/" + seed.ID + "/review/preview"
	view := viewReview(t, editor, seed.ID)
	req := combinedDecisionRequest{Token: view.Token}
	for _, s := range view.Slots {
		option := -1
		if s.Field == "title" {
			option = 0
		}
		req.Choices = append(req.Choices, combinedChoice{Field: s.Field, Key: s.Key, Option: option})
	}

	rec := doRequest(t, editor, http.MethodPost, path, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview = %d: %s", rec.Code, rec.Body.String())
	}
	states := map[int]string{}
	for _, s := range previewOf(t, rec.Body.Bytes()).Submissions {
		states[s.Version] = s.State
	}
	if states[winner] != "partially_accepted" || states[loser] != "needs_mode" {
		t.Fatalf("states = %v, want winner partially_accepted and loser needs_mode", states)
	}

	req.Modes = map[int]string{winner: "return"}
	rec = doRequest(t, editor, http.MethodPost, path, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_choice") {
		t.Fatalf("mode on the winner = %d, want 400 invalid_choice: %s", rec.Code, rec.Body.String())
	}
}
