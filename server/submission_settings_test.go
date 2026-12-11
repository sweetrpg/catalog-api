package server

import (
	"net/http"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/constants"
)

func TestSubmissionSettingsReportsTheGate(t *testing.T) {
	r := newTestRouter(t, []string{authz.RoleUser})
	for value, want := range map[string]string{"on": "on", "off": "off", "": "unavailable", "yes": "unavailable"} {
		t.Setenv(constants.SUBMISSION_GATING, value)
		rec := doRequest(t, r, http.MethodGet, "/submission-settings", nil)
		var got submissionSettingsResponse
		decodeBody(t, rec, &got)
		if rec.Code != http.StatusOK || got.Gating != want {
			t.Errorf("gating %q = %d %q, want %q", value, rec.Code, got.Gating, want)
		}
	}
}

// Turning gating off keeps pending submissions reviewable, with or without a reject mode.
func TestTurningGatingOffKeepsOpenSubmissionsReviewable(t *testing.T) {
	t.Setenv(constants.SUBMISSION_GATING, gatingOn)
	t.Setenv("SUBMISSION_CAP_DEFAULT_PUBLISHER", "100000")
	submitter := newCreateRouter(t, authz.RoleSubmitter)
	var ids []string
	for range 2 {
		var created pendingCreateResponse
		rec := doPost(t, submitter, "/publishers", map[string]any{"name": "Open"})
		if rec.Code != http.StatusAccepted {
			t.Fatalf("create = %d %s", rec.Code, rec.Body.String())
		}
		decodeBody(t, rec, &created)
		ids = append(ids, created.ID)
	}

	t.Setenv(constants.SUBMISSION_GATING, gatingOff)
	editor := newCreateRouter(t, authz.RoleEditor)

	if rec := doPost(t, editor, "/publishers/"+ids[0]+"/versions/1/accept", nil); rec.Code != http.StatusOK {
		t.Errorf("accept = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doPost(t, editor, "/publishers/"+ids[1]+"/versions/1/reject", map[string]any{"mode": "remove"}); rec.Code != http.StatusOK {
		t.Errorf("reject = %d %s", rec.Code, rec.Body.String())
	}
}
