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
	modelcore "github.com/sweetrpg/model-core.go/vo"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	oteltrace "go.opentelemetry.io/otel/trace"
)

var licenseVersionConfig = entityVersionAPIConfig[vo.LicenseVO, vo.LicenseVersionVO]{
	recordType: "license",
	listPath:   "/licenses",
	get: func(c *gin.Context, id string) (*vo.LicenseVO, error) {
		return data.GetLicense(c.Request.Context(), id)
	},
	create: func(c *gin.Context, entity *vo.LicenseVO, createdBy string) (*string, error) {
		entity.CreatedBy = createdBy
		return data.AddLicense(c.Request.Context(), entity)
	},
	setUpdatedBy: func(v *vo.LicenseVO, userID string) { v.UpdatedBy = userID },
	createPending: func(c *gin.Context, entity *vo.LicenseVO, submittedBy string) (*string, error) {
		entity.CreatedBy = submittedBy
		return data.AddPendingLicense(c.Request.Context(), entity, submittedBy)
	},
	createVersion: func(c *gin.Context, id string, entity *vo.LicenseVO, state catalogmodels.VersionState) (*vo.LicenseVersionVO, error) {
		return data.UpdateLicense(c.Request.Context(), id, entity, state)
	},
	listVersions: func(c *gin.Context, id string, reader data.VersionReader) ([]*vo.LicenseVersionVO, error) {
		return data.ListLicenseVersions(c.Request.Context(), id, reader)
	},
	getVersion: func(c *gin.Context, id string, version int, reader data.VersionReader) (*vo.LicenseVersionVO, error) {
		return data.GetLicenseVersion(c.Request.Context(), id, version, reader)
	},
	acceptVersion: func(c *gin.Context, id string, version int, selectedFields []string, reviewedBy string, reviewNote *string) (*vo.LicenseVersionVO, []string, error) {
		return data.AcceptLicenseVersion(c.Request.Context(), id, version, selectedFields, reviewedBy, reviewNote)
	},
	rejectVersion: func(c *gin.Context, id string, version int, reviewedBy string, reviewNote *string) error {
		return data.RejectLicenseVersion(c.Request.Context(), id, version, reviewedBy, reviewNote)
	},
	setCurrentVersion: func(c *gin.Context, id string, version int) (*vo.LicenseVersionVO, error) {
		return data.SetCurrentLicenseVersion(c.Request.Context(), id, version, authz.Viewer(c))
	},
	softDelete: func(c *gin.Context, id string, deletedBy string) error {
		return data.SoftDeleteLicense(c.Request.Context(), id, deletedBy)
	},
	restore: func(c *gin.Context, id string) error {
		return data.RestoreLicense(c.Request.Context(), id, authz.Viewer(c))
	},
	versionState:  func(v *vo.LicenseVersionVO) string { return string(v.State) },
	versionNumber: func(v *vo.LicenseVersionVO) int { return v.Version },
	versionRef: func(v *vo.LicenseVersionVO) versionRef {
		return versionRef{v.Version, v.ID, v.SubmissionID, string(v.State)}
	},
	baseVersion: func(v *vo.LicenseVersionVO) *int { return v.BaseVersion },
	fields: map[string]entityFieldAccessor[vo.LicenseVO]{
		"title": {
			get: func(v *vo.LicenseVO) string { return v.Title },
			set: func(v *vo.LicenseVO, s string) { v.Title = s },
		},
		"short_title": {
			get: func(v *vo.LicenseVO) string { return v.ShortTitle },
			set: func(v *vo.LicenseVO, s string) { v.ShortTitle = s },
		},
		"version": {
			get: func(v *vo.LicenseVO) string { return v.Version },
			set: func(v *vo.LicenseVO, s string) { v.Version = s },
		},
		"deed": {
			get: func(v *vo.LicenseVO) string { return v.Deed },
			set: func(v *vo.LicenseVO, s string) { v.Deed = s },
		},
		"legal_code": {
			get: func(v *vo.LicenseVO) string { return v.LegalCode },
			set: func(v *vo.LicenseVO, s string) { v.LegalCode = s },
		},
		// Website is a plain string on the VO (catalog-objects.go v0.4.1+) - no url.Parse
		// round-trip needed here anymore.
		"website": {
			get: func(v *vo.LicenseVO) string { return v.Website },
			set: func(v *vo.LicenseVO, s string) { v.Website = s },
		},
		"status": {
			get: func(v *vo.LicenseVO) string { return v.Status },
			set: func(v *vo.LicenseVO, s string) { v.Status = s },
		},
		"availability": {
			get: func(v *vo.LicenseVO) string { return v.Availability },
			set: func(v *vo.LicenseVO, s string) { v.Availability = s },
		},
		"notes": {
			get: func(v *vo.LicenseVO) string { return v.Notes },
			set: func(v *vo.LicenseVO, s string) { v.Notes = s },
		},
	},
	// Tags are a plain free-text label here (Name only, Value unused) - not a linked vocabulary
	// with stable IDs like publisher/studio. Publisher/studio/person tags editing isn't part of
	// this - only license needed it (sweetrpg/catalog-web#121).
	arrayFields: map[string]entityArrayFieldAccessor[vo.LicenseVO]{
		"tags": {
			get: func(v *vo.LicenseVO) []string {
				names := make([]string, len(v.Tags))
				for i, t := range v.Tags {
					names[i] = t.Name
				}
				return names
			},
			set: func(v *vo.LicenseVO, names []string) {
				tags := make([]modelcore.TagVO, len(names))
				for i, n := range names {
					tags[i] = modelcore.TagVO{Name: n}
				}
				v.Tags = tags
			},
		},
	},
}

func setupLicenseHandlers(g *gin.Engine, store persistence.CacheStore, ttls cachettl.Config, authzClient *authz.Client, eventPublisher *events.Publisher) {
	logging.Logger.Info("Setting up license endpoint handlers...")
	licenseVersionConfig.onPublishEvent = events.PublishLicenseEvent(eventPublisher)
	ttl := ttls.TTL("licenses")
	g.GET("/licenses", cache.CachePage(store, ttl, listLicenses))
	g.GET("/licenses/search", cache.CachePage(store, ttl, searchLicenses))
	g.GET("/licenses/:id", cache.CachePage(store, ttl, getLicense))
	g.GET("/licenses/:id/volumes", cache.CachePage(store, ttl, getLicenseVolumes))
	versionReads := resolveVersionReader(authzClient)
	g.GET("/licenses/:id/versions", versionReads, listEntityVersions(licenseVersionConfig))
	g.GET("/licenses/:id/versions/:version", versionReads, getEntityVersion(licenseVersionConfig))

	writeRoles := authz.RequireAnyRole(authzClient, constants.ServiceName, authz.RoleAdmin, authz.RoleEditor, authz.RoleSubmitter)
	g.POST("/licenses", writeRoles, createEntityVersion(licenseVersionConfig, store))
	g.PATCH("/licenses/:id", writeRoles, patchEntityVersion(licenseVersionConfig, store))
	g.POST("/licenses/:id/versions/:version/retract", writeRoles, retractEntityVersion(licenseVersionConfig))
	g.POST("/licenses/:id/versions/:version/resubmit", writeRoles, resubmitEntityVersion(licenseVersionConfig))
	g.POST("/licenses/:id/versions/:version/pull-back", writeRoles, pullBackSubmission("license"))

	reviewRoles := authz.RequireAnyRole(authzClient, constants.ServiceName, authz.RoleAdmin, authz.RoleEditor)
	g.POST("/licenses/:id/versions/:version/accept", reviewRoles, acceptEntityVersion(licenseVersionConfig, store))
	g.POST("/licenses/:id/versions/:version/reject", reviewRoles, rejectEntityVersion(licenseVersionConfig))
	g.PATCH("/licenses/:id/volumes", reviewRoles, func(c *gin.Context) {
		patchLicenseVolumes(c, store)
	})

	rollbackRoles := authz.RequireAnyRole(authzClient, constants.ServiceName, authz.RoleAdmin)
	g.POST("/licenses/:id/versions/:version/current", rollbackRoles, setCurrentEntityVersion(licenseVersionConfig))
	g.DELETE("/licenses/:id", rollbackRoles, deleteEntity(licenseVersionConfig, store))
	g.POST("/licenses/:id/restore", rollbackRoles, restoreEntity(licenseVersionConfig, store))
}

// List licenses.
//
//	@Summary		List licenses
//	@Description	Lists the licenses in the database.
//	@Tags			licenses
//	@Produce		json
//	@Success		200		{object}	interface{}
//	@Failure		500		{object}	interface{}
//	@Router			/licenses [get]
func listLicenses(c *gin.Context) {
	params, ok := listParams(c, licenseFields)
	if !ok {
		return
	}

	span := tracing.BuildSpanWithParams(c.Request.Context(), "licenses", "list-licenses", params)
	vos, err := data.QueryLicenses(c.Request.Context(), params)
	span.End()
	if err != nil {
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": internalMessage(c, err)})
		return
	}

	total, err := data.CountLicenses(c.Request.Context(), params)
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

// Search licenses.
//
//	@Summary		Search licenses
//	@Description	Finds licenses whose title contains the query string - backs autocomplete/picker inputs.
//	@Tags			licenses
//	@Produce		json
//	@Param			q		query		string			true	"Search query"
//	@Success		200		{object}	interface{}
//	@Failure		400		{object}	interface{}
//	@Failure		500		{object}	interface{}
//	@Router			/licenses/search [get]
func searchLicenses(c *gin.Context) {
	q := c.Query("q")
	if q == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "q is required"})
		return
	}

	_, span := otel.Tracer("licenses").Start(c.Request.Context(), "search-licenses", oteltrace.WithAttributes(attribute.String("q", q)))
	vos, err := data.SearchLicenses(c.Request.Context(), q)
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

// Get license volumes.
//
//	@Summary		Get license volumes
//	@Description	Gets all the volumes associated with a particular license
//	@Tags			licenses
//	@Produce		json
//	@Param			id		path		string			true	"License ID"
//	@Success		204		{object}	interface{}
//	@Failure		404		{object}	interface{}
//	@Failure		500		{object}	interface{}
//	@Router			/licenses/{id}/volumes [get]
func getLicenseVolumes(c *gin.Context) {
	id, err := primitive.ObjectIDFromHex(c.Param("id"))
	if err != nil {
		sentry.CaptureException(err)
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	params, ok := listParams(c, nestedVolumeFields)
	if !ok {
		return
	}

	inOp := "$in"
	params.Filter = []apiutil.Filter{{
		Field:     "license_ids",
		Operation: &inOp,
		Value:     []string{id.Hex()},
	}}

	span := tracing.BuildSpanWithParams(c.Request.Context(), "licenses", "list-license-volumes", params)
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

// Get a license.
//
//	@Summary		Get a license
//	@Description	Get the details of a license from the database.
//	@Tags			licenses
//	@Produce		json
//	@Param			id		path		string			true	"License ID"
//	@Success		204		{object}	interface{}
//	@Failure		404		{object}	interface{}
//	@Failure		500		{object}	interface{}
//	@Router			/licenses/{id} [get]
func getLicense(c *gin.Context) {
	id := c.Param("id")

	_, span := otel.Tracer("licenses").Start(c.Request.Context(), "get-license", oteltrace.WithAttributes(attribute.String("id", id)))
	vo, err := data.GetLicense(c.Request.Context(), id)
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
