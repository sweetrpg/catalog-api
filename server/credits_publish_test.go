package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-api/vocabularies"
	"github.com/sweetrpg/catalog-data.go/data"
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

func contributionCount(t *testing.T, volumeID string) int {
	t.Helper()
	got, err := data.QueryContributionsByVolume(t.Context(), volumeID)
	if err != nil {
		t.Fatalf("contributions: %v", err)
	}
	return len(got)
}

func TestPendingVolumeCreditsAreCreatedAtAccept(t *testing.T) {
	t.Setenv(constants.SUBMISSION_GATING, "on")
	deps := newTestDeps(t, []string{authz.RoleSubmitter})
	person := seedPerson(t, "Credited Author")
	if _, err := vocabularies.Add(t.Context(), vocabularies.TypeContributionType, "Author"); err != nil {
		t.Fatal(err)
	}
	rec := doPost(t, deps.Router, "/volumes", map[string]any{"title": "Credited",
		"credits": []map[string]string{{"personId": person, "contributionType": "Author"}}})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("create status = %d, body: %s", rec.Code, rec.Body.String())
	}
	var created pendingCreateResponse
	decodeBody(t, rec, &created)
	if n := contributionCount(t, created.ID); n != 0 {
		t.Fatalf("contributions before accept = %d, want 0", n)
	}

	editor := newTestDepsWithAssets(t, []string{authz.RoleEditor}, deps.AssetsURL)
	if accept := doPost(t, editor.Router, "/volumes/"+created.ID+"/versions/1/accept", nil); accept.Code != http.StatusOK {
		t.Fatalf("accept status = %d, body: %s", accept.Code, accept.Body.String())
	}
	if n := contributionCount(t, created.ID); n != 1 {
		t.Fatalf("contributions after accept = %d, want 1", n)
	}
}

func TestCreateVolumeRefusesBadCredits(t *testing.T) {
	t.Setenv(constants.SUBMISSION_GATING, "on")
	router := newTestRouter(t, []string{authz.RoleSubmitter})
	person := seedPerson(t, "Real Person")
	for name, credit := range map[string]map[string]string{
		"unknown person": {"personId": "nobody", "contributionType": "Author"},
		"unknown role":   {"personId": person, "contributionType": "Not A Role"},
		"missing role":   {"personId": person},
	} {
		rec := doPost(t, router, "/volumes", map[string]any{"title": "Bad", "credits": []any{credit}})
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, body: %s", name, rec.Code, rec.Body.String())
		}
	}
}

func TestAnotherUsersPendingCreditsAreHidden(t *testing.T) {
	id, err := data.AddPendingVolumeWithCredits(t.Context(), &vo.VolumeVO{Title: "Private"}, "auth0|other-owner",
		nil, nil, []catalogmodels.Credit{{PersonID: "secret-person", Role: "Author"}})
	if err != nil {
		t.Fatal(err)
	}
	router := newTestRouter(t, []string{authz.RoleSubmitter})
	for _, path := range []string{"/volumes/" + *id + "/versions", "/volumes/" + *id + "/versions/1"} {
		if body := doGet(t, router, path).Body.String(); strings.Contains(body, "secret-person") {
			t.Errorf("%s leaks pending credits: %s", path, body)
		}
	}
}

func TestAcceptIsRefusedWhileACreditedPersonIsUnpublished(t *testing.T) {
	person, err := data.AddPendingPerson(t.Context(), &vo.PersonVO{Name: "Pending Author"}, "auth0|other-owner")
	if err != nil {
		t.Fatal(err)
	}
	id, err := data.AddPendingVolumeWithCredits(t.Context(), &vo.VolumeVO{Title: "Blocked"}, "auth0|other-owner",
		nil, nil, []catalogmodels.Credit{{PersonID: *person, Role: "Author"}})
	if err != nil {
		t.Fatal(err)
	}
	editor := newTestRouter(t, []string{authz.RoleEditor})

	rec := doPost(t, editor, "/volumes/"+*id+"/versions/1/accept", nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), *person) {
		t.Fatalf("accept status = %d, body: %s", rec.Code, rec.Body.String())
	}
	if got, err := data.GetVolume(t.Context(), *id); err != nil || got != nil {
		t.Fatalf("volume = %+v, err = %v, want still pending", got, err)
	}
	if n := contributionCount(t, *id); n != 0 {
		t.Fatalf("contributions = %d, want 0", n)
	}
}

func TestAcceptWithoutAVetoedUnpublishedPerson(t *testing.T) {
	person, err := data.AddPendingPerson(t.Context(), &vo.PersonVO{Name: "Vetoed Author"}, "auth0|other-owner")
	if err != nil {
		t.Fatal(err)
	}
	id, err := data.AddPendingVolumeWithCredits(t.Context(), &vo.VolumeVO{Title: "Without"}, "auth0|other-owner",
		nil, nil, []catalogmodels.Credit{{PersonID: *person, Role: "Author"}})
	if err != nil {
		t.Fatal(err)
	}
	editor := newTestRouter(t, []string{authz.RoleEditor})

	rec := doPost(t, editor, "/volumes/"+*id+"/versions/1/accept",
		map[string]any{"vetoes": map[string]any{"addedPersonIds": []string{*person}}})
	if rec.Code != http.StatusOK {
		t.Fatalf("accept status = %d, body: %s", rec.Code, rec.Body.String())
	}
	if n := contributionCount(t, *id); n != 0 {
		t.Fatalf("contributions = %d, want 0", n)
	}
}

func TestCreditEditLeavesACreditWithoutAPublishedPerson(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	volume := seedVolume(t, "Dangling")
	if _, err := data.AddContribution(t.Context(), "gone-person", volume.ID, "Author", "seed"); err != nil {
		t.Fatal(err)
	}
	rec := doRequest(t, editor, http.MethodPatch, "/volumes/"+volume.ID, map[string]any{
		"credits": []map[string]string{{"personId": seedPerson(t, "Added"), "contributionType": "Author"}}})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch status = %d, body: %s", rec.Code, rec.Body.String())
	}
	if n := contributionCount(t, volume.ID); n != 2 {
		t.Fatalf("contributions = %d, want 2", n)
	}
}
