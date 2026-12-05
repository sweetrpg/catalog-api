package server

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-data.go/data"
)

// Parallel reserves for different records compete for one draft and one free slot.
func TestParallelReservesNeverExceedOneDraftOrTheCap(t *testing.T) {
	deps := draftDeps(t, authz.RoleSubmitter)
	if err := data.EnsureDraftReservationIndexes(t.Context()); err != nil {
		t.Fatalf("EnsureDraftReservationIndexes() error = %v", err)
	}
	records := []string{data.NewRecord}
	for range 4 {
		records = append(records, seedVolume(t, "Parallel").ID)
	}
	held, err := data.CountSlots(t.Context(), "volume", draftUser)
	if err != nil {
		t.Fatalf("CountSlots() error = %v", err)
	}
	t.Setenv("SUBMISSION_CAP_DEFAULT", strconv.FormatInt(held+1, 10))

	codes := make([]int, len(records))
	var wg sync.WaitGroup
	for i, record := range records {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i] = doPost(t, deps.Router, "/volume-drafts", map[string]any{"recordId": record}).Code
		}()
	}
	wg.Wait()
	t.Cleanup(func() {
		drafts, _ := data.ListUserDrafts(context.Background(), "volume", draftUser)
		for _, d := range drafts {
			_ = data.ReleaseDraft(context.Background(), d.ID, draftUser)
		}
	})

	accepted := 0
	for _, code := range codes {
		if code == http.StatusOK {
			accepted++
		}
	}
	if accepted != 1 {
		t.Errorf("reserved %d drafts, want exactly 1 (codes %v)", accepted, codes)
	}
	if after, err := data.CountSlots(t.Context(), "volume", draftUser); err != nil || after > held+1 {
		t.Errorf("slots = %d, err = %v, want at most %d", after, err, held+1)
	}
}

// An expired reservation holds no slot and can't be renewed or block another record.
func TestExpiredDraftHoldsNoSlot(t *testing.T) {
	deps := draftDeps(t, authz.RoleSubmitter)
	short, err := data.ReserveDraft(t.Context(), data.DraftRequest{UserID: draftUser, EntityType: "volume", RecordID: data.NewRecord, TTL: time.Millisecond})
	if err != nil {
		t.Fatalf("ReserveDraft() error = %v", err)
	}
	t.Cleanup(func() { _ = data.ReleaseDraft(context.Background(), short.ID, draftUser) })
	time.Sleep(10 * time.Millisecond)

	if rec := doRequest(t, deps.Router, http.MethodPut, "/volume-drafts/"+short.ID+"/renew", nil); rec.Code != http.StatusConflict {
		t.Errorf("renew expired = %d %s", rec.Code, rec.Body.String())
	}
	fresh := reserve(t, deps, seedVolume(t, "After Expiry").ID)
	t.Cleanup(func() { _ = data.ReleaseDraft(context.Background(), fresh.ID, draftUser) })
}
