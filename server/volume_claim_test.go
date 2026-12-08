package server

import (
	"net/http"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/editsession"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

func TestAcceptRespectsTheVolumeClaim(t *testing.T) {
	id, err := data.AddPendingVolume(t.Context(), &vo.VolumeVO{Title: "Claimed"}, "auth0|other-owner", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	token, err := data.ClaimRecord(t.Context(), recordTypeVolume, *id, "auth0|other-reviewer")
	if err != nil {
		t.Fatal(err)
	}
	editor := newTestRouter(t, []string{authz.RoleEditor})
	path := "/volumes/" + *id + "/versions/1/accept"

	if rec := doPost(t, editor, path, nil); rec.Code != http.StatusConflict {
		t.Fatalf("accept while claimed = %d, body: %s", rec.Code, rec.Body.String())
	}
	if err := data.ReleaseRecordClaim(t.Context(), recordTypeVolume, *id, token); err != nil {
		t.Fatal(err)
	}
	if rec := doPost(t, editor, path, nil); rec.Code != http.StatusOK {
		t.Fatalf("accept after release = %d, body: %s", rec.Code, rec.Body.String())
	}
	if _, err := data.ClaimRecord(t.Context(), recordTypeVolume, *id, "auth0|next"); err != nil {
		t.Fatalf("claim not released by accept: %v", err)
	}
}

func TestEditorFinalizeRespectsTheVolumeClaim(t *testing.T) {
	deps := newTestDeps(t, []string{authz.RoleEditor})
	volume := seedVolume(t, "Claimed Finalize")
	if _, err := data.ClaimRecord(t.Context(), recordTypeVolume, volume.ID, "auth0|other-reviewer"); err != nil {
		t.Fatal(err)
	}
	seedEditSession(t, deps, testSubject, recordTypeVolume, editsession.Session{
		RecordID: volume.ID, Fields: map[string]any{"title": "Overwritten"}})
	rec := doPost(t, deps.Router, "/volumes/"+volume.ID+"/finalize-session", nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("finalize while claimed = %d, body: %s", rec.Code, rec.Body.String())
	}
}

func TestAcceptNeedsADecisionForAnUnpublishedPublisher(t *testing.T) {
	publisher, err := data.AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: "Pending Press"}, "auth0|other-owner")
	if err != nil {
		t.Fatal(err)
	}
	id, err := data.AddPendingVolume(t.Context(), &vo.VolumeVO{Title: "Linked",
		Publishers: []*vo.PublisherVO{{ID: *publisher}}}, "auth0|other-owner", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	editor := newTestRouter(t, []string{authz.RoleEditor})
	path := "/volumes/" + *id + "/versions/1/accept"

	if rec := doPost(t, editor, path, nil); rec.Code != http.StatusConflict {
		t.Fatalf("accept = %d, body: %s", rec.Code, rec.Body.String())
	}
	rec := doPost(t, editor, path, map[string]any{"vetoes": map[string]any{"addedPublisherIds": []string{*publisher}}})
	if rec.Code != http.StatusOK {
		t.Fatalf("accept without it = %d, body: %s", rec.Code, rec.Body.String())
	}
}
