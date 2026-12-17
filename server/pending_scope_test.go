package server

import (
	"context"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

// addPendingFor submits one never-published record of kind on behalf of owner.
func addPendingFor(ctx context.Context, kind, owner string) (*string, error) {
	switch kind {
	case "volume":
		return data.AddPendingVolume(ctx, &vo.VolumeVO{Title: "Scope Volume"}, owner, nil, nil)
	case "publisher":
		return data.AddPendingPublisher(ctx, &vo.PublisherVO{Name: "Scope Publisher"}, owner)
	case "studio":
		return data.AddPendingStudio(ctx, &vo.StudioVO{Name: "Scope Studio"}, owner)
	case "person":
		return data.AddPendingPerson(ctx, &vo.PersonVO{Name: "Scope Person"}, owner)
	default:
		return data.AddPendingLicense(ctx, &vo.LicenseVO{Title: "Scope License"}, owner)
	}
}

func TestPendingListScopesSubmittersToTheirOwnRecordsForEveryType(t *testing.T) {
	const me = "auth0|test-reviewer"
	for _, kind := range []string{"volume", "publisher", "studio", "person", "license"} {
		t.Run(kind, func(t *testing.T) {
			mine, err := addPendingFor(t.Context(), kind, me)
			if err != nil {
				t.Fatal(err)
			}
			theirs, err := addPendingFor(t.Context(), kind, "auth0|scope-other-owner")
			if err != nil {
				t.Fatal(err)
			}

			submitter := listPending(t, []string{authz.RoleSubmitter}, kind).Items
			reviewer := listPending(t, []string{authz.RoleEditor}, kind).Items

			if _, ok := findPending(submitter, *mine); !ok {
				t.Error("a submitter did not see their own pending record")
			}
			if _, ok := findPending(submitter, *theirs); ok {
				t.Error("a submitter saw another user's pending record")
			}
			if _, ok := findPending(reviewer, *theirs); !ok {
				t.Error("a reviewer did not see another user's pending record")
			}
		})
	}
}
