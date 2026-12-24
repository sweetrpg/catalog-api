package server

import (
	"net/http"

	"github.com/getsentry/sentry-go"
	"github.com/gin-contrib/cache"
	"github.com/gin-contrib/cache/persistence"
	"github.com/gin-gonic/gin"
	"github.com/google/jsonapi"
	"github.com/sweetrpg/api-core.go/tracing"
	apiutil "github.com/sweetrpg/api-core.go/util"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/assets"
	"github.com/sweetrpg/catalog-api/cachettl"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-api/editsession"
	"github.com/sweetrpg/catalog-api/internal/events"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/common.go/logging"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	oteltrace "go.opentelemetry.io/otel/trace"
)

// volumeEventPublisher is the NATS JetStream publisher for volume events, set by setupVolumeHandlers.
var volumeEventPublisher *events.Publisher

func setupVolumeHandlers(g *gin.Engine, store persistence.CacheStore, ttls cachettl.Config, authzClient *authz.Client, assetsClient *assets.Client, editSessions *editsession.Store, eventPublisher *events.Publisher) {
	volumeEventPublisher = eventPublisher
	logging.Logger.Info("Setting up volume endpoint handlers...")
	ttl := ttls.TTL("volumes")
	g.GET("/volumes", cache.CachePage(store, ttl, listVolumes))
	g.GET("/volumes/tags", cache.CachePage(store, ttl, getVolumeTags))
	g.GET("/volumes/:id", cache.CachePage(store, ttl, getVolume))
	versionReads := resolveVersionReader(authzClient)
	g.GET("/volumes/:id/versions", versionReads, listVolumeVersions)
	g.GET("/volumes/:id/versions/:version", versionReads, getVolumeVersion)
	g.GET("/volumes/:id/contributions", cache.CachePage(store, ttls.TTL("contributions"), getVolumeContributions))
	g.GET("/volumes/:id/reviews", cache.CachePage(store, ttls.TTL("reviews"), getVolumeReviews))
	// g.GET("/volumes/:id/volumes", cache.CachePage(store, ttl, getVolumeVolumes))

	writeRoles := authz.RequireAnyRole(authzClient, constants.ServiceName, authz.RoleAdmin, authz.RoleEditor, authz.RoleSubmitter)
	// Public: clients need it to choose which form flow to show.
	g.GET("/submission-settings", getSubmissionSettings)
	setupDraftHandlers(g, writeRoles)
	g.GET("/my-submissions/decided", writeRoles, listMyDecidedSubmissions)
	g.POST("/volumes", writeRoles, func(c *gin.Context) {
		createVolume(c, assetsClient, store)
	})
	g.PATCH("/volumes/:id", writeRoles, func(c *gin.Context) {
		patchVolume(c, store)
	})
	g.POST("/volumes/:id/finalize-session", writeRoles, func(c *gin.Context) {
		finalizeVolumeSession(c, assetsClient, editSessions, store)
	})

	reviewRoles := authz.RequireAnyRole(authzClient, constants.ServiceName, authz.RoleAdmin, authz.RoleEditor)

	g.GET("/review-queue/unfinished", reviewRoles, listUnfinishedBundles)
	g.GET("/review-queue/unfinished-combined", reviewRoles, listUnfinishedCombined)
	g.GET("/review-queue/edits", reviewRoles, privateResponse, listEditedRecords)
	g.GET("/review-queue/pending", writeRoles, privateResponse, listPendingSubmissions)
	g.GET("/review-queue/pending-count", reviewRoles, privateResponse, countPendingSubmissions)
	g.GET("/review-queue/name-matches", writeRoles, privateResponse, listNameMatches)
	g.DELETE("/volumes/:id/versions/:version/accept", reviewRoles, cancelBundleAccept)
	g.POST("/volumes/:id/versions/:version/accept", reviewRoles, func(c *gin.Context) {
		acceptVolumeVersion(c, assetsClient, store)
	})
	g.DELETE("/volumes/:id/versions/:version/reject", reviewRoles, cancelBundleAccept)
	g.POST("/volumes/:id/versions/:version/reject", reviewRoles, func(c *gin.Context) {
		rejectVolumeVersion(c, store)
	})
	g.POST("/volumes/:id/versions/:version/retract", writeRoles, retractVolumeVersion)
	g.POST("/volumes/:id/versions/:version/resubmit", writeRoles, func(c *gin.Context) {
		resubmitVolumeVersion(c, assetsClient, editSessions)
	})
	g.POST("/volumes/:id/versions/:version/pull-back", writeRoles, func(c *gin.Context) {
		pullBackVolumeVersion(c, editSessions)
	})

	rollbackRoles := authz.RequireAnyRole(authzClient, constants.ServiceName, authz.RoleAdmin)
	g.POST("/volumes/:id/versions/:version/current", rollbackRoles, setCurrentVolumeVersion)
	g.DELETE("/volumes/:id", rollbackRoles, func(c *gin.Context) {
		deleteVolume(c, store)
	})
	g.POST("/volumes/:id/restore", rollbackRoles, func(c *gin.Context) {
		restoreVolume(c, store)
	})
}

// Get a volume's contributions.
//
//	@Summary		Get volume contributions
//	@Description	Lists every contribution (person credit) for a single volume, filtered at the
//	@Description	query layer rather than by fetching the whole /contributions collection.
//	@Tags			volumes
//	@Produce		json
//	@Param			id		path		string	true	"Volume ID"
//	@Success		200		{object}	interface{}
//	@Failure		500		{object}	interface{}
//	@Router			/volumes/{id}/contributions [get]
func getVolumeContributions(c *gin.Context) {
	id := c.Param("id")

	_, span := otel.Tracer("volumes").Start(c.Request.Context(), "list-volume-contributions", oteltrace.WithAttributes(attribute.String("id", id)))
	vos, err := data.QueryContributionsByVolume(c.Request.Context(), id)
	span.End()
	if err != nil {
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": internalMessage(c, err)})
		return
	}

	c.Writer.Header().Set("Content-type", jsonapi.MediaType)
	if err := jsonapi.MarshalPayload(c.Writer, vos); err != nil {
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": internalMessage(c, err)})
	}
}

// Get a volume's reviews.
//
//	@Summary		Get volume reviews
//	@Description	Lists every review for a single volume, filtered at the query layer rather than
//	@Description	by fetching the whole /reviews collection. catalog-data has no ReviewsByVolume
//	@Description	helper, so this scopes the shared QueryReviews with a volume_id $in filter -
//	@Description	same approach as getPublisherVolumes.
//	@Tags			volumes
//	@Produce		json
//	@Param			id		path		string	true	"Volume ID"
//	@Success		200		{object}	interface{}
//	@Failure		400		{object}	interface{}
//	@Failure		500		{object}	interface{}
//	@Router			/volumes/{id}/reviews [get]
func getVolumeReviews(c *gin.Context) {
	id := c.Param("id")

	params, ok := listParams(c, nestedFixedFields)
	if !ok {
		return
	}

	inOp := "$in"
	params.Filter = []apiutil.Filter{{
		Field:     "volume_id",
		Operation: &inOp,
		Value:     []string{id},
	}}

	span := tracing.BuildSpanWithParams(c.Request.Context(), "volumes", "list-volume-reviews", params)
	vos, err := data.QueryReviews(c.Request.Context(), params)
	span.End()
	if err != nil {
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": internalMessage(c, err)})
		return
	}

	c.Writer.Header().Set("Content-type", jsonapi.MediaType)
	if err := jsonapi.MarshalPayload(c.Writer, vos); err != nil {
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": internalMessage(c, err)})
	}
}

// Soft-delete a volume - admin only.
//
//	@Summary		Delete a volume
//	@Description	Soft-deletes a volume, hiding it from list/browse/picker reads without removing it.
//	@Tags			volumes
//	@Param			id		path		string			true	"Volume ID"
//	@Success		204		{object}	interface{}
//	@Failure		404		{object}	interface{}
//	@Failure		500		{object}	interface{}
//	@Router			/volumes/{id} [delete]
func deleteVolume(c *gin.Context, store persistence.CacheStore) {
	id := c.Param("id")
	logging.Logger.Debug("deleteVolume: enter", "id", id)

	existing, err := data.GetVolume(c.Request.Context(), id)
	if err != nil {
		logging.Logger.Error("deleteVolume: volume lookup failed", "id", id, "error", err)
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": internalMessage(c, err)})
		return
	}
	if existing == nil {
		logging.Logger.Debug("deleteVolume: exit", "id", id, "outcome", "not_found")
		c.JSON(http.StatusNotFound, gin.H{})
		return
	}

	if err := data.SoftDeleteVolume(c.Request.Context(), id, authz.Viewer(c)); err != nil {
		logging.Logger.Error("deleteVolume: soft delete failed", "id", id, "error", err)
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": internalMessage(c, err)})
		return
	}

	if volumeEventPublisher != nil {
		volumeEventPublisher.PublishEntityDeleted(c.Request.Context(), "volume", id)
	}

	logging.Logger.Info("deleteVolume: exit", "id", id, "outcome", "ok")
	invalidateCachedPaths(store, "/volumes", "/volumes/"+id)
	c.Status(http.StatusNoContent)
}

// Restore a soft-deleted volume - admin only.
//
//	@Summary		Restore a volume
//	@Description	Clears a soft-deleted volume's deletion, returning it to normal read paths.
//	@Tags			volumes
//	@Produce		json
//	@Param			id		path		string			true	"Volume ID"
//	@Success		200		{object}	interface{}
//	@Failure		404		{object}	interface{}
//	@Failure		500		{object}	interface{}
//	@Router			/volumes/{id}/restore [post]
func restoreVolume(c *gin.Context, store persistence.CacheStore) {
	id := c.Param("id")
	logging.Logger.Debug("restoreVolume: enter", "id", id)

	existing, err := data.GetVolume(c.Request.Context(), id)
	if err != nil {
		logging.Logger.Error("restoreVolume: volume lookup failed", "id", id, "error", err)
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": internalMessage(c, err)})
		return
	}
	if existing == nil {
		logging.Logger.Debug("restoreVolume: exit", "id", id, "outcome", "not_found")
		c.JSON(http.StatusNotFound, gin.H{})
		return
	}

	if err := data.RestoreVolume(c.Request.Context(), id, authz.Viewer(c)); err != nil {
		logging.Logger.Error("restoreVolume: restore failed", "id", id, "error", err)
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": internalMessage(c, err)})
		return
	}
	invalidateCachedPaths(store, "/volumes", "/volumes/"+id)

	publishCurrentVolume(c, id)

	result, err := data.GetVolume(c.Request.Context(), id)
	if err != nil {
		logging.Logger.Error("restoreVolume: post-restore query failed", "id", id, "error", err)
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": internalMessage(c, err)})
		return
	}
	logging.Logger.Info("restoreVolume: exit", "id", id, "outcome", "ok")
	c.Writer.Header().Set("Content-type", jsonapi.MediaType)
	if err := jsonapi.MarshalPayload(c.Writer, result); err != nil {
		sentry.CaptureException(err)
	}
}

// List volumes.
//
//	@Summary		List volumes
//	@Description	Lists the volumes in the database.
//	@Tags			volumes
//	@Produce		json
//	@Success		200		{object}	interface{}
//	@Failure		500		{object}	interface{}
//	@Router			/volumes [get]
func listVolumes(c *gin.Context) {
	params, ok := listParams(c, volumeFields)
	if !ok {
		return
	}
	logging.Logger.Debug("Listing volumes with params", "params", params)

	span := tracing.BuildSpanWithParams(c.Request.Context(), "volumes", "list-volumes", params)
	vos, err := data.QueryVolumes(c.Request.Context(), params)
	logging.Logger.Debug("Retrieved volumes", "vos", vos)
	span.End()
	if err != nil {
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": internalMessage(c, err)})
		return
	}

	total, err := data.CountVolumes(c.Request.Context(), params)
	if err != nil {
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": internalMessage(c, err)})
		return
	}

	c.Writer.Header().Set("Content-type", jsonapi.MediaType)
	if err := marshalListWithTotal(c.Writer, vos, total); err != nil {
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": internalMessage(c, err)})
	}
}

// Get a volume.
//
//	@Summary		Get a volume
//	@Description	Get the details of a volume from the database.
//	@Tags			volumes
//	@Produce		json
//	@Param			id		path		string			true	"Volume ID"
//	@Success		204		{object}	interface{}
//	@Failure		404		{object}	interface{}
//	@Failure		500		{object}	interface{}
//	@Router			/volumes/{id} [get]
func getVolume(c *gin.Context) {
	id := c.Param("id")

	_, span := otel.Tracer("volumes").Start(c.Request.Context(), "get-volume", oteltrace.WithAttributes(attribute.String("id", id)))
	vo, err := data.GetVolume(c.Request.Context(), id)
	span.End()
	if err != nil {
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": internalMessage(c, err)})
		return
	}

	if vo == nil {
		c.JSON(http.StatusNotFound, gin.H{})
		return
	}

	c.Writer.Header().Set("Content-type", jsonapi.MediaType)
	if err := jsonapi.MarshalPayload(c.Writer, vo); err != nil {
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": internalMessage(c, err)})
	}
}
