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
