package server

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/gin-contrib/cache/persistence"
	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/assets"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-data.go/data"
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/common.go/logging"
)

// A combined review decides every submitted edit of one published record at once.

// combinedTypePaths are the route prefixes of the record types a combined review covers.
var combinedTypePaths = map[string]string{
	recordTypeVolume: "/volumes", "publisher": "/publishers", "studio": "/studios", "person": "/persons", "license": "/licenses",
}

type combinedSubmission struct {
	Version     int       `json:"version"`
	SubmittedBy string    `json:"submittedBy"`
	SubmittedAt time.Time `json:"submittedAt"`
}

type combinedProposal struct {
	Content any   `json:"content"`
	By      []int `json:"by"`
}

type combinedSlot struct {
	Field string `json:"field"`
	Key   string `json:"key,omitempty"`
	// Kind is value, item (on or off a list), or name (one entry per tag or property name).
	Kind      string             `json:"kind"`
	Current   any                `json:"current"`
	Proposals []combinedProposal `json:"proposals"`
	// LiveChanged are the versions whose base differs from the current content.
	LiveChanged []int `json:"liveChanged,omitempty"`
	NeedsChoice bool  `json:"needsChoice"`
}

// combinedEntry is an unpublished record a submission links to, which needs its own decision.
type combinedEntry struct {
	Type    string `json:"type"`
	ID      string `json:"id"`
	Version int    `json:"version"`
	State   string `json:"state"`
}

// combinedState is what a decision is made against; the review token covers all of it.
type combinedState struct {
	Current     int                  `json:"current"`
	Submissions []combinedSubmission `json:"submissions"`
	Slots       []combinedSlot       `json:"slots"`
	Entries     []combinedEntry      `json:"entries"`
	// credits are all of a volume's current credits: only changed ones appear in Slots, but the
	// token covers every one. Base credits are fixed per submitted version.
	credits []catalogmodels.Credit
}

type combinedViewResponse struct {
	combinedState
	Token string `json:"token"`
	// Unfinished is set while a review of this record has a stored plan.
	Unfinished bool `json:"unfinished"`
}

func setupCombinedReviewHandlers(g *gin.Engine, store persistence.CacheStore, authzClient *authz.Client, assetsClient *assets.Client) {
	reviewRoles := authz.RequireAnyRole(authzClient, constants.ServiceName, authz.RoleAdmin, authz.RoleEditor)
	writeRoles := authz.RequireAnyRole(authzClient, constants.ServiceName, authz.RoleAdmin, authz.RoleEditor, authz.RoleSubmitter)
	for entityType, path := range combinedTypePaths {
		g.GET(path+"/:id/review", reviewRoles, privateResponse, viewCombinedReview(entityType))
		g.POST(path+"/:id/review", reviewRoles, privateResponse, decideCombinedReview(entityType, store, assetsClient))
		g.POST(path+"/:id/review/preview", reviewRoles, privateResponse, previewCombinedReview(entityType))
		g.DELETE(path+"/:id/review", reviewRoles, cancelCombinedReview(entityType))
		g.GET(path+"/:id/versions/:version/outcome", writeRoles, privateResponse, getSubmissionOutcome(entityType))
	}
}

// privateResponse keeps a per-caller response out of shared caches.
func privateResponse(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Vary", "Authorization")
}

// combinedFailed answers a failure without exposing its detail.
func combinedFailed(c *gin.Context, step string, err error) {
	logging.Logger.Error("combined review failed", "id", c.Param("id"), "step", step, "error", err)
	sentry.CaptureException(err)
	c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: step, Message: "the review could not be completed"})
}

// currentCredits are a volume's credits now. A credit whose person doesn't read as published is
// left out, as applying credits leaves it alone.
func currentCredits(ctx context.Context, volumeID string) (*[]catalogmodels.Credit, error) {
	contributions, err := data.QueryContributionsByVolume(ctx, volumeID)
	if err != nil {
		return nil, err
	}
	credits := []catalogmodels.Credit{}
	for _, c := range contributions {
		if c.Person != nil {
			credits = append(credits, catalogmodels.Credit{PersonID: c.Person.ID, Role: c.Role})
		}
	}
	return &credits, nil
}

// loadCombinedState reads what a reviewer decides on. credits are nil except for a volume.
func loadCombinedState(ctx context.Context, entityType, recordID string, credits *[]catalogmodels.Credit) (*combinedState, error) {
	view, err := data.ViewCombinedReview(ctx, entityType, recordID, credits)
	if err != nil {
		return nil, err
	}
	state := &combinedState{Current: view.Current, Submissions: []combinedSubmission{}, Slots: []combinedSlot{}, Entries: []combinedEntry{}}
	for _, s := range view.Submissions {
		state.Submissions = append(state.Submissions, combinedSubmission{s.Version, s.SubmittedBy, s.SubmittedAt})
	}
	slices.SortFunc(state.Submissions, func(a, b combinedSubmission) int { return a.Version - b.Version })
	for _, s := range view.Slots {
		slot := combinedSlot{Field: s.Field, Key: s.Key, Kind: s.Kind, Current: slotContent(s.Current),
			Proposals: []combinedProposal{}, LiveChanged: s.LiveChanged, NeedsChoice: s.NeedsChoice}
		for _, p := range s.Proposals {
			slot.Proposals = append(slot.Proposals, combinedProposal{slotContent(p.Content), p.By})
		}
		state.Slots = append(state.Slots, slot)
	}
	if entityType == recordTypeVolume {
		state.credits = slices.Clone(*credits)
		slices.SortFunc(state.credits, func(a, b catalogmodels.Credit) int {
			return cmp.Or(cmp.Compare(a.PersonID, b.PersonID), cmp.Compare(a.Role, b.Role))
		})
		state.Entries, err = combinedEntries(ctx, recordID, state.Submissions)
	}
	return state, err
}

// slotContent gives a content its wire names.
func slotContent(v any) any {
	if s, ok := v.(data.SystemSelection); ok {
		return map[string]any{"ids": s.IDs, "titles": s.Titles}
	}
	return v
}

// combinedEntries are the unpublished records the submissions add, each once.
func combinedEntries(ctx context.Context, volumeID string, submissions []combinedSubmission) ([]combinedEntry, error) {
	entries := []combinedEntry{}
	seen := map[linkedEntry]bool{}
	for _, s := range submissions {
		version, err := data.GetVolumeVersion(ctx, volumeID, s.Version, internalReader)
		if err != nil {
			return nil, err
		}
		if version == nil {
			return nil, data.ErrVersionNotFound
		}
		blocked, err := blockedLinks(ctx, version, nil, removalVetoes{})
		if err != nil {
			return nil, err
		}
		for _, e := range blocked {
			if seen[e] {
				continue
			}
			seen[e] = true
			first, state, err := entryKinds[e.Type].first(ctx, e.ID)
			if err != nil {
				return nil, err
			}
			entries = append(entries, combinedEntry{Type: e.Type, ID: e.ID, Version: first, State: state})
		}
	}
	return entries, nil
}

// reviewToken changes whenever anything a decision was made against does.
func reviewToken(state *combinedState) (string, error) {
	raw, err := json.Marshal(struct {
		State   *combinedState
		Credits []catalogmodels.Credit
	}{state, state.credits})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// View every submitted edit of a published record.
//
//	@Summary		View a record's combined review
//	@Description	editor/admin only. Returns each choice to make and the token a decision must send back.
//	@Description	The same route exists under /publishers, /studios, /persons, and /licenses.
//	@Tags			review
//	@Produce		json
//	@Param			id	path		string	true	"Record ID"
//	@Success		200	{object}	combinedViewResponse
//	@Failure		404	{object}	apiv.ErrorVO
//	@Failure		500	{object}	apiv.ErrorVO
//	@Router			/volumes/{id}/review [get]
//	@Router			/publishers/{id}/review [get]
//	@Router			/studios/{id}/review [get]
//	@Router			/persons/{id}/review [get]
//	@Router			/licenses/{id}/review [get]
func viewCombinedReview(entityType string) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx, id := c.Request.Context(), c.Param("id")
		var credits *[]catalogmodels.Credit
		if entityType == recordTypeVolume {
			var err error
			if credits, err = currentCredits(ctx, id); err != nil {
				combinedFailed(c, "query_failed", err)
				return
			}
		}
		state, err := loadCombinedState(ctx, entityType, id, credits)
		if errors.Is(err, data.ErrVersionNotFound) {
			c.JSON(http.StatusNotFound, apiv.ErrorVO{})
			return
		}
		if err != nil {
			combinedFailed(c, "query_failed", err)
			return
		}
		token, err := reviewToken(state)
		if err != nil {
			combinedFailed(c, "query_failed", err)
			return
		}
		_, err = data.GetCombinedPlan(ctx, entityType, id)
		if err != nil && !errors.Is(err, data.ErrNoCombinedPlan) {
			combinedFailed(c, "query_failed", err)
			return
		}
		c.JSON(http.StatusOK, combinedViewResponse{combinedState: *state, Token: token, Unfinished: err == nil})
	}
}

type outcomeResponse struct {
	State            string  `json:"state"`
	ResultingVersion *int    `json:"resultingVersion,omitempty"`
	Comment          *string `json:"comment,omitempty"`
	// Changes have the keys field, key, proposed, outcome, and result.
	Changes []map[string]any `json:"changes"`
}

// Read what a combined review decided for a submission.
//
//	@Summary		Read a submission's outcome
//	@Description	The submitter or an editor/admin; anyone else gets 404. The same route exists under
//	@Description	/publishers, /studios, /persons, and /licenses.
//	@Tags			review
//	@Produce		json
//	@Param			id		path		string	true	"Record ID"
//	@Param			version	path		int		true	"Submitted version number"
//	@Success		200		{object}	outcomeResponse
//	@Failure		404		{object}	apiv.ErrorVO
//	@Failure		500		{object}	apiv.ErrorVO
//	@Router			/volumes/{id}/versions/{version}/outcome [get]
//	@Router			/publishers/{id}/versions/{version}/outcome [get]
//	@Router			/studios/{id}/versions/{version}/outcome [get]
//	@Router			/persons/{id}/versions/{version}/outcome [get]
//	@Router			/licenses/{id}/versions/{version}/outcome [get]
func getSubmissionOutcome(entityType string) gin.HandlerFunc {
	return func(c *gin.Context) {
		version, ok := versionParam(c)
		if !ok {
			return
		}
		outcome, err := data.GetSubmissionOutcome(c.Request.Context(), entityType, c.Param("id"), version, roleReader(c))
		if errors.Is(err, data.ErrVersionNotFound) {
			c.JSON(http.StatusNotFound, apiv.ErrorVO{})
			return
		}
		if err != nil {
			combinedFailed(c, "query_failed", err)
			return
		}
		out := outcomeResponse{State: string(outcome.State), ResultingVersion: outcome.ResultingVersion, Comment: outcome.Note,
			Changes: []map[string]any{}}
		for _, r := range outcome.Records {
			out.Changes = append(out.Changes, r)
		}
		c.JSON(http.StatusOK, out)
	}
}
