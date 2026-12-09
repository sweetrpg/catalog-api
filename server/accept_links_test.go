package server

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/gin-contrib/cache"
	"github.com/gin-contrib/cache/persistence"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-data.go/data"
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

func TestAcceptOfAnEditChecksOnlyTheLinksItAdds(t *testing.T) {
	owner := "auth0|other-owner"
	published := seedPublisher(t, "Existing Press")
	pending, err := data.AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: "New Press"}, owner)
	if err != nil {
		t.Fatal(err)
	}
	editor := newTestRouter(t, []string{authz.RoleEditor})
	volume := seedVolume(t, "Linked Edit")
	if rec := doRequest(t, editor, http.MethodPatch, "/volumes/"+volume.ID,
		map[string]any{"publisherIds": []string{published}}); rec.Code != http.StatusOK {
		t.Fatalf("link = %d, body: %s", rec.Code, rec.Body.String())
	}
	edit, err := data.GetVolume(t.Context(), volume.ID)
	if err != nil {
		t.Fatal(err)
	}
	edit.Title = "Retitled"
	edit.Publishers = []*vo.PublisherVO{{ID: published}, {ID: *pending}}
	version, err := data.CreateSubmittedVolumeVersionWithStagedAssets(t.Context(), volume.ID, edit, owner, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	path := "/volumes/" + volume.ID + "/versions/" + strconv.Itoa(version.Version) + "/accept"

	if rec := doPost(t, editor, path, nil); rec.Code != http.StatusConflict {
		t.Fatalf("accept all = %d, body: %s", rec.Code, rec.Body.String())
	}
	rec := doPost(t, editor, path, map[string]any{"fields": []string{"title"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("accept title = %d, body: %s", rec.Code, rec.Body.String())
	}
	var accepted reviewVersionResponse
	decodeBody(t, rec, &accepted)
	// Reads leave unpublished links out, so check the stored ids.
	links, err := data.VolumeVersionLinks(t.Context(), volume.ID, accepted.Version)
	if err != nil || links == nil || !slices.Equal(links.PublisherIDs, []string{published}) {
		t.Fatalf("stored links = %+v, err = %v, want only the existing publisher", links, err)
	}
}

func TestBundleAcceptOfAnEditResumes(t *testing.T) {
	original := afterBundleStep
	t.Cleanup(func() { afterBundleStep = original })
	pending, err := data.AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: "Edit Press"}, bundleOwner)
	if err != nil {
		t.Fatal(err)
	}
	volume := seedVolume(t, "Edit Bundle")
	version, err := data.CreateSubmittedVolumeVersionWithStagedAssets(t.Context(), volume.ID,
		&vo.VolumeVO{Title: "Edit Bundle Done", Publishers: []*vo.PublisherVO{{ID: *pending}}}, bundleOwner, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	editor := newTestRouter(t, []string{authz.RoleEditor})
	path := "/volumes/" + volume.ID + "/versions/" + strconv.Itoa(version.Version) + "/accept"
	afterBundleStep = func(step string) error {
		if step == "publish_volume" {
			return errors.New("boom")
		}
		return nil
	}
	doPost(t, editor, path, map[string]any{"decisions": []map[string]string{{"type": "publisher", "id": *pending, "decision": "publish"}}})
	afterBundleStep = original

	if rec := doPost(t, editor, path, nil); rec.Code != http.StatusOK {
		t.Fatalf("resume = %d, body: %s", rec.Code, rec.Body.String())
	}
	got, err := data.GetVolume(t.Context(), volume.ID)
	if err != nil || got.Title != "Edit Bundle Done" || len(got.Publishers) != 1 {
		t.Fatalf("volume = %+v, err = %v", got, err)
	}
}

func TestBundleAcceptRemovesAReturnedEntry(t *testing.T) {
	volume, publisher, person := seedBundle(t)
	if err := data.ReturnSubmission(t.Context(), "publisher", publisher, 1, "auth0|reviewer", nil); err != nil {
		t.Fatal(err)
	}
	editor := newTestRouter(t, []string{authz.RoleEditor})

	rec := doPost(t, editor, "/volumes/"+volume+"/versions/1/accept", decide(publisher, "reject_remove", person, "publish"))
	if rec.Code != http.StatusOK {
		t.Fatalf("accept = %d, body: %s", rec.Code, rec.Body.String())
	}
	if _, state, err := entryKinds["publisher"].first(t.Context(), publisher); err != nil || state != "rejected" {
		t.Fatalf("publisher state = %q, err = %v", state, err)
	}
}

func TestBundleAcceptOfAnEditWithACoverResumesBeforeRelease(t *testing.T) {
	original := afterBundleStep
	t.Cleanup(func() { afterBundleStep = original })
	deps := newTestDeps(t, []string{authz.RoleEditor})
	volume := seedVolume(t, "Cover Bundle")
	staged := "cover-bundle-staged"
	seedStagedAsset(t, deps, "cover-staged", staged, []byte("cover-bytes"))
	publisher, version := seedPublisherEdit(t, volume.ID, "Cover Bundle Done", &staged)
	path := "/volumes/" + volume.ID + "/versions/" + strconv.Itoa(version) + "/accept"
	afterBundleStep = func(step string) error {
		if step == "release" {
			return errors.New("boom")
		}
		return nil
	}
	body := map[string]any{"decisions": []map[string]string{{"type": "publisher", "id": publisher, "decision": "leave_out"}}}
	if rec := doPost(t, deps.Router, path, body); rec.Code != http.StatusInternalServerError {
		t.Fatalf("failing accept = %d, body: %s", rec.Code, rec.Body.String())
	}
	afterBundleStep = original

	if rec := doPost(t, deps.Router, path, nil); rec.Code != http.StatusOK {
		t.Fatalf("resume = %d, body: %s", rec.Code, rec.Body.String())
	}
}

func TestBundleAcceptThatChangesNothingReleasesTheBundle(t *testing.T) {
	volume := seedVolume(t, "Nothing Bundle")
	publisher, version := seedPublisherEdit(t, volume.ID, "Nothing Bundle", nil)
	editor := newTestRouter(t, []string{authz.RoleEditor})
	path := "/volumes/" + volume.ID + "/versions/" + strconv.Itoa(version) + "/accept"

	rec := doPost(t, editor, path, map[string]any{"decisions": []map[string]string{{"type": "publisher", "id": publisher, "decision": "leave_out"}}})
	if rec.Code == http.StatusOK {
		t.Fatalf("accept = %d, body: %s", rec.Code, rec.Body.String())
	}
	if _, err := data.GetBundle(t.Context(), data.VersionRef{RecordID: volume.ID, Version: version}); !errors.Is(err, data.ErrNoBundle) {
		t.Fatalf("bundle left behind: %v", err)
	}
}

// seedPublisherEdit submits an edit of a volume that adds an unpublished publisher.
func seedPublisherEdit(t *testing.T, volumeID, title string, stagedCover *string) (string, int) {
	t.Helper()
	pending, err := data.AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: title + " Press"}, bundleOwner)
	if err != nil {
		t.Fatal(err)
	}
	// Start from the live record, so only what's set here counts as a change.
	proposed, err := data.GetVolume(t.Context(), volumeID)
	if err != nil {
		t.Fatal(err)
	}
	proposed.Title, proposed.Publishers = title, []*vo.PublisherVO{{ID: *pending}}
	version, err := data.CreateSubmittedVolumeVersionWithStagedAssets(t.Context(), volumeID, proposed, bundleOwner, stagedCover, nil)
	if err != nil {
		t.Fatal(err)
	}
	return *pending, version.Version
}

func TestPublishedEntriesLeaveTheCache(t *testing.T) {
	store := persistence.NewInMemoryStore(time.Minute)
	stale := []string{"/publishers", "/publishers/p1", "/persons/p2"}
	for _, path := range stale {
		if err := store.Set(cache.CreateKey(path), "stale", time.Minute); err != nil {
			t.Fatal(err)
		}
	}

	invalidatePublishedEntries(store, catalogmodels.AcceptRecord{Decisions: []catalogmodels.AcceptDecision{
		{EntryType: "publisher", EntryID: "p1", Decision: catalogmodels.AcceptDecisionPublish},
		{EntryType: "person", EntryID: "p2", Decision: catalogmodels.AcceptDecisionLeaveOut},
	}})

	for i, path := range stale {
		var got string
		if kept := store.Get(cache.CreateKey(path), &got) == nil; kept != (i == 2) {
			t.Errorf("%s cached = %v", path, kept)
		}
	}
}
