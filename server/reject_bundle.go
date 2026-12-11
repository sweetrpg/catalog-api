package server

import (
	"errors"
	"net/http"
	"os"
	"slices"

	"github.com/getsentry/sentry-go"
	"github.com/gin-contrib/cache/persistence"
	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-data.go/data"
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/common.go/logging"
)

// A volume rejection with entry decisions uses the bundle accept's claim and resume mechanism:
// claim, publish entries, return or remove the volume (the commit point), apply the entry
// rejections, release. The stored plan marks itself with a decision for the volume, whose value
// is the volume's mode and whose comment is the review note.

// keepEntry is the request's name for leaving an entry in review.
const keepEntry = "keep"

// rejectionOf returns the volume's part of a stored plan, or nil for an accept.
func rejectionOf(record catalogmodels.AcceptRecord) *catalogmodels.AcceptDecision {
	i := slices.IndexFunc(record.Decisions, func(d catalogmodels.AcceptDecision) bool { return d.EntryType == recordTypeVolume })
	if i < 0 {
		return nil
	}
	return &record.Decisions[i]
}

// handleRejectBundle runs or resumes a rejection with entry decisions, and reports whether the
// request was one.
func handleRejectBundle(c *gin.Context, store persistence.CacheStore, ref data.VersionRef, req rejectVersionRequest) bool {
	ctx := c.Request.Context()
	bundle, err := data.GetBundle(ctx, ref)
	if err != nil && !errors.Is(err, data.ErrNoBundle) {
		writeDataError(c, err, http.StatusInternalServerError, "query_failed")
		return true
	}
	if bundle != nil && rejectionOf(bundle.Record) == nil {
		writeDataError(c, data.ErrReviewInProgress, http.StatusConflict, "reject_failed")
		return true
	}
	submitted, err := data.GetVolumeVersion(ctx, ref.RecordID, ref.Version, internalReader)
	if err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "query_failed")
		return true
	}
	if bundle == nil {
		// Edits' entries are decided in a combined review.
		if submitted == nil || submitted.BaseVersion != nil || string(submitted.State) != stateSubmitted {
			if len(req.Decisions) > 0 {
				staleReview(c, "only a new volume awaiting review takes decisions")
				return true
			}
			return false
		}
		var handled bool
		if bundle, handled = startRejection(c, submitted, req); bundle == nil {
			return handled
		}
	}
	runRejection(c, store, submitted, bundle)
	return true
}

// startRejection validates and claims. A nil bundle with handled false means no entry needs a
// plan, so the volume is rejected alone.
func startRejection(c *gin.Context, submitted *vo.VolumeVersionVO, req rejectVersionRequest) (_ *data.Bundle, handled bool) {
	ctx := c.Request.Context()
	unpublished, err := blockedLinks(ctx, submitted, nil, removalVetoes{})
	if err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "query_failed")
		return nil, true
	}
	var open []linkedEntry
	for _, entry := range unpublished {
		_, state, err := entryKinds[entry.Type].first(ctx, entry.ID)
		if err != nil {
			writeDataError(c, err, http.StatusInternalServerError, "query_failed")
			return nil, true
		}
		if state == stateSubmitted || state == stateReturned {
			open = append(open, entry)
		}
	}
	mode, ok := rejectMode(c, req.Mode)
	if !ok {
		return nil, true
	}
	// With gating off, clients that send no decisions keep every entry.
	missing := ""
	if os.Getenv(constants.SUBMISSION_GATING) != gatingOn {
		missing = catalogmodels.AcceptDecisionLeaveOut
	}
	if len(req.Decisions) == 0 && (len(open) == 0 || missing != "") {
		return nil, false
	}
	decisions := slices.Clone(req.Decisions)
	for i := range decisions {
		switch decisions[i].Decision {
		case keepEntry:
			decisions[i].Decision = catalogmodels.AcceptDecisionLeaveOut
		case catalogmodels.AcceptDecisionLeaveOut:
			decisions[i].Decision = "" // an accept's choice, refused below
		}
	}
	record, claimed, ok := planDecisions(c, open, decisions, missing)
	if !ok {
		return nil, true
	}
	volumeDecision := catalogmodels.AcceptDecisionRejectRemove
	if mode == rejectReturn {
		volumeDecision = catalogmodels.AcceptDecisionRejectReturn
	}
	record.Decisions = append(record.Decisions, catalogmodels.AcceptDecision{
		EntryType: recordTypeVolume, EntryID: submitted.RecordID, Decision: volumeDecision, Comment: req.Note})
	bundle, ok := claimBundle(c, submitted, record, claimed)
	return bundle, !ok
}

// runRejection performs the stored plan. A failure leaves the claims, so rejecting again
// finishes the job.
func runRejection(c *gin.Context, store persistence.CacheStore, submitted *vo.VolumeVersionVO, bundle *data.Bundle) {
	if submitted == nil {
		c.JSON(http.StatusNotFound, apiv.ErrorVO{})
		return
	}
	id, version, reviewer := submitted.RecordID, submitted.Version, authz.Viewer(c)
	ctx := data.ContextWithClaim(c.Request.Context(), bundle.Token)
	plan := *rejectionOf(bundle.Record)
	entries := catalogmodels.AcceptRecord{Decisions: slices.DeleteFunc(slices.Clone(bundle.Record.Decisions),
		func(d catalogmodels.AcceptDecision) bool { return d.EntryType == recordTypeVolume })}
	step := func(name string, err error) bool {
		if err == nil {
			err = afterBundleStep(name)
		}
		if err != nil {
			logging.Logger.Error("runRejection: failed", "id", id, "step", name, "error", err)
			sentry.CaptureException(err)
			writeDataError(c, err, http.StatusInternalServerError, "reject_failed")
		}
		return err == nil
	}
	defer invalidatePublishedEntries(store, entries)
	if !step("claim", nil) || !step("publish_entries", publishEntries(ctx, entries, reviewer)) {
		return
	}
	var note *string
	if plan.Comment != "" {
		note = &plan.Comment
	}
	state := catalogmodels.VersionStateRejected
	if plan.Decision == catalogmodels.AcceptDecisionRejectReturn {
		state = catalogmodels.VersionStateReturned
	}
	var err error
	// A volume no longer submitted was already written by this plan.
	if string(submitted.State) == stateSubmitted {
		if state == catalogmodels.VersionStateReturned {
			err = data.ReturnSubmission(ctx, recordTypeVolume, id, version, reviewer, note)
		} else {
			err = data.RejectVolumeVersion(ctx, id, version, reviewer, note)
		}
	}
	if !step("reject_volume", err) || !step("reject_entries", rejectEntries(ctx, entries, reviewer)) {
		return
	}
	if !step("release", data.FinishBundle(ctx, data.VersionRef{RecordID: id, Version: version}, bundle.Token)) {
		return
	}
	c.JSON(http.StatusOK, reviewVersionResponse{Version: version, State: string(state)})
}
