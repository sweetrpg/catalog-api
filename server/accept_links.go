package server

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

// linkedEntry names a record a volume submission links to.
type linkedEntry struct{ Type, ID string }

// checkAcceptLinks refuses an accept that would link an unpublished or deleted record. Only links
// the submission adds against its base count, less the vetoed and unselected ones. It writes the
// response when it returns false.
func checkAcceptLinks(c *gin.Context, submitted *vo.VolumeVersionVO, fields *[]string, vetoes removalVetoes) bool {
	entries, err := blockedLinks(c.Request.Context(), submitted, fields, vetoes)
	if err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "query_failed")
		return false
	}
	if len(entries) == 0 {
		return true
	}
	var blocked []string
	for _, e := range entries {
		blocked = append(blocked, e.Type+" "+e.ID)
	}
	c.JSON(http.StatusConflict, apiv.ErrorVO{Error: "decisions_required",
		Message: "unpublished records: " + strings.Join(blocked, ", ")})
	return false
}

func blockedLinks(ctx context.Context, submitted *vo.VolumeVersionVO, fields *[]string, vetoes removalVetoes) ([]linkedEntry, error) {
	// The version VO leaves unpublished links out, so read the stored ids.
	links, err := data.VolumeVersionLinks(ctx, submitted.RecordID, submitted.Version)
	if err != nil || links == nil {
		return nil, err
	}
	base := &data.StoredVolumeLinks{}
	var persons []string
	if submitted.BaseVersion == nil {
		// Only a new volume's credits are published at accept.
		persons = links.PendingPersonIDs
	} else {
		stored, err := data.VolumeVersionLinks(ctx, submitted.RecordID, *submitted.BaseVersion)
		if err != nil {
			return nil, err
		}
		if stored != nil {
			base = stored
		}
	}
	var blocked []linkedEntry
	for _, list := range []struct {
		field             string
		kind              referenceKind
		ids, base, vetoed []string
	}{
		{"publisher_ids", publisherReference, links.PublisherIDs, base.PublisherIDs, vetoes.AddedPublisherIDs},
		{"studio_ids", studioReference, links.StudioIDs, base.StudioIDs, vetoes.AddedStudioIDs},
		{"license_ids", licenseReference, links.LicenseIDs, base.LicenseIDs, vetoes.AddedLicenseIDs},
		{"credits", personReference, persons, nil, vetoes.AddedPersonIDs},
	} {
		if fields != nil && submitted.BaseVersion != nil && !slices.Contains(*fields, list.field) {
			continue
		}
		for _, id := range list.ids {
			if slices.Contains(list.base, id) || slices.Contains(list.vetoed, id) {
				continue
			}
			found, deleted, err := list.kind.published(ctx, id)
			if err != nil {
				return nil, err
			}
			if !found || deleted {
				blocked = append(blocked, linkedEntry{Type: list.kind.name, ID: id})
			}
		}
	}
	return blocked, nil
}
