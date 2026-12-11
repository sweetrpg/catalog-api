package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

func nameMatchesFor(t *testing.T, roles []string, name string) nameMatchResponse {
	t.Helper()
	rec := doGet(t, newTestRouter(t, roles), "/review-queue/name-matches?type=publisher&name="+name)
	if rec.Code != http.StatusOK {
		t.Fatalf("name matches = %d: %s", rec.Code, rec.Body.String())
	}
	var out nameMatchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestNameMatchesShowReviewersEveryPendingRecordAndSubmittersOnlyTheirOwn(t *testing.T) {
	const me = "auth0|test-reviewer"
	mine, err := data.AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: "Twin Press"}, me)
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := data.AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: "twin press"}, "auth0|other-owner")
	if err != nil {
		t.Fatal(err)
	}

	ids := func(r nameMatchResponse) map[string]bool {
		out := map[string]bool{}
		for _, m := range r.Matches {
			out[m.ID] = true
		}
		return out
	}
	if got := ids(nameMatchesFor(t, []string{authz.RoleSubmitter}, "Twin%20Press")); !got[*mine] || got[*theirs] {
		t.Errorf("submitter matches = %v, want only their own", got)
	}
	if got := ids(nameMatchesFor(t, []string{authz.RoleEditor}, "Twin%20Press")); !got[*mine] || !got[*theirs] {
		t.Errorf("reviewer matches = %v, want both", got)
	}
}

func TestPendingListShowsReviewersTheOtherRecordsWithTheSameName(t *testing.T) {
	const me = "auth0|test-reviewer"
	first, err := data.AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: "Pair Press"}, me)
	if err != nil {
		t.Fatal(err)
	}
	second, err := data.AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: "PAIR PRESS"}, "auth0|other-owner")
	if err != nil {
		t.Fatal(err)
	}

	item, ok := findPending(listPending(t, []string{authz.RoleEditor}, "publisher").Items, *first)
	if !ok || len(item.Duplicates) != 1 || item.Duplicates[0].ID != *second {
		t.Fatalf("reviewer item = %+v, found = %v", item, ok)
	}
	item, ok = findPending(listPending(t, []string{authz.RoleSubmitter}, "publisher").Items, *first)
	if !ok || len(item.Duplicates) != 0 {
		t.Fatalf("submitter item = %+v, found = %v", item, ok)
	}
}

func TestNameMatchesNeedATypeAndAName(t *testing.T) {
	r := newTestRouter(t, []string{authz.RoleSubmitter})
	for _, path := range []string{"/review-queue/name-matches", "/review-queue/name-matches?type=volume&name=x", "/review-queue/name-matches?type=publisher"} {
		if rec := doGet(t, r, path); rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", path, rec.Code)
		}
	}
}
