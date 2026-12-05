package server

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-api/submissioncap"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

// gatedCap turns gating on and gives the test user cap publisher slots beyond those in use.
func gatedCap(t *testing.T, spare int) int64 {
	t.Helper()
	t.Setenv(constants.SUBMISSION_GATING, gatingOn)
	user := "auth0|test-reviewer"
	inUse, err := data.CountSlots(t.Context(), "publisher", user)
	if err != nil {
		t.Fatalf("CountSlots() error = %v", err)
	}
	if err := submissioncap.SetOverride(t.Context(), user, "publisher", int(inUse)+spare); err != nil {
		t.Fatalf("SetOverride() error = %v", err)
	}
	t.Cleanup(func() { _ = submissioncap.ClearOverride(context.Background(), user, "publisher") })
	return inUse
}

func TestCreateAtTheCapIsRefused(t *testing.T) {
	r := newCreateRouter(t, authz.RoleSubmitter)
	before := gatedCap(t, 0)

	rec := doPost(t, r, "/publishers", map[string]any{"name": "Over"})

	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "submission_cap_reached") {
		t.Fatalf("status = %d, body: %s", rec.Code, rec.Body.String())
	}
	if after, _ := data.CountSlots(t.Context(), "publisher", "auth0|test-reviewer"); after != before {
		t.Errorf("slots = %d, want %d", after, before)
	}
}

func TestParallelCreatesNeverExceedTheCap(t *testing.T) {
	r := newCreateRouter(t, authz.RoleSubmitter)
	before := gatedCap(t, 1)

	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			doPost(t, r, "/publishers", map[string]any{"name": "Race"})
		}()
	}
	wg.Wait()

	if after, err := data.CountSlots(t.Context(), "publisher", "auth0|test-reviewer"); err != nil || after > before+1 {
		t.Errorf("slots = %d, err = %v, want at most %d", after, err, before+1)
	}
}

func TestEntityPatchIsAttributedToTheEditorAndCounted(t *testing.T) {
	name := "Slot Publisher"
	id, err := data.AddPublisher(t.Context(), &vo.PublisherVO{Name: name, CreatedBy: "someone-else", UpdatedBy: "someone-else"})
	if err != nil {
		t.Fatalf("AddPublisher() error = %v", err)
	}
	r := newCreateRouter(t, authz.RoleSubmitter)
	gatedCap(t, 1)

	first := doPatch(t, r, "/publishers/"+*id, map[string]string{"name": "Mine"})
	if first.Code != http.StatusAccepted {
		t.Fatalf("status = %d, body: %s", first.Code, first.Body.String())
	}
	version, err := data.GetPublisherVersion(t.Context(), *id, 2, internalReader)
	if err != nil || version == nil || version.SubmittedBy != "auth0|test-reviewer" {
		t.Fatalf("version = %+v, err = %v, want submitted by the editor", version, err)
	}

	second := doPatch(t, r, "/publishers/"+*id, map[string]string{"name": "One too many"})
	if second.Code != http.StatusBadRequest || !strings.Contains(second.Body.String(), "submission_cap_reached") {
		t.Fatalf("status = %d, body: %s", second.Code, second.Body.String())
	}
}
