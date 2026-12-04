package server

import (
	"context"
	"net/http"
	"os"

	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-data.go/data"
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
)

const (
	rejectReturn = "return"
	rejectRemove = "remove"
)

// rejectMode settles what a rejection does. With gating on the reviewer must choose; otherwise no
// mode means remove, and nothing can be returned. It writes the response when ok is false.
func rejectMode(c *gin.Context, requested string) (mode string, ok bool) {
	on := os.Getenv(constants.SUBMISSION_GATING) == gatingOn
	switch {
	case requested == rejectRemove, requested == rejectReturn && on:
		return requested, true
	case requested == "" && !on:
		return rejectRemove, true
	}
	code, message := "invalid_request", `mode must be "return" or "remove"`
	switch requested {
	case "":
		code, message = "reject_mode_required", `choose a mode: "return" or "remove"`
	case rejectReturn:
		code, message = "not_enabled", "returning a submission isn't enabled"
	}
	c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: code, Message: message})
	return "", false
}

// applyRejection rejects a submitted version in mode, using remove for the "remove" mode, and
// returns the state it left the version in.
func applyRejection(ctx context.Context, mode, entityType, id string, version int, reviewer string, note *string, remove func() error) (catalogmodels.VersionState, error) {
	if mode == rejectReturn {
		return catalogmodels.VersionStateReturned, data.ReturnSubmission(ctx, entityType, id, version, reviewer, note)
	}
	return catalogmodels.VersionStateRejected, remove()
}
