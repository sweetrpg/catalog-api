package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
)

func listEdits(t *testing.T, role, query string) (editedRecordsResponse, int, string, http.Header) {
	t.Helper()
	rec := doGet(t, newTestRouter(t, []string{role}), "/review-queue/edits?"+query)
	var out editedRecordsResponse
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
	}
	return out, rec.Code, rec.Body.String(), rec.Header()
}

func TestEditsQueueListsAPublishedRecordWithItsEditsAndNoSubmitter(t *testing.T) {
	seed := seedVolume(t, "Edits Queue")
	submitTitle(t, seed.ID, "Edits Queue B", "bobsubmitter")
	submitTitle(t, seed.ID, "Edits Queue C", "corasubmitter")

	out, code, body, header := listEdits(t, authz.RoleEditor, "type=volume&limit=200")
	if code != http.StatusOK {
		t.Fatalf("list = %d: %s", code, body)
	}
	var found *editedRecordVO
	for i, it := range out.Items {
		if it.RecordID == seed.ID {
			found = &out.Items[i]
		}
	}
	if found == nil {
		t.Fatalf("volume %s not listed: %s", seed.ID, body)
	}
	if found.Type != "volume" || found.Name != "Edits Queue" || found.Submissions != 2 || found.Current != 1 || found.Unfinished {
		t.Fatalf("item = %+v", *found)
	}
	for _, leak := range []string{"bobsubmitter", "corasubmitter", "token"} {
		if strings.Contains(body, leak) {
			t.Fatalf("list leaks %q: %s", leak, body)
		}
	}
	if header.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("Cache-Control = %q", header.Get("Cache-Control"))
	}
}

func TestEditsQueueIsForReviewersAndNeedsAKnownType(t *testing.T) {
	if _, code, _, _ := listEdits(t, authz.RoleSubmitter, "type=volume"); code != http.StatusForbidden {
		t.Fatalf("submitter = %d, want 403", code)
	}
	for _, query := range []string{"type=bogus", "", "type=volume&start=x", "type=volume&limit=x"} {
		if _, code, _, _ := listEdits(t, authz.RoleEditor, query); code != http.StatusBadRequest {
			t.Fatalf("%q = %d, want 400", query, code)
		}
	}
}
