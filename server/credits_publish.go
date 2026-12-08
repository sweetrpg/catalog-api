package server

import (
	"net/http"
	"slices"
	"strings"

	"github.com/getsentry/sentry-go"
	"github.com/gin-contrib/cache/persistence"
	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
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

// checkCreditsPublished refuses an accept while a credited person is unpublished or deleted.
// Vetoed persons are skipped: the accept drops their credits. It writes the response when it
// returns false.
func checkCreditsPublished(c *gin.Context, credits []vo.CreditVO, vetoed []string) bool {
	var blocked []string
	for _, credit := range credits {
		if slices.Contains(vetoed, credit.PersonID) {
			continue
		}
		found, deleted, err := personReference.published(c.Request.Context(), credit.PersonID)
		if err != nil {
			writeDataError(c, err, http.StatusInternalServerError, "query_failed")
			return false
		}
		if (!found || deleted) && !slices.Contains(blocked, credit.PersonID) {
			blocked = append(blocked, credit.PersonID)
		}
	}
	if len(blocked) == 0 {
		return true
	}
	c.JSON(http.StatusConflict, apiv.ErrorVO{Error: "decisions_required",
		Message: "unpublished persons: " + strings.Join(blocked, ", ")})
	return false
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
