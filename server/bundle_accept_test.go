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

const bundleOwner = "auth0|other-owner"

// seedBundle is a pending volume with a pending publisher and a pending credited person.
func seedBundle(t *testing.T) (volume, publisher, person string) {
	t.Helper()
	pub, err := data.AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: "Bundle Press"}, bundleOwner)
	if err != nil {
		t.Fatal(err)
	}
	who, err := data.AddPendingPerson(t.Context(), &vo.PersonVO{Name: "Bundle Author"}, bundleOwner)
	if err != nil {
		t.Fatal(err)
	}
	id, err := data.AddPendingVolumeWithCredits(t.Context(), &vo.VolumeVO{Title: "Bundle",
		Publishers: []*vo.PublisherVO{{ID: *pub}}}, bundleOwner, nil, nil,
		[]catalogmodels.Credit{{PersonID: *who, Role: "Author"}})
	if err != nil {
		t.Fatal(err)
	}
	return *id, *pub, *who
}

func decide(publisher, publisherDecision, person, personDecision string) map[string]any {
	return map[string]any{"decisions": []map[string]string{
		{"type": "publisher", "id": publisher, "decision": publisherDecision},
		{"type": "person", "id": person, "decision": personDecision},
	}}
}

func assertBundlePublished(t *testing.T, volume, publisher, person string) {
	t.Helper()
	got, err := data.GetVolume(t.Context(), volume)
	if err != nil || got == nil || len(got.Publishers) != 1 {
		t.Fatalf("volume = %+v, err = %v", got, err)
	}
	if p, err := data.GetPerson(t.Context(), person); err != nil || p == nil {
		t.Fatalf("person %s not published: %v", person, err)
	}
	if n := contributionCount(t, volume); n != 1 {
		t.Fatalf("contributions = %d, want 1", n)
	}
	if _, err := data.GetBundle(t.Context(), data.VersionRef{RecordID: volume, Version: 1}); !errors.Is(err, data.ErrNoBundle) {
		t.Fatalf("bundle left behind: %v", err)
	}
}

func TestBundleAcceptResumesAfterAFailureAtEachStep(t *testing.T) {
	original := afterBundleStep
	t.Cleanup(func() { afterBundleStep = original })
	editor := newTestRouter(t, []string{authz.RoleEditor})
	for _, failing := range []string{"claim", "copy", "publish_entries", "publish_volume", "reject_entries", "release"} {
		t.Run(failing, func(t *testing.T) {
			volume, publisher, person := seedBundle(t)
			path := "/volumes/" + volume + "/versions/1/accept"
			afterBundleStep = func(step string) error {
				if step == failing {
					return errors.New("boom")
				}
				return nil
			}
			if rec := doPost(t, editor, path, decide(publisher, "publish", person, "publish")); rec.Code != http.StatusInternalServerError {
				t.Fatalf("failing accept = %d, body: %s", rec.Code, rec.Body.String())
			}
			afterBundleStep = original
			if rec := doPost(t, editor, path, nil); rec.Code != http.StatusOK {
				t.Fatalf("resume = %d, body: %s", rec.Code, rec.Body.String())
			}
			assertBundlePublished(t, volume, publisher, person)
		})
	}
}

func TestBundleResumeAfterPublicationDoesNotCopyAgain(t *testing.T) {
	original := afterBundleStep
	t.Cleanup(func() { afterBundleStep = original })
	deps := newTestDeps(t, []string{authz.RoleEditor})
	cover := "auth0-other-owner-1"
	seedStagedAsset(t, deps, stagedCoverKind, cover, []byte("reviewed"))
	pub, err := data.AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: "Recopy Press"}, bundleOwner)
	if err != nil {
		t.Fatal(err)
	}
	id, err := data.AddPendingVolume(t.Context(), &vo.VolumeVO{Title: "Recopy",
		Publishers: []*vo.PublisherVO{{ID: *pub}}}, bundleOwner, &cover, nil)
	if err != nil {
		t.Fatal(err)
	}
	afterBundleStep = func(step string) error {
		if step == "reject_entries" {
			return errors.New("boom")
		}
		return nil
	}
	path := "/volumes/" + *id + "/versions/1/accept"
	body := map[string]any{"decisions": []map[string]string{{"type": "publisher", "id": *pub, "decision": "publish"}}}
	if rec := doPost(t, deps.Router, path, body); rec.Code != http.StatusInternalServerError {
		t.Fatalf("failing accept = %d, body: %s", rec.Code, rec.Body.String())
	}
	afterBundleStep = original
	seedStagedAsset(t, deps, stagedCoverKind, cover, []byte("uploaded later"))
	if rec := doPost(t, deps.Router, path, nil); rec.Code != http.StatusOK {
		t.Fatalf("resume = %d, body: %s", rec.Code, rec.Body.String())
	}
	live, _, err := assets.NewClient(deps.AssetsURL).Get(t.Context(), "", "cover", *id)
	if err != nil || string(live) != "reviewed" {
		t.Fatalf("live cover = %q, err = %v", live, err)
	}
}

func TestBundleAcceptRejectsWhatItIsTold(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	volume, publisher, person := seedBundle(t)
	path := "/volumes/" + volume + "/versions/1/accept"

	rec := doPost(t, editor, path, decide(publisher, "reject_remove", person, "leave_out"))
	if rec.Code != http.StatusOK {
		t.Fatalf("accept = %d, body: %s", rec.Code, rec.Body.String())
	}
	links, err := data.VolumeVersionLinks(t.Context(), volume, 1)
	if err != nil || links == nil || len(links.PublisherIDs) != 0 || contributionCount(t, volume) != 0 {
		t.Fatalf("stored links = %+v, err = %v", links, err)
	}
	if _, state, err := entryKinds["publisher"].first(t.Context(), publisher); err != nil || state != "rejected" {
		t.Fatalf("publisher state = %q, err = %v", state, err)
	}
}

func TestBundleAcceptRefusals(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	volume, publisher, person := seedBundle(t)
	path := "/volumes/" + volume + "/versions/1/accept"
	for name, tc := range map[string]struct {
		body map[string]any
		code string
	}{
		"missing": {map[string]any{"decisions": []map[string]string{{"type": "publisher", "id": publisher, "decision": "publish"}}}, "decisions_required"},
		"unfit":   {decide(publisher, "nonsense", person, "publish"), "stale_review"},
	} {
		rec := doPost(t, editor, path, tc.body)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), tc.code) {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
}

func TestCancelBundleAccept(t *testing.T) {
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
	path := "/volumes/" + volume + "/versions/1/accept"
	doPost(t, editor, path, decide(publisher, "publish", person, "publish"))

	rec := doRequest(t, editor, http.MethodDelete, path, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), publisher) {
		t.Fatalf("cancel = %d, body: %s", rec.Code, rec.Body.String())
	}
	if _, err := data.GetBundle(t.Context(), data.VersionRef{RecordID: volume, Version: 1}); !errors.Is(err, data.ErrNoBundle) {
		t.Fatalf("bundle left behind: %v", err)
	}
}

func TestBundleAcceptThatFailsAfterFinishingHasNothingToResume(t *testing.T) {
	original := afterBundleStep
	t.Cleanup(func() { afterBundleStep = original })
	afterBundleStep = func(step string) error {
		if step == "finish" {
			return errors.New("boom")
		}
		return nil
	}
	editor := newTestRouter(t, []string{authz.RoleEditor})
	volume, publisher, person := seedBundle(t)
	path := "/volumes/" + volume + "/versions/1/accept"

	if rec := doPost(t, editor, path, decide(publisher, "publish", person, "publish")); rec.Code != http.StatusInternalServerError {
		t.Fatalf("failing accept = %d, body: %s", rec.Code, rec.Body.String())
	}
	afterBundleStep = original
	assertBundlePublished(t, volume, publisher, person)
	if rec := doPost(t, editor, path, nil); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "not awaiting review") {
		t.Fatalf("retry = %d, body: %s", rec.Code, rec.Body.String())
	}
}
