package server

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/submissioncap"
	"github.com/sweetrpg/catalog-data.go/data"
)

func getMyCaps(t *testing.T, roles []string) (int, submissionCapsResponse) {
	t.Helper()
	rec := doGet(t, newTestRouter(t, roles), "/my-submission-cap")
	var out submissionCapsResponse
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode: %v: %s", err, rec.Body.String())
		}
	}
	return rec.Code, out
}

func TestMySubmissionCapListsEveryTypeForTheCaller(t *testing.T) {
	for _, role := range []string{authz.RoleSubmitter, authz.RoleEditor, authz.RoleAdmin} {
		t.Run(role, func(t *testing.T) {
			code, out := getMyCaps(t, []string{role})
			if code != http.StatusOK {
				t.Fatalf("status = %d, want %d", code, http.StatusOK)
			}
			if out.UserID != "auth0|test-reviewer" || len(out.Caps) != len(submissioncap.Types) {
				t.Fatalf("response = %+v", out)
			}
		})
	}
}

func TestMySubmissionCapShowsOverrideAndSlotsInUse(t *testing.T) {
	const user = "auth0|test-reviewer"
	inUse, err := data.CountSlots(t.Context(), "publisher", user)
	if err != nil {
		t.Fatalf("CountSlots() error = %v", err)
	}
	if err := submissioncap.SetOverride(t.Context(), user, "publisher", int(inUse)+7); err != nil {
		t.Fatalf("SetOverride() error = %v", err)
	}
	t.Cleanup(func() { _ = submissioncap.ClearOverride(context.Background(), user, "publisher") })

	_, out := getMyCaps(t, []string{authz.RoleSubmitter})

	for _, usage := range out.Caps {
		if usage.Type != "publisher" {
			continue
		}
		if usage.Limit != int(inUse)+7 || usage.Source != "override" || usage.InUse != inUse {
			t.Fatalf("publisher cap = %+v, want limit %d override inUse %d", usage, int(inUse)+7, inUse)
		}
		return
	}
	t.Fatal("no publisher cap in the response")
}

func TestMySubmissionCapRefusesCallersWithoutAWriteRole(t *testing.T) {
	code, _ := getMyCaps(t, []string{})
	if code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", code, http.StatusForbidden)
	}
}
