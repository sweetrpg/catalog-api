package server

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/getsentry/sentry-go"
	"github.com/gin-contrib/cache/persistence"
	"github.com/gin-gonic/gin"
	"github.com/google/jsonapi"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-data.go/data"
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/common.go/logging"
)

// entityFieldAccessor reads/writes one patchable string field on a live entity VO - used to
// build the "updated" record from a PATCH request's present, known fields.
type entityFieldAccessor[T any] struct {
	get func(*T) string
	set func(*T, string)
}

// entityArrayFieldAccessor is entityFieldAccessor's counterpart for a patchable []string field
// (e.g. license tags) - a separate map rather than widening entityFieldAccessor itself, since
// every existing field on every entity is a plain string and this keeps that common case
// untyped-any-free.
type entityArrayFieldAccessor[T any] struct {
	get func(*T) []string
	set func(*T, []string)
}

// entityVersionAPIConfig wires the generic version-based patch/review/rollback flow below (shared
// across publisher, studio, person, license, and system - the meta+version model
// volumes_patch.go/volumes_versions.go implement bespoke for volumes, predating this shared
// type) to one entity type's real data-layer calls and patchable field accessors. This replaced
// the former entity_patch.go's proposed_changes-based generic mechanism once every type using it
// migrated onto the version model (task group 7).
type entityVersionAPIConfig[T any, V any] struct {
	recordType string
	// listPath is this type's top-level list route (e.g. "/persons") - invalidated, along with
	// the affected record's own "<listPath>/<id>", whenever create/patch/accept changes what a
	// GET to either would return. Response caching (cache.CachePage) predates the version model;
	// nothing in this generic flow invalidated it before, so a newly created record (or an
	// applied/accepted edit) stayed invisible in list/detail responses for the rest of
	// CACHE_TTLS' window.
	listPath      string
	fields        map[string]entityFieldAccessor[T]
	arrayFields   map[string]entityArrayFieldAccessor[T]
	get           func(c *gin.Context, id string) (*T, error)
	create        func(c *gin.Context, entity *T, createdBy string) (*string, error)
	createPending func(c *gin.Context, entity *T, submittedBy string) (*string, error)
	// setUpdatedBy names the editor; the data layer stores it as the version's submitted_by.
	setUpdatedBy      func(entity *T, userID string)
	createVersion     func(c *gin.Context, id string, entity *T, state catalogmodels.VersionState) (*V, error)
	listVersions      func(c *gin.Context, id string, reader data.VersionReader) ([]*V, error)
	getVersion        func(c *gin.Context, id string, version int, reader data.VersionReader) (*V, error)
	acceptVersion     func(c *gin.Context, id string, version int, selectedFields []string, reviewedBy string, reviewNote *string) (*V, []string, error)
	rejectVersion     func(c *gin.Context, id string, version int, reviewedBy string, reviewNote *string) error
	setCurrentVersion func(c *gin.Context, id string, version int) (*V, error)
	softDelete        func(c *gin.Context, id string, deletedBy string) error
	restore           func(c *gin.Context, id string) error
	versionState      func(*V) string
	versionNumber     func(*V) int
	baseVersion       func(*V) *int
	versionRef        func(*V) versionRef
	// onPublishEvent is called after successful persistence to publish events.
	// action is one of: "created", "updated", "deleted".
	// data is the entity's current state (or null for delete).
	onPublishEvent func(c *gin.Context, id string, revision int, action string, data T)
}

// createEntityVersion creates a brand-new record: live for editor and admin, and for a submitter
// either live or pending review, per createsPending.
//
//	@Summary		Create a record
//	@Description	Live for editor and admin. A submitter's create waits for review while gating is on.
//	@Tags			entities
//	@Accept			json
//	@Produce		json
//	@Param			request	body	object	true	"Record fields"
//	@Success		201	{object}	object
//	@Success		202	{object}	pendingCreateResponse
//	@Failure		400		{object}	apiv.ErrorVO	"error: invalid_request, field_too_long, too_many_items"
//	@Failure		413		{object}	apiv.ErrorVO	"error: body_too_large (JSON body over 1 MiB)"
//	@Failure		500	{object}	apiv.ErrorVO
//	@Failure		503	{object}	apiv.ErrorVO
//	@Router			/publishers [post]
//	@Router			/studios [post]
//	@Router			/persons [post]
//	@Router			/licenses [post]
func createEntityVersion[T any, V any](cfg entityVersionAPIConfig[T, V], store persistence.CacheStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		var entity T
		logging.Logger.Debug("createEntityVersion: enter", "recordType", cfg.recordType)
		if err := c.ShouldBindJSON(&entity); err != nil {
			c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: err.Error()})
			return
		}

		if e := entityLimitError(cfg, &entity, nil); e != nil {
			writeLimitError(c, e)
			return
		}

		pending, ok := createsPending(c)
		if !ok {
			return
		}
		var id *string
		var err error
		if pending {
			err = withSlot(c, cfg.recordType, func() (string, int, error) {
				created, err := cfg.createPending(c, &entity, authz.Viewer(c))
				if err != nil || created == nil {
					return "", 0, err
				}
				id = created
				return *created, 1, nil
			})
		} else {
			id, err = cfg.create(c, &entity, authz.Viewer(c))
		}
		if err != nil {
			sentry.CaptureException(err)
			writeDataError(c, err, http.StatusInternalServerError, "create_failed")
			return
		}
		if id == nil {
			c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "create_failed", Message: "no id returned"})
			return
		}
		// Nothing public changed yet: caches and the created event wait for the accept.
		if pending {
			writePendingCreate(c, *id)
			return
		}
		invalidateCachedPaths(store, cfg.listPath, cfg.listPath+"/"+*id)

		result, err := cfg.get(c, *id)
		if err != nil {
			sentry.CaptureException(err)
			c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "query_failed", Message: internalMessage(c, err)})
			return
		}

		if cfg.onPublishEvent != nil && result != nil {
			cfg.onPublishEvent(c, *id, 1, "created", *result)
		}

		c.Writer.Header().Set("Content-type", jsonapi.MediaType)
		c.Writer.WriteHeader(http.StatusCreated)
		if err := jsonapi.MarshalPayload(c.Writer, result); err != nil {
			sentry.CaptureException(err)
		}
	}
}

// bulkCreateResult is one entry's outcome in a bulkCreateEntityVersion response - success/id for
// a created record, or an error message, never both.
type bulkCreateResult struct {
	Success bool    `json:"success"`
	ID      *string `json:"id,omitempty"`
	Error   *string `json:"error,omitempty"`
}

// bulkCreateEntityVersion creates N brand-new records from a single request, mirroring
// createEntityVersion per entry rather than reusing it directly (createEntityVersion writes its
// own response per call; this needs to collect N outcomes into one response instead). Each entry
// succeeds or fails independently - one bad entry (e.g. a blank required field) does not block
// the rest of the batch, per catalog-entity-bulk-add's spec. If cfg.fields has a "name" field
// (every current bulk-create consumer, e.g. Person, keys its required display name that way),
// a blank value fails that entry before ever reaching cfg.create - this generic engine has no
// other validation of its own.
//
//	@Summary		Create many persons
//	@Description	editor/admin only. Each entry succeeds or fails on its own.
//	@Tags			entities
//	@Accept			json
//	@Produce		json
//	@Param			request	body	[]object	true	"Records"
//	@Success		200	{object}	map[string][]bulkCreateResult
//	@Failure		400	{object}	apiv.ErrorVO
//	@Router			/persons/bulk [post]
func bulkCreateEntityVersion[T any, V any](cfg entityVersionAPIConfig[T, V]) gin.HandlerFunc {
	return func(c *gin.Context) {
		var rawEntries []json.RawMessage
		logging.Logger.Debug("bulkCreateEntityVersion: enter", "recordType", cfg.recordType)
		if err := c.ShouldBindJSON(&rawEntries); err != nil {
			c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: err.Error()})
			return
		}

		createdBy := authz.Viewer(c)
		results := make([]bulkCreateResult, len(rawEntries))
		for i, raw := range rawEntries {
			var entity T
			if err := json.Unmarshal(raw, &entity); err != nil {
				msg := err.Error()
				results[i] = bulkCreateResult{Error: &msg}
				continue
			}

			if nameField, ok := cfg.fields["name"]; ok && nameField.get(&entity) == "" {
				msg := "name is required"
				results[i] = bulkCreateResult{Error: &msg}
				continue
			}

			if e := entityLimitError(cfg, &entity, nil); e != nil {
				results[i] = bulkCreateResult{Error: &e.message}
				continue
			}

			id, err := cfg.create(c, &entity, createdBy)
			if err != nil {
				sentry.CaptureException(err)
				msg := internalMessage(c, err)
				results[i] = bulkCreateResult{Error: &msg}
				continue
			}
			if id == nil {
				msg := "no id returned"
				results[i] = bulkCreateResult{Error: &msg}
				continue
			}
			publishCurrentEntity(c, cfg, *id, "created", 1)
			results[i] = bulkCreateResult{Success: true, ID: id}
		}

		c.JSON(http.StatusOK, gin.H{"results": results})
	}
}

// patchEntityVersion edits an entity, or submits an edit for review, creating a version either
// way - the version-model counterpart of patchEntity.
//
//	@Summary		Edit a record
//	@Description	Applied at once for editor and admin; a submitter's edit waits for review.
//	@Tags			entities
//	@Accept			json
//	@Produce		json
//	@Param			id	path	string	true	"Record ID"
//	@Param			request	body	object	true	"Changed fields"
//	@Success		200	{object}	object
//	@Success		202	{object}	submittedVersionResponse
//	@Failure		400		{object}	apiv.ErrorVO	"error: invalid_request, field_too_long, too_many_items"
//	@Failure		413		{object}	apiv.ErrorVO	"error: body_too_large (JSON body over 1 MiB)"
//	@Failure		404	{object}	apiv.ErrorVO
//	@Failure		500	{object}	apiv.ErrorVO
//	@Router			/publishers/{id} [patch]
//	@Router			/studios/{id} [patch]
//	@Router			/persons/{id} [patch]
//	@Router			/licenses/{id} [patch]
func patchEntityVersion[T any, V any](cfg entityVersionAPIConfig[T, V], store persistence.CacheStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.Param("id")

		logging.Logger.Debug("patchEntityVersion: enter", "recordType", cfg.recordType, "id", id)

		// Bound to json.RawMessage rather than *string so a field can be either a string
		// (cfg.fields) or an array (cfg.arrayFields, e.g. license tags) - each raw value is
		// unmarshaled against whichever map recognizes its key below.
		stringValues, arrayValues, ok := bindPatchFields(c, cfg)
		if !ok {
			return
		}
		if len(stringValues)+len(arrayValues) == 0 {
			c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: "no recognized fields to change"})
			return
		}

		existing, err := cfg.get(c, id)
		if err != nil {
			sentry.CaptureException(err)
			c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "query_failed", Message: internalMessage(c, err)})
			return
		}
		if existing == nil {
			c.JSON(http.StatusNotFound, apiv.ErrorVO{})
			return
		}

		updated := *existing
		for field, value := range stringValues {
			cfg.fields[field].set(&updated, value)
		}
		for field, value := range arrayValues {
			cfg.arrayFields[field].set(&updated, value)
		}

		if e := entityLimitError(cfg, &updated, existing); e != nil {
			writeLimitError(c, e)
			return
		}

		// updated is a copy of the live record, which still names its last editor.
		cfg.setUpdatedBy(&updated, authz.Viewer(c))

		roles := authz.Roles(c)
		state := catalogmodels.VersionStateSubmitted
		if authz.HasRole(roles, authz.RoleAdmin) || authz.HasRole(roles, authz.RoleEditor) {
			state = catalogmodels.VersionStateLive
		}

		var version *V
		submit := func() (string, int, error) {
			version, err = cfg.createVersion(c, id, &updated, state)
			if err != nil || version == nil {
				return "", 0, err
			}
			return id, cfg.versionNumber(version), nil
		}
		if state == catalogmodels.VersionStateSubmitted {
			err = withSlot(c, cfg.recordType, submit)
		} else {
			_, _, err = submit()
		}
		if err != nil {
			sentry.CaptureException(err)
			writeDataError(c, err, http.StatusInternalServerError, "update_failed")
			return
		}
		if version == nil {
			c.JSON(http.StatusNotFound, apiv.ErrorVO{})
			return
		}

		if state != catalogmodels.VersionStateLive {
			c.JSON(http.StatusAccepted, submittedVersionResponse{
				Version: cfg.versionNumber(version), State: cfg.versionState(version),
				Message: "Change submitted for review",
			})
			return
		}
		invalidateCachedPaths(store, cfg.listPath, cfg.listPath+"/"+id)

		result, err := cfg.get(c, id)
		if err != nil {
			sentry.CaptureException(err)
			c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "query_failed", Message: internalMessage(c, err)})
			return
		}

		if cfg.onPublishEvent != nil && result != nil {
			cfg.onPublishEvent(c, id, cfg.versionNumber(version), "updated", *result)
		}

		c.Writer.Header().Set("Content-type", jsonapi.MediaType)
		c.Writer.WriteHeader(http.StatusOK)
		if err := jsonapi.MarshalPayload(c.Writer, result); err != nil {
			sentry.CaptureException(err)
		}
	}
}

// deleteEntity soft-deletes a record - admin only (see rollbackRoles' gate on the caller's
// route registration). Idempotent: deleting an already-deleted record just re-stamps
// deleted_at/deleted_by, matching data.softDelete's own idempotent behavior.
//
//	@Summary		Delete a record
//	@Description	admin only. Soft delete.
//	@Tags			entities
//	@Produce		json
//	@Param			id	path	string	true	"Record ID"
//	@Success		204
//	@Failure		404	{object}	apiv.ErrorVO
//	@Failure		500	{object}	apiv.ErrorVO
//	@Router			/publishers/{id} [delete]
//	@Router			/studios/{id} [delete]
//	@Router			/persons/{id} [delete]
//	@Router			/licenses/{id} [delete]
func deleteEntity[T any, V any](cfg entityVersionAPIConfig[T, V], store persistence.CacheStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.Param("id")
		existing, err := cfg.get(c, id)
		if err != nil {
			sentry.CaptureException(err)
			c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "query_failed", Message: internalMessage(c, err)})
			return
		}
		if existing == nil {
			c.JSON(http.StatusNotFound, apiv.ErrorVO{})
			return
		}
		if err := cfg.softDelete(c, id, authz.Viewer(c)); err != nil {
			logging.Logger.Debug("deleteEntity: enter", "recordType", cfg.recordType, "id", id)
			sentry.CaptureException(err)
			c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "delete_failed", Message: internalMessage(c, err)})
			return
		}

		if cfg.onPublishEvent != nil {
			var zeroVal T
			cfg.onPublishEvent(c, id, 0, "deleted", zeroVal)
		}

		invalidateCachedPaths(store, cfg.listPath, cfg.listPath+"/"+id)
		c.Status(http.StatusNoContent)
	}
}

// restoreEntity clears a soft-deleted record's deletion - admin only.
//
//	@Summary		Restore a deleted record
//	@Description	admin only.
//	@Tags			entities
//	@Produce		json
//	@Param			id	path	string	true	"Record ID"
//	@Success		200	{object}	object
//	@Failure		404	{object}	apiv.ErrorVO
//	@Failure		500	{object}	apiv.ErrorVO
//	@Router			/publishers/{id}/restore [post]
//	@Router			/studios/{id}/restore [post]
//	@Router			/persons/{id}/restore [post]
//	@Router			/licenses/{id}/restore [post]
func restoreEntity[T any, V any](cfg entityVersionAPIConfig[T, V], store persistence.CacheStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.Param("id")
		existing, err := cfg.get(c, id)
		if err != nil {
			sentry.CaptureException(err)
			c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "query_failed", Message: internalMessage(c, err)})
			return
		}
		if existing == nil {
			c.JSON(http.StatusNotFound, apiv.ErrorVO{})
			return
		}
		if err := cfg.restore(c, id); err != nil {
			logging.Logger.Debug("restoreEntity: enter", "recordType", cfg.recordType, "id", id)
			sentry.CaptureException(err)
			c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "restore_failed", Message: internalMessage(c, err)})
			return
		}
		invalidateCachedPaths(store, cfg.listPath, cfg.listPath+"/"+id)
		publishCurrentEntity(c, cfg, id, "updated", 0)
		result, err := cfg.get(c, id)
		if err != nil {
			sentry.CaptureException(err)
			c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "query_failed", Message: internalMessage(c, err)})
			return
		}
		c.Writer.Header().Set("Content-type", jsonapi.MediaType)
		c.Writer.WriteHeader(http.StatusOK)
		if err := jsonapi.MarshalPayload(c.Writer, result); err != nil {
			sentry.CaptureException(err)
		}
	}
}

func entityVersionParam(c *gin.Context) (int, bool) {
	version, err := strconv.Atoi(c.Param("version"))
	if err != nil || version < 1 {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: "version must be a positive integer"})
		return 0, false
	}
	return version, true
}

// listEntityVersions lists a record's version history, newest first.
//
//	@Summary		List versions
//	@Description	Newest first. Only editor and admin see other people's unpublished versions.
//	@Tags			entities
//	@Produce		json
//	@Param			id	path	string	true	"Record ID"
//	@Success		200	{array}	object
//	@Failure		500	{object}	apiv.ErrorVO
//	@Router			/publishers/{id}/versions [get]
//	@Router			/studios/{id}/versions [get]
//	@Router			/persons/{id}/versions [get]
//	@Router			/licenses/{id}/versions [get]
func listEntityVersions[T any, V any](cfg entityVersionAPIConfig[T, V]) gin.HandlerFunc {
	return func(c *gin.Context) {
		versions, err := cfg.listVersions(c, c.Param("id"), versionReader(c))
		if err != nil {
			sentry.CaptureException(err)
			c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "query_failed", Message: internalMessage(c, err)})
			return
		}
		c.JSON(http.StatusOK, versions)
	}
}

// getEntityVersion fetches one version's full field snapshot.
//
//	@Summary		Get a version
//	@Description	A version the caller may not see is 404.
//	@Tags			entities
//	@Produce		json
//	@Param			id	path	string	true	"Record ID"
//	@Param			version	path	int	true	"Version number"
//	@Success		200	{object}	object
//	@Failure		400	{object}	apiv.ErrorVO
//	@Failure		404	{object}	apiv.ErrorVO
//	@Failure		500	{object}	apiv.ErrorVO
//	@Router			/publishers/{id}/versions/{version} [get]
//	@Router			/studios/{id}/versions/{version} [get]
//	@Router			/persons/{id}/versions/{version} [get]
//	@Router			/licenses/{id}/versions/{version} [get]
func getEntityVersion[T any, V any](cfg entityVersionAPIConfig[T, V]) gin.HandlerFunc {
	return func(c *gin.Context) {
		version, ok := entityVersionParam(c)
		if !ok {
			return
		}
		result, err := cfg.getVersion(c, c.Param("id"), version, versionReader(c))
		if err != nil {
			sentry.CaptureException(err)
			c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "query_failed", Message: internalMessage(c, err)})
			return
		}
		if result == nil {
			c.JSON(http.StatusNotFound, apiv.ErrorVO{})
			return
		}
		c.JSON(http.StatusOK, result)
	}
}

// acceptEntityVersion accepts a submitted version, in full or in part.
//
//	@Summary		Accept a version
//	@Description	editor/admin only. Accepts all fields, or those named.
//	@Tags			entities
//	@Accept			json
//	@Produce		json
//	@Param			id	path	string	true	"Record ID"
//	@Param			version	path	int	true	"Version number"
//	@Param			request	body	acceptVersionRequest	false	"Fields to accept"
//	@Success		200	{object}	reviewVersionResponse
//	@Failure		400	{object}	apiv.ErrorVO
//	@Failure		404	{object}	apiv.ErrorVO
//	@Failure		409	{object}	apiv.ErrorVO
//	@Failure		500	{object}	apiv.ErrorVO
//	@Router			/publishers/{id}/versions/{version}/accept [post]
//	@Router			/studios/{id}/versions/{version}/accept [post]
//	@Router			/persons/{id}/versions/{version}/accept [post]
//	@Router			/licenses/{id}/versions/{version}/accept [post]
func acceptEntityVersion[T any, V any](cfg entityVersionAPIConfig[T, V], store persistence.CacheStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.Param("id")
		version, ok := entityVersionParam(c)
		if !ok {
			return
		}
		var req acceptVersionRequest
		logging.Logger.Debug("acceptEntityVersion: enter", "recordType", cfg.recordType, "id", id)
		if err := c.ShouldBindJSON(&req); err != nil && err.Error() != "EOF" {
			c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: err.Error()})
			return
		}
		var selectedFields []string
		if req.Fields != nil {
			selectedFields = *req.Fields
		}
		// Only volumes have links to keep; ignoring a veto would accept what the reviewer refused.
		if !req.Vetoes.empty() {
			c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_veto", Message: "this record type takes no vetoes"})
			return
		}
		// Read before the accept: a version with no base publishes the record for the first time.
		submitted, err := cfg.getVersion(c, id, version, internalReader)
		if err != nil {
			writeDataError(c, err, http.StatusInternalServerError, "query_failed")
			return
		}
		var base *int
		if submitted != nil {
			base = cfg.baseVersion(submitted)
		}
		accepted, conflicts, err := cfg.acceptVersion(c, id, version, selectedFields, authz.Viewer(c), nil)
		if err != nil {
			sentry.CaptureException(err)
			writeDataError(c, err, http.StatusBadRequest, "accept_failed")
			return
		}

		if cfg.onPublishEvent != nil {
			result, err := cfg.get(c, id)
			if err == nil && result != nil {
				cfg.onPublishEvent(c, id, cfg.versionNumber(accepted), publishAction(base), *result)
			}
		}

		invalidateCachedPaths(store, cfg.listPath, cfg.listPath+"/"+id)
		c.JSON(http.StatusOK, reviewVersionResponse{
			Version: cfg.versionNumber(accepted), State: cfg.versionState(accepted), Conflicts: conflicts,
		})
	}
}

// rejectEntityVersion rejects a submitted version in full.
//
//	@Summary		Reject a version
//	@Description	editor/admin only.
//	@Tags			entities
//	@Accept			json
//	@Produce		json
//	@Param			id	path	string	true	"Record ID"
//	@Param			version	path	int	true	"Version number"
//	@Param			request	body	rejectVersionRequest	false	"Note and mode"
//	@Success		200	{object}	reviewVersionResponse
//	@Failure		400	{object}	apiv.ErrorVO
//	@Failure		404	{object}	apiv.ErrorVO
//	@Failure		409	{object}	apiv.ErrorVO
//	@Failure		500	{object}	apiv.ErrorVO
//	@Router			/publishers/{id}/versions/{version}/reject [post]
//	@Router			/studios/{id}/versions/{version}/reject [post]
//	@Router			/persons/{id}/versions/{version}/reject [post]
//	@Router			/licenses/{id}/versions/{version}/reject [post]
func rejectEntityVersion[T any, V any](cfg entityVersionAPIConfig[T, V]) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.Param("id")
		version, ok := entityVersionParam(c)
		if !ok {
			return
		}
		var req rejectVersionRequest
		if err := c.ShouldBindJSON(&req); err != nil && err.Error() != "EOF" {
			logging.Logger.Debug("rejectEntityVersion: enter", "recordType", cfg.recordType, "id", id)
			c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: err.Error()})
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
		state, err := applyRejection(c.Request.Context(), mode, cfg.recordType, id, version, authz.Viewer(c), note, func() error {
			return cfg.rejectVersion(c, id, version, authz.Viewer(c), note)
		})
		if err != nil {
			sentry.CaptureException(err)
			writeDataError(c, err, http.StatusBadRequest, "reject_failed")
			return
		}
		c.JSON(http.StatusOK, reviewVersionResponse{Version: version, State: string(state)})
	}
}

// retractEntityVersion lets the original submitter withdraw their submitted or returned version.
//
//	@Summary		Retract a submission
//	@Description	The submitter only. Withdraws a submitted or returned version.
//	@Tags			entities
//	@Produce		json
//	@Param			id	path	string	true	"Record ID"
//	@Param			version	path	int	true	"Version number"
//	@Success		200	{object}	reviewVersionResponse
//	@Failure		400	{object}	apiv.ErrorVO
//	@Failure		404	{object}	apiv.ErrorVO
//	@Failure		409	{object}	apiv.ErrorVO
//	@Failure		500	{object}	apiv.ErrorVO
//	@Router			/publishers/{id}/versions/{version}/retract [post]
//	@Router			/studios/{id}/versions/{version}/retract [post]
//	@Router			/persons/{id}/versions/{version}/retract [post]
//	@Router			/licenses/{id}/versions/{version}/retract [post]
func retractEntityVersion[T any, V any](cfg entityVersionAPIConfig[T, V]) gin.HandlerFunc {
	return func(c *gin.Context) {
		withdrawSubmission(c, cfg.recordType)
	}
}

// setCurrentEntityVersion rolls a record back (or forward) to an arbitrary existing version.
//
//	@Summary		Set the current version
//	@Description	admin only.
//	@Tags			entities
//	@Produce		json
//	@Param			id	path	string	true	"Record ID"
//	@Param			version	path	int	true	"Version number"
//	@Success		200	{object}	object
//	@Failure		400	{object}	apiv.ErrorVO
//	@Failure		404	{object}	apiv.ErrorVO
//	@Failure		500	{object}	apiv.ErrorVO
//	@Router			/publishers/{id}/versions/{version}/current [post]
//	@Router			/studios/{id}/versions/{version}/current [post]
//	@Router			/persons/{id}/versions/{version}/current [post]
//	@Router			/licenses/{id}/versions/{version}/current [post]
func setCurrentEntityVersion[T any, V any](cfg entityVersionAPIConfig[T, V]) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.Param("id")
		version, ok := entityVersionParam(c)
		if !ok {
			return
		}
		result, err := cfg.setCurrentVersion(c, id, version)
		if err != nil {
			sentry.CaptureException(err)
			writeDataError(c, err, http.StatusBadRequest, "rollback_failed")
			return
		}
		if result == nil {
			c.JSON(http.StatusNotFound, apiv.ErrorVO{})
			return
		}
		publishCurrentEntity(c, cfg, id, "updated", cfg.versionNumber(result))
		c.JSON(http.StatusOK, result)
	}
}

// bindPatchFields reads the body's recognized fields. It writes the response when ok is false.
func bindPatchFields[T any, V any](c *gin.Context, cfg entityVersionAPIConfig[T, V]) (map[string]string, map[string][]string, bool) {
	var req map[string]json.RawMessage
	if err := c.ShouldBindJSON(&req); err != nil && err.Error() != "EOF" {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: err.Error()})
		return nil, nil, false
	}

	stringValues := make(map[string]string, len(req))
	arrayValues := make(map[string][]string, len(req))
	for field, raw := range req {
		if len(raw) == 0 || string(raw) == "null" {
			continue
		}
		if _, known := cfg.fields[field]; known {
			var s string
			if err := json.Unmarshal(raw, &s); err != nil {
				c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: field + ": " + err.Error()})
				return nil, nil, false
			}
			stringValues[field] = s
			continue
		}
		if _, known := cfg.arrayFields[field]; known {
			var a []string
			if err := json.Unmarshal(raw, &a); err != nil {
				c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: field + ": " + err.Error()})
				return nil, nil, false
			}
			arrayValues[field] = a
		}
	}
	return stringValues, arrayValues, true
}
