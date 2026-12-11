package server

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/getsentry/sentry-go"
	"github.com/gin-contrib/cache/persistence"
	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/assets"
	"github.com/sweetrpg/catalog-data.go/data"
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/common.go/logging"
)

// A bundle accept publishes a volume submission together with decisions on the unpublished records
// it links to. It is a resumable sequence: claim, copy files, publish entries, publish the volume
// (the commit point), apply rejections, create contributions, release. Every step is safe to
// repeat, and accepting again resumes the stored decisions.

// entryDecision is the reviewer's choice for one unpublished linked record.
type entryDecision struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	// Decision is publish, leave_out, reject_return, or reject_remove.
	Decision string `json:"decision"`
	Comment  string `json:"comment,omitempty"`
}

// afterBundleStep lets tests stop an accept after a named step. Such tests must not run parallel.
var afterBundleStep = func(string) error { return nil }

// handleBundle runs or resumes a bundle accept, and reports whether the request was one.
func handleBundle(c *gin.Context, assetsClient *assets.Client, store persistence.CacheStore, claim volumeClaim,
	submitted *vo.VolumeVersionVO, req acceptVersionRequest) bool {
	ref := data.VersionRef{RecordID: submitted.RecordID, Version: submitted.Version}
	bundle, err := data.GetBundle(c.Request.Context(), ref)
	if err != nil && !errors.Is(err, data.ErrNoBundle) {
		writeDataError(c, err, http.StatusInternalServerError, "query_failed")
		return true
	}
	if bundle != nil && rejectionOf(bundle.Record) != nil {
		writeDataError(c, data.ErrReviewInProgress, http.StatusConflict, "accept_failed")
		return true
	}
	if bundle == nil {
		if len(req.Decisions) == 0 {
			return false
		}
		var ok bool
		if bundle, ok = startBundle(c, submitted, req); !ok {
			return true
		}
	}
	runBundle(c, assetsClient, store, claim, submitted, bundle)
	return true
}

// startBundle validates the decisions, then claims everything they change. It writes the response
// when ok is false.
func startBundle(c *gin.Context, submitted *vo.VolumeVersionVO, req acceptVersionRequest) (*data.Bundle, bool) {
	ctx := c.Request.Context()
	if req.Fields != nil || !req.Vetoes.empty() {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: "decisions can't be combined with fields or vetoes"})
		return nil, false
	}
	if string(submitted.State) != stateSubmitted {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "accept_failed", Message: "version is not awaiting review"})
		return nil, false
	}
	required, err := blockedLinks(ctx, submitted, nil, removalVetoes{})
	if err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "query_failed")
		return nil, false
	}
	record, claimed, ok := planDecisions(c, required, req.Decisions, "")
	if !ok {
		return nil, false
	}
	return claimBundle(c, submitted, record, claimed)
}

// planDecisions matches the request against the entries that need a decision and returns what to
// store and claim. An entry without one gets missing, or is refused when missing is empty. It
// writes the response when ok is false.
func planDecisions(c *gin.Context, entries []linkedEntry, decisions []entryDecision, missing string) (
	record catalogmodels.AcceptRecord, claimed []data.EntryRef, ok bool) {
	ctx := c.Request.Context()
	used := 0
	for _, entry := range entries {
		d := entryDecision{Type: entry.Type, ID: entry.ID, Decision: missing}
		if i := slices.IndexFunc(decisions, func(d entryDecision) bool { return d.Type == entry.Type && d.ID == entry.ID }); i >= 0 {
			d, used = decisions[i], used+1
		} else if missing == "" {
			c.JSON(http.StatusConflict, apiv.ErrorVO{Error: "decisions_required", Message: "no decision for " + entry.Type + " " + entry.ID})
			return record, nil, false
		}
		version, state, err := entryKinds[entry.Type].first(ctx, entry.ID)
		if err != nil {
			writeDataError(c, err, http.StatusInternalServerError, "query_failed")
			return record, nil, false
		}
		if !decisionFits(d.Decision, state) {
			staleReview(c, d.Decision+" no longer fits "+entry.Type+" "+entry.ID)
			return record, nil, false
		}
		if d.Decision == catalogmodels.AcceptDecisionRejectReturn {
			if _, ok := rejectMode(c, rejectReturn); !ok {
				return record, nil, false
			}
		}
		if d.Decision != catalogmodels.AcceptDecisionLeaveOut {
			claimed = append(claimed, data.EntryRef{EntityType: entry.Type, VersionRef: data.VersionRef{RecordID: entry.ID, Version: version}})
		}
		record.Decisions = append(record.Decisions, catalogmodels.AcceptDecision{
			EntryType: d.Type, EntryID: d.ID, Decision: d.Decision, Comment: d.Comment})
	}
	if used != len(decisions) {
		staleReview(c, "a decision names a record that needs none")
		return record, nil, false
	}
	return record, claimed, true
}

func claimBundle(c *gin.Context, submitted *vo.VolumeVersionVO, record catalogmodels.AcceptRecord, claimed []data.EntryRef) (*data.Bundle, bool) {
	ref := data.VersionRef{RecordID: submitted.RecordID, Version: submitted.Version}
	token, err := data.StartBundle(c.Request.Context(), ref, claimed, record, authz.Viewer(c))
	if err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "accept_failed")
		return nil, false
	}
	return &data.Bundle{Token: token, Record: record}, true
}

func staleReview(c *gin.Context, message string) {
	c.JSON(http.StatusConflict, apiv.ErrorVO{Error: "stale_review", Message: message})
}

// decisionFits reports whether a decision applies to an entry whose first submission is in state.
// A returned entry can also be removed; anything else not open for review can only be left out.
func decisionFits(decision, state string) bool {
	switch decision {
	case catalogmodels.AcceptDecisionLeaveOut:
		return true
	case catalogmodels.AcceptDecisionPublish, catalogmodels.AcceptDecisionRejectReturn:
		return state == stateSubmitted
	case catalogmodels.AcceptDecisionRejectRemove:
		return state == stateSubmitted || state == stateReturned
	}
	return false
}

// bundleVetoes leaves off the volume every entry that isn't being published.
func bundleVetoes(record catalogmodels.AcceptRecord) removalVetoes {
	var v removalVetoes
	lists := map[string]*[]string{"publisher": &v.AddedPublisherIDs, "studio": &v.AddedStudioIDs,
		"license": &v.AddedLicenseIDs, "person": &v.AddedPersonIDs}
	for _, d := range record.Decisions {
		if d.Decision != catalogmodels.AcceptDecisionPublish {
			*lists[d.EntryType] = append(*lists[d.EntryType], d.EntryID)
		}
	}
	return v
}

// runBundle performs the stored decisions. A failure leaves the claims, so accepting again
// finishes the job.
func runBundle(c *gin.Context, assetsClient *assets.Client, store persistence.CacheStore, claim volumeClaim,
	submitted *vo.VolumeVersionVO, bundle *data.Bundle) {
	id, reviewer := submitted.RecordID, authz.Viewer(c)
	ctx := data.ContextWithClaim(c.Request.Context(), bundle.Token)
	fail := func(step string, err error) {
		logging.Logger.Error("runBundle: failed", "id", id, "step", step, "error", err)
		sentry.CaptureException(err)
		writeDataError(c, err, http.StatusInternalServerError, "accept_failed")
	}
	step := func(name string, err error) bool {
		if err == nil {
			err = afterBundleStep(name)
		}
		if err != nil {
			fail(name, err)
		}
		return err == nil
	}
	// Deferred: a later step failing doesn't unpublish the entries.
	defer invalidatePublishedEntries(store, bundle.Record)
	if !step("claim", nil) {
		return
	}
	staged, err := bundleStaged(c, assetsClient, submitted)
	if errors.Is(err, errStagedChanged) {
		// Retrying can't succeed, and a kept plan blocks rejecting or pulling back.
		ref := data.VersionRef{RecordID: id, Version: submitted.Version}
		if cancelErr := data.CancelBundle(context.WithoutCancel(ctx), ref, bundle.Token); cancelErr != nil {
			logging.Logger.Error("runBundle: cancel after a changed staged file failed", "id", id, "error", cancelErr)
			sentry.CaptureException(cancelErr)
		}
	}
	if err != nil || !claim.renew(c) {
		return
	}
	if !step("copy", nil) || !step("publish_entries", publishEntries(ctx, bundle.Record, reviewer)) {
		return
	}
	creditsChanged, err := editChangesCredits(ctx, submitted)
	if err != nil {
		fail("publish_volume", err)
		return
	}
	// The data layer finishes an accept this bundle started and didn't complete.
	accepted, conflicts, err := acceptWithVetoes(ctx, id, submitted.Version, submitted.BaseVersion != nil, nil, reviewer, staged, bundleVetoes(bundle.Record))
	if errors.Is(err, data.ErrNoChangesAccepted) {
		// Retrying can't succeed, so free the claims for a rejection or new decisions.
		ref := data.VersionRef{RecordID: id, Version: submitted.Version}
		err = errors.Join(err, data.CancelBundle(context.WithoutCancel(ctx), ref, bundle.Token))
	}
	if !step("publish_volume", err) || !step("reject_entries", rejectEntries(ctx, bundle.Record, reviewer)) {
		return
	}
	missing, creditsErr := acceptedCredits(c, store, submitted, accepted, creditsChanged, nil)
	// A resume copies the staged files again, so they go only once the bundle is finished. With
	// credits missing they stay for that resume; assets-web's reclaim job removes leftovers.
	if creditsErr == nil {
		ref := data.VersionRef{RecordID: id, Version: submitted.Version}
		if !step("release", nil) || !step("finish", data.FinishBundle(ctx, ref, bundle.Token)) {
			return
		}
		staged.deleteStaged(ctx, assetsClient, authz.Token(c))
	}
	publishAcceptedVolume(c, id, accepted.Version, submitted.BaseVersion)
	c.JSON(http.StatusOK, reviewVersionResponse{
		Version: accepted.Version, State: string(accepted.State), Conflicts: conflicts, MissingCredits: missing,
		CreditsIncomplete: creditsErr != nil})
}

// bundleStaged copies the submission's staged files to their live ids. A resume after publication
// doesn't copy again, as a staged file may have been uploaded anew since the review.
func bundleStaged(c *gin.Context, assetsClient *assets.Client, submitted *vo.VolumeVersionVO) (promotion, error) {
	if string(submitted.State) == stateSubmitted {
		return copyStaged(c, assetsClient, submitted, nil)
	}
	var cover string
	if submitted.StagedCoverAssetId != nil {
		cover = *submitted.StagedCoverAssetId
	}
	return newPromotion(submitted.RecordID, cover, submitted.StagedSampleAssetIds), nil
}

func publishEntries(ctx context.Context, record catalogmodels.AcceptRecord, reviewer string) error {
	for _, d := range record.Decisions {
		if d.Decision != catalogmodels.AcceptDecisionPublish {
			continue
		}
		found, _, err := linkKinds[d.EntryType].published(ctx, d.EntryID)
		if err != nil {
			return err
		}
		if found {
			continue // already applied
		}
		kind := entryKinds[d.EntryType]
		version, _, err := kind.first(ctx, d.EntryID)
		if err != nil {
			return err
		}
		if err := kind.publish(ctx, d.EntryID, version, reviewer); err != nil {
			return err
		}
		if volumeEventPublisher != nil {
			volumeEventPublisher.PublishEntityCreated(ctx, d.EntryType, d.EntryID, version, map[string]interface{}{})
		}
	}
	return nil
}

func rejectEntries(ctx context.Context, record catalogmodels.AcceptRecord, reviewer string) error {
	for _, d := range record.Decisions {
		if d.Decision != catalogmodels.AcceptDecisionRejectReturn && d.Decision != catalogmodels.AcceptDecisionRejectRemove {
			continue
		}
		kind := entryKinds[d.EntryType]
		version, state, err := kind.first(ctx, d.EntryID)
		if err != nil {
			return err
		}
		remove := d.Decision == catalogmodels.AcceptDecisionRejectRemove
		// Any other state means the decision is already applied.
		if state != stateSubmitted && (!remove || state != stateReturned) {
			continue
		}
		var note *string
		if d.Comment != "" {
			note = &d.Comment
		}
		switch {
		case !remove:
			err = data.ReturnSubmission(ctx, d.EntryType, d.EntryID, version, reviewer, note)
		case state == stateReturned:
			err = data.RemoveReturnedSubmission(ctx, d.EntryType, d.EntryID, version, reviewer, note)
		default:
			err = kind.reject(ctx, d.EntryID, version, reviewer, note)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type cancelAcceptResponse struct {
	// Published are the entries the accept had already published; they stay published.
	Published []entryDecision `json:"published"`
}

// canCancel reports whether a plan can still be dropped: the volume is submitted, and it isn't an
// accept of an edit with staged images, whose live images may already have changed.
func canCancel(submitted *vo.VolumeVersionVO, record catalogmodels.AcceptRecord) bool {
	// A rejection never touches live images.
	hasStaged := rejectionOf(record) == nil && (submitted.StagedCoverAssetId != nil || len(submitted.StagedSampleAssetIds) > 0)
	return string(submitted.State) == stateSubmitted && (submitted.BaseVersion == nil || !hasStaged)
}

// Cancel an unfinished bundle accept.
//
//	@Summary		Cancel an unfinished volume accept
//	@Description	editor/admin only. Refused once the volume is published, or once live images may have been overwritten.
//	@Tags			volumes
//	@Produce		json
//	@Param			id		path		string	true	"Volume ID"
//	@Param			version	path		int		true	"Submitted version number"
//	@Success		200		{object}	cancelAcceptResponse
//	@Failure		404		{object}	apiv.ErrorVO
//	@Failure		409		{object}	apiv.ErrorVO
//	@Failure		500		{object}	apiv.ErrorVO
//	@Router			/volumes/{id}/versions/{version}/accept [delete]
//	@Router			/volumes/{id}/versions/{version}/reject [delete]
func cancelBundleAccept(c *gin.Context) {
	id := c.Param("id")
	version, ok := versionParam(c)
	if !ok {
		return
	}
	claim, ok := claimVolume(c, id)
	if !ok {
		return
	}
	defer claim.release(c)

	ctx := c.Request.Context()
	ref := data.VersionRef{RecordID: id, Version: version}
	bundle, err := data.GetBundle(ctx, ref)
	if errors.Is(err, data.ErrNoBundle) {
		c.JSON(http.StatusNotFound, apiv.ErrorVO{})
		return
	}
	if err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "query_failed")
		return
	}
	submitted, err := data.GetVolumeVersion(ctx, id, version, internalReader)
	if err != nil || submitted == nil {
		c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "query_failed"})
		return
	}
	if !canCancel(submitted, bundle.Record) {
		c.JSON(http.StatusConflict, apiv.ErrorVO{Error: "cannot_cancel", Message: "this accept can only be completed"})
		return
	}
	published := []entryDecision{}
	for _, d := range bundle.Record.Decisions {
		if d.Decision != catalogmodels.AcceptDecisionPublish {
			continue
		}
		found, _, err := linkKinds[d.EntryType].published(ctx, d.EntryID)
		if err != nil {
			writeDataError(c, err, http.StatusInternalServerError, "query_failed")
			return
		}
		if found {
			published = append(published, entryDecision{Type: d.EntryType, ID: d.EntryID, Decision: d.Decision})
		}
	}
	if err := data.CancelBundle(ctx, ref, bundle.Token); err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "cancel_failed")
		return
	}
	c.JSON(http.StatusOK, cancelAcceptResponse{Published: published})
}
