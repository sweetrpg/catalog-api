package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/constants"
)

func stopAfter(t *testing.T, step string) {
	t.Helper()
	original := afterBundleStep
	t.Cleanup(func() { afterBundleStep = original })
	afterBundleStep = func(s string) error {
		if s == step {
			return errors.New("boom")
		}
		return nil
	}
}

func queueItem(t *testing.T, volume string) (unfinishedBundleVO, string) {
	t.Helper()
	editor := newTestRouter(t, []string{authz.RoleEditor})
	rec := doGet(t, editor, "/review-queue/unfinished?limit=200")
	if rec.Code != http.StatusOK {
		t.Fatalf("queue = %d, body: %s", rec.Code, rec.Body.String())
	}
	var out unfinishedBundlesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	for _, it := range out.Items {
		if it.RecordID == volume {
			return it, rec.Body.String()
		}
	}
	t.Fatalf("volume %s not in queue: %s", volume, rec.Body.String())
	return unfinishedBundleVO{}, ""
}

func TestQueueListsAnUnfinishedAcceptWithoutItsToken(t *testing.T) {
	stopAfter(t, "publish_entries")
	editor := newTestRouter(t, []string{authz.RoleEditor})
	volume, publisher, person := seedBundle(t)
	doPost(t, editor, "/volumes/"+volume+"/versions/1/accept", decide(publisher, "publish", person, "publish"))

	item, body := queueItem(t, volume)
	if item.Action != "accept" || !item.CanCancel || len(item.Decisions) == 0 {
		t.Fatalf("item = %+v", item)
	}
	if strings.Contains(body, "token") {
		t.Fatalf("queue leaks a token: %s", body)
	}
}

func TestQueueListsAnUnfinishedRejectionAsAReject(t *testing.T) {
	t.Setenv(constants.SUBMISSION_GATING, gatingOn)
	stopAfter(t, "reject_volume")
	editor := newTestRouter(t, []string{authz.RoleEditor})
	volume, publisher, person := seedBundle(t)
	doPost(t, editor, "/volumes/"+volume+"/versions/1/reject",
		rejectBody(rejectReturn, publisher, "reject_return", person, "reject_remove"))

	item, _ := queueItem(t, volume)
	if item.Action != "reject" || item.Mode != rejectReturn || item.CanCancel || len(item.Decisions) != 2 {
		t.Fatalf("item = %+v", item)
	}
}

func TestQueueDoesNotOfferToCancelAnEditWithAStagedCover(t *testing.T) {
	deps := newTestDeps(t, []string{authz.RoleEditor})
	volume := seedVolume(t, "Queue Cover")
	staged := "queue-cover-staged"
	seedStagedAsset(t, deps, "cover-staged", staged, []byte("cover-bytes"))
	publisher, version := seedPublisherEdit(t, volume.ID, "Queue Cover Done", &staged)
	stopAfter(t, "publish_entries")
	path := "/volumes/" + volume.ID + "/versions/" + strconv.Itoa(version) + "/accept"
	doPost(t, deps.Router, path, map[string]any{"decisions": []map[string]string{{"type": "publisher", "id": publisher, "decision": "leave_out"}}})

	if item, _ := queueItem(t, volume.ID); item.CanCancel {
		t.Fatalf("item = %+v", item)
	}
	if rec := doRequest(t, deps.Router, http.MethodDelete, path, nil); rec.Code != http.StatusConflict {
		t.Fatalf("cancel = %d, body: %s", rec.Code, rec.Body.String())
	}
}

func TestQueueIsForReviewers(t *testing.T) {
	submitter := newTestRouter(t, []string{authz.RoleSubmitter})
	if rec := doGet(t, submitter, "/review-queue/unfinished"); rec.Code != http.StatusForbidden {
		t.Fatalf("submitter = %d", rec.Code)
	}
}
