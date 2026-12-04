package server

import (
	"net/http"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-data.go/data"
)

// returnedPublisher is a pending publisher a reviewer has returned.
func returnedPublisher(t *testing.T) string {
	t.Helper()
	t.Setenv(constants.SUBMISSION_GATING, gatingOn)
	t.Setenv("SUBMISSION_CAP_DEFAULT_PUBLISHER", "100000")
	rec := doPost(t, newCreateRouter(t, authz.RoleSubmitter), "/publishers", map[string]any{"name": "First"})
	var created pendingCreateResponse
	decodeBody(t, rec, &created)
	path := "/publishers/" + created.ID + "/versions/1/reject"
	if got := doPost(t, newCreateRouter(t, authz.RoleEditor), path, map[string]any{"mode": "return"}); got.Code != http.StatusOK {
		t.Fatalf("return = %d %s", got.Code, got.Body.String())
	}
	return created.ID
}

func TestResubmitAReturnedPublisher(t *testing.T) {
	id := returnedPublisher(t)
	r := newCreateRouter(t, authz.RoleSubmitter)

	rec := doPost(t, r, "/publishers/"+id+"/versions/1/resubmit", map[string]any{"name": "Second", "website": "https://example.com"})

	var got submittedVersionResponse
	decodeBody(t, rec, &got)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("resubmit = %d %s", rec.Code, rec.Body.String())
	}
	version, err := data.GetPublisherVersion(t.Context(), id, got.Version, internalReader)
	if err != nil || version == nil || version.Name != "Second" || version.Website != "https://example.com" || version.State != "submitted" {
		t.Errorf("version = %+v, err = %v", version, err)
	}
}

func TestWithdrawAReturnedPublisher(t *testing.T) {
	id := returnedPublisher(t)
	r := newCreateRouter(t, authz.RoleSubmitter)
	before, err := data.CountSlots(t.Context(), "publisher", "auth0|test-reviewer")
	if err != nil {
		t.Fatalf("CountSlots() error = %v", err)
	}

	rec := doPost(t, r, "/publishers/"+id+"/versions/1/retract", nil)

	if rec.Code != http.StatusOK {
		t.Fatalf("retract = %d %s", rec.Code, rec.Body.String())
	}
	if after, _ := data.CountSlots(t.Context(), "publisher", "auth0|test-reviewer"); after != before-1 {
		t.Errorf("slots = %d, want %d", after, before-1)
	}
}

func TestResubmitRefusesDuplicateTags(t *testing.T) {
	if _, err := entityChanges(nil, map[string][]string{"tags": {"a", " A "}}); err == nil {
		t.Error("duplicate tags accepted")
	}
}
