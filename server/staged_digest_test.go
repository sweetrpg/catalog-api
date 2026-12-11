package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/assets"
	"github.com/sweetrpg/catalog-api/editsession"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

// submitCover submits an edit of a new volume with a staged cover, returning the accept path.
func submitCover(t *testing.T, deps testDeps, cover string) (volumeID, accept string) {
	t.Helper()
	seed := seedVolume(t, "Digest")
	seedStagedAsset(t, deps, stagedCoverKind, cover, []byte("submitted"))
	seedEditSession(t, deps, "auth0|test-reviewer", "volume", editsession.Session{
		RecordID: seed.ID, Fields: map[string]any{"title": "Proposed"}, StagedCoverAssetId: cover,
	})
	rec := doPost(t, deps.Router, "/volumes/"+seed.ID+"/finalize-session", nil)
	var got submittedVersionResponse
	if rec.Code != http.StatusAccepted || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		t.Fatalf("finalize = %d: %s", rec.Code, rec.Body.String())
	}
	return seed.ID, "/volumes/" + seed.ID + "/versions/" + strconv.Itoa(got.Version) + "/accept"
}

func TestAcceptRefusesAStagedFileChangedSinceSubmit(t *testing.T) {
	deps := newTestDeps(t, []string{authz.RoleSubmitter})
	cover := "auth0-test-reviewer-71"
	volumeID, accept := submitCover(t, deps, cover)
	seedStagedAsset(t, deps, stagedCoverKind, cover, []byte("swapped"))

	editor := newTestDepsWithAssets(t, []string{authz.RoleEditor}, deps.AssetsURL)
	if rec := doPost(t, editor.Router, accept, nil); rec.Code != http.StatusConflict {
		t.Fatalf("accept = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	got, err := data.GetVolume(t.Context(), volumeID)
	if err != nil || got.CoverAssetId != "" || got.Title != "Digest" {
		t.Fatalf("volume = %+v, err = %v", got, err)
	}
}

func TestAcceptSparesAStagedFileAnotherVolumeStillNames(t *testing.T) {
	deps := newTestDeps(t, []string{authz.RoleSubmitter})
	cover := "auth0-test-reviewer-72"
	_, accept := submitCover(t, deps, cover)
	if _, err := data.AddPendingVolume(t.Context(), &vo.VolumeVO{Title: "Sharer"}, "auth0|test-reviewer", &cover, nil); err != nil {
		t.Fatal(err)
	}

	editor := newTestDepsWithAssets(t, []string{authz.RoleEditor}, deps.AssetsURL)
	if rec := doPost(t, editor.Router, accept, nil); rec.Code != http.StatusOK {
		t.Fatalf("accept = %d: %s", rec.Code, rec.Body.String())
	}
	if _, _, err := assets.NewClient(deps.AssetsURL).Get(t.Context(), "", stagedCoverKind, cover); err != nil {
		t.Fatalf("shared staged cover: %v", err)
	}
}
