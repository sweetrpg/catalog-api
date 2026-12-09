package server

import (
	"net/http"
	"slices"
	"strconv"

	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/catalog-data.go/data"
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
)

// unfinishedBundleVO is one accept or rejection that stopped partway. The plan token is left out:
// it authorizes resuming the plan, and the reviewer resumes through the accept or reject route.
type unfinishedBundleVO struct {
	RecordID string `json:"record_id"`
	Version  int    `json:"version"`
	State    string `json:"state"`
	// Action is "accept" or "reject"; resume by POSTing that action on the version.
	Action string `json:"action"`
	// Mode ("return" or "remove") and Note are the rejection's; empty for an accept.
	Mode      string                         `json:"mode,omitempty"`
	Note      string                         `json:"note,omitempty"`
	StartedBy string                         `json:"started_by"`
	Decisions []catalogmodels.AcceptDecision `json:"decisions"`
	// CanCancel is true while the volume is still submitted, when DELETE on the action drops the plan.
	CanCancel bool `json:"can_cancel"`
}

type unfinishedBundlesResponse struct {
	Items []unfinishedBundleVO `json:"items"`
	Total int64                `json:"total"`
}

func toUnfinishedVO(b *data.UnfinishedBundle) unfinishedBundleVO {
	vo := unfinishedBundleVO{
		RecordID: b.RecordID, Version: b.Version, State: string(b.State), Action: "accept",
		StartedBy: b.By, Decisions: b.Record.Decisions,
		CanCancel: b.State == catalogmodels.VersionStateSubmitted,
	}
	if r := rejectionOf(b.Record); r != nil {
		vo.Action, vo.Mode, vo.Note = "reject", rejectRemove, r.Comment
		if r.Decision == catalogmodels.AcceptDecisionRejectReturn {
			vo.Mode = rejectReturn
		}
		// The volume's own decision is the marker, already reported as Action and Mode.
		vo.Decisions = slices.DeleteFunc(slices.Clone(b.Record.Decisions),
			func(d catalogmodels.AcceptDecision) bool { return d.EntryType == recordTypeVolume })
	}
	return vo
}

// List unfinished review plans.
//
//	@Summary		List accepts and rejections that stopped partway
//	@Description	Volume submissions whose accept or rejection holds claims, oldest first. Reviewers resume one by repeating its action, or cancel it while the volume is still submitted.
//	@Tags			volumes
//	@Produce		json
//	@Param			start	query		int	false	"Offset"
//	@Param			limit	query		int	false	"Page size (default 50, at most 200)"
//	@Success		200		{object}	unfinishedBundlesResponse
//	@Failure		400		{object}	apiv.ErrorVO
//	@Failure		500		{object}	apiv.ErrorVO
//	@Router			/review-queue/unfinished [get]
func listUnfinishedBundles(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	start, startErr := strconv.ParseInt(c.DefaultQuery("start", "0"), 10, 64)
	limit, limitErr := strconv.Atoi(c.DefaultQuery("limit", "0"))
	if startErr != nil || limitErr != nil {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: "numeric start and limit are required"})
		return
	}
	found, total, err := data.ListUnfinishedBundles(c.Request.Context(), start, limit)
	if err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "query_failed")
		return
	}
	items := make([]unfinishedBundleVO, 0, len(found))
	for _, b := range found {
		items = append(items, toUnfinishedVO(b))
	}
	c.JSON(http.StatusOK, unfinishedBundlesResponse{Items: items, Total: total})
}
