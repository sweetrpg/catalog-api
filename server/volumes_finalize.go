package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/getsentry/sentry-go"
	"github.com/gin-contrib/cache/persistence"
	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/assets"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-api/editsession"
	"github.com/sweetrpg/catalog-api/submissioncap"
	"github.com/sweetrpg/catalog-data.go/data"
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/common.go/logging"
	modelcore "github.com/sweetrpg/model-core.go/vo"
)

// recordTypeVolume is the edit-session recordType this endpoint reads (see docs/
// frontend-conventions.md's edit-session schema in sweetrpg/platform - Volume is the only
// record type the session mechanism supports today).
const recordTypeVolume = "volume"

// Finalize a volume's in-flight edit session.
//
//	@Summary		Finalize a volume edit session
//	@Description	Reads the caller's in-flight edit session for this volume. admin/editor roles apply it directly (promoting any staged cover/samples to live); submitter roles create a submitted version referencing the staged assets without promoting them.
//	@Tags			volumes
//	@Produce		json
//	@Param			id	path		string	true	"Volume ID"
//	@Success		200	{object}	interface{}
//	@Success		202	{object}	submittedVersionResponse
//	@Failure		400	{object}	apiv.ErrorVO
//	@Failure		404	{object}	apiv.ErrorVO
//	@Failure		409	{object}	apiv.ErrorVO
//	@Failure		500	{object}	apiv.ErrorVO
//	@Router			/volumes/{id}/finalize-session [post]
func finalizeVolumeSession(
	c *gin.Context, assetsClient *assets.Client, editSessions *editsession.Store,
	store persistence.CacheStore,
) {
	volumeID := c.Param("id")
	userID := authz.Viewer(c)
	// The shared edit-session store is keyed by the raw IdP subject: catalog-web (the writer)
	// has no canonical users._id, so it keys sessions by the token sub. Reads here must use the
	// same key. authz.Viewer stays the acting user for roles / UpdatedBy / submission cap.
	sessionKey := authz.Subject(c)
	logging.Logger.Debug("finalizeVolumeSession: enter", "volumeId", volumeID, "userId", userID)

	session, err := editSessions.Get(c.Request.Context(), sessionKey, recordTypeVolume)
	if err != nil {
		logging.Logger.Error("finalizeVolumeSession: session lookup failed", "userId", userID, "error", err)
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "session_lookup_failed", Message: internalMessage(c, err)})
		return
	}
	if session == nil {
		logging.Logger.Warn("finalizeVolumeSession: no session found", "userId", userID, "volumeId", volumeID)
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "no_session", Message: "No in-flight edit session for this volume"})
		return
	}
	if session.RecordID != volumeID {
		logging.Logger.Warn("finalizeVolumeSession: session mismatch", "userId", userID, "sessionId", session.RecordID, "requestedId", volumeID)
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "session_mismatch", Message: "The in-flight session belongs to a different volume"})
		return
	}
	logging.Logger.Info("finalizeVolumeSession: session found", "userId", userID, "recordId", session.RecordID)

	roles := authz.Roles(c)
	isEditor := authz.HasRole(roles, authz.RoleAdmin) || authz.HasRole(roles, authz.RoleEditor)
	// An editor writes the live volume and its images, so the read below happens under the claim.
	var claim volumeClaim
	if isEditor {
		var ok bool
		if claim, ok = claimVolume(c, volumeID); !ok {
			return
		}
		defer claim.release(c)
	}

	existing, err := data.GetVolume(c.Request.Context(), volumeID)
	if err != nil {
		logging.Logger.Error("finalizeVolumeSession: volume lookup failed", "volumeId", volumeID, "error", err)
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "query_failed", Message: internalMessage(c, err)})
		return
	}
	if existing == nil {
		logging.Logger.Debug("finalizeVolumeSession: exit", "volumeId", volumeID, "outcome", "not_found")
		c.JSON(http.StatusNotFound, apiv.ErrorVO{})
		return
	}

	// session.Fields round-trips through patchVolumeRequest's own JSON tags (title,
	// description, notes, tags, properties, publisherIds, studioIds, credits, format) rather than
	// hand-unmarshaling each key - the two shapes are deliberately the same, since finalize
	// reuses the PATCH role-branch below instead of introducing a second code path.
	req, err := fieldsToPatchRequest(session.Fields)
	if err != nil {
		logging.Logger.Warn("finalizeVolumeSession: invalid session fields", "userId", userID, "volumeId", volumeID)
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_session", Message: err.Error()})
		return
	}

	// Check staged ids before anything is read or stored.
	if err := validateStagedIDs(sessionKey, session.StagedCoverAssetId, session.SampleAssetIds); err != nil {
		logging.Logger.Warn("finalizeVolumeSession: invalid staged asset", "userId", userID, "volumeId", volumeID, "error", err)
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_staged_asset", Message: err.Error()})
		return
	}

	if isEditor {
		logging.Logger.Info("finalizeVolumeSession: editor path", "userId", userID, "volumeId", volumeID)
		// Before any copy: a refused edit must not have overwritten the live images.
		if !checkPatchReferences(c, existing, req, "") {
			return
		}
		staged := newPromotion(volumeID, session.StagedCoverAssetId, session.SampleAssetIds)
		if code, err := staged.copy(c.Request.Context(), assetsClient, authz.Token(c)); err != nil {
			c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: code, Message: internalMessage(c, err)})
			return
		}
		if !claim.renew(c) {
			return
		}
		if staged.coverID != nil {
			req.CoverAssetId = staged.coverID
		}
		if staged.sampleIDs != nil {
			req.SampleAssetIds = &staged.sampleIDs
		}

		if !applyVolumePatch(c, existing, req, catalogmodels.VersionStateLive, store) {
			logging.Logger.Debug("finalizeVolumeSession: exit", "volumeId", volumeID, "outcome", "apply_failed")
			return
		}
		staged.deleteStaged(c.Request.Context(), assetsClient, authz.Token(c))
		if err := editSessions.Delete(c.Request.Context(), sessionKey, recordTypeVolume); err != nil {
			logging.Logger.Error("finalizeVolumeSession: session delete failed after apply", "userId", userID, "error", err)
			sentry.CaptureException(err)
		}
		logging.Logger.Info("finalizeVolumeSession: exit", "volumeId", volumeID, "outcome", "editor_applied")
		return
	}

	logging.Logger.Info("finalizeVolumeSession: submitter path", "userId", userID, "volumeId", volumeID)
	if done, submitted := finishedDraft(c, session.ReservationID, volumeID); done {
		if submitted {
			deleteSubmittedSession(c, editSessions, sessionKey)
		}
		return
	}

	digests, ok := checkStagedFiles(c, assetsClient, session.StagedCoverAssetId, session.SampleAssetIds)
	if !ok {
		return
	}

	// With gating on, submitVolume checks the cap around the write. Off keeps the earlier check.
	if os.Getenv(constants.SUBMISSION_GATING) != gatingOn && !underPendingCap(c, userID) {
		return
	}
	if !checkPatchReferences(c, existing, req, userID) {
		return
	}

	// The staged cover/samples ride along on the submitted version as StagedCoverAssetId/
	// StagedSampleAssetIds rather than being promoted now - see design.md's "Staged edit-session
	// assets ride on the submitted version as separate staged fields". existing's own
	// CoverAssetId/SampleAssetIds are left untouched (still the current live values) since
	// nothing has been promoted yet.
	updated := *existing
	if req.Title != nil {
		updated.Title = *req.Title
	}
	if req.Description != nil {
		updated.Description = *req.Description
	}
	if req.Notes != nil {
		updated.Notes = *req.Notes
	}
	if req.Tags != nil {
		tags := make([]modelcore.TagVO, len(*req.Tags))
		for i, name := range *req.Tags {
			tags[i] = modelcore.TagVO{Name: name}
		}
		updated.Tags = tags
	}
	applyLinks(&updated, req)
	updated.UpdatedBy = userID

	var stagedCoverAssetId *string
	if session.StagedCoverAssetId != "" {
		stagedCoverAssetId = &session.StagedCoverAssetId
	}

	var version *vo.VolumeVersionVO
	err = submitVolume(c, session.ReservationID, volumeID, func(ctx context.Context) (string, int, error) {
		var err error
		version, err = data.CreateSubmittedVolumeEdit(digests.context(ctx), volumeID, &updated, userID, stagedCoverAssetId,
			session.SampleAssetIds, submittedCredits(req))
		if err != nil || version == nil {
			return "", 0, err
		}
		return volumeID, version.Version, nil
	})
	if err != nil {
		logging.Logger.Error("finalizeVolumeSession: submitted version creation failed", "volumeId", volumeID, "userId", userID, "error", err)
		sentry.CaptureException(err)
		writeDataError(c, err, http.StatusInternalServerError, "propose_failed")
		return
	}
	if version == nil {
		logging.Logger.Debug("finalizeVolumeSession: exit", "volumeId", volumeID, "outcome", "not_found")
		c.JSON(http.StatusNotFound, apiv.ErrorVO{})
		return
	}

	deleteSubmittedSession(c, editSessions, sessionKey)

	logging.Logger.Info("finalizeVolumeSession: exit", "volumeId", volumeID, "userId", userID, "outcome", "submitted", "version", version.Version)
	c.JSON(http.StatusAccepted, submittedVersionResponse{
		Version: version.Version,
		State:   string(version.State),
		Message: "Change submitted for review",
	})
}

// deleteSubmittedSession removes a session whose changes are submitted; a failure is only logged.
func deleteSubmittedSession(c *gin.Context, editSessions *editsession.Store, sessionKey string) {
	if err := editSessions.Delete(c.Request.Context(), sessionKey, recordTypeVolume); err != nil {
		logging.Logger.Error("finalizeVolumeSession: session delete failed after submit", "error", err)
		sentry.CaptureException(err)
	}
}

// fieldsToPatchRequest decodes a session's Fields map into the same shape patchVolumeRequest
// binds from a PATCH body, via a JSON round-trip rather than per-key type assertions.
func fieldsToPatchRequest(fields map[string]any) (patchVolumeRequest, error) {
	raw, err := json.Marshal(fields)
	if err != nil {
		return patchVolumeRequest{}, fmt.Errorf("marshal session fields: %w", err)
	}
	var req patchVolumeRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return patchVolumeRequest{}, fmt.Errorf("unmarshal session fields: %w", err)
	}
	return req, nil
}

// underPendingCap is the cap check used while gating is off: pending volume submissions against
// the volume cap. It writes the response when it returns false.
func underPendingCap(c *gin.Context, userID string) bool {
	capValue, err := submissioncap.CapFor(c.Request.Context(), userID, submissioncap.Volume)
	if err != nil {
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "cap_lookup_failed", Message: internalMessage(c, err)})
		return false
	}
	pendingCount, err := data.CountSubmittedVolumeVersionsBySubmitter(c.Request.Context(), userID)
	if err != nil {
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "cap_lookup_failed", Message: internalMessage(c, err)})
		return false
	}
	if int(pendingCount) >= capValue {
		logging.Logger.Warn("finalizeVolumeSession: submission cap reached", "userId", userID, "pending", pendingCount, "cap", capValue)
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{
			Error:   "submission_cap_reached",
			Message: fmt.Sprintf("You have %d pending submissions, at your cap of %d - retract one before finalizing another", pendingCount, capValue),
		})
		return false
	}
	return true
}
