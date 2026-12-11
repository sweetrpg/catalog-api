package server

import (
	"context"
	"slices"

	"github.com/getsentry/sentry-go"
	"github.com/gin-contrib/cache/persistence"
	"github.com/gin-gonic/gin"
	"github.com/sweetrpg/catalog-data.go/data"
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/common.go/logging"
)

// pendingCredits are the credits held on a pending version until it is accepted.
func pendingCredits(credits []creditRequest) []catalogmodels.Credit {
	var out []catalogmodels.Credit
	for _, credit := range credits {
		out = append(out, catalogmodels.Credit{PersonID: credit.PersonID, Role: credit.ContributionType})
	}
	return out
}

func requestedCredits(credits []vo.CreditVO) []creditRequest {
	var out []creditRequest
	for _, credit := range credits {
		out = append(out, creditRequest{PersonID: credit.PersonID, ContributionType: credit.Role})
	}
	return out
}

// publishCredits creates a newly published volume's contributions. On failure it returns the
// requested credits that may be missing: the volume is already published and stays so.
func publishCredits(c *gin.Context, store persistence.CacheStore, volumeID string, credits []creditRequest, by string) []creditRequest {
	if len(credits) == 0 {
		return nil
	}
	missing, _ := replaceCredits(c, store, volumeID, credits, by)
	return missing
}

// replaceCredits makes the volume's contributions match credits, which may be empty. On failure it
// also returns the requested credits that may be missing.
func replaceCredits(c *gin.Context, store persistence.CacheStore, volumeID string, credits []creditRequest, by string) ([]creditRequest, error) {
	persons, err := applyCreditsDiff(c, volumeID, credits, by)
	if err != nil {
		logging.Logger.Error("publishCredits: failed", "volumeId", volumeID, "error", err)
		sentry.CaptureException(err)
		for _, credit := range credits {
			persons = append(persons, credit.PersonID)
		}
	}
	invalidateVolumeCreditsCache(store, volumeID, persons)
	if err != nil {
		return credits, err
	}
	return nil, nil
}

// acceptedCredits applies the credits an accept published. A new volume's are all added; an edit
// replaces them only if it proposed a change and "credits" was among the accepted fields.
func acceptedCredits(c *gin.Context, store persistence.CacheStore, submitted, accepted *vo.VolumeVersionVO,
	changed bool, fields []string) ([]creditRequest, error) {
	id, credits := submitted.RecordID, requestedCredits(accepted.PendingCredits)
	if submitted.BaseVersion == nil {
		if len(credits) == 0 {
			return nil, nil
		}
		return replaceCredits(c, store, id, credits, submitted.SubmittedBy)
	}
	if !changed || (fields != nil && !slices.Contains(fields, "credits")) {
		return nil, nil
	}
	return replaceCredits(c, store, id, credits, submitted.SubmittedBy)
}

// editChangesCredits reports whether a submitted edit proposes different credits.
func editChangesCredits(ctx context.Context, submitted *vo.VolumeVersionVO) (bool, error) {
	links, err := data.VolumeVersionLinks(ctx, submitted.RecordID, submitted.Version)
	if err != nil || links == nil {
		return false, err
	}
	return links.CreditsChanged, nil
}
