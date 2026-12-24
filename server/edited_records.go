package server

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/catalog-data.go/data"
)

type editedRecordVO struct {
	Type     string `json:"type"`
	RecordID string `json:"recordId"`
	Name     string `json:"name"`
	// Current is the live version the edits are reviewed against.
	Current           int       `json:"current"`
	Submissions       int       `json:"submissions"`
	OldestSubmittedAt time.Time `json:"oldestSubmittedAt"`
	// Unfinished is true while a combined review of the record has a stored plan.
	Unfinished bool `json:"unfinished"`
}

type editedRecordsResponse struct {
	Items []editedRecordVO `json:"items"`
	Total int64            `json:"total"`
}

// List published records with submitted edits.
//
//	@Summary		List published records that have submitted edits
//	@Description	editor/admin only. One item per record of the type, oldest waiting first, with no submitter. Review one at GET /{plural}/{recordId}/review.
//	@Tags			review
//	@Produce		json
//	@Param			type	query		string	true	"volume, publisher, studio, person, or license"
//	@Param			start	query		int		false	"Offset"
//	@Param			limit	query		int		false	"Page size (default 50, at most 200)"
//	@Success		200		{object}	editedRecordsResponse
//	@Failure		400		{object}	apiv.ErrorVO
//	@Failure		500		{object}	apiv.ErrorVO
//	@Router			/review-queue/edits [get]
func listEditedRecords(c *gin.Context) {
	start, startErr := strconv.ParseInt(c.DefaultQuery("start", "0"), 10, 64)
	limit, limitErr := strconv.Atoi(c.DefaultQuery("limit", "0"))
	if startErr != nil || limitErr != nil {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: "numeric start and limit are required"})
		return
	}
	records, total, err := data.ListEditedRecords(c.Request.Context(), c.Query("type"), start, limit)
	if errors.Is(err, data.ErrUnknownEntityType) {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: "a known type is required"})
		return
	}
	if err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "query_failed")
		return
	}
	items := make([]editedRecordVO, 0, len(records))
	for _, r := range records {
		items = append(items, editedRecordVO{r.Type, r.RecordID, r.Name, r.Current, r.Submissions, r.OldestSubmittedAt, r.Unfinished})
	}
	c.JSON(http.StatusOK, editedRecordsResponse{Items: items, Total: total})
}
