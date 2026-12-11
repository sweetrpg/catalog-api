package server

import (
	"net/http"
	"os"

	"github.com/gin-gonic/gin"
	"github.com/sweetrpg/catalog-api/constants"
)

type submissionSettingsResponse struct {
	// Gating is "on", "off", or "unavailable" when the setting is missing or invalid, in which
	// case submitter creates are refused.
	Gating string `json:"gating"`
}

// Report the submission settings.
//
//	@Summary		Get submission settings
//	@Description	Whether submitter creates wait for review: "on", "off", or "unavailable".
//	@Tags			users
//	@Produce		json
//	@Success		200	{object}	submissionSettingsResponse
//	@Router			/submission-settings [get]
func getSubmissionSettings(c *gin.Context) {
	gating := os.Getenv(constants.SUBMISSION_GATING)
	if gating != gatingOn && gating != gatingOff {
		gating = "unavailable"
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, submissionSettingsResponse{Gating: gating})
}
