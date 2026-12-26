package server

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/getsentry/sentry-go"
	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/assets"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-api/editsession"
	"github.com/sweetrpg/catalog-data.go/data"
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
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

// pullBackSubmission takes an entry out of the queue while its submitter revises it, keeping its
// slot until a resubmit. With gating off it withdraws, as before returned versions existed.
// Entries have no edit session: the form revises and resubmits.
//
//	@Summary		Pull back a pending entry submission
//	@Description	The submitter only. The same route exists under /studios, /persons, and /licenses.
//	@Tags			review
//	@Produce		json
//	@Param			id		path		string	true	"Record ID"
//	@Param			version	path		int		true	"Submitted version number"
//	@Success		200		{object}	reviewVersionResponse
//	@Failure		404		{object}	apiv.ErrorVO
//	@Failure		409		{object}	apiv.ErrorVO
//	@Router			/publishers/{id}/versions/{version}/pull-back [post]
//	@Router			/studios/{id}/versions/{version}/pull-back [post]
//	@Router			/persons/{id}/versions/{version}/pull-back [post]
//	@Router			/licenses/{id}/versions/{version}/pull-back [post]
func pullBackSubmission(entityType string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if os.Getenv(constants.SUBMISSION_GATING) != gatingOn {
			withdrawSubmission(c, entityType)
			return
		}
		version, ok := entityVersionParam(c)
		if !ok {
			return
		}
		if err := data.PullBackSubmission(c.Request.Context(), entityType, c.Param("id"), version, authz.Viewer(c)); err != nil {
			writeSubmissionError(c, err, "pull_back_failed")
			return
		}
		c.JSON(http.StatusOK, reviewVersionResponse{Version: version, State: stateReturned})
	}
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

// versionRef is what the edit guard reads of a version.
type versionRef struct {
	number           int
	id, submissionID string
	state            string
}

// takesEdits reports whether a resubmit of version can still apply changes. Once it has a
// resubmission, the data layer ignores changes and reports success, which would lose them. That
// includes a version still "returned" because a crash left the older one unsettled.
func takesEdits(versions []versionRef, version int) bool {
	var target *versionRef
	for i := range versions {
		if versions[i].number == version {
			target = &versions[i]
		}
	}
	// Not the caller's: the data layer answers 404.
	if target == nil {
		return true
	}
	slot := target.submissionID
	if slot == "" {
		slot = target.id
	}
	for _, v := range versions {
		if v.number > version && v.submissionID == slot {
			return false
		}
	}
	return target.state == string(catalogmodels.VersionStateReturned)
}

// guardEdits writes a 409 and returns false if edits to version would be dropped.
func guardEdits(c *gin.Context, versions []versionRef, err error, version int) bool {
	if err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "query_failed")
		return false
	}
	if !takesEdits(versions, version) {
		c.JSON(http.StatusConflict, apiv.ErrorVO{Error: "already_resubmitted",
			Message: "this version can't take edits; reload your submissions. Resubmitting it without edits is safe"})
		return false
	}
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
//
//	@Summary		Resubmit a returned submission
//	@Description	The submitter only. Takes the same fields as PATCH; an empty body resubmits unchanged.
//	@Tags			entities
//	@Accept			json
//	@Produce		json
//	@Param			id	path	string	true	"Record ID"
//	@Param			version	path	int	true	"Version number"
//	@Param			request	body	object	false	"Changed fields"
//	@Success		202	{object}	submittedVersionResponse
//	@Failure		400	{object}	apiv.ErrorVO
//	@Failure		404	{object}	apiv.ErrorVO
//	@Failure		409	{object}	apiv.ErrorVO
//	@Failure		500	{object}	apiv.ErrorVO
//	@Router			/publishers/{id}/versions/{version}/resubmit [post]
//	@Router			/studios/{id}/versions/{version}/resubmit [post]
//	@Router			/persons/{id}/versions/{version}/resubmit [post]
//	@Router			/licenses/{id}/versions/{version}/resubmit [post]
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
		if len(changes) > 0 {
			found, err := cfg.listVersions(c, c.Param("id"), data.VersionReader{UserID: authz.Viewer(c)})
			refs := make([]versionRef, len(found))
			for i, v := range found {
				refs[i] = cfg.versionRef(v)
			}
			if !guardEdits(c, refs, err, version) {
				return
			}
		}
		resubmit(c, cfg.recordType, version, changes)
	}
}

// sessionChanges are the submitter-editable fields of a volume edit session. A never-published
// volume (newRecord) also takes the fields POST /volumes accepts from a submitter and PATCH
// reserves for editors: format, properties, and systems.
func sessionChanges(ctx context.Context, sessionKey string, session *editsession.Session, newRecord bool) (bson.M, error) {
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
	for field, ids := range map[string]*[]string{
		"publisher_ids": req.PublisherIDs, "studio_ids": req.StudioIDs, "license_ids": req.LicenseIDs,
	} {
		if ids != nil {
			changes[field] = *ids
		}
	}
	if req.Credits != nil {
		changes["pending_credits"] = pendingCredits(*req.Credits)
	}
	if newRecord {
		newRecordChanges(ctx, req, changes)
	}
	if session.StagedCoverAssetId != "" {
		changes["staged_cover_asset_id"] = session.StagedCoverAssetId
	}
	if len(session.SampleAssetIds) > 0 {
		changes["staged_sample_asset_ids"] = session.SampleAssetIds
	}
	return changes, nil
}

// newRecordChanges adds the editor-only fields of a never-published volume, mapped as the create
// handler stores them.
func newRecordChanges(ctx context.Context, req patchVolumeRequest, changes bson.M) {
	if req.Format != nil {
		changes["format"] = *req.Format
	}
	if req.Properties != nil {
		props := make([]modelcore.Property, len(*req.Properties))
		for i, p := range *req.Properties {
			props[i] = modelcore.Property{Name: p.Name, Kind: p.Kind, Value: p.Value}
		}
		changes["properties"] = props
	}
	if req.SystemIDs != nil {
		refs := make([]*vo.SystemVO, len(*req.SystemIDs))
		for i, id := range *req.SystemIDs {
			refs[i] = &vo.SystemVO{ID: id}
		}
		var hint map[string]string
		if req.SystemTitles != nil {
			hint = *req.SystemTitles
		}
		systems, titles := resolveSystemRefs(ctx, refs, hint)
		changes["system_ids"] = systemIDsOf(systems)
		changes["system_titles"] = titles
	}
}

// checkResubmittedLinks applies a submitter edit's reference rules to a session being
// resubmitted. It writes the response when it returns false.
func checkResubmittedLinks(c *gin.Context, session *editsession.Session, newRecord bool) bool {
	req, err := fieldsToPatchRequest(session.Fields)
	if err != nil {
		writeDataError(c, err, http.StatusBadRequest, "invalid_session")
		return false
	}
	existing, err := data.GetVolume(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "query_failed")
		return false
	}
	// A volume that was never published has no links yet, so every one is checked.
	if existing == nil {
		existing = &vo.VolumeVO{ID: c.Param("id")}
	}
	if !checkPatchReferences(c, existing, req, authz.Viewer(c)) {
		return false
	}
	if !newRecord {
		return true
	}
	// A new volume's format and property names reach review as a create would carry them.
	var format string
	if req.Format != nil {
		format = *req.Format
	}
	var properties []propertyRequest
	if req.Properties != nil {
		properties = *req.Properties
	}
	if err := checkVocabulary(c.Request.Context(), format, properties, nil); err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "query_failed")
		return false
	}
	return true
}

// isNewRecord reports whether version is of a never-published volume: a submission with no base
// version, as pending_queue.go reads it.
func isNewRecord(versions []*vo.VolumeVersionVO, version int) bool {
	for _, v := range versions {
		if v.Version == version {
			return v.BaseVersion == nil
		}
	}
	return false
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
func resubmitVolumeVersion(c *gin.Context, assetsClient *assets.Client, editSessions *editsession.Store) {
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
		found, err := data.ListVolumeVersions(c.Request.Context(), c.Param("id"), data.VersionReader{UserID: authz.Viewer(c)})
		refs := make([]versionRef, len(found))
		for i, v := range found {
			refs[i] = versionRef{v.Version, v.ID, v.SubmissionID, string(v.State)}
		}
		if !guardEdits(c, refs, err, version) {
			return
		}
		newRecord := isNewRecord(found, version)
		digests, ok := checkStagedFiles(c, assetsClient, session.StagedCoverAssetId, session.SampleAssetIds)
		if !ok {
			return
		}
		if changes, err = sessionChanges(c.Request.Context(), sessionKey, session, newRecord); err != nil {
			writeDataError(c, err, http.StatusBadRequest, "invalid_session")
			return
		}
		// The copy keeps the returned version's digests, so replaced files need new ones.
		if session.StagedCoverAssetId != "" {
			changes["staged_cover_digest"] = digests.cover
		}
		if len(session.SampleAssetIds) > 0 {
			changes["staged_sample_digests"] = digests.samples
		}
		if !checkResubmittedLinks(c, session, newRecord) {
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
