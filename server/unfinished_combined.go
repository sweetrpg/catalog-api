package server

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/catalog-data.go/data"
)

// unfinishedCombinedVO is one combined review that stopped partway. The plan token is left out:
// it authorizes resuming the plan, and the reviewer resumes through POST /{plural}/{id}/review.
type unfinishedCombinedVO struct {
	// Type is the record type: volume, publisher, studio, person, or license.
	Type     string `json:"type"`
	RecordID string `json:"record_id"`
	// Resume by POSTing /{plural}/{record_id}/review (the body is ignored); cancel with DELETE
	// on the same path when can_cancel is true.
	StartedBy string    `json:"started_by"`
	StartedAt time.Time `json:"started_at"`
	// Submitted are the submitted versions the review decides.
	Submitted []int `json:"submitted"`
	CanCancel bool  `json:"can_cancel"`
}

type unfinishedCombinedResponse struct {
	Items []unfinishedCombinedVO `json:"items"`
	Total int64                  `json:"total"`
}

// List unfinished combined reviews.
//
//	@Summary		List combined reviews that stopped partway
//	@Description	Editor/admin only. Oldest first. Reviewers resume one by POSTing /{plural}/{record_id}/review, or cancel it when can_cancel is true.
//	@Tags			review
//	@Produce		json
//	@Param			start	query		int	false	"Offset"
//	@Param			limit	query		int	false	"Page size (default 50, at most 200)"
//	@Success		200		{object}	unfinishedCombinedResponse
//	@Failure		400		{object}	apiv.ErrorVO
//	@Failure		500		{object}	apiv.ErrorVO
//	@Router			/review-queue/unfinished-combined [get]
func listUnfinishedCombined(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	start, startErr := strconv.ParseInt(c.DefaultQuery("start", "0"), 10, 64)
	limit, limitErr := strconv.Atoi(c.DefaultQuery("limit", "0"))
	if startErr != nil || limitErr != nil {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: "numeric start and limit are required"})
		return
	}
	plans, total, err := data.ListCombinedPlans(c.Request.Context(), start, limit)
	if err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "query_failed")
		return
	}
	items := make([]unfinishedCombinedVO, 0, len(plans))
	for _, p := range plans {
		items = append(items, unfinishedCombinedVO{Type: p.EntityType, RecordID: p.RecordID, StartedBy: p.Reviewer,
			StartedAt: p.CreatedAt, Submitted: append([]int{}, p.Submitted...), CanCancel: !p.Committing})
	}
	c.JSON(http.StatusOK, unfinishedCombinedResponse{Items: items, Total: total})
}
