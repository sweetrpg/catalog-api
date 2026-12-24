package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-api/submissioncap"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/common.go/logging"
)

const (
	defaultDraftTTLDays = 30
	// maxDraftTTLDays bounds the setting; a huge value would overflow time.Duration.
	maxDraftTTLDays = 3650
	// draftSubmitTimeout must stay well under the data layer's two minute claim lease.
	draftSubmitTimeout = 20 * time.Second
)

// draftTTL is how long an idle draft lasts: DRAFT_TTL_DAYS if a positive integer, else 30 days.
func draftTTL() time.Duration {
	days, err := strconv.Atoi(os.Getenv(constants.DRAFT_TTL_DAYS))
	if err != nil || days <= 0 || days > maxDraftTTLDays {
		days = defaultDraftTTLDays
	}
	return time.Duration(days) * 24 * time.Hour
}

// errDraftBusy means another request is submitting this draft, or already did.
var errDraftBusy = errors.New("this draft is being submitted or was already submitted")

type reserveDraftRequest struct {
	// RecordID is the volume being edited, or "new".
	RecordID string `json:"recordId" binding:"required"`
	// RevisesVersion is the caller's returned or pending version the draft revises; the draft
	// then shares that submission's slot.
	RevisesVersion int `json:"revisesVersion"`
}

type draftResponse struct {
	// Required is false when the caller needs no reservation to keep a draft.
	Required  bool       `json:"required"`
	ID        string     `json:"id,omitempty"`
	RecordID  string     `json:"recordId,omitempty"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	// CreatedAt is when the reservation was first made. Reserving again returns the same
	// reservation with the same createdAt, so a client can tell an earlier draft from a new one.
	CreatedAt *time.Time `json:"createdAt,omitempty"`
	// LastSavedAt is when a save last renewed the reservation. Only renewing sets it, never
	// creating or reserving again, so its absence means no save has happened.
	LastSavedAt *time.Time `json:"lastSavedAt,omitempty"`
}

func toDraftResponse(d *data.DraftReservation) draftResponse {
	return draftResponse{Required: true, ID: d.ID, RecordID: d.RecordID, ExpiresAt: &d.ExpiresAt,
		CreatedAt: reservationCreatedAt(d), LastSavedAt: reservationLastSavedAt(d)}
}

// reservationCreatedAt is nil for a reservation stored before createdAt existed. Stored times
// have millisecond precision; a reservation just inserted has more.
func reservationCreatedAt(d *data.DraftReservation) *time.Time {
	if d.CreatedAt.IsZero() {
		return nil
	}
	created := d.CreatedAt.Truncate(time.Millisecond)
	return &created
}

// reservationLastSavedAt is nil until a save has renewed the reservation.
func reservationLastSavedAt(d *data.DraftReservation) *time.Time {
	if d.LastSavedAt == nil {
		return nil
	}
	saved := d.LastSavedAt.Truncate(time.Millisecond)
	return &saved
}

func setupDraftHandlers(g *gin.Engine, writeRoles gin.HandlerFunc) {
	g.GET("/volume-drafts", writeRoles, listDrafts)
	g.POST("/volume-drafts", writeRoles, reserveDraft)
	g.PUT("/volume-drafts/:draftId/renew", writeRoles, renewDraft)
	g.DELETE("/volume-drafts/:draftId", writeRoles, releaseDraft)
}

// Reserve a slot for a volume draft.
//
//	@Summary		Reserve a volume draft slot
//	@Description	Required before a submitter's draft is saved. Reserving again for the same record renews it. editor/admin, and gating off, return required=false.
//	@Tags			volume-drafts
//	@Accept			json
//	@Produce		json
//	@Param			request	body		reserveDraftRequest	true	"Record to draft"
//	@Success		200		{object}	draftResponse
//	@Failure		400		{object}	apiv.ErrorVO
//	@Failure		404		{object}	apiv.ErrorVO
//	@Failure		409		{object}	apiv.ErrorVO
//	@Failure		500		{object}	apiv.ErrorVO
//	@Failure		503		{object}	apiv.ErrorVO
//	@Router			/volume-drafts [post]
func reserveDraft(c *gin.Context) {
	var req reserveDraftRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: err.Error()})
		return
	}
	pending, ok := createsPending(c)
	if !ok {
		return
	}
	if !pending {
		c.JSON(http.StatusOK, draftResponse{})
		return
	}
	ctx, userID := c.Request.Context(), authz.Viewer(c)
	request := data.DraftRequest{UserID: userID, EntityType: recordTypeVolume, RecordID: req.RecordID, TTL: draftTTL()}

	if req.RevisesVersion > 0 {
		version, err := data.GetVolumeVersion(ctx, req.RecordID, req.RevisesVersion, data.VersionReader{UserID: userID})
		if err != nil {
			writeDataError(c, err, http.StatusInternalServerError, "query_failed")
			return
		}
		if version == nil || version.SubmittedBy != userID {
			c.JSON(http.StatusNotFound, apiv.ErrorVO{})
			return
		}
		// A version stored before submission ids existed counts under its own id. The slot is
		// already held, so no limit applies, even to a user now over a lowered cap.
		request.SlotID = version.SubmissionID
		if request.SlotID == "" {
			request.SlotID = version.ID
		}
	} else {
		if req.RecordID != data.NewRecord {
			volume, err := data.GetVolume(ctx, req.RecordID)
			if err != nil {
				writeDataError(c, err, http.StatusInternalServerError, "query_failed")
				return
			}
			if volume == nil {
				c.JSON(http.StatusNotFound, apiv.ErrorVO{})
				return
			}
		}
		limit, err := submissioncap.CapFor(ctx, userID, submissioncap.Volume)
		if err != nil {
			writeDataError(c, fmt.Errorf("%w: %w", errCapLookup, err), http.StatusInternalServerError, "cap_lookup_failed")
			return
		}
		// The data layer reads a limit of 0 as unlimited.
		if limit <= 0 {
			writeDataError(c, data.ErrSlotLimit, http.StatusBadRequest, "submission_cap_reached")
			return
		}
		request.Limit = limit
	}

	draft, err := data.ReserveDraft(ctx, request)
	if err != nil {
		logging.Logger.Warn("reserveDraft: refused", "userId", userID, "recordId", req.RecordID, "error", err)
		writeDataError(c, err, http.StatusInternalServerError, "reserve_failed")
		return
	}
	c.JSON(http.StatusOK, toDraftResponse(draft))
}

type listedDraft struct {
	ID        string    `json:"id"`
	RecordID  string    `json:"recordId"`
	ExpiresAt time.Time `json:"expiresAt"`
	Expired   bool      `json:"expired"`
	// CreatedAt is absent for a reservation made before it was recorded.
	CreatedAt *time.Time `json:"createdAt,omitempty"`
	// LastSavedAt is absent until a save has renewed the reservation.
	LastSavedAt *time.Time `json:"lastSavedAt,omitempty"`
}

// List the caller's volume drafts.
//
//	@Summary		List own volume drafts
//	@Description	The caller's live draft and those that expired in the last 30 days, latest expiry first. Reading doesn't renew. Delete an expired one to dismiss it.
//	@Tags			volume-drafts
//	@Produce		json
//	@Success		200	{array}		listedDraft
//	@Failure		500	{object}	apiv.ErrorVO
//	@Router			/volume-drafts [get]
func listDrafts(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	drafts, err := data.ListUserDrafts(c.Request.Context(), recordTypeVolume, authz.Viewer(c))
	if err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "query_failed")
		return
	}
	// Mapped field by field: the reservation carries its claim token.
	out := make([]listedDraft, len(drafts))
	for i, d := range drafts {
		out[i] = listedDraft{ID: d.ID, RecordID: d.RecordID, ExpiresAt: d.ExpiresAt, Expired: !d.ExpiresAt.After(time.Now()),
			CreatedAt: reservationCreatedAt(&drafts[i]), LastSavedAt: reservationLastSavedAt(&drafts[i])}
	}
	c.JSON(http.StatusOK, out)
}

// Renew a volume draft slot.
//
//	@Summary		Renew a volume draft slot
//	@Description	Restarts the expiry and records the save as lastSavedAt; call on each save or upload. Reserving again never sets lastSavedAt.
//	@Tags			volume-drafts
//	@Produce		json
//	@Param			draftId	path		string	true	"Reservation ID"
//	@Success		200		{object}	draftResponse
//	@Failure		409		{object}	apiv.ErrorVO
//	@Failure		500		{object}	apiv.ErrorVO
//	@Router			/volume-drafts/{draftId}/renew [put]
func renewDraft(c *gin.Context) {
	draft, err := data.RenewDraft(c.Request.Context(), c.Param("draftId"), authz.Viewer(c), draftTTL())
	if err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "renew_failed")
		return
	}
	c.JSON(http.StatusOK, toDraftResponse(draft))
}

// Release a volume draft slot.
//
//	@Summary		Release a volume draft slot
//	@Description	Call after discarding a draft. Releasing one already gone succeeds.
//	@Tags			volume-drafts
//	@Param			draftId	path	string	true	"Reservation ID"
//	@Success		204
//	@Failure		500	{object}	apiv.ErrorVO
//	@Router			/volume-drafts/{draftId} [delete]
func releaseDraft(c *gin.Context) {
	if err := data.ReleaseDraft(c.Request.Context(), c.Param("draftId"), authz.Viewer(c)); err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "release_failed")
		return
	}
	c.Status(http.StatusNoContent)
}

// liveVolumeDraft returns the caller's live reservation for recordID, or nil if draftID names
// none, in which case the submission needs a free slot like any other.
func liveVolumeDraft(ctx context.Context, userID, draftID, recordID string) (*data.DraftReservation, error) {
	if draftID == "" || os.Getenv(constants.SUBMISSION_GATING) != gatingOn {
		return nil, nil
	}
	draft, err := data.GetLiveDraft(ctx, draftID, userID)
	if errors.Is(err, data.ErrDraftInvalid) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errCapLookup, err)
	}
	if draft.Type != recordTypeVolume || draft.RecordID != recordID {
		return nil, nil
	}
	return draft, nil
}

// submitVolume runs a submitter's volume submission in the slot of their draft reservation, or in
// a free slot without one. submit returns the record and version it created, or "" for none.
func submitVolume(c *gin.Context, draftID, recordID string, submit func(context.Context) (string, int, error)) error {
	ctx, userID := c.Request.Context(), authz.Viewer(c)
	draft, err := liveVolumeDraft(ctx, userID, draftID, recordID)
	if err != nil {
		return err
	}
	if draft == nil {
		return withSlot(c, recordTypeVolume, func() (string, int, error) { return submit(ctx) })
	}
	// A draft normally holds its slot already. One whose submission has since closed doesn't,
	// and the data layer still hands its slot out, so the count taken here decides.
	before, err := data.CountSlots(ctx, recordTypeVolume, userID)
	if err != nil {
		return fmt.Errorf("%w: %w", errCapLookup, err)
	}
	draftCtx, token, err := data.ContextForDraft(ctx, recordTypeVolume, userID, draft.ID)
	if errors.Is(err, data.ErrDraftInvalid) {
		return errDraftBusy
	}
	if err != nil {
		return err
	}
	draftCtx, cancel := context.WithTimeout(draftCtx, draftSubmitTimeout)
	defer cancel()

	created, version, err := submit(draftCtx)
	if err == nil && created != "" {
		err = refuseNewSlotOverCap(ctx, userID, created, version, before)
	}
	if err != nil || created == "" {
		if uerr := data.UnclaimDraft(context.WithoutCancel(ctx), draft.ID, userID, token); uerr != nil {
			sentry.CaptureException(uerr)
		}
		return err
	}
	releaseSubmittedDraft(ctx, draft.ID, userID)
	return nil
}

// refuseNewSlotOverCap withdraws a draft's submission if it added a slot and the user is now
// over their cap. A submission that took its draft's slot adds none, so it stands even for a user
// over a lowered cap.
func refuseNewSlotOverCap(ctx context.Context, userID, recordID string, version int, before int64) error {
	after, err := data.CountSlots(ctx, recordTypeVolume, userID)
	if err == nil && after <= before {
		return nil
	}
	var limit int
	if err == nil {
		limit, err = submissioncap.CapFor(ctx, userID, submissioncap.Volume)
	}
	switch {
	case err != nil:
		err = fmt.Errorf("%w: %w", errCapLookup, err)
	case after > int64(limit):
		err = fmt.Errorf("%s: %w", recordTypeVolume, data.ErrSlotLimit)
	default:
		return nil
	}
	if werr := data.WithdrawSubmission(context.WithoutCancel(ctx), recordTypeVolume, recordID, version, userID); werr != nil {
		sentry.CaptureException(werr)
	}
	return err
}

// releaseSubmittedDraft drops a reservation whose submission exists. A failure is only logged:
// the two share a slot ID, so they count once.
func releaseSubmittedDraft(ctx context.Context, draftID, userID string) {
	if err := data.ReleaseDraft(context.WithoutCancel(ctx), draftID, userID); err != nil {
		logging.Logger.Warn("draft release failed after submit", "draftId", draftID, "error", err)
		sentry.CaptureException(err)
	}
}

// finishedDraft answers a finalize whose draft already has an open submission. A crash between
// the submission and the release leaves the draft claimed; an unclaimed draft sharing a slot is
// revising that submission, so its edits aren't submitted yet and it and the session are kept. It reports whether it wrote a response.
func finishedDraft(c *gin.Context, draftID, recordID string) (done, submitted bool) {
	ctx, userID := c.Request.Context(), authz.Viewer(c)
	draft, err := liveVolumeDraft(ctx, userID, draftID, recordID)
	var versions []*vo.VolumeVersionVO
	if err == nil && draft != nil {
		versions, err = data.ListVolumeVersions(ctx, recordID, data.VersionReader{UserID: userID})
	}
	if err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "query_failed")
		return true, false
	}
	if draft == nil {
		return false, false
	}
	for _, v := range versions {
		if v.SubmittedBy != userID || (v.SubmissionID != draft.SlotID && v.ID != draft.SlotID) {
			continue
		}
		switch v.State {
		case "submitted":
			if draft.ClaimedAt == nil {
				c.JSON(http.StatusConflict, apiv.ErrorVO{Error: "submission_pending", Message: "This draft revises a submission still under review; pull it back before resubmitting"})
				return true, false
			}
			releaseSubmittedDraft(ctx, draft.ID, userID)
			c.JSON(http.StatusAccepted, submittedVersionResponse{Version: v.Version, State: string(v.State), Message: "Change submitted for review"})
			return true, true
		case "returned":
			c.JSON(http.StatusConflict, apiv.ErrorVO{Error: "resubmit_required", Message: "This draft revises a returned submission; resubmit it"})
			return true, false
		}
	}
	return false, false
}
