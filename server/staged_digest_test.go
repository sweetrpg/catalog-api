package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/assets"
	"github.com/sweetrpg/catalog-api/editsession"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

// submitCover submits an edit of a new volume with a staged cover, returning the accept path.
func submitCover(t *testing.T, deps testDeps, cover string, fields map[string]any) (volumeID, accept string) {
	t.Helper()
	seed := seedVolume(t, "Digest")
	seedStagedAsset(t, deps, stagedCoverKind, cover, []byte("submitted"))
	if fields == nil {
		fields = map[string]any{}
	}
	fields["title"] = "Proposed"
	seedEditSession(t, deps, "auth0|test-reviewer", "volume", editsession.Session{
		RecordID: seed.ID, Fields: fields, StagedCoverAssetId: cover,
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
	volumeID, accept := submitCover(t, deps, cover, nil)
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

func TestChangedStagedFileLeavesABundleEditRejectable(t *testing.T) {
	const me = "auth0|test-reviewer"
	publisher, err := data.AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: "Digest Press"}, me)
	if err != nil {
		t.Fatal(err)
	}
	deps := newTestDeps(t, []string{authz.RoleSubmitter})
	cover := "auth0-test-reviewer-73"
	_, accept := submitCover(t, deps, cover, map[string]any{"publisherIds": []string{*publisher}})
	seedStagedAsset(t, deps, stagedCoverKind, cover, []byte("swapped"))

	editor := newTestDepsWithAssets(t, []string{authz.RoleEditor}, deps.AssetsURL)
	body := map[string]any{"decisions": []map[string]string{{"type": "publisher", "id": *publisher, "decision": "publish"}}}
	if rec := doPost(t, editor.Router, accept, body); rec.Code != http.StatusConflict {
		t.Fatalf("accept = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	reject := strings.TrimSuffix(accept, "accept") + "reject"
	if rec := doPost(t, editor.Router, reject, nil); rec.Code != http.StatusOK {
		t.Fatalf("reject = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestAcceptSparesAStagedFileAnotherVolumeStillNames(t *testing.T) {
	deps := newTestDeps(t, []string{authz.RoleSubmitter})
	cover := "auth0-test-reviewer-72"
	_, accept := submitCover(t, deps, cover, nil)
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

func TestEditorCreatePromotesStagedAssets(t *testing.T) {
	deps := newTestDeps(t, []string{authz.RoleEditor})
	cover, sample := testOwner+"-9101", testOwner+"-9102"
	seedStagedAsset(t, deps, stagedCoverKind, cover, []byte("cover"))
	seedStagedAsset(t, deps, stagedSampleKind, sample, []byte("sample"))

	rec := doPost(t, deps.Router, "/volumes", map[string]any{"title": "With Art",
		"coverAssetId": cover, "sampleAssetIds": []string{sample}})

	if rec.Code != http.StatusCreated || rec.Header().Get("X-Unattached-Asset") != "" {
		t.Fatalf("create = %d, unattached = %q: %s", rec.Code, rec.Header().Values("X-Unattached-Asset"), rec.Body.String())
	}
	var body struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	decodeBody(t, rec, &body)
	got, err := data.GetVolume(t.Context(), body.Data.ID)
	if err != nil || got == nil {
		t.Fatalf("volume = %v, err = %v", got, err)
	}
	if got.CoverAssetId != got.ID || len(got.SampleAssetIds) != 1 || got.SampleAssetIds[0] != got.ID+"-0" {
		t.Fatalf("assets = %q %v", got.CoverAssetId, got.SampleAssetIds)
	}
	if assetExists(t, deps.AssetsURL, stagedCoverKind, cover) {
		t.Error("staged cover left after promotion")
	}
}

func TestEditorCreateKeepsTheVolumeWhenPromotionFails(t *testing.T) {
	base := newTestDeps(t, []string{authz.RoleEditor})
	cover := testOwner + "-9103"
	seedStagedAsset(t, base, stagedCoverKind, cover, []byte("cover"))
	broken := failingAssets(t, base.AssetsURL, func(r *http.Request) bool {
		return r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/asset/cover/")
	})
	deps := newTestDepsWithAssets(t, []string{authz.RoleEditor}, broken)

	rec := doPost(t, deps.Router, "/volumes", map[string]any{"title": "Art Failed", "coverAssetId": cover})

	if rec.Code != http.StatusCreated || rec.Header().Get("X-Unattached-Asset") != "cover:"+cover {
		t.Fatalf("create = %d, unattached = %q: %s", rec.Code, rec.Header().Values("X-Unattached-Asset"), rec.Body.String())
	}
	if !assetExists(t, base.AssetsURL, stagedCoverKind, cover) {
		t.Error("staged cover deleted though nothing was attached")
	}
}

func TestEditorCreateRefusesAnotherUsersStagedFile(t *testing.T) {
	deps := newTestDeps(t, []string{authz.RoleEditor})
	rec := doPost(t, deps.Router, "/volumes", map[string]any{"title": "Not Mine", "coverAssetId": "auth0-other-owner-1"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
}
