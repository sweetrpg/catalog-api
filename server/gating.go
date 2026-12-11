package server

import (
	"net/http"
	"os"

	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/common.go/logging"
)

const (
	gatingOn  = "on"
	gatingOff = "off"
)

// createsPending reports whether this caller's create waits for review. editor and admin always
// publish at once. For a submitter the setting must be "on" or "off": it fails closed, writing a
// 503 and returning ok=false, so a missing value can't publish unreviewed records.
func createsPending(c *gin.Context) (pending, ok bool) {
	roles := authz.Roles(c)
	if authz.HasRole(roles, authz.RoleAdmin) || authz.HasRole(roles, authz.RoleEditor) {
		return false, true
	}
	switch os.Getenv(constants.SUBMISSION_GATING) {
	case gatingOn:
		return true, true
	case gatingOff:
		return false, true
	}
	logging.Logger.Error("create refused: submission gating is not set to on or off", "variable", constants.SUBMISSION_GATING)
	c.JSON(http.StatusServiceUnavailable, apiv.ErrorVO{Error: "submission_gating_unset", Message: "submissions are unavailable"})
	return false, false
}

// pendingCreateResponse is the 202 body of a create that waits for review.
type pendingCreateResponse struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
	State   string `json:"state"`
}

func writePendingCreate(c *gin.Context, id string) {
	c.JSON(http.StatusAccepted, pendingCreateResponse{ID: id, Version: 1, State: "submitted"})
}

// publishAction names the event for an accepted version. A version with no base had nothing
// published before it: the record is new, even if it was resubmitted under a later number.
func publishAction(base *int) string {
	if base == nil {
		return "created"
	}
	return "updated"
}
