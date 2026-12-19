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

func TestPendingReferencesCarryTheEntrysNameAndVersion(t *testing.T) {
	volume, publisher, _ := seedBundle(t)

	item, ok := findPending(listPending(t, []string{authz.RoleEditor}, "volume").Items, volume)

	if !ok {
		t.Fatal("pending volume not listed")
	}
	for _, ref := range item.References {
		if ref.ID == publisher && (ref.Name != "Bundle Press" || ref.Version < 1) {
			t.Fatalf("publisher reference = %+v, want name Bundle Press and a version", ref)
		}
	}
}

func TestPendingListNarrowsAVolumeToTheGivenID(t *testing.T) {
	volume, publisher, _ := seedBundle(t)
	editor := newTestRouter(t, []string{authz.RoleEditor})

	rec := doGet(t, editor, "/review-queue/pending?type=volume&id="+volume)

	var out pendingListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("status = %d, err = %v: %s", rec.Code, err, rec.Body.String())
	}
	if _, ok := findPending(out.Items, volume); !ok || len(out.Items) != 1 || out.Total != 1 {
		t.Fatalf("items = %d, total = %d, found = %v", len(out.Items), out.Total, ok)
	}
	if len(out.Items[0].References) == 0 || out.Items[0].References[0].ID != publisher {
		t.Fatalf("references = %+v", out.Items[0].References)
	}
}

func TestPendingIDFilterHidesAnotherUsersVolumeFromSubmitters(t *testing.T) {
	volume, _, _ := seedBundle(t)

	rec := doGet(t, newTestRouter(t, []string{authz.RoleSubmitter}), "/review-queue/pending?type=volume&id="+volume)

	var out pendingListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK || len(out.Items) != 0 {
		t.Fatalf("status = %d, items = %d, err = %v", rec.Code, len(out.Items), err)
	}
}

func TestPendingIDFilterIsOnlyForVolumes(t *testing.T) {
	rec := doGet(t, newTestRouter(t, []string{authz.RoleEditor}), "/review-queue/pending?type=publisher&id=anything")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
}

func TestPendingIDFilterShowsASubmitterTheirOwnVolume(t *testing.T) {
	id, err := data.AddPendingVolume(t.Context(), &vo.VolumeVO{Title: "Mine By ID"}, "auth0|test-reviewer", nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	rec := doGet(t, newTestRouter(t, []string{authz.RoleSubmitter}), "/review-queue/pending?type=volume&id="+*id)

	var out pendingListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("status = %d, err = %v", rec.Code, err)
	}
	if _, ok := findPending(out.Items, *id); !ok || out.Total != 1 {
		t.Fatalf("items = %d, total = %d, found = %v", len(out.Items), out.Total, ok)
	}
}

func TestPendingIDFilterReturnsNothingForAnUnknownOrMalformedID(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	for _, id := range []string{"6a9b5c316f9a9834197cffff", "not-an-object-id", "%24ne"} {
		t.Run(id, func(t *testing.T) {
			rec := doGet(t, editor, "/review-queue/pending?type=volume&id="+id)

			var out pendingListResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK || len(out.Items) != 0 || out.Total != 0 {
				t.Fatalf("status = %d, items = %d, total = %d, err = %v", rec.Code, len(out.Items), out.Total, err)
			}
		})
	}
}
