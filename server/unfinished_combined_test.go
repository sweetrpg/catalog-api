package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-data.go/data"
)

func listCombined(t *testing.T, role string) (unfinishedCombinedResponse, *http.Response, string) {
	t.Helper()
	rec := doGet(t, newTestRouter(t, []string{role}), "/review-queue/unfinished-combined?limit=200")
	var out unfinishedCombinedResponse
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
	}
	return out, &http.Response{StatusCode: rec.Code}, rec.Body.String()
}

func TestQueueListsUnfinishedCombinedReviewsWithoutTheirToken(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	t.Cleanup(func() { afterBundleStep = func(string) error { return nil } })
	cases := map[string]bool{"claim": true, "publish": false}
	ids := map[string]string{}
	for step := range cases {
		seed := seedVolume(t, "Combined queue "+step)
		submitTitle(t, seed.ID, "Queued "+step, "bob")
		req := decisionFor(viewReview(t, editor, seed.ID), 0)
		afterBundleStep = func(name string) error {
			if name == step {
				return errors.New("stop")
			}
			return nil
		}
		doRequest(t, editor, http.MethodPost, "/volumes/"+seed.ID+"/review", req)
		afterBundleStep = func(string) error { return nil }
		ids[step] = seed.ID
	}

	out, resp, body := listCombined(t, authz.RoleEditor)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list = %d: %s", resp.StatusCode, body)
	}
	for _, id := range ids {
		plan, err := data.GetCombinedPlan(t.Context(), recordTypeVolume, id)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(body, plan.Token) {
			t.Fatalf("list leaks the plan token for %s: %s", id, body)
		}
	}
	if strings.Contains(body, "token") {
		t.Fatalf("list leaks a token: %s", body)
	}
	found := map[string]unfinishedCombinedVO{}
	for _, it := range out.Items {
		found[it.RecordID] = it
	}
	for step, canCancel := range cases {
		it, ok := found[ids[step]]
		if !ok || it.Type != recordTypeVolume || it.CanCancel != canCancel || len(it.Submitted) != 1 {
			t.Fatalf("%s: item = %+v (found %v)", step, it, ok)
		}
	}
}

func TestUnfinishedCombinedListIsForReviewers(t *testing.T) {
	if _, resp, _ := listCombined(t, authz.RoleSubmitter); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("submitter = %d, want 403", resp.StatusCode)
	}
}
