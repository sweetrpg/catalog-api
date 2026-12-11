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
	"github.com/sweetrpg/catalog-api/cachettl"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-api/internal/events"
	"github.com/sweetrpg/catalog-data.go/data"
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/common.go/logging"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	oteltrace "go.opentelemetry.io/otel/trace"
)

var publisherVersionConfig = entityVersionAPIConfig[vo.PublisherVO, vo.PublisherVersionVO]{
	recordType: "publisher",
	listPath:   "/publishers",
	get: func(c *gin.Context, id string) (*vo.PublisherVO, error) {
		return data.GetPublisher(c.Request.Context(), id)
	},
	create: func(c *gin.Context, entity *vo.PublisherVO, createdBy string) (*string, error) {
		entity.CreatedBy = createdBy
		return data.AddPublisher(c.Request.Context(), entity)
	},
	setUpdatedBy: func(v *vo.PublisherVO, userID string) { v.UpdatedBy = userID },
	createPending: func(c *gin.Context, entity *vo.PublisherVO, submittedBy string) (*string, error) {
		entity.CreatedBy = submittedBy
		return data.AddPendingPublisher(c.Request.Context(), entity, submittedBy)
	},
	createVersion: func(c *gin.Context, id string, entity *vo.PublisherVO, state catalogmodels.VersionState) (*vo.PublisherVersionVO, error) {
		return data.UpdatePublisher(c.Request.Context(), id, entity, state)
	},
	listVersions: func(c *gin.Context, id string, reader data.VersionReader) ([]*vo.PublisherVersionVO, error) {
		return data.ListPublisherVersions(c.Request.Context(), id, reader)
	},
	getVersion: func(c *gin.Context, id string, version int, reader data.VersionReader) (*vo.PublisherVersionVO, error) {
		return data.GetPublisherVersion(c.Request.Context(), id, version, reader)
	},
	acceptVersion: func(c *gin.Context, id string, version int, selectedFields []string, reviewedBy string, reviewNote *string) (*vo.PublisherVersionVO, []string, error) {
		return data.AcceptPublisherVersion(c.Request.Context(), id, version, selectedFields, reviewedBy, reviewNote)
	},
	rejectVersion: func(c *gin.Context, id string, version int, reviewedBy string, reviewNote *string) error {
		return data.RejectPublisherVersion(c.Request.Context(), id, version, reviewedBy, reviewNote)
	},
	setCurrentVersion: func(c *gin.Context, id string, version int) (*vo.PublisherVersionVO, error) {
		return data.SetCurrentPublisherVersion(c.Request.Context(), id, version, authz.Viewer(c))
	},
	softDelete: func(c *gin.Context, id string, deletedBy string) error {
		return data.SoftDeletePublisher(c.Request.Context(), id, deletedBy)
	},
	restore: func(c *gin.Context, id string) error {
		return data.RestorePublisher(c.Request.Context(), id, authz.Viewer(c))
	},
	versionState:  func(v *vo.PublisherVersionVO) string { return string(v.State) },
	versionNumber: func(v *vo.PublisherVersionVO) int { return v.Version },
	versionRef: func(v *vo.PublisherVersionVO) versionRef {
		return versionRef{v.Version, v.ID, v.SubmissionID, string(v.State)}
	},
	baseVersion: func(v *vo.PublisherVersionVO) *int { return v.BaseVersion },
	fields: map[string]entityFieldAccessor[vo.PublisherVO]{
		"name": {
			get: func(v *vo.PublisherVO) string { return v.Name },
			set: func(v *vo.PublisherVO, s string) { v.Name = s },
		},
		"address": {
			get: func(v *vo.PublisherVO) string { return v.Address },
			set: func(v *vo.PublisherVO, s string) { v.Address = s },
		},
		// Website is a plain string on the VO (catalog-objects.go v0.4.1+) - no url.Parse
		// round-trip needed here anymore.
		"website": {
			get: func(v *vo.PublisherVO) string { return v.Website },
			set: func(v *vo.PublisherVO, s string) { v.Website = s },
		},
		"notes": {
			get: func(v *vo.PublisherVO) string { return v.Notes },
			set: func(v *vo.PublisherVO, s string) { v.Notes = s },
		},
	},
}

func setupPublisherHandlers(g *gin.Engine, store persistence.CacheStore, ttls cachettl.Config, authzClient *authz.Client, eventPublisher *events.Publisher) {
	logging.Logger.Info("Setting up publisher endpoint handlers...")
	publisherVersionConfig.onPublishEvent = events.PublishPublisherEvent(eventPublisher)
	ttl := ttls.TTL("publishers")
	g.GET("/publishers", cache.CachePage(store, ttl, listPublishers))
	g.GET("/publishers/search", cache.CachePage(store, ttl, searchPublishers))
	g.GET("/publishers/:id", cache.CachePage(store, ttl, getPublisher))
	g.GET("/publishers/:id/volumes", cache.CachePage(store, ttl, getPublisherVolumes))
	versionReads := resolveVersionReader(authzClient)
	g.GET("/publishers/:id/versions", versionReads, listEntityVersions(publisherVersionConfig))
	g.GET("/publishers/:id/versions/:version", versionReads, getEntityVersion(publisherVersionConfig))

	writeRoles := authz.RequireAnyRole(authzClient, constants.ServiceName, authz.RoleAdmin, authz.RoleEditor, authz.RoleSubmitter)
	g.POST("/publishers", writeRoles, createEntityVersion(publisherVersionConfig, store))
	g.PATCH("/publishers/:id", writeRoles, patchEntityVersion(publisherVersionConfig, store))
	g.POST("/publishers/:id/versions/:version/retract", writeRoles, retractEntityVersion(publisherVersionConfig))
	g.POST("/publishers/:id/versions/:version/resubmit", writeRoles, resubmitEntityVersion(publisherVersionConfig))
	g.POST("/publishers/:id/versions/:version/pull-back", writeRoles, pullBackSubmission("publisher"))

	reviewRoles := authz.RequireAnyRole(authzClient, constants.ServiceName, authz.RoleAdmin, authz.RoleEditor)
	g.POST("/publishers/:id/versions/:version/accept", reviewRoles, acceptEntityVersion(publisherVersionConfig, store))
	g.POST("/publishers/:id/versions/:version/reject", reviewRoles, rejectEntityVersion(publisherVersionConfig))
	g.PATCH("/publishers/:id/volumes", reviewRoles, func(c *gin.Context) {
		patchPublisherVolumes(c, store)
	})

	rollbackRoles := authz.RequireAnyRole(authzClient, constants.ServiceName, authz.RoleAdmin)
	g.POST("/publishers/:id/versions/:version/current", rollbackRoles, setCurrentEntityVersion(publisherVersionConfig))
	g.DELETE("/publishers/:id", rollbackRoles, deleteEntity(publisherVersionConfig, store))
	g.POST("/publishers/:id/restore", rollbackRoles, restoreEntity(publisherVersionConfig, store))
}

// List publishers.
//
//	@Summary		List publishers
//	@Description	Lists the publishers in the database.
//	@Tags			publishers
//	@Produce		json
//	@Success		200		{object}	interface{}
//	@Failure		500		{object}	interface{}
//	@Router			/publishers [get]
func listPublishers(c *gin.Context) {
	params, ok := listParams(c, namedFields)
	if !ok {
		return
	}

	span := tracing.BuildSpanWithParams(c.Request.Context(), "publishers", "list-publishers", params)
	vos, err := data.QueryPublishers(c.Request.Context(), params)
	span.End()
	if err != nil {
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": internalMessage(c, err)})
		return
	}

	total, err := data.CountPublishers(c.Request.Context(), params)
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

// Search publishers.
//
//	@Summary		Search publishers
//	@Description	Finds publishers whose name contains the query string - backs autocomplete/picker inputs.
//	@Tags			publishers
//	@Produce		json
//	@Param			q		query		string			true	"Search query"
//	@Success		200		{object}	interface{}
//	@Failure		400		{object}	interface{}
//	@Failure		500		{object}	interface{}
//	@Router			/publishers/search [get]
func searchPublishers(c *gin.Context) {
	q := c.Query("q")
	if q == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "q is required"})
		return
	}

	_, span := otel.Tracer("publishers").Start(c.Request.Context(), "search-publishers", oteltrace.WithAttributes(attribute.String("q", q)))
	vos, err := data.SearchPublishers(c.Request.Context(), q)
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

// Get publisher volumes.
//
//	@Summary		Get publisher volumes
//	@Description	Gets all the volumes associated with a particular publisher
//	@Tags			publishers
//	@Produce		json
//	@Param			id		path		string			true	"Publisher ID"
//	@Success		204		{object}	interface{}
//	@Failure		404		{object}	interface{}
//	@Failure		500		{object}	interface{}
//	@Router			/publishers/{id}/volumes [get]
func getPublisherVolumes(c *gin.Context) {
	id := c.Param("id")

	params, ok := listParams(c, nestedVolumeFields)
	if !ok {
		return
	}

	inOp := "$in"
	params.Filter = []apiutil.Filter{{
		Field:     "publisher_ids",
		Operation: &inOp,
		Value:     []string{id},
	}}

	span := tracing.BuildSpanWithParams(c.Request.Context(), "publishers", "list-publisher-volumes", params)
	vos, err := data.QueryVolumes(c.Request.Context(), params)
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

// Get a publisher.
//
//	@Summary		Get a publisher
//	@Description	Get the details of a publisher from the database.
//	@Tags			publishers
//	@Produce		json
//	@Param			id		path		string			true	"Publisher ID"
//	@Success		204		{object}	interface{}
//	@Failure		404		{object}	interface{}
//	@Failure		500		{object}	interface{}
//	@Router			/publishers/{id} [get]
func getPublisher(c *gin.Context) {
	id := c.Param("id")

	_, span := otel.Tracer("publishers").Start(c.Request.Context(), "get-publisher", oteltrace.WithAttributes(attribute.String("id", id)))
	vo, err := data.GetPublisher(c.Request.Context(), id)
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
