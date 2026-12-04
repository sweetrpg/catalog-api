package server

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/getsentry/sentry-go"
	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/editsession"
	"github.com/sweetrpg/catalog-data.go/data"
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
	modelcore "github.com/sweetrpg/model-core.go/models"
	"go.mongodb.org/mongo-driver/bson"
)

// withdrawSubmission closes the caller's submitted or returned version, freeing its slot.
func withdrawSubmission(c *gin.Context, entityType string) {
	version, ok := entityVersionParam(c)
	if !ok {
		return
	}
	err := data.WithdrawSubmission(c.Request.Context(), entityType, c.Param("id"), version, authz.Viewer(c))
	if err != nil {
		writeSubmissionError(c, err, "retract_failed")
		return
	}
	c.JSON(http.StatusOK, reviewVersionResponse{Version: version, State: string(catalogmodels.VersionStateWithdrawn)})
}

// writeSubmissionError answers a failed owner action on a submission. Someone else's version is
// not found.
func writeSubmissionError(c *gin.Context, err error, code string) {
	if errors.Is(err, data.ErrVersionNotFound) {
		c.JSON(http.StatusNotFound, apiv.ErrorVO{})
		return
	}
	sentry.CaptureException(err)
	writeDataError(c, err, http.StatusBadRequest, code)
}

// resubmit turns the caller's returned version into a new submitted one with changes. It keeps
// the submission's slot, so no cap applies. It reports whether it succeeded.
func resubmit(c *gin.Context, entityType string, version int, changes bson.M) bool {
	next, err := data.ResubmitSubmission(c.Request.Context(), entityType, c.Param("id"), version, authz.Viewer(c), changes)
	if err != nil {
		writeSubmissionError(c, err, "resubmit_failed")
		return false
	}
	c.JSON(http.StatusAccepted, submittedVersionResponse{
		Version: next, State: string(catalogmodels.VersionStateSubmitted), Message: "Change submitted for review",
	})
	return true
}

// tagModels turns tag names into stored tags, refusing a repeated name as other writes do.
func tagModels(names []string) ([]modelcore.Tag, error) {
	seen := map[string]bool{}
	tags := make([]modelcore.Tag, len(names))
	for i, name := range names {
		key := strings.ToLower(strings.TrimSpace(name))
		if seen[key] {
			return nil, &data.DuplicateItemError{Kind: "tag", Name: name}
		}
		seen[key] = true
		tags[i] = modelcore.Tag{Name: name}
	}
	return tags, nil
}

// entityChanges maps patched entity fields to their stored names.
func entityChanges(values map[string]string, arrays map[string][]string) (bson.M, error) {
	changes := bson.M{}
	for field, value := range values {
		switch field {
		case "name", "title":
			if strings.TrimSpace(value) == "" {
				return nil, errors.New(field + " is required")
			}
			changes[field] = value
		case "website":
			parsed, err := url.Parse(value)
			if err != nil {
				return nil, err
			}
			changes[field] = *parsed
		case "version":
			changes["version_label"] = value
		default:
			changes[field] = value
		}
	}
	if names, ok := arrays["tags"]; ok {
		tags, err := tagModels(names)
		if err != nil {
			return nil, err
		}
		changes["tags"] = tags
	}
	return changes, nil
}

// resubmitEntityVersion resubmits a returned publisher, studio, person, or license. The body
// takes the same fields as PATCH; an empty one resubmits unchanged.
func resubmitEntityVersion[T any, V any](cfg entityVersionAPIConfig[T, V]) gin.HandlerFunc {
	return func(c *gin.Context) {
		version, ok := entityVersionParam(c)
		if !ok {
			return
		}
		values, arrays, ok := bindPatchFields(c, cfg)
		if !ok {
			return
		}
		changes, err := entityChanges(values, arrays)
		if err != nil {
			writeDataError(c, err, http.StatusBadRequest, "invalid_request")
			return
		}
		resubmit(c, cfg.recordType, version, changes)
	}
}

// sessionChanges are the submitter-editable fields of a volume edit session.
func sessionChanges(sessionKey string, session *editsession.Session) (bson.M, error) {
	req, err := fieldsToPatchRequest(session.Fields)
	if err != nil {
		return nil, err
	}
	if err := validateStagedIDs(sessionKey, session.StagedCoverAssetId, session.SampleAssetIds); err != nil {
		return nil, err
	}
	changes := bson.M{}
	if req.Title != nil {
		if strings.TrimSpace(*req.Title) == "" {
			return nil, errors.New("title is required")
		}
		changes["title"] = *req.Title
	}
	if req.Description != nil {
		changes["description"] = *req.Description
	}
	if req.Notes != nil {
		changes["notes"] = *req.Notes
	}
	if req.Tags != nil {
		tags, err := tagModels(*req.Tags)
		if err != nil {
			return nil, err
		}
		changes["tags"] = tags
	}
	if session.StagedCoverAssetId != "" {
		changes["staged_cover_asset_id"] = session.StagedCoverAssetId
	}
	if len(session.SampleAssetIds) > 0 {
		changes["staged_sample_asset_ids"] = session.SampleAssetIds
	}
	return changes, nil
}

// Resubmit a returned volume version.
//
//	@Summary		Resubmit a returned volume submission
//	@Description	Owner only. Applies the caller's edit session for this volume, if any, then ends it and releases its draft reservation. Keeps the submission's slot.
//	@Tags			volumes
//	@Produce		json
//	@Param			id		path		string	true	"Volume ID"
//	@Param			version	path		int		true	"Returned version number"
//	@Success		202		{object}	submittedVersionResponse
//	@Failure		400		{object}	apiv.ErrorVO
//	@Failure		404		{object}	apiv.ErrorVO
//	@Failure		409		{object}	apiv.ErrorVO
//	@Router			/volumes/{id}/versions/{version}/resubmit [post]
func resubmitVolumeVersion(c *gin.Context, editSessions *editsession.Store) {
	version, ok := versionParam(c)
	if !ok {
		return
	}
	// Sessions are keyed by the raw IdP subject; see finalizeVolumeSession.
	sessionKey := authz.Subject(c)
	session, err := editSessions.Get(c.Request.Context(), sessionKey, recordTypeVolume)
	if err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "session_lookup_failed")
		return
	}
	if session != nil && session.RecordID != c.Param("id") {
		session = nil
	}
	changes := bson.M{}
	if session != nil {
		if changes, err = sessionChanges(sessionKey, session); err != nil {
			writeDataError(c, err, http.StatusBadRequest, "invalid_session")
			return
		}
	}
	if !resubmit(c, recordTypeVolume, version, changes) || session == nil {
		return
	}
	// The draft was never claimed, so releasing it is all that's left of it.
	if session.ReservationID != "" {
		releaseSubmittedDraft(c.Request.Context(), session.ReservationID, authz.Viewer(c))
	}
	deleteSubmittedSession(c, editSessions, sessionKey)
}
