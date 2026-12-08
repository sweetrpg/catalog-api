package server

import (
	"context"
	"fmt"
	"time"

	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

var (
	publisherReference = referenceKindOf("publisher", data.GetPublisher, data.ListPublisherVersions,
		func(r *vo.PublisherVO) *time.Time { return r.DeletedAt },
		func(v *vo.PublisherVersionVO) (string, string, *int) {
			return v.SubmittedBy, string(v.State), v.BaseVersion
		})
	studioReference = referenceKindOf("studio", data.GetStudio, data.ListStudioVersions,
		func(r *vo.StudioVO) *time.Time { return r.DeletedAt },
		func(v *vo.StudioVersionVO) (string, string, *int) {
			return v.SubmittedBy, string(v.State), v.BaseVersion
		})
	licenseReference = referenceKindOf("license", data.GetLicense, data.ListLicenseVersions,
		func(r *vo.LicenseVO) *time.Time { return r.DeletedAt },
		func(v *vo.LicenseVersionVO) (string, string, *int) {
			return v.SubmittedBy, string(v.State), v.BaseVersion
		})
)

// checkCreate validates a volume create's links, and a pending create's vocabulary values.
// ownerID is the submitter of a pending create, empty for a live one.
func checkCreate(ctx context.Context, req createVolumeRequest, ownerID string) error {
	for _, ref := range []struct {
		kind referenceKind
		ids  []string
	}{
		{publisherReference, req.PublisherIDs},
		{studioReference, req.StudioIDs},
		{licenseReference, req.LicenseIDs},
	} {
		if err := checkReferences(ctx, ref.kind, ref.ids, ownerID); err != nil {
			return err
		}
	}
	if err := checkSystems(ctx, req.SystemIDs); err != nil {
		return err
	}
	var persons, roles []string
	for _, credit := range req.Credits {
		if credit.PersonID == "" || credit.ContributionType == "" {
			return fmt.Errorf("%w: a credit needs personId and contributionType", errBadValue)
		}
		persons, roles = append(persons, credit.PersonID), append(roles, credit.ContributionType)
	}
	if err := checkReferences(ctx, personReference, persons, ownerID); err != nil {
		return err
	}
	if ownerID == "" {
		return nil
	}
	return checkVocabulary(ctx, req.Format, req.Properties, roles)
}
