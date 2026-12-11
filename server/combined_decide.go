package server

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/getsentry/sentry-go"
	"github.com/gin-contrib/cache/persistence"
	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-data.go/data"
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/common.go/logging"
)

// A decision is stored as a held plan, then run: publish entries, publish the record, apply
// credits, apply entry rejections, finish. Every step is safe to repeat, so a failure leaves the
// plan and deciding again resumes it.

type combinedChoice struct {
	Field string `json:"field"`
	Key   string `json:"key,omitempty"`
	// Option is the proposal's index, or -1 to keep the current content.
	Option int `json:"option"`
}

type combinedDecisionRequest struct {
	// Token is the view's token.
	Token   string           `json:"token"`
	Choices []combinedChoice `json:"choices"`
	// Modes ("return" or "remove") and Notes are keyed by submitted version.
	Modes     map[int]string  `json:"modes,omitempty"`
	Notes     map[int]string  `json:"notes,omitempty"`
	Decisions []entryDecision `json:"decisions,omitempty"`
}

type combinedDecisionResponse struct {
	Version int `json:"version"`
	// CreditsIncomplete means the review is unfinished; deciding again applies the credits.
	CreditsIncomplete bool            `json:"creditsIncomplete,omitempty"`
	MissingCredits    []creditRequest `json:"missingCredits,omitempty"`
}

var combinedChoiceErrors = []error{data.ErrChoiceRequired, data.ErrBadChoice, data.ErrModeRequired}

func combinedDataError(c *gin.Context, step string, err error) {
	switch {
	case slices.ContainsFunc(combinedChoiceErrors, func(e error) bool { return errors.Is(err, e) }):
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_choice", Message: err.Error()})
	case errors.Is(err, data.ErrVersionNotFound), errors.Is(err, data.ErrNoCombinedPlan):
		c.JSON(http.StatusNotFound, apiv.ErrorVO{})
	case errors.Is(err, data.ErrStaleReview), errors.Is(err, data.ErrReviewInProgress):
		writeDataError(c, err, http.StatusConflict, "review_failed")
	default:
		combinedFailed(c, step, err)
	}
}

// Decide every submitted edit of a published record, or resume an unfinished decision.
//
//	@Summary		Decide a record's combined review
//	@Description	editor/admin only. While a review is unfinished the body is ignored and the stored
//	@Description	decision is resumed. The same route exists under /publishers, /studios, /persons,
//	@Description	and /licenses.
//	@Tags			review
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string					true	"Record ID"
//	@Param			request	body		combinedDecisionRequest	true	"Decision"
//	@Success		200		{object}	combinedDecisionResponse
//	@Failure		400		{object}	apiv.ErrorVO
//	@Failure		404		{object}	apiv.ErrorVO
//	@Failure		409		{object}	apiv.ErrorVO
//	@Failure		500		{object}	apiv.ErrorVO
//	@Router			/volumes/{id}/review [post]
func decideCombinedReview(entityType string, store persistence.CacheStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx, id := c.Request.Context(), c.Param("id")
		plan, err := data.GetCombinedPlan(ctx, entityType, id)
		if errors.Is(err, data.ErrNoCombinedPlan) {
			var ok bool
			if plan, ok = planCombined(c, entityType, id); !ok {
				return
			}
		} else if err != nil {
			combinedFailed(c, "query_failed", err)
			return
		}
		runCombined(c, store, plan)
	}
}

// planCombined validates the request and stores the plan. It writes the response when ok is false.
func planCombined(c *gin.Context, entityType, id string) (*data.CombinedPlanInfo, bool) {
	ctx := c.Request.Context()
	var req combinedDecisionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: "invalid decision"})
		return nil, false
	}
	var credits *[]catalogmodels.Credit
	if entityType == recordTypeVolume {
		var err error
		if credits, err = currentCredits(ctx, id); err != nil {
			combinedFailed(c, "query_failed", err)
			return nil, false
		}
	}
	state, err := loadCombinedState(ctx, entityType, id, credits)
	if err != nil {
		combinedDataError(c, "query_failed", err)
		return nil, false
	}
	token, err := reviewToken(state)
	if err != nil {
		combinedFailed(c, "query_failed", err)
		return nil, false
	}
	if token != req.Token || len(state.Submissions) == 0 {
		staleReview(c, "the record changed since it was viewed")
		return nil, false
	}
	if !checkStagedImages(c, entityType, id, state) {
		return nil, false
	}
	dataReq, ok := combinedDataRequest(c, state, req)
	if !ok {
		return nil, false
	}
	dataReq.ExpectedCredits, dataReq.CurrentCredits = credits, credits
	plan, err := data.PlanCombinedReview(ctx, entityType, id, dataReq)
	if err != nil {
		combinedDataError(c, "plan_failed", err)
		return nil, false
	}
	return plan, true
}

// checkStagedImages refuses a review with new image files: nothing here copies them yet.
func checkStagedImages(c *gin.Context, entityType, id string, state *combinedState) bool {
	if entityType != recordTypeVolume {
		return true
	}
	for _, s := range state.Submissions {
		v, err := data.GetVolumeVersion(c.Request.Context(), id, s.Version, internalReader)
		if err != nil || v == nil {
			combinedFailed(c, "query_failed", errors.Join(err, data.ErrVersionNotFound))
			return false
		}
		if v.StagedCoverAssetId != nil || len(v.StagedSampleAssetIds) > 0 {
			c.JSON(http.StatusConflict, apiv.ErrorVO{Error: "staged_images_unsupported",
				Message: "a submission with new images can't be combined-reviewed yet"})
			return false
		}
	}
	return true
}

func combinedDataRequest(c *gin.Context, state *combinedState, req combinedDecisionRequest) (data.CombinedRequest, bool) {
	out := data.CombinedRequest{Reviewer: authz.Viewer(c), ExpectedCurrent: state.Current,
		Modes: map[int]data.RejectMode{}, Notes: map[int]*string{}}
	for _, s := range state.Submissions {
		out.ExpectedSubmitted = append(out.ExpectedSubmitted, s.Version)
	}
	for _, choice := range req.Choices {
		out.Picks = append(out.Picks, data.Pick{Field: choice.Field, Key: choice.Key, Option: choice.Option})
	}
	for version, mode := range req.Modes {
		if mode != string(data.ModeReturn) && mode != string(data.ModeRemove) {
			c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_choice", Message: "mode must be return or remove"})
			return out, false
		}
		out.Modes[version] = data.RejectMode(mode)
	}
	for version, note := range req.Notes {
		out.Notes[version] = &note
	}
	entries := make([]linkedEntry, len(state.Entries))
	for i, e := range state.Entries {
		entries[i] = linkedEntry{Type: e.Type, ID: e.ID}
	}
	record, claimed, ok := planDecisions(c, entries, req.Decisions, "")
	if !ok {
		return out, false
	}
	if err := checkListedEntries(state, req.Choices, record); err != nil {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "entry_must_publish", Message: err.Error()})
		return out, false
	}
	out.Record, out.Entries = record, claimed
	return out, true
}

// checkListedEntries refuses a choice that lists a record the decisions don't publish.
func checkListedEntries(state *combinedState, choices []combinedChoice, record catalogmodels.AcceptRecord) error {
	for _, choice := range choices {
		i := slices.IndexFunc(state.Slots, func(s combinedSlot) bool { return s.Field == choice.Field && s.Key == choice.Key })
		if i < 0 || choice.Option < 0 || choice.Option >= len(state.Slots[i].Proposals) ||
			state.Slots[i].Proposals[choice.Option].Content == nil {
			continue
		}
		for _, d := range record.Decisions {
			if d.Decision != catalogmodels.AcceptDecisionPublish && listsEntry(choice, d) {
				return fmt.Errorf("%s %s is listed, so it must be published", d.EntryType, d.EntryID)
			}
		}
	}
	return nil
}

func planCredits(credits []catalogmodels.Credit) []creditRequest {
	out := make([]creditRequest, len(credits))
	for i, credit := range credits {
		out[i] = creditRequest{PersonID: credit.PersonID, ContributionType: credit.Role}
	}
	return out
}

// listsEntry reports whether a link or credit item is for the decided record.
func listsEntry(choice combinedChoice, d catalogmodels.AcceptDecision) bool {
	if choice.Field == "credits" {
		// A credit's key is the person ID, a NUL, and the role.
		person, _, _ := strings.Cut(choice.Key, "\x00")
		return d.EntryType == "person" && person == d.EntryID
	}
	return choice.Field == d.EntryType+"_ids" && choice.Key == d.EntryID
}

func runCombined(c *gin.Context, store persistence.CacheStore, plan *data.CombinedPlanInfo) {
	entityType, id := plan.EntityType, plan.RecordID
	ctx := data.ContextWithClaim(c.Request.Context(), plan.Token)
	step := func(name string, err error) bool {
		if err == nil {
			err = afterBundleStep(name)
		}
		if err != nil {
			combinedDataError(c, name, err)
		}
		return err == nil
	}
	// Deferred: a later step failing doesn't unpublish the entries.
	defer invalidatePublishedEntries(store, plan.Record)
	if !step("claim", nil) || !step("publish_entries", publishEntries(ctx, plan.Record, plan.Reviewer)) {
		return
	}
	result, err := data.ResumeCombinedReview(ctx, entityType, id)
	if !step("publish", err) {
		return
	}
	list := combinedTypePaths[entityType]
	invalidateCachedPaths(store, list, list+"/"+id)
	out := combinedDecisionResponse{Version: result.Version}
	if plan.CreditsChanged {
		out.MissingCredits, err = replaceCredits(c, store, id, planCredits(plan.Credits), plan.Reviewer)
		out.CreditsIncomplete = err != nil
	}
	if !step("reject_entries", rejectEntries(ctx, plan.Record, plan.Reviewer)) {
		return
	}
	// With credits missing the plan stays, so deciding again applies them.
	if !out.CreditsIncomplete && (!step("release", nil) || !step("finish", data.FinishCombinedReview(ctx, entityType, id))) {
		return
	}
	if entityType == recordTypeVolume {
		publishAcceptedVolume(c, id, result.Version, &result.Version)
	} else if volumeEventPublisher != nil {
		volumeEventPublisher.PublishEntityUpdated(ctx, entityType, id, result.Version, map[string]interface{}{})
	}
	c.JSON(http.StatusOK, out)
}

// Cancel an unfinished combined review.
//
//	@Summary		Cancel an unfinished combined review
//	@Description	editor/admin only. Refused once the record is published; entries already published
//	@Description	stay published. The same route exists under /publishers, /studios, /persons, and /licenses.
//	@Tags			review
//	@Produce		json
//	@Param			id	path	string	true	"Record ID"
//	@Success		204
//	@Failure		404	{object}	apiv.ErrorVO
//	@Failure		409	{object}	apiv.ErrorVO
//	@Failure		500	{object}	apiv.ErrorVO
//	@Router			/volumes/{id}/review [delete]
func cancelCombinedReview(entityType string) gin.HandlerFunc {
	return func(c *gin.Context) {
		err := data.CancelCombinedReview(c.Request.Context(), entityType, c.Param("id"))
		switch {
		case errors.Is(err, data.ErrWrongState):
			c.JSON(http.StatusConflict, apiv.ErrorVO{Error: "cannot_cancel", Message: "this review can only be completed"})
		case errors.Is(err, data.ErrNoCombinedPlan):
			c.JSON(http.StatusNotFound, apiv.ErrorVO{})
		case err != nil:
			logging.Logger.Error("combined review cancel failed", "id", c.Param("id"), "error", err)
			sentry.CaptureException(err)
			c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "cancel_failed"})
		default:
			c.Status(http.StatusNoContent)
		}
	}
}
