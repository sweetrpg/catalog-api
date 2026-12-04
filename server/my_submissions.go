package server

import (
	"context"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-data.go/data"
)

type decidedSubmissionsResponse struct {
	// Items are version objects of the requested type.
	Items any   `json:"items"`
	Total int64 `json:"total"`
}

type decidedLister func(c context.Context, submitterID string, start int64, limit int) (any, int64, error)

func listDecided[V any](list func(context.Context, string, int64, int) ([]*V, int64, error)) decidedLister {
	return func(c context.Context, submitterID string, start int64, limit int) (any, int64, error) {
		items, total, err := list(c, submitterID, start, limit)
		if items == nil {
			items = []*V{}
		}
		return items, total, err
	}
}

var decidedListers = map[string]decidedLister{
	"volume":    listDecided(data.ListOwnDecidedVolumes),
	"publisher": listDecided(data.ListOwnDecidedPublishers),
	"studio":    listDecided(data.ListOwnDecidedStudios),
	"person":    listDecided(data.ListOwnDecidedPersons),
	"license":   listDecided(data.ListOwnDecidedLicenses),
}

// List the caller's decided submissions.
//
//	@Summary		List own returned and decided submissions
//	@Description	The caller's returned, rejected, withdrawn, and accepted submissions of one type, with review notes, newest first.
//	@Tags			users
//	@Produce		json
//	@Param			type	query		string	true	"volume, publisher, studio, person, or license"
//	@Param			start	query		int		false	"Offset"
//	@Param			limit	query		int		false	"Page size (default 50, at most 200)"
//	@Success		200		{object}	decidedSubmissionsResponse
//	@Failure		400		{object}	apiv.ErrorVO
//	@Failure		500		{object}	apiv.ErrorVO
//	@Router			/my-submissions/decided [get]
func listMyDecidedSubmissions(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	list, known := decidedListers[c.Query("type")]
	start, startErr := strconv.ParseInt(c.DefaultQuery("start", "0"), 10, 64)
	limit, limitErr := strconv.Atoi(c.DefaultQuery("limit", "0"))
	if !known || startErr != nil || limitErr != nil {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: "a known type and numeric start and limit are required"})
		return
	}
	items, total, err := list(c.Request.Context(), authz.Viewer(c), start, limit)
	if err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "query_failed")
		return
	}
	c.JSON(http.StatusOK, decidedSubmissionsResponse{Items: items, Total: total})
}
