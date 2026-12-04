package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
)

func TestMyDecidedSubmissions(t *testing.T) {
	r := newTestRouter(t, []string{authz.RoleSubmitter})
	for entityType := range decidedListers {
		rec := doRequest(t, r, http.MethodGet, "/my-submissions/decided?type="+entityType, nil)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"items":[`) {
			t.Errorf("%s = %d %s", entityType, rec.Code, rec.Body.String())
		}
	}
	for _, query := range []string{"", "?type=system", "?type=volume&limit=x"} {
		if rec := doRequest(t, r, http.MethodGet, "/my-submissions/decided"+query, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("%q = %d, want 400", query, rec.Code)
		}
	}
}
