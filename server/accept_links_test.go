package server

import (
	"net/http"
	"slices"
	"strconv"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-data.go/data"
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

	decisions := map[string]any{"decisions": []map[string]string{{"type": "publisher", "id": *pending, "decision": "publish"}}}
	if rec := doPost(t, editor, path, decisions); rec.Code != http.StatusBadRequest {
		t.Fatalf("decisions on an edit = %d, body: %s", rec.Code, rec.Body.String())
	}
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
