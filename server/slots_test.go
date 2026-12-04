package server

import (
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-api/submissioncap"
	"github.com/sweetrpg/catalog-data.go/data"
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
	t.Cleanup(func() { _ = submissioncap.ClearOverride(t.Context(), user, "publisher") })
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
