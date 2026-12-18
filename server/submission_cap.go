package server

import (
	"net/http"

	"github.com/getsentry/sentry-go"
	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-api/submissioncap"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/common.go/logging"
)

func setupSubmissionCapHandlers(g *gin.Engine, authzClient *authz.Client) {
	logging.Logger.Info("Setting up submission cap endpoint handlers...")

	adminOnly := authz.RequireAnyRole(authzClient, constants.ServiceName, authz.RoleAdmin)
	g.PUT("/users/:userId/submission-cap", adminOnly, setSubmissionCapOverride)
	g.GET("/users/:userId/submission-cap", adminOnly, getSubmissionCaps)

	writeRoles := authz.RequireAnyRole(authzClient, constants.ServiceName, authz.RoleAdmin, authz.RoleEditor, authz.RoleSubmitter)
	g.GET("/my-submission-cap", writeRoles, privateResponse, getMySubmissionCaps)
}

// setSubmissionCapRequest's Cap is a pointer so an absent/null value (clear the override) is
// distinguishable from an explicit 0 (a real cap of zero).
type setSubmissionCapRequest struct {
	Cap *int `json:"cap"`
	// Type is the entity type the cap applies to; empty means volume.
	Type string `json:"type"`
}

type submissionCapResponse struct {
	UserID string `json:"userId"`
	Cap    int    `json:"cap"`
	Type   string `json:"type"`
}

type submissionCapUsage struct {
	Type   string `json:"type"`
	Limit  int    `json:"limit"`
	Source string `json:"source"` // "override" or "default"
	InUse  int64  `json:"inUse"`
}

type submissionCapsResponse struct {
	UserID string               `json:"userId"`
	Caps   []submissionCapUsage `json:"caps"`
}

// Show a user's submission caps and slots in use.
//
//	@Summary		Get a user's submission caps
//	@Description	admin only. Each type's limit, where it comes from, and slots in use.
//	@Tags			users
//	@Produce		json
//	@Param			userId	path		string	true	"User ID"
//	@Success		200		{object}	submissionCapsResponse
//	@Failure		500		{object}	apiv.ErrorVO
//	@Router			/users/{userId}/submission-cap [get]
func getSubmissionCaps(c *gin.Context) {
	respondSubmissionCaps(c, c.Param("userId"))
}

// Show the caller's own submission caps and slots in use.
//
//	@Summary		Get the caller's submission caps
//	@Description	Each type's limit, where it comes from, and the caller's slots in use.
//	@Tags			users
//	@Produce		json
//	@Success		200	{object}	submissionCapsResponse
//	@Failure		401	{object}	apiv.ErrorVO
//	@Failure		500	{object}	apiv.ErrorVO
//	@Router			/my-submission-cap [get]
func getMySubmissionCaps(c *gin.Context) {
	userID := authz.Viewer(c)
	if userID == "" {
		c.JSON(http.StatusUnauthorized, apiv.ErrorVO{Error: "unauthorized", Message: "sign in to see your submission cap"})
		return
	}
	respondSubmissionCaps(c, userID)
}

func respondSubmissionCaps(c *gin.Context, userID string) {
	ctx := c.Request.Context()
	out := submissionCapsResponse{UserID: userID}
	for _, entityType := range submissioncap.Types {
		usage := submissionCapUsage{Type: entityType, Limit: submissioncap.Default(entityType), Source: "default"}
		override, err := submissioncap.GetOverride(ctx, userID, entityType)
		if err == nil {
			usage.InUse, err = data.CountSlots(ctx, entityType, userID)
		}
		if err != nil {
			logging.Logger.Error("submission caps: lookup failed", "userId", userID, "type", entityType, "error", err)
			sentry.CaptureException(err)
			c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "cap_lookup_failed", Message: internalMessage(c, err)})
			return
		}
		if override != nil {
			usage.Limit, usage.Source = *override, "override"
		}
		out.Caps = append(out.Caps, usage)
	}
	c.JSON(http.StatusOK, out)
}

// Set or clear a user's unapproved-submission cap override.
//
//	@Summary		Set a user's submission cap override
//	@Description	admin only. Omit "cap" (or pass null) to clear the override, falling the user back to the platform default.
//	@Tags			users
//	@Accept			json
//	@Produce		json
//	@Param			userId	path		string					true	"User ID"
//	@Param			request	body		setSubmissionCapRequest	true	"Cap to set, or null to clear"
//	@Success		200		{object}	submissionCapResponse
//	@Failure		400		{object}	apiv.ErrorVO
//	@Failure		500		{object}	apiv.ErrorVO
//	@Router			/users/{userId}/submission-cap [put]
func setSubmissionCapOverride(c *gin.Context) {
	userID := c.Param("userId")
	logging.Logger.Debug("setSubmissionCapOverride: enter", "userId", userID)

	var req setSubmissionCapRequest
	if err := c.ShouldBindJSON(&req); err != nil && err.Error() != "EOF" {
		logging.Logger.Debug("setSubmissionCapOverride: exit", "userId", userID, "outcome", "bad_request")
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: err.Error()})
		return
	}

	if req.Type == "" {
		req.Type = submissioncap.Volume
	}
	if !submissioncap.IsType(req.Type) || (req.Cap != nil && *req.Cap < 0) {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: "unknown type or negative cap"})
		return
	}

	if req.Cap == nil {
		if err := submissioncap.ClearOverride(c.Request.Context(), userID, req.Type); err != nil {
			logging.Logger.Error("setSubmissionCapOverride: clear override failed", "userId", userID, "error", err)
			sentry.CaptureException(err)
			c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "clear_failed", Message: internalMessage(c, err)})
			return
		}
		logging.Logger.Info("setSubmissionCapOverride: exit", "userId", userID, "outcome", "cleared")
		c.JSON(http.StatusOK, submissionCapResponse{UserID: userID, Cap: submissioncap.Default(req.Type), Type: req.Type})
		return
	}

	if err := submissioncap.SetOverride(c.Request.Context(), userID, req.Type, *req.Cap); err != nil {
		logging.Logger.Error("setSubmissionCapOverride: set override failed", "userId", userID, "error", err)
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "set_failed", Message: internalMessage(c, err)})
		return
	}
	logging.Logger.Info("setSubmissionCapOverride: exit", "userId", userID, "outcome", "ok", "cap", *req.Cap)
	c.JSON(http.StatusOK, submissionCapResponse{UserID: userID, Cap: *req.Cap, Type: req.Type})
}
