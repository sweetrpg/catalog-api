package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

func listPending(t *testing.T, roles []string, kind string) pendingListResponse {
	t.Helper()
	rec := doGet(t, newTestRouter(t, roles), "/review-queue/pending?limit=200&type="+kind)
	if rec.Code != http.StatusOK {
		t.Fatalf("list %s = %d: %s", kind, rec.Code, rec.Body.String())
	}
	var out pendingListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func findPending(items []pendingItem, id string) (pendingItem, bool) {
	for _, item := range items {
		if record, ok := item.Record.(map[string]any); ok && record["recordId"] == id {
			return item, true
		}
	}
	return pendingItem{}, false
}

func TestPendingListShowsAssociatedSubmissionsToReviewers(t *testing.T) {
	volume, publisher, _ := seedBundle(t)
	editor := []string{authz.RoleEditor}

	item, ok := findPending(listPending(t, editor, "volume").Items, volume)
	if !ok || len(item.References) != 2 || item.References[0].ID != publisher || item.References[0].State != stateSubmitted {
		t.Fatalf("volume item = %+v, found = %v", item, ok)
	}
	item, ok = findPending(listPending(t, editor, "publisher").Items, publisher)
	if !ok || item.UsedByTotal != 1 || item.UsedBy[0].ID != volume {
		t.Fatalf("publisher item = %+v, found = %v", item, ok)
	}
}

func TestPendingListHidesOtherUsersRecordsFromSubmitters(t *testing.T) {
	volume, _, _ := seedBundle(t)
	if _, ok := findPending(listPending(t, []string{authz.RoleSubmitter}, "volume").Items, volume); ok {
		t.Fatal("a submitter saw another user's pending volume")
	}
}

func TestPendingListShowsASubmitterOnlyTheirOwnUses(t *testing.T) {
	const me = "auth0|test-reviewer"
	pub, err := data.AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: "Own Press"}, me)
	if err != nil {
		t.Fatal(err)
	}
	add := func(by string) string {
		id, err := data.AddPendingVolume(t.Context(), &vo.VolumeVO{Title: "Uses", Publishers: []*vo.PublisherVO{{ID: *pub}}}, by, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return *id
	}
	mine := add(me)
	add("auth0|other-owner")

	roles := []string{authz.RoleSubmitter}
	item, ok := findPending(listPending(t, roles, "publisher").Items, *pub)
	if !ok || item.UsedByTotal != 1 || len(item.UsedBy) != 1 || item.UsedBy[0].ID != mine {
		t.Fatalf("publisher item = %+v, found = %v", item, ok)
	}
	item, ok = findPending(listPending(t, roles, "volume").Items, mine)
	if !ok || len(item.References) != 1 || item.References[0].ID != *pub {
		t.Fatalf("volume item = %+v, found = %v", item, ok)
	}
}
