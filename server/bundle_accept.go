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

// A bundle accept publishes a new volume submission together with decisions on the unpublished records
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
	// An edit is published by a state write and then a pointer write, and nothing here can read the
	// pointer to prove a resumed accept committed. A new volume proves it by being readable.
	if submitted.BaseVersion != nil {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "not_enabled", Message: "decisions apply only to a new volume; use vetoes"})
		return nil, false
	}
	required, err := blockedLinks(ctx, submitted, nil, removalVetoes{})
	if err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "query_failed")
		return nil, false
	}
	record := catalogmodels.AcceptRecord{}
	var claimed []data.EntryRef
	for _, entry := range required {
		i := slices.IndexFunc(req.Decisions, func(d entryDecision) bool { return d.Type == entry.Type && d.ID == entry.ID })
		if i < 0 {
			c.JSON(http.StatusConflict, apiv.ErrorVO{Error: "decisions_required", Message: "no decision for " + entry.Type + " " + entry.ID})
			return nil, false
		}
		d := req.Decisions[i]
		version, state, err := entryKinds[entry.Type].first(ctx, entry.ID)
		if err != nil {
			writeDataError(c, err, http.StatusInternalServerError, "query_failed")
			return nil, false
		}
		if !decisionFits(d.Decision, state) {
			staleReview(c, d.Decision+" no longer fits "+entry.Type+" "+entry.ID)
			return nil, false
		}
		if d.Decision == catalogmodels.AcceptDecisionRejectReturn {
			if _, ok := rejectMode(c, rejectReturn); !ok {
				return nil, false
			}
		}
		if d.Decision != catalogmodels.AcceptDecisionLeaveOut {
			claimed = append(claimed, data.EntryRef{EntityType: entry.Type, VersionRef: data.VersionRef{RecordID: entry.ID, Version: version}})
		}
		record.Decisions = append(record.Decisions, catalogmodels.AcceptDecision{
			EntryType: d.Type, EntryID: d.ID, Decision: d.Decision, Comment: d.Comment})
	}
	if len(req.Decisions) != len(required) {
		staleReview(c, "a decision names a record that needs none")
		return nil, false
	}
	ref := data.VersionRef{RecordID: submitted.RecordID, Version: submitted.Version}
	token, err := data.StartBundle(ctx, ref, claimed, record, authz.Viewer(c))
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
// Anything not open for review can only be left out. A returned entry can't be removed until the
// data layer can do it.
func decisionFits(decision, state string) bool {
	switch decision {
	case catalogmodels.AcceptDecisionLeaveOut:
		return true
	case catalogmodels.AcceptDecisionPublish, catalogmodels.AcceptDecisionRejectReturn, catalogmodels.AcceptDecisionRejectRemove:
		return state == stateSubmitted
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
	if !step("claim", nil) {
		return
	}
	var staged promotion
	// Once the volume is published its staged files are already live.
	if string(submitted.State) == stateSubmitted {
		var ok bool
		if staged, ok = copyStaged(c, assetsClient, submitted, nil); !ok || !claim.renew(c) {
			return
		}
	}
	if !step("copy", nil) || !step("publish_entries", publishEntries(ctx, bundle.Record, reviewer)) {
		return
	}
	accepted, conflicts, err := publishBundleVolume(ctx, submitted, reviewer, staged, bundle.Record)
	if !step("publish_volume", err) || !step("reject_entries", rejectEntries(ctx, bundle.Record, reviewer)) {
		return
	}
	var missing []creditRequest
	if submitted.BaseVersion == nil {
		missing = publishCredits(c, store, id, requestedCredits(accepted.PendingCredits), submitted.SubmittedBy)
	}
	staged.deleteStaged(ctx, assetsClient, authz.Token(c))
	if len(missing) == 0 {
		ref := data.VersionRef{RecordID: id, Version: submitted.Version}
		if !step("finish", data.FinishBundle(ctx, ref, bundle.Token)) {
			return
		}
	}
	publishAcceptedVolume(c, id, accepted.Version, submitted.BaseVersion)
	c.JSON(http.StatusOK, reviewVersionResponse{
		Version: accepted.Version, State: string(accepted.State), Conflicts: conflicts, MissingCredits: missing})
}

// publishBundleVolume publishes the volume, unless an earlier attempt already has: the data layer
// refuses to accept a version that is no longer submitted while the bundle claims it.
// ponytail: a crash between the data layer's own state and pointer writes isn't repaired here;
// that needs catalog-data.go to let the claim's holder repeat an accept.
func publishBundleVolume(ctx context.Context, submitted *vo.VolumeVersionVO, reviewer string, staged promotion,
	record catalogmodels.AcceptRecord) (*vo.VolumeVersionVO, []string, error) {
	if string(submitted.State) != stateSubmitted {
		published, err := data.GetVolume(ctx, submitted.RecordID)
		if err == nil && published == nil {
			err = data.ErrWrongState
		}
		return submitted, nil, err
	}
	return acceptWithVetoes(ctx, submitted.RecordID, submitted.Version, nil, reviewer, staged, bundleVetoes(record))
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
		if state != stateSubmitted {
			continue // already applied
		}
		var note *string
		if d.Comment != "" {
			note = &d.Comment
		}
		if d.Decision == catalogmodels.AcceptDecisionRejectReturn {
			err = data.ReturnSubmission(ctx, d.EntryType, d.EntryID, version, reviewer, note)
		} else {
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
	hasStaged := submitted.StagedCoverAssetId != nil || len(submitted.StagedSampleAssetIds) > 0
	if string(submitted.State) != stateSubmitted || (submitted.BaseVersion != nil && hasStaged) {
		c.JSON(http.StatusConflict, apiv.ErrorVO{Error: "cannot_cancel", Message: "this accept can only be completed"})
		return
	}
	published := []entryDecision{}
	for _, d := range bundle.Record.Decisions {
		found, _, err := linkKinds[d.EntryType].published(ctx, d.EntryID)
		if err != nil {
			writeDataError(c, err, http.StatusInternalServerError, "query_failed")
			return
		}
		if d.Decision == catalogmodels.AcceptDecisionPublish && found {
			published = append(published, entryDecision{Type: d.EntryType, ID: d.EntryID, Decision: d.Decision})
		}
	}
	if err := data.CancelBundle(ctx, ref, bundle.Token); err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "cancel_failed")
		return
	}
	c.JSON(http.StatusOK, cancelAcceptResponse{Published: published})
}
