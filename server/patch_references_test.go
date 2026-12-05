package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

func TestVolumeEditRefusesUnpublishedAdditions(t *testing.T) {
	seed := seedVolume(t, "Edited")
	pending, err := data.AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: "Pending"}, "someone")
	if err != nil {
		t.Fatalf("AddPendingPublisher() error = %v", err)
	}
	editor := newTestRouter(t, []string{authz.RoleEditor})
	for name, body := range map[string]any{
		"pending publisher": map[string]any{"publisherIds": []string{*pending}},
		"unknown studio":    map[string]any{"studioIds": []string{"nope"}},
		"unknown person":    map[string]any{"credits": []map[string]string{{"personId": "nope", "contributionType": "author"}}},
	} {
		rec := doPatch(t, editor, "/volumes/"+seed.ID, body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "unknown_reference") {
			t.Errorf("%s = %d %s", name, rec.Code, rec.Body.String())
		}
	}
}
