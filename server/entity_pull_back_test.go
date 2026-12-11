package server

import (
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-api/editsession"
	"github.com/sweetrpg/catalog-data.go/data"
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

func TestEntityPullBackFollowsGating(t *testing.T) {
	submitter := newCreateRouter(t, authz.RoleSubmitter)
	for gating, want := range map[string]catalogmodels.VersionState{
		gatingOn: catalogmodels.VersionStateReturned, gatingOff: catalogmodels.VersionStateWithdrawn,
	} {
		t.Setenv(constants.SUBMISSION_GATING, gating)
		for _, kind := range pendingKinds() {
			id, err := kind.add(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			var got reviewVersionResponse
			rec := doRequest(t, submitter, http.MethodPost, kind.path+"/"+*id+"/versions/1/pull-back", nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s pull-back (%s) = %d: %s", kind.path, gating, rec.Code, rec.Body.String())
			}
			decodeBody(t, rec, &got)
			if got.State != string(want) {
				t.Errorf("%s pull-back (%s) state = %q, want %q", kind.path, gating, got.State, want)
			}
			if kind.published(t.Context(), *id) {
				t.Errorf("%s pull-back published the record", kind.path)
			}
		}
	}
}

func TestVolumePullBackReturnsWithGatingOn(t *testing.T) {
	t.Setenv(constants.SUBMISSION_GATING, gatingOn)
	const me = "auth0|test-reviewer"
	seed := seedVolume(t, "Returned Base")
	deps := newTestDeps(t, []string{authz.RoleSubmitter})
	version := submitTitle(t, seed.ID, "Revise me", me)

	rec := doPost(t, deps.Router, "/volumes/"+seed.ID+"/versions/"+strconv.Itoa(version)+"/pull-back", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("pull-back = %d: %s", rec.Code, rec.Body.String())
	}
	got, err := data.GetVolumeVersion(t.Context(), seed.ID, version, internalReader)
	if err != nil || string(got.State) != stateReturned {
		t.Fatalf("version = %+v, err = %v", got, err)
	}
	session, err := editsession.NewStore(deps.RedisPool).Get(t.Context(), me, recordTypeVolume)
	if err != nil || session == nil || session.ReservationID == "" {
		t.Fatalf("session = %+v, err = %v", session, err)
	}
	if err := data.ReleaseDraft(t.Context(), session.ReservationID, me); err != nil {
		t.Fatal(err)
	}
}

func TestVolumeResubmitKeepsLinksToPendingRecords(t *testing.T) {
	t.Setenv(constants.SUBMISSION_GATING, gatingOn)
	const me = "auth0|test-reviewer"
	publisher, err := data.AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: "Pending Press"}, me)
	if err != nil {
		t.Fatal(err)
	}
	studio, err := data.AddPendingStudio(t.Context(), &vo.StudioVO{Name: "Pending Studio"}, me)
	if err != nil {
		t.Fatal(err)
	}
	id, err := data.AddPendingVolume(t.Context(), &vo.VolumeVO{Title: "Linked",
		Publishers: []*vo.PublisherVO{{ID: *publisher}}, Studios: []*vo.StudioVO{{ID: *studio}}}, me, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	deps := newTestDeps(t, []string{authz.RoleSubmitter})
	for action, want := range []string{"pull-back", "resubmit"} {
		rec := doPost(t, deps.Router, "/volumes/"+*id+"/versions/1/"+want, nil)
		if rec.Code != http.StatusOK+2*action {
			t.Fatalf("%s = %d: %s", want, rec.Code, rec.Body.String())
		}
	}
	links, err := data.VolumeVersionLinks(t.Context(), *id, 2)
	if err != nil || links == nil || !slices.Equal(links.PublisherIDs, []string{*publisher}) ||
		!slices.Equal(links.StudioIDs, []string{*studio}) {
		t.Fatalf("resubmitted links = %+v, err = %v", links, err)
	}
}

func TestVolumePullBackRefusals(t *testing.T) {
	t.Setenv(constants.SUBMISSION_GATING, gatingOn)
	const me = "auth0|test-reviewer"
	seed := seedVolume(t, "Refused Base")
	deps := newTestDeps(t, []string{authz.RoleSubmitter})
	version := submitTitle(t, seed.ID, "Revise me", me)
	path := "/volumes/" + seed.ID + "/versions/" + strconv.Itoa(version) + "/pull-back"

	draft, err := data.ReserveDraft(t.Context(), data.DraftRequest{UserID: me, EntityType: recordTypeVolume,
		RecordID: seed.ID, TTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if rec := doPost(t, deps.Router, path, nil); rec.Code != http.StatusConflict {
		t.Fatalf("draft in another slot = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	// Releasing fails if the refused pull-back already released it.
	if err := data.ReleaseDraft(t.Context(), draft.ID, me); err != nil {
		t.Fatal(err)
	}

	if err := data.WithdrawSubmission(t.Context(), recordTypeVolume, seed.ID, version, me); err != nil {
		t.Fatal(err)
	}
	if rec := doPost(t, deps.Router, path, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("withdrawn version pull-back = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestEntityPullBackRefusesOthersAndClosedVersions(t *testing.T) {
	t.Setenv(constants.SUBMISSION_GATING, gatingOn)
	submitter := newCreateRouter(t, authz.RoleSubmitter)
	theirs, err := data.AddPendingPublisher(t.Context(), &vo.PublisherVO{Name: "Theirs"}, "auth0|other-owner")
	if err != nil {
		t.Fatal(err)
	}
	mine, err := pendingKinds()[0].add(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	path := func(id string) string { return "/publishers/" + id + "/versions/1/pull-back" }
	if rec := doRequest(t, submitter, http.MethodPost, path(*theirs), nil); rec.Code != http.StatusNotFound {
		t.Fatalf("another's pull-back = %d, want 404", rec.Code)
	}
	doRequest(t, submitter, http.MethodPost, path(*mine), nil)
	if rec := doRequest(t, submitter, http.MethodPost, path(*mine), nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("second pull-back = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}
