package server

import (
	"errors"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/common.go/logging"
)

// dataErrors maps catalog-data refusals to responses. Order matters: ErrConcurrentAccept wraps
// ErrStaleReview, so it reports stale_review.
var dataErrors = []struct {
	err    error
	status int
	code   string
}{
	{data.ErrNoChangesAccepted, http.StatusBadRequest, "no_changes_accepted"},
	{data.ErrWholeVersionOnly, http.StatusBadRequest, "whole_version_only"},
	{data.ErrDuplicateItem, http.StatusBadRequest, "duplicate_item"},
	{data.ErrReviewInProgress, http.StatusConflict, "review_in_progress"},
	{data.ErrStaleReview, http.StatusConflict, "stale_review"},
	{data.ErrSlotLimit, http.StatusBadRequest, "submission_cap_reached"},
	{errCapLookup, http.StatusInternalServerError, "cap_lookup_failed"},
	{errBadReference, http.StatusBadRequest, "unknown_reference"},
	{errBadValue, http.StatusBadRequest, "unknown_vocabulary_value"},
	{data.ErrDraftExists, http.StatusConflict, "draft_exists"},
	{data.ErrDraftInvalid, http.StatusConflict, "draft_invalid"},
	{errStagedChanged, http.StatusConflict, "staged_asset_changed"},
	{errDraftBusy, http.StatusConflict, "draft_busy"},
}

// callerErrors keep their text but take the call's status and code.
var callerErrors = []error{data.ErrWrongState, data.ErrNoBundle}

// writeDataError writes err's mapped response, or status and code when it has none.
func writeDataError(c *gin.Context, err error, status int, code string) {
	known := slices.ContainsFunc(callerErrors, func(e error) bool { return errors.Is(err, e) })
	for _, m := range dataErrors {
		if errors.Is(err, m.err) {
			status, code, known = m.status, m.code, true
			break
		}
	}
	// Only a listed error's text is safe to send, whatever the status.
	var message string
	if known && status < http.StatusInternalServerError {
		message = err.Error()
	} else {
		message = internalMessage(c, err)
	}
	c.JSON(status, apiv.ErrorVO{Error: code, Message: message})
}

// internalMessage logs err and returns what a caller may see: server errors can name hosts,
// collections, and queries.
func internalMessage(c *gin.Context, err error) string {
	logging.Logger.Error("request failed", "method", c.Request.Method, "path", c.FullPath(), "error", err)
	return "internal error"
}
