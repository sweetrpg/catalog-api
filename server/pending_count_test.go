package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

func pendingCounts(t *testing.T, roles []string) pendingCountResponse {
	t.Helper()
	rec := doGet(t, newTestRouter(t, roles), "/review-queue/pending-count")
	if rec.Code != http.StatusOK {
		t.Fatalf("pending-count = %d: %s", rec.Code, rec.Body.String())
	}
	var out pendingCountResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPendingCountMatchesEachListTotalForReviewers(t *testing.T) {
	seedBundle(t)
	editor := []string{authz.RoleEditor}

	got := pendingCounts(t, editor)

	want := map[string]int64{"volume": got.Volume, "publisher": got.Publisher, "studio": got.Studio, "person": got.Person, "license": got.License}
	for kind, count := range want {
		if total := listPending(t, editor, kind).Total; total != count {
			t.Errorf("%s: pending-count = %d, list total = %d", kind, count, total)
		}
	}
}

func TestPendingCountRisesWhenAPublisherIsSubmitted(t *testing.T) {
	before := pendingCounts(t, []string{authz.RoleAdmin})
	if _, err := data.AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: "Counted Press"}, "auth0|count-owner"); err != nil {
		t.Fatal(err)
	}

	after := pendingCounts(t, []string{authz.RoleAdmin})

	if after.Publisher != before.Publisher+1 || after.Volume != before.Volume || after.Person != before.Person {
		t.Fatalf("before = %+v, after = %+v", before, after)
	}
}

func TestPendingCountIsClosedToSubmitters(t *testing.T) {
	rec := doGet(t, newTestRouter(t, []string{authz.RoleSubmitter}), "/review-queue/pending-count")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusForbidden)
	}
}

func TestPendingCountEditsMatchEachEditsQueueTotal(t *testing.T) {
	seed := seedVolume(t, "Edits Counted")
	submitTitle(t, seed.ID, "Edits Counted B", "countsubmitter")
	editor := []string{authz.RoleEditor}

	got := pendingCounts(t, editor).Edits

	if got.Volume < 1 {
		t.Fatalf("edits.volume = %d, want at least 1", got.Volume)
	}
	want := map[string]int64{"volume": got.Volume, "publisher": got.Publisher, "studio": got.Studio, "person": got.Person, "license": got.License}
	for kind, count := range want {
		out, code, body, _ := listEdits(t, authz.RoleEditor, "type="+kind+"&limit=200")
		if code != http.StatusOK {
			t.Fatalf("%s: edits list = %d: %s", kind, code, body)
		}
		if int64(len(out.Items)) != count {
			t.Errorf("%s: edits count = %d, list has %d", kind, count, len(out.Items))
		}
	}
}
