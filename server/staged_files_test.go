package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/constants"
)

func TestValidateStagedIDsCoverForms(t *testing.T) {
	for cover, ok := range map[string]bool{
		testOwner: true, testOwner + "-3": true,
		testOwner + "-": false, testOwner + "-x": false, testOwner + "-1-2": false,
		"auth0-other": false, "auth0-other-1": false,
	} {
		if err := validateStagedIDs(testSubject, cover, nil); (err == nil) != ok {
			t.Errorf("cover %q: err = %v, want ok=%v", cover, err, ok)
		}
	}
}

func TestPendingCreateRequiresTheStagedFile(t *testing.T) {
	t.Setenv(constants.SUBMISSION_GATING, gatingOn)
	t.Setenv("SUBMISSION_CAP_DEFAULT", "100000")
	deps := newTestDeps(t, []string{authz.RoleSubmitter})
	body := map[string]any{"title": "Staged", "coverAssetId": testOwner + "-1"}

	missing := doPost(t, deps.Router, "/volumes", body)
	if missing.Code != http.StatusBadRequest || !strings.Contains(missing.Body.String(), "invalid_staged_asset") {
		t.Fatalf("missing file = %d %s", missing.Code, missing.Body.String())
	}
	seedStagedAsset(t, deps, stagedCoverKind, testOwner+"-1", []byte("cover"))
	if got := doPost(t, deps.Router, "/volumes", body); got.Code != http.StatusAccepted {
		t.Fatalf("with file = %d %s", got.Code, got.Body.String())
	}
}
