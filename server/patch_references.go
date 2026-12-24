package server

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

var personReference = referenceKindOf("person", data.GetPerson, data.ListPersonVersions,
	func(r *vo.PersonVO) *time.Time { return r.DeletedAt },
	func(v *vo.PersonVersionVO) (string, string, *int) {
		return v.SubmittedBy, string(v.State), v.BaseVersion
	})

// addedIDs are the requested ids the volume doesn't already link. Existing links aren't
// rechecked, so a volume that links a since-deleted record stays editable.
func addedIDs[T any](requested []string, existing []*T, id func(*T) string) []string {
	return slices.DeleteFunc(slices.Clone(requested), func(r string) bool {
		return slices.ContainsFunc(existing, func(e *T) bool { return id(e) == r })
	})
}

// checkPatchReferences refuses an edit that breaks a size limit or adds a link to a record that
// isn't published. It
// writes the response when it returns false. ownerID is the submitter of an edit held for review,
// who may also link their own pending records and whose roles must be known; empty for a live edit.
func checkPatchReferences(c *gin.Context, existing *vo.VolumeVO, req patchVolumeRequest, ownerID string) bool {
	if !checkVolumeLimits(c, req.shape(), existing, existing.ID) {
		return false
	}
	err := patchReferencesError(c.Request.Context(), existing, req, ownerID)
	if err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "query_failed")
	}
	return err == nil
}

func patchReferencesError(ctx context.Context, existing *vo.VolumeVO, req patchVolumeRequest, ownerID string) error {
	if req.PublisherIDs != nil {
		added := addedIDs(*req.PublisherIDs, existing.Publishers, func(p *vo.PublisherVO) string { return p.ID })
		if err := checkReferences(ctx, publisherReference, added, ownerID); err != nil {
			return err
		}
	}
	if req.StudioIDs != nil {
		added := addedIDs(*req.StudioIDs, existing.Studios, func(s *vo.StudioVO) string { return s.ID })
		if err := checkReferences(ctx, studioReference, added, ownerID); err != nil {
			return err
		}
	}
	if req.LicenseIDs != nil {
		added := addedIDs(*req.LicenseIDs, existing.Licenses, func(l *vo.LicenseVO) string { return l.ID })
		if err := checkReferences(ctx, licenseReference, added, ownerID); err != nil {
			return err
		}
	}
	if req.Credits == nil || len(*req.Credits) == 0 {
		return nil
	}
	contributions, err := data.QueryContributionsByVolume(ctx, existing.ID)
	if err != nil {
		return err
	}
	var persons, roles []string
	for _, credit := range *req.Credits {
		if credit.PersonID == "" || credit.ContributionType == "" {
			return fmt.Errorf("%w: a credit needs personId and contributionType", errBadValue)
		}
		persons = append(persons, credit.PersonID)
		if !slices.ContainsFunc(contributions, func(c *vo.ContributionVO) bool { return c.Role == credit.ContributionType }) {
			roles = append(roles, credit.ContributionType)
		}
	}
	added := slices.DeleteFunc(persons, func(id string) bool {
		return slices.ContainsFunc(contributions, func(c *vo.ContributionVO) bool { return c.Person != nil && c.Person.ID == id })
	})
	if err := checkReferences(ctx, personReference, added, ownerID); err != nil || ownerID == "" {
		return err
	}
	return checkVocabulary(ctx, "", nil, roles)
}

// refuseDeletedAdditions stops a link route adding volumes to a soft-deleted record. Removing
// links stays allowed. It writes the response when it returns true.
func refuseDeletedAdditions(c *gin.Context, deletedAt *time.Time, current map[string]bool, requested []string) bool {
	if deletedAt == nil || !slices.ContainsFunc(requested, func(id string) bool { return !current[id] }) {
		return false
	}
	writeDataError(c, errBadReference, http.StatusBadRequest, "unknown_reference")
	return true
}
