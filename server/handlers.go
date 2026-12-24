package server

import (
	"github.com/gin-contrib/cache/persistence"
	"github.com/gin-gonic/gin"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/assets"
	"github.com/sweetrpg/catalog-api/cachettl"
	"github.com/sweetrpg/catalog-api/editsession"
	"github.com/sweetrpg/catalog-api/internal/events"
)

func SetupHandlers(g *gin.Engine, cache persistence.CacheStore, ttls cachettl.Config, authzClient *authz.Client, assetsClient *assets.Client, editSessions *editsession.Store, eventPublisher *events.Publisher) {
	// Must precede route registration: gin applies middleware only to routes added after it.
	g.Use(events.PublishBudget())
	g.Use(bodyLimit())
	g.Use(redactIdentity(authzClient))
	g.Use(submitterContext())
	setupCombinedReviewHandlers(g, cache, authzClient, assetsClient)
	setupContributionHandlers(g, cache, ttls)
	setupLicenseHandlers(g, cache, ttls, authzClient, eventPublisher)
	setupPersonHandlers(g, cache, ttls, authzClient, eventPublisher)
	setupPublisherHandlers(g, cache, ttls, authzClient, eventPublisher)
	setupReviewHandlers(g, cache, ttls)
	setupStatsHandlers(g, cache, ttls)
	setupStudioHandlers(g, cache, ttls, authzClient, eventPublisher)
	setupSystemHandlers(g, cache, ttls, eventPublisher)
	setupVolumeHandlers(g, cache, ttls, authzClient, assetsClient, editSessions, eventPublisher)
	setupVocabularyHandlers(g, authzClient)
	setupStagedAssetHandlers(g)
	setupSubmissionCapHandlers(g, authzClient)
	setupStatusHandlers(g)
}
