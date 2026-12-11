package server

import (
	"net/http"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/constants"
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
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
