package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-data.go/data"
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

func TestKeepingOneRemovedStudio(t *testing.T) {
	var ids []string
	for _, name := range []string{"Keep", "Drop"} {
		id, err := data.AddStudio(t.Context(), &vo.StudioVO{Name: name})
		if err != nil {
			t.Fatalf("AddStudio() error = %v", err)
		}
		ids = append(ids, *id)
	}
	volumeID, err := data.AddVolume(t.Context(), &vo.VolumeVO{Title: "Vetoed", Studios: []*vo.StudioVO{{ID: ids[0]}, {ID: ids[1]}}})
	if err != nil {
		t.Fatalf("AddVolume() error = %v", err)
	}
	proposed, err := data.GetVolume(t.Context(), *volumeID)
	if err != nil {
		t.Fatalf("GetVolume() error = %v", err)
	}
	proposed.Studios = nil
	proposed.UpdatedBy = "submitter"
	if _, err := data.UpdateVolume(t.Context(), *volumeID, proposed, catalogmodels.VersionStateSubmitted); err != nil {
		t.Fatalf("UpdateVolume() error = %v", err)
	}
	editor := newTestRouter(t, []string{authz.RoleEditor})
	path := fmt.Sprintf("/volumes/%s/versions/2/accept", *volumeID)

	blank := doPost(t, editor, path, map[string]any{"vetoes": map[string]any{"removedStudioIds": []string{""}}})
	if blank.Code != http.StatusBadRequest || !strings.Contains(blank.Body.String(), "invalid_veto") {
		t.Fatalf("blank veto = %d %s", blank.Code, blank.Body.String())
	}
	stale := doPost(t, editor, path, map[string]any{"vetoes": map[string]any{"removedStudioIds": []string{"never-there"}}})
	if stale.Code != http.StatusConflict || !strings.Contains(stale.Body.String(), "stale_review") {
		t.Fatalf("stale veto = %d %s", stale.Code, stale.Body.String())
	}
	rec := doPost(t, editor, path, map[string]any{"vetoes": map[string]any{"removedStudioIds": []string{ids[0]}}})
	if rec.Code != http.StatusOK {
		t.Fatalf("accept = %d %s", rec.Code, rec.Body.String())
	}
	var got reviewVersionResponse
	decodeBody(t, rec, &got)
	if got.Kept == nil || len(got.Kept.StudioIDs) != 1 || got.Kept.StudioIDs[0] != ids[0] {
		t.Errorf("kept = %+v, want %s", got.Kept, ids[0])
	}
	live, err := data.GetVolume(t.Context(), *volumeID)
	if err != nil || len(live.Studios) != 1 || live.Studios[0].ID != ids[0] {
		t.Errorf("live studios = %+v, err = %v, want only %s", live.Studios, err, ids[0])
	}
}
