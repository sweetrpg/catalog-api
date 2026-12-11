package server

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/gin-contrib/cache/persistence"
	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/assets"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-api/editsession"
	"github.com/sweetrpg/catalog-data.go/data"
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/common.go/logging"
)

// acceptVersionRequest mirrors acceptProposalRequest for the version-based accept action.
type acceptVersionRequest struct {
	// Fields lists which changed field names to accept; the rest are left unaccepted. Nil (the
	// key omitted entirely) means accept every changed field.
	Fields *[]string `json:"fields"`
	// Vetoes are link changes to refuse: removals to keep, or additions to leave off.
	Vetoes removalVetoes `json:"vetoes"`
	// Decisions say what to do with each unpublished record the submission links to. They can't
	// be combined with fields or vetoes.
	Decisions []entryDecision `json:"decisions,omitempty"`
}

type rejectVersionRequest struct {
	Note string `json:"note"`
	// Mode is "return" (the submitter revises it) or "remove". Required while gating is on.
	Mode string `json:"mode"`
	// Decisions covers a new volume's unpublished entries: keep, publish, reject_return, or
	// reject_remove. Required while gating is on.
	Decisions []entryDecision `json:"decisions"`
}

type reviewVersionResponse struct {
	Version   int      `json:"version"`
	State     string   `json:"state"`
	Conflicts []string `json:"conflicts,omitempty"`
	// Kept lists the vetoed removals still on the published volume.
	Kept *removalVetoes `json:"kept,omitempty"`
	// MissingCredits are a new volume's credits that may not have saved; the volume is published.
	MissingCredits []creditRequest `json:"missingCredits,omitempty"`
	// CreditsIncomplete is set when saving credits failed, including a removal.
	CreditsIncomplete bool `json:"creditsIncomplete,omitempty"`
}

// versionParam parses the :version path parameter, writing a 400 response and returning ok=false
// if it isn't a positive integer.
func versionParam(c *gin.Context) (int, bool) {
	version, err := strconv.Atoi(c.Param("version"))
	if err != nil || version < 1 {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: "version must be a positive integer"})
		return 0, false
	}
	return version, true
}

// List a volume's version history.
//
//	@Summary		List a volume's versions
//	@Description	Every version for this volume, newest first.
//	@Tags			volumes
//	@Produce		json
//	@Param			id	path		string	true	"Volume ID"
//	@Success		200	{array}		vo.VolumeVersionVO
//	@Failure		500	{object}	apiv.ErrorVO
//	@Router			/volumes/{id}/versions [get]
func listVolumeVersions(c *gin.Context) {
	id := c.Param("id")
	logging.Logger.Debug("listVolumeVersions: enter", "id", id)

	versions, err := data.ListVolumeVersions(c.Request.Context(), id, versionReader(c))
	if err != nil {
		logging.Logger.Error("listVolumeVersions: query failed", "id", id, "error", err)
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "query_failed", Message: internalMessage(c, err)})
		return
	}
	logging.Logger.Debug("listVolumeVersions: exit", "id", id, "count", len(versions))

	c.JSON(http.StatusOK, versions)
}

// Get one version of a volume.
//
//	@Summary		Get a volume version
//	@Description	One version's full field snapshot, regardless of whether it's current.
//	@Tags			volumes
//	@Produce		json
//	@Param			id		path		string	true	"Volume ID"
//	@Param			version	path		int		true	"Version number"
//	@Success		200		{object}	vo.VolumeVersionVO
//	@Failure		400		{object}	apiv.ErrorVO
//	@Failure		404		{object}	apiv.ErrorVO
//	@Failure		500		{object}	apiv.ErrorVO
//	@Router			/volumes/{id}/versions/{version} [get]
func getVolumeVersion(c *gin.Context) {
	id := c.Param("id")
	version, ok := versionParam(c)
	if !ok {
		return
	}
	logging.Logger.Debug("getVolumeVersion: enter", "id", id, "version", version)

	result, err := data.GetVolumeVersion(c.Request.Context(), id, version, versionReader(c))
	if err != nil {
		logging.Logger.Error("getVolumeVersion: query failed", "id", id, "version", version, "error", err)
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "query_failed", Message: internalMessage(c, err)})
		return
	}
	if result == nil {
		logging.Logger.Debug("getVolumeVersion: exit", "id", id, "outcome", "not_found")
		c.JSON(http.StatusNotFound, apiv.ErrorVO{})
		return
	}
	logging.Logger.Debug("getVolumeVersion: exit", "id", id, "version", version, "outcome", "ok")

	c.JSON(http.StatusOK, result)
}

// Accept a submitted version, in full or in part.
//
//	@Summary		Accept a submitted volume version
//	@Description	editor/admin only. Omit "fields" to accept every changed field.
//	@Tags			volumes
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string					true	"Volume ID"
//	@Param			version	path		int						true	"Submitted version number"
//	@Param			request	body		acceptVersionRequest	false	"Fields to accept"
//	@Success		200		{object}	reviewVersionResponse
//	@Failure		400		{object}	apiv.ErrorVO
//	@Failure		404		{object}	apiv.ErrorVO
//	@Failure		409		{object}	apiv.ErrorVO
//	@Failure		500		{object}	apiv.ErrorVO
//	@Router			/volumes/{id}/versions/{version}/accept [post]
func acceptVolumeVersion(c *gin.Context, assetsClient *assets.Client, store persistence.CacheStore) {
	id := c.Param("id")
	version, ok := versionParam(c)
	if !ok {
		return
	}
	logging.Logger.Debug("acceptVolumeVersion: enter", "id", id, "version", version)

	var req acceptVersionRequest
	if err := c.ShouldBindJSON(&req); err != nil && err.Error() != "EOF" {
		logging.Logger.Debug("acceptVolumeVersion: exit", "id", id, "outcome", "bad_request")
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: err.Error()})
		return
	}

	var selectedFields []string
	if req.Fields != nil {
		selectedFields = *req.Fields
	}

	// Held from the first check to the last write: copying overwrites the live images.
	claim, ok := claimVolume(c, id)
	if !ok {
		return
	}
	defer claim.release(c)

	submitted, err := data.GetVolumeVersion(c.Request.Context(), id, version, internalReader)
	if err != nil {
		logging.Logger.Error("acceptVolumeVersion: version lookup failed", "id", id, "version", version, "error", err)
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "query_failed", Message: internalMessage(c, err)})
		return
	}
	if submitted == nil {
		logging.Logger.Debug("acceptVolumeVersion: exit", "id", id, "outcome", "not_found")
		c.JSON(http.StatusNotFound, apiv.ErrorVO{})
		return
	}

	if handleBundle(c, assetsClient, store, claim, submitted, req) {
		return
	}

	// Checked before any file is copied: copying overwrites the live images.
	if string(submitted.State) != string(catalogmodels.VersionStateSubmitted) {
		logging.Logger.Warn("acceptVolumeVersion: not pending", "id", id, "version", version, "state", submitted.State)
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "accept_failed", Message: "version is not awaiting review"})
		return
	}

	if err := req.Vetoes.check(submitted); err != nil {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_veto", Message: err.Error()})
		return
	}

	// Also before any copy: a published volume never references an unpublished record.
	if !checkAcceptLinks(c, submitted, req.Fields, req.Vetoes) {
		return
	}

	staged, err := copyStaged(c, assetsClient, submitted, selectedFields)
	if err != nil {
		return
	}
	if !claim.renew(c) {
		return
	}

	creditsChanged, err := editChangesCredits(c.Request.Context(), submitted)
	if err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "query_failed")
		return
	}
	accepted, conflicts, err := acceptWithVetoes(c.Request.Context(), id, version, submitted.BaseVersion != nil, selectedFields, authz.Viewer(c), staged, req.Vetoes)
	if err != nil {
		logging.Logger.Error("acceptVolumeVersion: accept failed", "id", id, "version", version, "error", err)
		sentry.CaptureException(err)
		// Copies are left in place even on ErrConcurrentAccept: live ids are shared, and the
		// winner may not have moved the pointer yet, so any delete could lose its image.
		writeDataError(c, err, http.StatusBadRequest, "accept_failed")
		return
	}
	staged.deleteStaged(c.Request.Context(), assetsClient, authz.Token(c))
	// Held credits become contributions only now.
	missing, creditsErr := acceptedCredits(c, store, submitted, accepted, creditsChanged, selectedFields)

	publishAcceptedVolume(c, id, accepted.Version, submitted.BaseVersion)

	logging.Logger.Info("acceptVolumeVersion: exit", "id", id, "version", version, "outcome", "ok", "conflicts", len(conflicts))
	c.JSON(http.StatusOK, reviewVersionResponse{
		Version:           accepted.Version,
		State:             string(accepted.State),
		Conflicts:         conflicts,
		Kept:              req.Vetoes.kept(accepted),
		MissingCredits:    missing,
		CreditsIncomplete: creditsErr != nil,
	})
}

// copyStaged copies the staged files an accept will apply to their live ids. Staged edit-session
// assets ride with the submission as a whole, and an unselected or conflicted image must not
// overwrite the live file. It writes the response when it returns an error.
func copyStaged(c *gin.Context, assetsClient *assets.Client, submitted *vo.VolumeVersionVO, fields []string) (promotion, error) {
	id := submitted.RecordID
	var coverID string
	if submitted.StagedCoverAssetId != nil {
		coverID = *submitted.StagedCoverAssetId
	}
	applyCover, applySamples, err := data.StagedImagesToApply(c.Request.Context(), id, submitted.Version, fields)
	if err != nil {
		logging.Logger.Error("copyStaged: staged image check failed", "id", id, "version", submitted.Version, "error", err)
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "query_failed", Message: internalMessage(c, err)})
		return promotion{}, err
	}
	sampleIDs := submitted.StagedSampleAssetIds
	if !applyCover {
		coverID = ""
	}
	if !applySamples {
		sampleIDs = nil
	}
	staged := newPromotion(id, coverID, sampleIDs)
	staged.expect(submitted)
	if code, err := staged.copy(c.Request.Context(), assetsClient, authz.Token(c)); err != nil {
		if errors.Is(err, errStagedChanged) {
			writeDataError(c, err, http.StatusConflict, code)
		} else {
			c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: code, Message: internalMessage(c, err)})
		}
		return promotion{}, err
	}
	return staged, nil
}

func publishAcceptedVolume(c *gin.Context, id string, version int, base *int) {
	if volumeEventPublisher == nil {
		return
	}
	result, err := data.GetVolume(c.Request.Context(), id)
	if err != nil || result == nil {
		return
	}
	publish := volumeEventPublisher.PublishEntityUpdated
	if publishAction(base) == "created" {
		publish = volumeEventPublisher.PublishEntityCreated
	}
	publish(c.Request.Context(), "volume", id, version, map[string]interface{}{"title": result.Title})
}

// Reject a submitted version in full.
//
//	@Summary		Reject a submitted volume version
//	@Description	editor/admin only.
//	@Tags			volumes
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string					true	"Volume ID"
//	@Param			version	path		int						true	"Submitted version number"
//	@Param			request	body		rejectVersionRequest	false	"Optional review note"
//	@Success		200		{object}	reviewVersionResponse
//	@Failure		400		{object}	apiv.ErrorVO
//	@Failure		404		{object}	apiv.ErrorVO
//	@Failure		500		{object}	apiv.ErrorVO
//	@Router			/volumes/{id}/versions/{version}/reject [post]
func rejectVolumeVersion(c *gin.Context, store persistence.CacheStore) {
	id := c.Param("id")
	version, ok := versionParam(c)
	if !ok {
		return
	}
	logging.Logger.Debug("rejectVolumeVersion: enter", "id", id, "version", version)

	var req rejectVersionRequest
	if err := c.ShouldBindJSON(&req); err != nil && err.Error() != "EOF" {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: err.Error()})
		return
	}

	claim, ok := claimVolume(c, id)
	if !ok {
		return
	}
	defer claim.release(c)
	if handleRejectBundle(c, store, data.VersionRef{RecordID: id, Version: version}, req) {
		return
	}

	var note *string
	if req.Note != "" {
		note = &req.Note
	}

	mode, ok := rejectMode(c, req.Mode)
	if !ok {
		return
	}
	state, err := applyRejection(c.Request.Context(), mode, recordTypeVolume, id, version, authz.Viewer(c), note, func() error {
		return data.RejectVolumeVersion(c.Request.Context(), id, version, authz.Viewer(c), note)
	})
	if err != nil {
		logging.Logger.Error("rejectVolumeVersion: reject failed", "id", id, "version", version, "error", err)
		sentry.CaptureException(err)
		writeDataError(c, err, http.StatusBadRequest, "reject_failed")
		return
	}

	logging.Logger.Info("rejectVolumeVersion: exit", "id", id, "version", version, "outcome", "ok")
	c.JSON(http.StatusOK, reviewVersionResponse{Version: version, State: string(state)})
}

// Retract a pending or returned submitted version.
//
//	@Summary		Retract a submitted volume version
//	@Description	submitter only, and only their own submissions.
//	@Tags			volumes
//	@Produce		json
//	@Param			id		path		string	true	"Volume ID"
//	@Param			version	path		int		true	"Submitted version number"
//	@Success		200		{object}	reviewVersionResponse
//	@Failure		400		{object}	apiv.ErrorVO
//	@Failure		404		{object}	apiv.ErrorVO
//	@Failure		500		{object}	apiv.ErrorVO
//	@Router			/volumes/{id}/versions/{version}/retract [post]
func retractVolumeVersion(c *gin.Context) {
	withdrawSubmission(c, recordTypeVolume)
}

// pullBackVersionResponse is the response for a successful pull-back.
type pullBackVersionResponse struct {
	RecordID string `json:"recordId"`
	Status   string `json:"status"`
}

// Pull a pending submitted version back into a fresh edit session, retracting it in the process.
//
//	@Summary		Pull a submitted volume version back into an edit session
//	@Description	submitter only, and only their own submissions. Fails with 409 if the caller already has an in-flight session for this record type.
//	@Tags			volumes
//	@Produce		json
//	@Param			id		path		string	true	"Volume ID"
//	@Param			version	path		int		true	"Submitted version number"
//	@Success		200		{object}	pullBackVersionResponse
//	@Failure		400		{object}	apiv.ErrorVO
//	@Failure		404		{object}	apiv.ErrorVO
//	@Failure		409		{object}	apiv.ErrorVO
//	@Failure		500		{object}	apiv.ErrorVO
//	@Router			/volumes/{id}/versions/{version}/pull-back [post]
func pullBackVolumeVersion(c *gin.Context, editSessions *editsession.Store) {
	id := c.Param("id")
	version, ok := versionParam(c)
	if !ok {
		return
	}
	userID := authz.Viewer(c)
	// The shared edit-session store is keyed by the raw IdP subject (catalog-web, the writer,
	// has no canonical users._id). Session reads/writes here use that key; authz.Viewer stays
	// the acting user for the retract below.
	sessionKey := authz.Subject(c)
	logging.Logger.Debug("pullBackVolumeVersion: enter", "id", id, "version", version, "userId", userID)

	submitted, err := data.GetVolumeVersion(c.Request.Context(), id, version, roleReader(c))
	if err != nil {
		logging.Logger.Error("pullBackVolumeVersion: version lookup failed", "id", id, "version", version, "error", err)
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "query_failed", Message: internalMessage(c, err)})
		return
	}
	if submitted == nil {
		logging.Logger.Debug("pullBackVolumeVersion: exit", "id", id, "outcome", "not_found")
		c.JSON(http.StatusNotFound, apiv.ErrorVO{})
		return
	}
	// Ownership comes before state: anyone else falls through to the data layer's 404.
	if submitted.SubmittedBy == userID && string(submitted.State) != stateSubmitted {
		writeNotSubmitted(c)
		return
	}

	existingSession, err := editSessions.Get(c.Request.Context(), sessionKey, recordTypeVolume)
	if err != nil {
		logging.Logger.Error("pullBackVolumeVersion: session lookup failed", "userId", userID, "error", err)
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "session_lookup_failed", Message: internalMessage(c, err)})
		return
	}
	if existingSession != nil {
		logging.Logger.Warn("pullBackVolumeVersion: session already exists", "userId", userID)
		c.JSON(http.StatusConflict, apiv.ErrorVO{
			Error:   "session_exists",
			Message: "You already have an in-flight edit session for this record type - finish or discard it before pulling back a submission",
		})
		return
	}

	var stagedCoverAssetId string
	if submitted.StagedCoverAssetId != nil {
		stagedCoverAssetId = *submitted.StagedCoverAssetId
	}
	links, err := data.VolumeVersionLinks(c.Request.Context(), id, version)
	if err != nil || links == nil {
		writeDataError(c, errors.Join(err, data.ErrVersionNotFound), http.StatusInternalServerError, "query_failed")
		return
	}
	now := time.Now()
	session := editsession.Session{
		RecordID:           submitted.RecordID,
		Fields:             pullBackFields(submitted, links),
		StagedCoverAssetId: stagedCoverAssetId,
		SampleAssetIds:     submitted.StagedSampleAssetIds,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	reservationID, ok := reservePullBack(c, submitted)
	if !ok {
		return
	}
	session.ReservationID = reservationID
	if err := editSessions.Set(c.Request.Context(), sessionKey, recordTypeVolume, session); err != nil {
		releasePullBack(c, reservationID)
		logging.Logger.Error("pullBackVolumeVersion: session create failed", "userId", userID, "error", err)
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "session_create_failed", Message: internalMessage(c, err)})
		return
	}

	state, err := takeOutOfReview(c, id, version, reservationID)
	if err != nil {
		// A concurrent pull-back that won shares the session and reservation: leave both.
		if !errors.Is(err, data.ErrVersionNotFound) && takenBack(c, id, version) {
			writeNotSubmitted(c)
			return
		}
		releasePullBack(c, reservationID)
		// Compensate: the session was created but the source version couldn't be retracted -
		// "creates the session and retracts the source, or does neither", same pattern as
		// pullBackVolumeProposedChange. Roll the session back out rather than leaving one
		// without the other.
		if delErr := editSessions.Delete(c.Request.Context(), sessionKey, recordTypeVolume); delErr != nil {
			sentry.CaptureException(delErr)
		}
		if errors.Is(err, data.ErrVersionNotFound) {
			logging.Logger.Debug("pullBackVolumeVersion: exit", "id", id, "outcome", "not_found")
			c.JSON(http.StatusNotFound, apiv.ErrorVO{})
			return
		}
		logging.Logger.Error("pullBackVolumeVersion: retract failed after session creation, session rolled back", "id", id, "version", version, "userId", userID, "error", err)
		sentry.CaptureException(err)
		writeDataError(c, err, http.StatusInternalServerError, "pull_back_failed")
		return
	}

	logging.Logger.Info("pullBackVolumeVersion: exit", "id", id, "version", version, "userId", userID, "outcome", "ok")
	c.JSON(http.StatusOK, pullBackVersionResponse{RecordID: id, Status: state})
}

// reservePullBack holds the revision draft in the submission's own slot. Only a submitter with
// gating on needs one. It writes the response when ok is false.
func reservePullBack(c *gin.Context, submitted *vo.VolumeVersionVO) (reservationID string, ok bool) {
	if os.Getenv(constants.SUBMISSION_GATING) != gatingOn || isReviewer(authz.Roles(c)) {
		return "", true
	}
	slot := submitted.SubmissionID
	if slot == "" {
		slot = submitted.ID
	}
	draft, err := data.ReserveDraft(c.Request.Context(), data.DraftRequest{UserID: authz.Viewer(c),
		EntityType: recordTypeVolume, RecordID: submitted.RecordID, SlotID: slot, TTL: draftTTL()})
	if err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "pull_back_failed")
		return "", false
	}
	// The user's existing draft of this record is reused, whatever slot it holds. It isn't ours
	// to release.
	if draft.SlotID != slot {
		writeDataError(c, data.ErrDraftInvalid, http.StatusConflict, "pull_back_failed")
		return "", false
	}
	return draft.ID, true
}

func writeNotSubmitted(c *gin.Context) {
	c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "wrong_state", Message: "only a submitted version can be pulled back"})
}

func takenBack(c *gin.Context, id string, version int) bool {
	now, err := data.GetVolumeVersion(context.WithoutCancel(c.Request.Context()), id, version, roleReader(c))
	if err != nil || now == nil {
		return false
	}
	state := string(now.State)
	return state == stateReturned || state == string(catalogmodels.VersionStateWithdrawn)
}

func releasePullBack(c *gin.Context, reservationID string) {
	if reservationID == "" {
		return
	}
	if err := data.ReleaseDraft(context.WithoutCancel(c.Request.Context()), reservationID, authz.Viewer(c)); err != nil {
		logging.Logger.Warn("pull-back: draft release failed", "draftId", reservationID, "error", err)
		sentry.CaptureException(err)
	}
}

// takeOutOfReview returns the submission, keeping its slot. With gating off it withdraws, as
// before returned versions existed.
func takeOutOfReview(c *gin.Context, id string, version int, reservationID string) (string, error) {
	ctx, userID := c.Request.Context(), authz.Viewer(c)
	if os.Getenv(constants.SUBMISSION_GATING) != gatingOn {
		retracted, err := data.RetractVolumeVersion(ctx, id, version, userID)
		if err != nil {
			return "", err
		}
		return string(retracted.State), nil
	}
	if reservationID == "" {
		return stateReturned, data.PullBackSubmission(ctx, recordTypeVolume, id, version, userID)
	}
	return stateReturned, data.PullBackSubmissionWithDraft(ctx, recordTypeVolume, id, version, userID, reservationID)
}

// Roll a volume back (or forward) to an arbitrary existing version.
//
//	@Summary		Set a volume's current version
//	@Description	admin only. Marks the given version live and archives whichever version was previously current.
//	@Tags			volumes
//	@Produce		json
//	@Param			id		path		string	true	"Volume ID"
//	@Param			version	path		int		true	"Version number to make current"
//	@Success		200		{object}	vo.VolumeVersionVO
//	@Failure		400		{object}	apiv.ErrorVO
//	@Failure		404		{object}	apiv.ErrorVO
//	@Failure		500		{object}	apiv.ErrorVO
//	@Router			/volumes/{id}/versions/{version}/current [post]
func setCurrentVolumeVersion(c *gin.Context) {
	id := c.Param("id")
	version, ok := versionParam(c)
	if !ok {
		return
	}
	logging.Logger.Debug("setCurrentVolumeVersion: enter", "id", id, "version", version)

	result, err := data.SetCurrentVolumeVersion(c.Request.Context(), id, version, authz.Viewer(c))
	if err != nil {
		logging.Logger.Error("setCurrentVolumeVersion: rollback failed", "id", id, "version", version, "error", err)
		sentry.CaptureException(err)
		writeDataError(c, err, http.StatusBadRequest, "rollback_failed")
		return
	}
	if result == nil {
		logging.Logger.Debug("setCurrentVolumeVersion: exit", "id", id, "outcome", "not_found")
		c.JSON(http.StatusNotFound, apiv.ErrorVO{})
		return
	}
	publishCurrentVolume(c, id)
	logging.Logger.Info("setCurrentVolumeVersion: exit", "id", id, "version", version, "outcome", "ok")

	c.JSON(http.StatusOK, result)
}
