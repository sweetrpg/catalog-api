package server

import (
	"github.com/getsentry/sentry-go"
	"github.com/gin-contrib/cache/persistence"
	"github.com/gin-gonic/gin"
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
		return credits
	}
	return nil
}
