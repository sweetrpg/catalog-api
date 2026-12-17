package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

// pendingAdders submits one never-published record of each type on behalf of an owner.
var pendingAdders = map[string]func(ctx context.Context, owner string) (*string, error){
	"volume": func(ctx context.Context, owner string) (*string, error) {
		return data.AddPendingVolume(ctx, &vo.VolumeVO{Title: "Scope Volume"}, owner, nil, nil)
	},
	"publisher": func(ctx context.Context, owner string) (*string, error) {
		return data.AddPendingPublisher(ctx, &vo.PublisherVO{Name: "Scope Publisher"}, owner)
	},
	"studio": func(ctx context.Context, owner string) (*string, error) {
		return data.AddPendingStudio(ctx, &vo.StudioVO{Name: "Scope Studio"}, owner)
	},
	"person": func(ctx context.Context, owner string) (*string, error) {
		return data.AddPendingPerson(ctx, &vo.PersonVO{Name: "Scope Person"}, owner)
	},
	"license": func(ctx context.Context, owner string) (*string, error) {
		return data.AddPendingLicense(ctx, &vo.LicenseVO{Title: "Scope License"}, owner)
	},
}

// pendingVisible pages through the whole /review-queue/pending list for kind, so a shared test
// database with many pending records can't hide the one being looked for.
func pendingVisible(t *testing.T, r *gin.Engine, kind, id string) (found bool, status int) {
	t.Helper()
	const page = 200
	for start := 0; ; start += page {
		rec := doGet(t, r, "/review-queue/pending?type="+kind+"&limit="+strconv.Itoa(page)+"&start="+strconv.Itoa(start))
		if rec.Code != http.StatusOK {
			return false, rec.Code
		}
		var out pendingListResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if _, ok := findPending(out.Items, id); ok {
			return true, rec.Code
		}
		if int64(start+page) >= out.Total {
			return false, rec.Code
		}
	}
}

func TestPendingListScopesSubmittersToTheirOwnRecordsForEveryType(t *testing.T) {
	const me = "auth0|test-reviewer"
	for kind, add := range pendingAdders {
		t.Run(kind, func(t *testing.T) {
			mine, err := add(t.Context(), me)
			if err != nil {
				t.Fatal(err)
			}
			theirs, err := add(t.Context(), "auth0|scope-other-owner")
			if err != nil {
				t.Fatal(err)
			}
			submitter, reviewer := newTestRouter(t, []string{authz.RoleSubmitter}), newTestRouter(t, []string{authz.RoleEditor})

			if ok, _ := pendingVisible(t, submitter, kind, *mine); !ok {
				t.Error("a submitter did not see their own pending record")
			}
			if ok, _ := pendingVisible(t, submitter, kind, *theirs); ok {
				t.Error("a submitter saw another user's pending record")
			}
			if ok, _ := pendingVisible(t, reviewer, kind, *theirs); !ok {
				t.Error("a reviewer did not see another user's pending record")
			}
		})
	}
}

// The role middleware refuses a caller whose profile has no user ID (503 user_resolution_unavailable)
// before the handler runs, so nothing is listed for them.
func TestPendingListRefusesASubmitterWithoutAnID(t *testing.T) {
	anonymous := newTestDepsDistinctProfileID(t, []string{authz.RoleSubmitter}, "").Router
	for kind, add := range pendingAdders {
		t.Run(kind, func(t *testing.T) {
			id, err := add(t.Context(), "auth0|scope-other-owner")
			if err != nil {
				t.Fatal(err)
			}

			found, status := pendingVisible(t, anonymous, kind, *id)

			if found || status != http.StatusServiceUnavailable {
				t.Fatalf("found = %v, status = %d, want not found and %d", found, status, http.StatusServiceUnavailable)
			}
		})
	}
}

// Behind the middleware, the data layer is the second gate: a non-reviewer reader with no ID is refused.
func TestPendingListsRefuseANonReviewerWithoutAnID(t *testing.T) {
	reader := data.VersionReader{}
	lists := map[string]func() error{
		"volume":    func() error { _, _, err := data.ListPendingVolumes(t.Context(), reader, 0, 10); return err },
		"publisher": func() error { _, _, err := data.ListPendingPublishers(t.Context(), reader, 0, 10); return err },
		"studio":    func() error { _, _, err := data.ListPendingStudios(t.Context(), reader, 0, 10); return err },
		"person":    func() error { _, _, err := data.ListPendingPersons(t.Context(), reader, 0, 10); return err },
		"license":   func() error { _, _, err := data.ListPendingLicenses(t.Context(), reader, 0, 10); return err },
	}
	for kind, list := range lists {
		t.Run(kind, func(t *testing.T) {
			if err := list(); !errors.Is(err, data.ErrSubmitterRequired) {
				t.Fatalf("error = %v, want ErrSubmitterRequired", err)
			}
		})
	}
}
