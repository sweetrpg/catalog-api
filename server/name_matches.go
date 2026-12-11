package server

import (
	"context"
	"net/http"

	"github.com/getsentry/sentry-go"
	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/common.go/logging"
)

// nameMatch is a record whose name equals another's, ignoring case. It is a warning, not a rule.
type nameMatch struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
	Name    string `json:"name"`
	// State is live for a published record, or the pending version's state.
	State string `json:"state"`
}

type nameMatchResponse struct {
	Matches   []nameMatch `json:"matches"`
	Truncated bool        `json:"truncated"`
}

type nameMatcher func(ctx context.Context, reader data.VersionReader, name string) ([]nameMatch, bool, error)

func matcherFor[V any](find func(context.Context, data.VersionReader, string) ([]*V, bool, error),
	describe func(*V) nameMatch) nameMatcher {
	return func(ctx context.Context, reader data.VersionReader, name string) ([]nameMatch, bool, error) {
		found, truncated, err := find(ctx, reader, name)
		matches := make([]nameMatch, len(found))
		for i, v := range found {
			matches[i] = describe(v)
		}
		return matches, truncated, err
	}
}

var nameMatchers = map[string]nameMatcher{
	"publisher": matcherFor(data.FindPublisherNameMatches, func(v *vo.PublisherVersionVO) nameMatch {
		return nameMatch{v.RecordID, v.Version, v.Name, string(v.State)}
	}),
	"studio": matcherFor(data.FindStudioNameMatches, func(v *vo.StudioVersionVO) nameMatch {
		return nameMatch{v.RecordID, v.Version, v.Name, string(v.State)}
	}),
	"person": matcherFor(data.FindPersonNameMatches, func(v *vo.PersonVersionVO) nameMatch {
		return nameMatch{v.RecordID, v.Version, v.Name, string(v.State)}
	}),
	"license": matcherFor(data.FindLicenseNameMatches, func(v *vo.LicenseVersionVO) nameMatch {
		return nameMatch{v.RecordID, v.Version, v.Title, string(v.State)}
	}),
}

// List records that share a name.
//
//	@Summary		List records with the same name
//	@Description	Exact matches ignoring case, at most 20, published records first. A submitter sees published records and their own pending ones; editor/admin also see every pending one. Matches are a warning: nothing is refused.
//	@Tags			review
//	@Produce		json
//	@Param			type	query		string	true	"publisher, studio, person, or license"
//	@Param			name	query		string	true	"Name (a license's title)"
//	@Success		200		{object}	nameMatchResponse
//	@Failure		400		{object}	apiv.ErrorVO
//	@Failure		500		{object}	apiv.ErrorVO
//	@Router			/review-queue/name-matches [get]
func listNameMatches(c *gin.Context) {
	find, known := nameMatchers[c.Query("type")]
	if !known || c.Query("name") == "" {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: "a known type and a name are required"})
		return
	}
	matches, truncated, err := find(c.Request.Context(), roleReader(c), c.Query("name"))
	if err != nil {
		logging.Logger.Error("listNameMatches: query failed", "type", c.Query("type"), "error", err)
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "query_failed", Message: "matches could not be listed"})
		return
	}
	c.JSON(http.StatusOK, nameMatchResponse{Matches: matches, Truncated: truncated})
}
