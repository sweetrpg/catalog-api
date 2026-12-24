package main

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/gin-contrib/cache/persistence"
	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/gomodule/redigo/redis"
	"github.com/grafana/pyroscope-go"
	"github.com/joho/godotenv"
	"github.com/penglongli/gin-metrics/ginmetrics"
	sloggin "github.com/samber/slog-gin"
	actuator "github.com/sinhashubham95/go-actuator"
	swaggerfiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"
	apiconstants "github.com/sweetrpg/api-core.go/constants"
	"github.com/sweetrpg/api-core.go/featureflags"
	"github.com/sweetrpg/api-core.go/ratelimit"
	"github.com/sweetrpg/api-core.go/tracing"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/assets"
	"github.com/sweetrpg/catalog-api/cachettl"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-api/docs"
	"github.com/sweetrpg/catalog-api/editsession"
	"github.com/sweetrpg/catalog-api/internal/events"
	"github.com/sweetrpg/catalog-api/readiness"
	"github.com/sweetrpg/catalog-api/server"
	"github.com/sweetrpg/catalog-api/vocabularies"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-data.go/gamesystems"
	"github.com/sweetrpg/common.go/logging"
	"github.com/sweetrpg/common.go/util"
	"github.com/sweetrpg/mongodb.go/database"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
)

// redisConnectTimeout bounds startup/readiness pings to Redis so a stalled connection fails
// fast instead of hanging past the caller's own timeout (same rationale as api-core.go's
// healthCheckTimeout for Mongo).
const redisConnectTimeout = 5 * time.Second

// cacheRedisTimeout bounds each dial, read and write on the cache/rate-limit pool. A cached
// route makes several Redis calls per miss, so a stalled Redis must give up fast.
const cacheRedisTimeout = 500 * time.Millisecond

// @title Catalog API service
// @version 1.0
// @description Swagger APIs
// @description Every POST, PUT, and PATCH takes a JSON body of at most 1 MiB; a larger one gets 413 body_too_large. A bulk create is one body, so a batch over that is split by the caller.
// @termsOfService https://pilgrimagesoftware.com/terms/
// @contact.name API Support
// @contact.url https://sweetrpg.com
// @contact.email admin@sweetrpg.com
// @license.name MIT
// @license.url https://mit-license.org/
func main() {
	// run's deferred cleanup (Sentry flush, database, pools) has finished before this exits.
	os.Exit(run())
}

// run starts the service and returns the process exit code: 0 after a clean shutdown, 1 when
// the listener can't start or the server stops with an error, including a drain that times out.
func run() int {
	_ = godotenv.Load(".env")

	logging.Init()

	defer setupSentry()()

	ff := featureflags.New(constants.ServiceName)

	if stopProfiling := setupProfiling(ff); stopProfiling != nil {
		defer stopProfiling()
	}

	httpLogger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	r := gin.New()
	r.Use(sloggin.New(httpLogger))
	r.Use(gin.Recovery())
	// r.LoadHTMLGlob("tmpl/*")

	setupTracing(r)
	defer tracing.TeardownTracing()

	// CORS
	setupCORS(r)

	// Setup Prometheus metrics
	setupMetrics(r)

	redisPool := setupRedisPool()
	if redisPool != nil {
		defer func() { _ = redisPool.Close() }()
	}
	cache := setupCache(redisPool)
	ttls := cachettl.Load()
	// entity_version_patch.go (publishers/studios/persons/licenses) and volumes_patch.go/
	// volumes_versions.go have no per-route cache invalidation of their own - without this, a
	// successful write leaves cache.CachePage's cached GET responses stale for up to the
	// configured TTL (an hour by default), so a save looks like it silently failed until the
	// TTL expires. See cacheInvalidationMiddleware's own doc comment for why this is a full
	// Flush() rather than a targeted per-key delete.
	r.Use(cacheInvalidationMiddleware(cache, redisPool))

	database.SetupDatabase()
	defer database.TeardownDatabase()
	data.GameSystemsClient = gamesystems.NewClient(util.GetEnv(constants.GAME_SYSTEMS_API_URL, ""))
	if err := vocabularies.EnsureIndexes(context.Background()); err != nil {
		logging.Logger.Error("Error while ensuring vocabularies indexes", "error", err.Error())
	}
	if err := data.EnsureVolumeVersioningIndexes(context.Background()); err != nil {
		logging.Logger.Error("Error while ensuring volume versioning indexes", "error", err.Error())
	}
	for _, ensure := range []struct {
		name string
		fn   func(context.Context) error
	}{
		{"license", data.EnsureLicenseVersioningIndexes},
		{"person", data.EnsurePersonVersioningIndexes},
		{"publisher", data.EnsurePublisherVersioningIndexes},
		{"studio", data.EnsureStudioVersioningIndexes},
		{"draft reservation", data.EnsureDraftReservationIndexes},
		{"combined review", data.EnsureCombinedReviewIndexes},
	} {
		if err := ensure.fn(context.Background()); err != nil {
			logging.Logger.Error("Error while ensuring versioning indexes", "entity", ensure.name, "error", err.Error())
		}
	}
	// Contribution indexes are a lookup speed-up, so a slow or failed build is a warning, not a
	// startup failure.
	indexCtx, cancelIndexes := context.WithTimeout(context.Background(), 30*time.Second)
	if err := data.EnsureContributionIndexes(indexCtx); err != nil {
		logging.Logger.Warn("Could not ensure contribution indexes", "error", err.Error())
	}
	cancelIndexes()
	if err := vocabularies.Backfill(context.Background()); err != nil {
		logging.Logger.Error("Error while backfilling vocabularies", "error", err.Error())
	}

	// Actuator
	setupAcuator(r)

	// Swagger
	setupSwagger(r)

	// Per-client/IP rate limiter (Redis-backed, fail-closed). See api-core.go/ratelimit.
	r.Use(ratelimit.Middleware(redisPool, ratelimit.DefaultOptions()))

	authzClient := authz.NewClient(util.GetEnv(constants.AUTH_API_URL, ""), util.GetEnv(constants.USERS_API_URL, ""))
	assetsClient := assets.NewClient(util.GetEnv(constants.ASSETS_WEB_URL, ""))

	eventPublisher, err := events.NewPublisher(context.Background())
	if err != nil {
		logging.Logger.Error("Failed to initialize event publisher", "error", err.Error())
	}
	if eventPublisher != nil {
		defer eventPublisher.Close()
	}

	editSessionPool := setupEditSessionPool()
	if editSessionPool != nil {
		defer func() { _ = editSessionPool.Close() }()
	}
	editSessions := editsession.NewStore(editSessionPool)

	server.SetupHandlers(r, cache, ttls, authzClient, assetsClient, editSessions, eventPublisher)

	stopSystemSync := startSystemSync(cache, redisPool)
	defer stopSystemSync()

	// SIGTERM starts a graceful shutdown; returning from main then runs the deferred cleanup
	// above (Sentry flush, tracing, database, Redis, event publisher).
	ctx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stopSignals()
	addr := util.GetEnv(apiconstants.BIND_ADDRESS, ":8000")
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		logging.Logger.Error("Failed to listen", "address", addr, "error", err.Error())
		return 1
	}
	logging.Logger.Info("Listening", "address", addr)
	// ReadHeaderTimeout bounds slow-header clients; the drain on shutdown is serve's timeout.
	srv := newServer(r)
	if err := serve(ctx, srv, ln, shutdownTimeout); err != nil {
		logging.Logger.Error("Server stopped with an error", "error", err.Error())
		return 1
	}
	return 0
}

func setupSwagger(r *gin.Engine) {
	logging.Logger.Info("Setting up Swagger...")

	docs.SwaggerInfo.Version = os.Getenv(apiconstants.VERSION)
	docs.SwaggerInfo.Host = util.GetEnv(apiconstants.INGRESS_HOST, "localhost")
	docs.SwaggerInfo.BasePath = util.GetEnv(apiconstants.INGRESS_BASE_PATH, "/")
	docs.SwaggerInfo.Schemes = strings.Split(util.GetEnv(apiconstants.INGRESS_SCHEMES, "http"), ",")
	// swagger middleware to serve the API docs
	r.GET("/swagger/*any", ginSwagger.WrapHandler(swaggerfiles.Handler))
}

func setupCORS(r *gin.Engine) {
	logging.Logger.Info("Setting up CORS...")

	origins := util.GetEnv(constants.ALLOWED_ORIGINS, "")
	if origins == "" {
		logging.Logger.Warn("ALLOWED_ORIGINS not set, no cross-origin requests will be allowed")
		return
	}

	r.Use(cors.New(cors.Config{
		AllowOrigins:     strings.Split(origins, ","),
		AllowMethods:     []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowHeaders:     []string{"Origin", "Content-Type", "Accept", "Authorization"},
		AllowCredentials: true,
		MaxAge:           12 * time.Hour,
	}))
}

// setupSentry initializes Sentry when a DSN is set and returns the function that flushes it,
// which main defers so queued events are sent on exit.
func setupSentry() func() {
	logging.Logger.Info("Setting up Sentry...")

	sentryDsn, found := os.LookupEnv(apiconstants.SENTRY_DSN)
	if found {
		sentryDebug, _ := strconv.ParseBool(util.GetEnv(apiconstants.SENTRY_DEBUG, "false"))
		err := sentry.Init(sentry.ClientOptions{
			Dsn:              sentryDsn,
			Debug:            sentryDebug,
			AttachStacktrace: true,
			EnableTracing:    true,
			TracesSampleRate: 1.0,
			TracesSampler: sentry.TracesSampler(func(ctx sentry.SamplingContext) float64 {
				if strings.Contains(ctx.Span.Name, "/status/") {
					return 0.0
				}
				return 1.0
			}),
			// ProfilesSampleRate: 1.0,
			ServerName: constants.ServiceName,
		})
		if err != nil {
			logging.Logger.Error("Error while trying to initialize Sentry", "error", err.Error())
		}
		return func() {
			log.Print("Flushing Sentry...")
			sentry.Flush(2 * time.Second)
		}
	}
	return func() {}
}

// setupProfiling starts continuous profiling only when the profiling-enabled
// feature flag evaluates to true, regardless of whether
// PYROSCOPE_SERVER_ADDRESS happens to be set - the flag is the on/off
// control, PYROSCOPE_SERVER_ADDRESS is only the destination. See the
// pyroscope-profiling-flag spec's three scenarios.
func setupProfiling(ff *featureflags.Client) func() {
	logging.Logger.Info("Setting up continuous profiling...")

	if !ff.BoolFlag(context.Background(), constants.ProfilingEnabledFlag, false) {
		logging.Logger.Info("profiling-enabled flag is off, continuous profiling disabled")
		return nil
	}

	serverAddress, found := os.LookupEnv(constants.PYROSCOPE_SERVER_ADDRESS)
	if !found {
		logging.Logger.Warn("profiling-enabled flag is on but PYROSCOPE_SERVER_ADDRESS not set, continuous profiling disabled")
		return nil
	}

	profiler, err := pyroscope.Start(pyroscope.Config{
		ApplicationName: constants.ServiceName,
		ServerAddress:   serverAddress,
		TenantID:        util.GetEnv(constants.PYROSCOPE_TENANT_ID, ""),
		Tags: map[string]string{
			"env": util.GetEnv(apiconstants.ENV, "dev"),
		},
	})
	if err != nil {
		logging.Logger.Error("Error while trying to initialize continuous profiling", "error", err.Error())
		return nil
	}

	return func() {
		_ = profiler.Stop()
	}
}

func setupAcuator(r *gin.Engine) {
	logging.Logger.Info("Setting up actuator...")

	actuatorHandler := actuator.GetActuatorHandler(&actuator.Config{
		Endpoints: []int{
			actuator.Env,
			actuator.Info,
			actuator.Metrics,
			actuator.Ping,
			// actuator.Shutdown,
			actuator.ThreadDump,
		},
		Env:     util.GetEnv(apiconstants.ENV, "dev"),
		Name:    constants.ServiceName,
		Port:    util.GetEnvInt(apiconstants.PORT, 0),
		Version: util.GetEnv(apiconstants.VERSION, "v0.0.0"),
	})
	ginActuatorHandler := func(ctx *gin.Context) {
		actuatorHandler(ctx.Writer, ctx.Request)
	}
	r.GET("/actuator/*endpoint", ginActuatorHandler)
}

// setupRedisPool builds a shared redigo connection pool for both the rate limiter's counters
// and the cache's startup connectivity check, when REDIS_HOST is configured. Returns nil when
// no Redis is configured, so the service runs entirely without an external dependency.
func setupRedisPool() *redis.Pool {
	redisHost, found := os.LookupEnv(apiconstants.REDIS_HOST)
	if !found {
		return nil
	}

	redisPort := util.GetEnv(apiconstants.REDIS_PORT, "6379")
	redisPass := os.Getenv(apiconstants.REDIS_PASS)
	addr := fmt.Sprintf("%s:%s", redisHost, redisPort)

	return &redis.Pool{
		MaxIdle:     5,
		IdleTimeout: 240 * time.Second,
		Dial: func() (redis.Conn, error) {
			c, err := redis.Dial("tcp", addr, redis.DialConnectTimeout(cacheRedisTimeout),
				redis.DialReadTimeout(cacheRedisTimeout), redis.DialWriteTimeout(cacheRedisTimeout))
			if err != nil {
				return nil, err
			}
			if redisPass != "" {
				if _, err := c.Do("AUTH", redisPass); err != nil {
					_ = c.Close()
					return nil, err
				}
			}
			return c, nil
		},
	}
}

// editSessionRedisDB is the Redis DB index reserved for edit sessions on catalog-api's own
// Redis instance (REDIS_HOST/_PORT/_PASS) - no separate host/port config needed, see
// docs/frontend-conventions.md's Redis registry in sweetrpg/platform.
const editSessionRedisDB = 2

// setupEditSessionPool builds a second redigo pool against the same Redis instance as
// setupRedisPool, but selecting editSessionRedisDB - a separate pool (not a shared one with a
// per-command SELECT) so cache/rate-limit connections can never accidentally read/write edit
// session keys or vice versa. Returns nil when no Redis is configured, matching
// setupRedisPool's behavior.
func setupEditSessionPool() *redis.Pool {
	redisHost, found := os.LookupEnv(apiconstants.REDIS_HOST)
	if !found {
		return nil
	}

	redisPort := util.GetEnv(apiconstants.REDIS_PORT, "6379")
	redisPass := os.Getenv(apiconstants.REDIS_PASS)
	addr := fmt.Sprintf("%s:%s", redisHost, redisPort)

	return &redis.Pool{
		MaxIdle:     5,
		IdleTimeout: 240 * time.Second,
		Dial: func() (redis.Conn, error) {
			dialOpts := []redis.DialOption{
				redis.DialConnectTimeout(redisConnectTimeout),
				redis.DialDatabase(editSessionRedisDB),
			}
			if redisPass != "" {
				// DialPassword, not a manual AUTH after Dial - DialDatabase's SELECT runs
				// during Dial() itself, before any command this func could issue afterward;
				// against a password-protected Redis that SELECT would fail pre-auth. Passing
				// the password as a DialOption lets redigo order AUTH before SELECT internally.
				dialOpts = append(dialOpts, redis.DialPassword(redisPass))
			}
			return redis.Dial("tcp", addr, dialOpts...)
		},
	}
}

// setupCache builds the response cache store and, when REDIS_HOST is configured, registers the
// Redis pool with readiness so /status/health live-pings it on every call (see
// readiness.CacheReady) instead of trusting a boot-time snapshot. An unreachable cache is
// reported there but does not fail health; cached routes serve uncached. Also does one startup ping
// purely to log early if Redis is unreachable at boot; that ping no longer determines
// readiness by itself.
func setupCache(redisPool *redis.Pool) persistence.CacheStore {
	logging.Logger.Info("Setting up query cache...")

	redisHost, found := os.LookupEnv(apiconstants.REDIS_HOST)
	if !found {
		readiness.SetCachePool(nil)
		return persistence.NewInMemoryStore(time.Hour)
	}

	cache := persistence.NewRedisCacheWithPool(redisPool, time.Hour)

	readiness.SetCachePool(redisPool)

	ctx, cancel := context.WithTimeout(context.Background(), redisConnectTimeout)
	defer cancel()
	if err := ratelimit.Ping(ctx, redisPool); err != nil {
		logging.Logger.Error("REDIS_HOST is configured but unreachable at startup; the response cache is skipped until it recovers",
			"redis_host", redisHost, "error", err.Error())
	}

	return cache
}

func setupTracing(r *gin.Engine) {
	logging.Logger.Info("Setting up tracing...")

	// Teardown is deferred by the caller (main), not here - deferring it in this function
	// would run it as soon as this function returns, shutting down the tracer provider
	// before the server ever serves a request, silently dropping every span.
	tracing.SetupTracing(constants.ServiceName)
	r.Use(otelgin.Middleware(constants.ServiceName))
}

func setupMetrics(r *gin.Engine) {
	logging.Logger.Info("Setting up metrics endpoint...")

	m := ginmetrics.GetMonitor()
	m.SetMetricPath("/metrics")
	m.SetSlowTime(10)
	m.SetDuration([]float64{0.1, 0.3, 1.2, 5, 10})
	m.Use(r)
}

// cacheInvalidationMiddleware flushes the response cache after any write (POST/PATCH/PUT/
// DELETE) that succeeds (2xx status). A full flush rather than a targeted per-key delete:
// gin-contrib/cache's page-cache key is derived from the full request URL (including query
// string), which every read route (list with filters, single-record GET, sub-resource GETs)
// would need reconstructing to invalidate precisely - not worth the complexity against this
// service's write volume, which is low (admin/editor entity edits, not a hot path).
func cacheInvalidationMiddleware(store persistence.CacheStore, redisPool *redis.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()
		if !isCacheInvalidatingMethod(c.Request.Method) {
			return
		}
		if status := c.Writer.Status(); status < 200 || status >= 300 {
			return
		}
		flushResponseCache(store, redisPool)
	}
}

// flushResponseCache clears the response cache.
//
// This does NOT call persistence.RedisStore's own Flush() - that issues Redis FLUSHALL, which
// wipes every logical DB on the server, not just the cache's own (DB 0). This service shares
// its Redis instance with the edit-session store (DB 2, see setupEditSessionPool) specifically
// so cache/rate-limit and edit-session data can't collide - a FLUSHALL from here would erase
// every in-flight edit session on every write, platform-wide. When Redis is configured, this
// issues FLUSHDB directly against redisPool (which, like the cache, is never SELECTed off DB
// 0), scoped to only the response cache. When Redis isn't configured (in-memory fallback),
// store.Flush() is safe - persistence.MemoryStore's Flush() only clears its own local map.
func flushResponseCache(store persistence.CacheStore, redisPool *redis.Pool) {
	if redisPool == nil {
		if err := store.Flush(); err != nil {
			logging.Logger.Warn("failed to flush response cache", "error", err.Error())
		}
		return
	}
	conn := redisPool.Get()
	defer func() { _ = conn.Close() }()
	if _, err := conn.Do("FLUSHDB"); err != nil {
		logging.Logger.Warn("failed to flush response cache", "error", err.Error())
	}
}

func isCacheInvalidatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPatch, http.MethodPut, http.MethodDelete:
		return true
	default:
		return false
	}
}
