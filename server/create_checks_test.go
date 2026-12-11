package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

func TestVolumeCreateReferences(t *testing.T) {
	t.Setenv(constants.SUBMISSION_GATING, gatingOn)
	t.Setenv("SUBMISSION_CAP_DEFAULT", "100000")
	mine, err := data.AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: "Mine"}, "auth0|test-reviewer")
	if err != nil {
		t.Fatalf("AddPendingPublisher() error = %v", err)
	}
	theirs, err := data.AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: "Theirs"}, "someone-else")
	if err != nil {
		t.Fatalf("AddPendingPublisher() error = %v", err)
	}
	tests := []struct {
		name, role string
		body       map[string]any
		status     int
		code       string
	}{
		{"own pending", authz.RoleSubmitter, map[string]any{"publisherIds": []string{*mine}}, http.StatusAccepted, ""},
		{"another's pending", authz.RoleSubmitter, map[string]any{"publisherIds": []string{*theirs}}, http.StatusBadRequest, "unknown_reference"},
		{"unknown license", authz.RoleSubmitter, map[string]any{"licenseIds": []string{"nope"}}, http.StatusBadRequest, "unknown_reference"},
		{"live to pending", authz.RoleEditor, map[string]any{"publisherIds": []string{*mine}}, http.StatusBadRequest, "unknown_reference"},
		{"new format", authz.RoleSubmitter, map[string]any{"format": "never-listed"}, http.StatusBadRequest, "unknown_vocabulary_value"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.body["title"] = "Checked"
			rec := doPost(t, newTestRouter(t, []string{tt.role}), "/volumes", tt.body)
			if rec.Code != tt.status || !strings.Contains(rec.Body.String(), tt.code) {
				t.Fatalf("got %d %s, want %d %s", rec.Code, rec.Body.String(), tt.status, tt.code)
			}
		})
	}
}

func TestVolumeCreateRefusesADeletedPublisher(t *testing.T) {
	id := seedPublisher(t, "Deleted Press")
	if err := data.SoftDeletePublisher(t.Context(), id, "admin"); err != nil {
		t.Fatalf("SoftDeletePublisher() error = %v", err)
	}
	for _, role := range []string{authz.RoleEditor, authz.RoleSubmitter} {
		rec := doPost(t, newTestRouter(t, []string{role}), "/volumes",
			map[string]any{"title": "Linked", "publisherIds": []string{id}})
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "unknown_reference") {
			t.Errorf("%s = %d %s", role, rec.Code, rec.Body.String())
		}
	}
}
