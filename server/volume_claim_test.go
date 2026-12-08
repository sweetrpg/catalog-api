package server

import (
	"net/http"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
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
