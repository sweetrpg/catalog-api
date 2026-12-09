package server

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-data.go/data"
)

func rejectBody(mode, publisher, publisherDecision, person, personDecision string) map[string]any {
	body := decide(publisher, publisherDecision, person, personDecision)
	body["mode"] = mode
	return body
}

func entryState(t *testing.T, kind, id string) string {
	t.Helper()
	_, state, err := entryKinds[kind].first(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func slots(t *testing.T, kind string) int64 {
	t.Helper()
	n, err := data.CountSlots(t.Context(), kind, bundleOwner)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func assertRejected(t *testing.T, volume, publisher, person, volumeState string) {
	t.Helper()
	got, err := data.GetVolumeVersion(t.Context(), volume, 1, internalReader)
	if err != nil || string(got.State) != volumeState {
		t.Fatalf("volume version = %+v, err = %v, want %s", got, err, volumeState)
	}
	if p, s := entryState(t, "publisher", publisher), entryState(t, "person", person); p == stateSubmitted || s != "rejected" {
		t.Fatalf("publisher = %s, person = %s", p, s)
	}
	if _, err := data.GetBundle(t.Context(), data.VersionRef{RecordID: volume, Version: 1}); !errors.Is(err, data.ErrNoBundle) {
		t.Fatalf("plan left behind: %v", err)
	}
}

func TestRejectBundleFreesSlotsOnlyForWhatIsRemovedOrPublished(t *testing.T) {
	t.Setenv(constants.SUBMISSION_GATING, gatingOn)
	editor := newTestRouter(t, []string{authz.RoleEditor})
	for mode, volumeFreed := range map[string]int64{rejectReturn: 0, rejectRemove: 1} {
		volume, publisher, person := seedBundle(t)
		volumes, publishers, persons := slots(t, "volume"), slots(t, "publisher"), slots(t, "person")

		rec := doPost(t, editor, "/volumes/"+volume+"/versions/1/reject",
			rejectBody(mode, publisher, "reject_return", person, "reject_remove"))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", mode, rec.Code, rec.Body.String())
		}
		if v, p, s := volumes-slots(t, "volume"), publishers-slots(t, "publisher"), persons-slots(t, "person"); v != volumeFreed || p != 0 || s != 1 {
			t.Errorf("%s: freed volume %d, publisher %d, person %d", mode, v, p, s)
		}
	}
}

func TestRejectBundleResumesAfterAFailureAtEachStep(t *testing.T) {
	t.Setenv(constants.SUBMISSION_GATING, gatingOn)
	original := afterBundleStep
	t.Cleanup(func() { afterBundleStep = original })
	editor := newTestRouter(t, []string{authz.RoleEditor})
	for _, failing := range []string{"claim", "publish_entries", "reject_volume", "reject_entries", "release"} {
		t.Run(failing, func(t *testing.T) {
			volume, publisher, person := seedBundle(t)
			path := "/volumes/" + volume + "/versions/1/reject"
			afterBundleStep = func(step string) error {
				if step == failing {
					return errors.New("boom")
				}
				return nil
			}
			body := rejectBody(rejectRemove, publisher, "publish", person, "reject_remove")
			if rec := doPost(t, editor, path, body); rec.Code != http.StatusInternalServerError {
				t.Fatalf("failing reject = %d, body: %s", rec.Code, rec.Body.String())
			}
			afterBundleStep = original
			// "release" fails after FinishBundle, so there is nothing left to resume.
			if failing != "release" {
				if rec := doPost(t, editor, path, nil); rec.Code != http.StatusOK {
					t.Fatalf("resume = %d, body: %s", rec.Code, rec.Body.String())
				}
			}
			assertRejected(t, volume, publisher, person, "rejected")
		})
	}
}

func TestRejectBundleHoldsOwnerActionsUntilItFinishes(t *testing.T) {
	t.Setenv(constants.SUBMISSION_GATING, gatingOn)
	original := afterBundleStep
	t.Cleanup(func() { afterBundleStep = original })
	afterBundleStep = func(step string) error {
		if step == "reject_volume" {
			return errors.New("boom")
		}
		return nil
	}
	editor := newTestRouter(t, []string{authz.RoleEditor})
	volume, publisher, person := seedBundle(t)
	path := "/volumes/" + volume + "/versions/1/reject"
	doPost(t, editor, path, rejectBody(rejectReturn, publisher, "keep", person, "reject_remove"))

	for name, err := range map[string]error{
		"returned volume": data.WithdrawSubmission(t.Context(), "volume", volume, 1, bundleOwner),
		"claimed entry":   data.WithdrawSubmission(t.Context(), "person", person, 1, bundleOwner),
	} {
		if !errors.Is(err, data.ErrReviewInProgress) {
			t.Errorf("%s: withdraw error = %v, want review_in_progress", name, err)
		}
	}
	// A committed rejection can only be completed, and an accept can't take it over.
	for name, rec := range map[string]int{
		"cancel": doRequest(t, editor, http.MethodDelete, path, nil).Code,
		"accept": doPost(t, editor, "/volumes/"+volume+"/versions/1/accept", nil).Code,
	} {
		if rec != http.StatusConflict {
			t.Errorf("%s = %d, want 409", name, rec)
		}
	}
}

func TestCancelRejectBundleBeforeTheCommit(t *testing.T) {
	t.Setenv(constants.SUBMISSION_GATING, gatingOn)
	original := afterBundleStep
	t.Cleanup(func() { afterBundleStep = original })
	afterBundleStep = func(step string) error {
		if step == "publish_entries" {
			return errors.New("boom")
		}
		return nil
	}
	editor := newTestRouter(t, []string{authz.RoleEditor})
	volume, publisher, person := seedBundle(t)
	path := "/volumes/" + volume + "/versions/1/reject"
	doPost(t, editor, path, rejectBody(rejectRemove, publisher, "publish", person, "reject_remove"))

	rec := doRequest(t, editor, http.MethodDelete, path, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), publisher) {
		t.Fatalf("cancel = %d, body: %s", rec.Code, rec.Body.String())
	}
	if state := entryState(t, "person", person); state != stateSubmitted {
		t.Errorf("person = %s, want submitted", state)
	}
}

func TestRejectBundleRefusalsChangeNothing(t *testing.T) {
	t.Setenv(constants.SUBMISSION_GATING, gatingOn)
	editor := newTestRouter(t, []string{authz.RoleEditor})
	volume, publisher, person := seedBundle(t)
	path := "/volumes/" + volume + "/versions/1/reject"
	for name, tc := range map[string]struct {
		body map[string]any
		code string
	}{
		"missing":   {map[string]any{"mode": rejectRemove}, "decisions_required"},
		"leave_out": {rejectBody(rejectRemove, publisher, "leave_out", person, "keep"), "stale_review"},
	} {
		rec := doPost(t, editor, path, tc.body)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), tc.code) {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	if got, err := data.GetVolumeVersion(t.Context(), volume, 1, internalReader); err != nil || string(got.State) != stateSubmitted {
		t.Errorf("volume = %+v, err = %v", got, err)
	}
}

func TestRejectWithGatingOffKeepsEveryEntry(t *testing.T) {
	t.Setenv(constants.SUBMISSION_GATING, gatingOff)
	editor := newTestRouter(t, []string{authz.RoleEditor})
	volume, publisher, person := seedBundle(t)

	if rec := doPost(t, editor, "/volumes/"+volume+"/versions/1/reject", nil); rec.Code != http.StatusOK {
		t.Fatalf("reject = %d, body: %s", rec.Code, rec.Body.String())
	}
	if p, s := entryState(t, "publisher", publisher), entryState(t, "person", person); p != stateSubmitted || s != stateSubmitted {
		t.Errorf("publisher = %s, person = %s", p, s)
	}
}
