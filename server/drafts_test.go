package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-api/editsession"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
)

const draftUser = "auth0|test-reviewer"

// draftDeps turns gating on and drops the test user's volume draft before and after.
func draftDeps(t *testing.T, role string) testDeps {
	t.Helper()
	t.Setenv(constants.SUBMISSION_GATING, gatingOn)
	t.Setenv("SUBMISSION_CAP_DEFAULT", "100000")
	deps := newTestDeps(t, []string{role})
	drop := func() {
		d, err := data.ReserveDraft(context.Background(), data.DraftRequest{UserID: draftUser, EntityType: "volume", RecordID: data.NewRecord, TTL: time.Minute})
		if err == nil {
			_ = data.ReleaseDraft(context.Background(), d.ID, draftUser)
		}
	}
	drop()
	t.Cleanup(drop)
	return deps
}

func reserve(t *testing.T, deps testDeps, recordID string) draftResponse {
	t.Helper()
	rec := doPost(t, deps.Router, "/volume-drafts", map[string]any{"recordId": recordID})
	if rec.Code != http.StatusOK {
		t.Fatalf("reserve status = %d, body: %s", rec.Code, rec.Body.String())
	}
	var got draftResponse
	decodeBody(t, rec, &got)
	return got
}

func TestReserveRenewReleaseDraft(t *testing.T) {
	deps := draftDeps(t, authz.RoleSubmitter)
	seed := seedVolume(t, "Drafted")
	first := reserve(t, deps, seed.ID)
	defer func() { _ = data.ReleaseDraft(context.Background(), first.ID, draftUser) }()

	if first.CreatedAt == nil || first.CreatedAt.IsZero() {
		t.Fatalf("first reserve has no createdAt: %+v", first)
	}
	again := reserve(t, deps, seed.ID)
	if again.ID != first.ID {
		t.Errorf("second reserve = %q, want %q", again.ID, first.ID)
	}
	if again.CreatedAt == nil || !again.CreatedAt.Equal(*first.CreatedAt) {
		t.Errorf("second reserve createdAt = %v, want the first's %v", again.CreatedAt, first.CreatedAt)
	}
	other := doPost(t, deps.Router, "/volume-drafts", map[string]any{"recordId": data.NewRecord})
	if other.Code != http.StatusConflict || !strings.Contains(other.Body.String(), "draft_exists") {
		t.Errorf("other record = %d %s", other.Code, other.Body.String())
	}
	if rec := doRequest(t, deps.Router, http.MethodPut, "/volume-drafts/"+first.ID+"/renew", nil); rec.Code != http.StatusOK {
		t.Errorf("renew = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, deps.Router, http.MethodDelete, "/volume-drafts/"+first.ID, nil); rec.Code != http.StatusNoContent {
		t.Errorf("release = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, deps.Router, http.MethodPut, "/volume-drafts/"+first.ID+"/renew", nil); rec.Code != http.StatusConflict {
		t.Errorf("renew after release = %d %s", rec.Code, rec.Body.String())
	}
}

func TestEditorNeedsNoDraftReservation(t *testing.T) {
	deps := draftDeps(t, authz.RoleEditor)
	if got := reserve(t, deps, data.NewRecord); got.Required {
		t.Errorf("reservation = %+v, want not required", got)
	}
}

func TestDraftAtTheCapIsRefusedButItsSubmitIsNot(t *testing.T) {
	deps := draftDeps(t, authz.RoleSubmitter)
	seed := seedVolume(t, "Drafted")
	held, err := data.CountSlots(t.Context(), "volume", draftUser)
	if err != nil {
		t.Fatalf("CountSlots() error = %v", err)
	}
	// Room for exactly the draft.
	t.Setenv("SUBMISSION_CAP_DEFAULT", strconv.FormatInt(held+1, 10))
	draft := reserve(t, deps, seed.ID)
	seedEditSession(t, deps, draftUser, "volume", editsession.Session{
		RecordID: seed.ID, ReservationID: draft.ID, Fields: map[string]any{"title": "From Draft"},
	})

	rec := doPost(t, deps.Router, "/volumes/"+seed.ID+"/finalize-session", nil)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("finalize = %d %s", rec.Code, rec.Body.String())
	}
	if after, _ := data.CountSlots(t.Context(), "volume", draftUser); after != held+1 {
		t.Errorf("slots = %d, want %d", after, held+1)
	}
	full := doPost(t, deps.Router, "/volume-drafts", map[string]any{"recordId": data.NewRecord})
	if full.Code != http.StatusBadRequest || !strings.Contains(full.Body.String(), "submission_cap_reached") {
		t.Errorf("reserve at cap = %d %s", full.Code, full.Body.String())
	}
}

// A crash after the submission is written leaves the session and reservation behind.
func TestFinalizeAfterACrashReturnsTheExistingSubmission(t *testing.T) {
	deps := draftDeps(t, authz.RoleSubmitter)
	seed := seedVolume(t, "Drafted")
	draft := reserve(t, deps, seed.ID)
	ctx, _, err := data.ContextForDraft(t.Context(), "volume", draftUser, draft.ID)
	if err != nil {
		t.Fatalf("ContextForDraft() error = %v", err)
	}
	volume := *seed
	volume.Title = "Written Before The Crash"
	first, err := data.CreateSubmittedVolumeVersionWithStagedAssets(ctx, seed.ID, &volume, draftUser, nil, nil)
	if err != nil {
		t.Fatalf("submit error = %v", err)
	}
	seedEditSession(t, deps, draftUser, "volume", editsession.Session{
		RecordID: seed.ID, ReservationID: draft.ID, Fields: map[string]any{"title": "Written Before The Crash"},
	})

	rec := doPost(t, deps.Router, "/volumes/"+seed.ID+"/finalize-session", nil)

	var got submittedVersionResponse
	decodeBody(t, rec, &got)
	if rec.Code != http.StatusAccepted || got.Version != first.Version {
		t.Fatalf("finalize = %d %s, want version %d", rec.Code, rec.Body.String(), first.Version)
	}
	versions, err := data.ListVolumeVersions(t.Context(), seed.ID, internalReader)
	if err != nil || len(versions) != 2 {
		t.Errorf("versions = %d, err = %v, want 2", len(versions), err)
	}
}

// revisionDraft submits a change to a volume, then reserves a draft revising it.
func revisionDraft(t *testing.T, deps testDeps, volumeID string) (int, draftResponse) {
	t.Helper()
	seedEditSession(t, deps, draftUser, "volume", editsession.Session{RecordID: volumeID, Fields: map[string]any{"title": "First"}})
	if rec := doPost(t, deps.Router, "/volumes/"+volumeID+"/finalize-session", nil); rec.Code != http.StatusAccepted {
		t.Fatalf("finalize = %d %s", rec.Code, rec.Body.String())
	}
	rec := doPost(t, deps.Router, "/volume-drafts", map[string]any{"recordId": volumeID, "revisesVersion": 2})
	if rec.Code != http.StatusOK {
		t.Fatalf("reserve revision = %d %s", rec.Code, rec.Body.String())
	}
	var draft draftResponse
	decodeBody(t, rec, &draft)
	t.Cleanup(func() { _ = data.ReleaseDraft(context.Background(), draft.ID, draftUser) })
	return 2, draft
}

func TestFinalizeOfARevisionDraftKeepsEditsWhileTheSubmissionIsPending(t *testing.T) {
	deps := draftDeps(t, authz.RoleSubmitter)
	seed := seedVolume(t, "Drafted")
	_, draft := revisionDraft(t, deps, seed.ID)
	seedEditSession(t, deps, draftUser, "volume", editsession.Session{
		RecordID: seed.ID, ReservationID: draft.ID, Fields: map[string]any{"title": "Second"},
	})

	for range 2 {
		rec := doPost(t, deps.Router, "/volumes/"+seed.ID+"/finalize-session", nil)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "submission_pending") {
			t.Fatalf("finalize = %d %s", rec.Code, rec.Body.String())
		}
	}
	if _, err := data.GetLiveDraft(t.Context(), draft.ID, draftUser); err != nil {
		t.Errorf("draft was dropped: %v", err)
	}
}

func TestDraftOfAClosedSubmissionDoesNotPassTheCap(t *testing.T) {
	deps := draftDeps(t, authz.RoleSubmitter)
	seed, other := seedVolume(t, "Drafted"), seedVolume(t, "Other")
	version, draft := revisionDraft(t, deps, seed.ID)
	held, err := data.CountSlots(t.Context(), "volume", draftUser)
	if err != nil {
		t.Fatalf("CountSlots() error = %v", err)
	}
	t.Setenv("SUBMISSION_CAP_DEFAULT", strconv.FormatInt(held, 10))
	if _, err := data.RetractVolumeVersion(t.Context(), seed.ID, version, draftUser); err != nil {
		t.Fatalf("retract error = %v", err)
	}
	// The freed slot goes to another submission.
	seedEditSession(t, deps, draftUser, "volume", editsession.Session{RecordID: other.ID, Fields: map[string]any{"title": "Filler"}})
	if rec := doPost(t, deps.Router, "/volumes/"+other.ID+"/finalize-session", nil); rec.Code != http.StatusAccepted {
		t.Fatalf("filler = %d %s", rec.Code, rec.Body.String())
	}
	seedEditSession(t, deps, draftUser, "volume", editsession.Session{
		RecordID: seed.ID, ReservationID: draft.ID, Fields: map[string]any{"title": "Extra"},
	})

	rec := doPost(t, deps.Router, "/volumes/"+seed.ID+"/finalize-session", nil)

	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "submission_cap_reached") {
		t.Fatalf("finalize = %d %s", rec.Code, rec.Body.String())
	}
	if after, _ := data.CountSlots(t.Context(), "volume", draftUser); after != held {
		t.Errorf("slots = %d, want %d", after, held)
	}
}

func TestDraftTTLIsConfigurable(t *testing.T) {
	for value, days := range map[string]int{"": 30, "7": 7, "0": 30, "x": 30, "200000": 30} {
		t.Setenv(constants.DRAFT_TTL_DAYS, value)
		if got := draftTTL(); got != time.Duration(days)*24*time.Hour {
			t.Errorf("draftTTL(%q) = %v, want %d days", value, got, days)
		}
	}
}

func TestListOwnDrafts(t *testing.T) {
	deps := draftDeps(t, authz.RoleSubmitter)
	draft := reserve(t, deps, data.NewRecord)
	t.Cleanup(func() { _ = data.ReleaseDraft(context.Background(), draft.ID, draftUser) })

	rec := doRequest(t, deps.Router, http.MethodGet, "/volume-drafts", nil)

	var got []listedDraft
	decodeBody(t, rec, &got)
	if rec.Code != http.StatusOK || len(got) == 0 || got[0].ID != draft.ID || got[0].Expired {
		t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "laim") {
		t.Errorf("claim fields leaked: %s", rec.Body.String())
	}
	if draft.CreatedAt == nil || got[0].CreatedAt == nil || !got[0].CreatedAt.Equal(*draft.CreatedAt) {
		t.Errorf("listed createdAt = %v, want the reservation's %v", got[0].CreatedAt, draft.CreatedAt)
	}
}

func TestAReservationWithoutACreationTimeHasNoCreatedAt(t *testing.T) {
	old := &data.DraftReservation{ID: "d1", RecordID: "new", ExpiresAt: time.Now().Add(time.Hour)}
	if got := toDraftResponse(old); got.CreatedAt != nil {
		t.Errorf("createdAt = %v, want nil for a zero time", got.CreatedAt)
	}
	body, err := json.Marshal(toDraftResponse(old))
	if err != nil || strings.Contains(string(body), "createdAt") || strings.Contains(string(body), "0001-01-01") {
		t.Errorf("body = %s, err = %v", body, err)
	}
}

func renewResponse(t *testing.T, deps testDeps, id string) draftResponse {
	t.Helper()
	rec := doRequest(t, deps.Router, http.MethodPut, "/volume-drafts/"+id+"/renew", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("renew = %d %s", rec.Code, rec.Body.String())
	}
	var got draftResponse
	decodeBody(t, rec, &got)
	return got
}

func listDraftsFor(t *testing.T, deps testDeps) []listedDraft {
	t.Helper()
	rec := doRequest(t, deps.Router, http.MethodGet, "/volume-drafts", nil)
	var got []listedDraft
	decodeBody(t, rec, &got)
	return got
}

func TestOnlyARenewalSetsLastSavedAt(t *testing.T) {
	deps := draftDeps(t, authz.RoleSubmitter)
	seed := seedVolume(t, "Saved draft")
	first := reserve(t, deps, seed.ID)
	t.Cleanup(func() { _ = data.ReleaseDraft(context.Background(), first.ID, draftUser) })
	if first.LastSavedAt != nil {
		t.Fatalf("a new reservation has lastSavedAt %v", first.LastSavedAt)
	}
	if again := reserve(t, deps, seed.ID); again.LastSavedAt != nil {
		t.Fatalf("reserving again set lastSavedAt %v", again.LastSavedAt)
	}

	renewed := renewResponse(t, deps, first.ID)
	if renewed.LastSavedAt == nil || renewed.LastSavedAt.IsZero() {
		t.Fatalf("renew did not set lastSavedAt: %+v", renewed)
	}
	if renewed.LastSavedAt.Nanosecond()%int(time.Millisecond) != 0 {
		t.Errorf("lastSavedAt %v is finer than a millisecond", renewed.LastSavedAt)
	}
	if again := reserve(t, deps, seed.ID); again.LastSavedAt == nil || !again.LastSavedAt.Equal(*renewed.LastSavedAt) {
		t.Errorf("reserving again changed lastSavedAt: %v, want %v", again.LastSavedAt, renewed.LastSavedAt)
	}
	listed := listDraftsFor(t, deps)
	if len(listed) == 0 || listed[0].LastSavedAt == nil || !listed[0].LastSavedAt.Equal(*renewed.LastSavedAt) {
		t.Errorf("list = %+v, want lastSavedAt %v", listed, renewed.LastSavedAt)
	}
}

func TestAnExpiredSavedDraftKeepsItsLastSavedAtInTheList(t *testing.T) {
	deps := draftDeps(t, authz.RoleSubmitter)
	seed := seedVolume(t, "Expired saved draft")
	first := reserve(t, deps, seed.ID)
	t.Cleanup(func() { _ = data.ReleaseDraft(context.Background(), first.ID, draftUser) })
	renewed := renewResponse(t, deps, first.ID)

	_, err := database.Db.Collection("draft_reservations").UpdateOne(t.Context(), bson.M{"_id": first.ID},
		bson.M{"$set": bson.M{"expires_at": time.Now().Add(-time.Hour)}})
	if err != nil {
		t.Fatal(err)
	}
	second := reserve(t, deps, seed.ID)
	t.Cleanup(func() { _ = data.ReleaseDraft(context.Background(), second.ID, draftUser) })
	if second.ID == first.ID || second.LastSavedAt != nil {
		t.Fatalf("replacement = %+v, want a new reservation with no save", second)
	}
	for _, d := range listDraftsFor(t, deps) {
		if d.ID == first.ID {
			if !d.Expired || d.LastSavedAt == nil || !d.LastSavedAt.Equal(*renewed.LastSavedAt) {
				t.Fatalf("expired copy = %+v, want expired with lastSavedAt %v", d, renewed.LastSavedAt)
			}
			return
		}
	}
	t.Fatalf("the expired reservation is not listed")
}

func TestAReservationWithoutASaveHasNoLastSavedAt(t *testing.T) {
	body, err := json.Marshal(toDraftResponse(&data.DraftReservation{ID: "d1", RecordID: "new", ExpiresAt: time.Now().Add(time.Hour)}))
	if err != nil || strings.Contains(string(body), "lastSavedAt") {
		t.Errorf("body = %s, err = %v", body, err)
	}
}
