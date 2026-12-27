
## 0.54.1 - 2026-12-27

### Fixed
- Vocab-check a returned new volume's format and property names



## 0.54.0 - 2026-12-26

### Added
- Map format, properties, and systems for a returned new volume



## 0.53.0 - 2026-12-24

### Added
- Add edits counts to review-queue pending-count



## 0.52.0 - 2026-12-24

### Added
- Return when a draft was last saved



## 0.51.0 - 2026-12-24

### Added
- List published records that have submitted edits
- Bound request bodies and text fields
- Return a draft reservation's createdAt


### Fixed
- Refuse oversize bodies before reading and test every bound
- List createdAt and omit it for old reservations



## 0.50.0 - 2026-12-24

### Added
- Preview reports submissions that need a mode



## 0.49.0 - 2026-12-24

### Added
- List unfinished combined reviews
- Preview a combined review decision



## 0.48.0 - 2026-12-22

### Added
- Show the submitter's profile name to reviewers and the owner



## 0.47.1 - 2026-12-22

### Fixed
- Count pending submissions without reading records
- Bump catalog-data.go to v0.31.0 for counts-only pending count



## 0.47.0 - 2026-12-20

### Added
- Owner=me filter on the pending queue


### Fixed
- Exit non-zero when serving fails and bound header reads



## 0.46.1 - 2026-12-19

### Fixed
- Shut down gracefully on SIGTERM



## 0.46.0 - 2026-12-18

### Added
- Ensure contribution indexes at startup
- Name and version on pending references, id filter for pending volumes



## 0.45.0 - 2026-12-18

### Added
- Add GET /review-queue/pending-count
- Add GET /my-submission-cap for the caller's slot use and limit


### Fixed
- Roll out without dropping traffic
- Stop logging every listed contribution at INFO



## 0.44.1 - 2026-12-16

### Documentation
- Document POST /volumes responses and error codes
- Correct POST /volumes 201 body and header notes



## 0.44.0 - 2026-12-11

### Added
- Show reviewers records that share a name


### Documentation
- Document the entity version and review routes


### Fixed
- Promote an editor's staged cover and samples after a volume create



## 0.43.0 - 2026-12-11

### Added
- Verify staged file digests and spare files other submissions name


### Fixed
- Keep another draft or pull-back's reservation when refusing a pull-back
- Answer not found before wrong state on pull-back
- Keep another user's version hidden after a failed pull-back
- Restore every submitted value when pulling back a volume
- Restore stored link IDs on pull-back, including pending records
- Don't copy staged files again when resuming a published accept
- Cancel a bundle accept whose staged file changed



## 0.42.0 - 2026-12-11

### Added
- View a record's combined review and read a submission's outcome
- Decide, resume, and cancel a combined review
- List pending new records with their associated submissions
- Pull back a pending entry submission


### Fixed
- Report entry read errors and cover credits in the review token
- Match a listed entry by field, type, and whole ID
- Lease a combined review, copy staged images, and refuse credit edits meanwhile
- Keep database errors out of the pending list response
- Don't re-copy published images or delete a file still in review
- Skip the image copy once any reviewed submission has closed
- Keep internal error text out of responses
- Hide internal error text from 400 responses
- Return a pulled-back volume submission when gating is on



## 0.41.0 - 2026-12-11

### Added
- Adopt catalog-data.go 0.22.0 review refusals and indexes
- Hold submitter creates for review behind SUBMISSION_GATING
- Per-type submission slots for every submitter create and edit
- Volume draft reservations
- Let a reviewer refuse individual removals on accept
- Configurable draft expiry and a read of own drafts
- Reject and return or remove, with an optional note
- Resubmit returned submissions and withdraw them
- List the caller's decided submissions
- Licenses and reference checks on volume create
- Report the submission gating setting
- Accept numbered staged covers and require staged files to exist
- Edits and links may not add unpublished references
- Accept credits on volume create and publish them at accept
- Accept a volume with decisions on its pending entries
- Resume accepts by repeating them and decide entries on edits
- Reject a new volume with decisions on its entries
- List unfinished accept and reject plans for reviewers
- Let submitters edit a volume's publisher, studio, license and credit lists


### Documentation
- Regenerate API docs


### Fixed
- Keep promoted copies when an accept loses the race
- Match cap overrides with $eq
- Attribute an entity edit to the caller
- Keep a revision draft's edits and cap its closed-slot submit
- Refuse edits a repeated resubmit would drop
- Refuse soft-deleted references on volume create
- Refuse accepting a volume that credits an unpublished person
- Let a reviewer accept a new volume without a credited person
- Claim the volume before overwriting its live images
- Refuse an accept that would link an unpublished record
- Skip already published records when resuming an accept
- Limit accept decisions to new volumes
- Delete staged files only after a bundle is finished
- Invalidate caches for entries a review plan publishes
- Report rejection mode as return or remove in the unfinished queue
- Don't offer cancel for an accept of an edit with staged images
- Require a decision for pending persons credited by an edit



## 0.40.0 - 2026-12-02

### Added
- Return SHA-256 hashes of pending asset IDs
- Redact identity fields for non-admin callers



## 0.39.2 - 2026-12-01

### Fixed
- Filter volumes by exact title and tag name via updated libraries



## 0.39.1 - 2026-11-30

### Fixed
- Scope version reads to the caller
- Answer not found when retracting another user's version
- Only rewrite resolved identity subjects



## 0.39.0 - 2026-11-28

### Added
- Accept tags.name as a volume filter


### Fixed
- Limit list query parameters to supported fields



## 0.38.1 - 2026-11-27

### Fixed
- Tighten staged asset handling on volume edits
- Accept any decimal staged sample index



## 0.38.0 - 2026-11-26

### Added
- Remove references to deleted game systems


### Documentation
- Add the feature work checkpoint pointer


### Fixed
- Build the catalog-api package, not only main.go



## 0.37.0 - 2026-11-25

### Added
- Publish the missing catalog change events


### Fixed
- Serve uncached when Redis is unavailable
- Bound total publish delay per request
- Charge the publish budget only for failed publishes
- Make the Docs workflow generate and push swagger docs



## 0.36.4 - 2026-11-25

### Fixed
- Bump catalog-data.go to v0.20.5



## 0.36.3 - 2026-11-23

### Fixed
- Bump catalog-data.go to v0.20.3 and catalog-objects.go to v0.6.1



## 0.36.2 - 2026-11-23

### Fixed
- Size the merged title map from one input
- Set ndots 2 on API pods
- Bump catalog-data.go to v0.20.2



## 0.36.1 - 2026-10-29

### Fixed
- Bump api-core.go to v0.4.0 and set explicit limits



## 0.36.0 - 2026-09-09

### Added
- Adopt shared api-core per-client rate limiter (#106)



## 0.35.1 - 2026-09-09

### Fixed
- Bump api-core.go v0.3.1 + catalog-data.go v0.20.1



## 0.35.0 - 2026-09-09

### Added
- Add meta.total to entity list responses



## 0.34.0 - 2026-09-08

### Added
- Add volume-scoped contributions and reviews endpoints



## 0.33.1 - 2026-09-08

### Fixed
- Bust /contributions + /persons cache on a credits change



## 0.33.0 - 2026-09-08

### Added
- Query-layer filter/sort/search on entity list endpoints



## 0.32.3 - 2026-09-08

### Fixed
- Key the edit-session store by token subject, not canonical id



## 0.32.2 - 2026-09-08

### Fixed
- Bump catalog-data.go to v0.18.1 for game-systems /systems envelope



## 0.32.1 - 2026-09-07

### Changed
- Resolve write callers to canonical user ids via authz-client



## 0.32.0 - 2026-09-06

### Added
- Add tag cloud endpoint /volumes/tags



## 0.31.1 - 2026-09-05

### Fixed
- Bump ExternalSecret refreshInterval to 12h to cut Akeyless auth pressure



## 0.31.0 - 2026-09-04

### Added
- Add POST /volumes create endpoint



## 0.30.0 - 2026-09-03

### Added
- Thread the acting user into restore + set-current-version calls



## 0.29.0 - 2026-09-02

### Added
- Capture and sync denormalized system titles



## 0.28.1 - 2026-09-02


## 0.28.1 - 2026-09-02

### Fixed
- Append api-nats to envFrom via JSON patch, not strategic merge



## 0.28.0 - 2026-09-01

### Added
- Publish entity-change events to NATS JetStream
- Wire NATS publisher env into the dev overlay (task 3.6)
- NATS user/password auth


### Fixed
- Use conventional Akeyless path /sweetrpg/catalog-api/nats/creds
- NATS_URL points at nats.nats-system (flux runs NATS there)
- Drop NATS creds wiring - the flux-managed NATS has no auth
- Akeyless path /sweetrpg/catalog/api/nats/auth (convention)



## 0.27.0 - 2026-08-29

### Added
- Add GET /volumes/search endpoint



## 0.26.1 - 2026-08-28

### Changed
- Update game-systems-api names and URL


## 0.26.0 - 2026-08-25


## 0.26.0 - 2026-08-23

### Added
- Support tags on volume PATCH and finalize-session



## 0.25.0 - 2026-08-23

### Added
- Ensure license/person/publisher/studio versioning indexes at startup


### Fixed
- Single role per contribution



## 0.24.0 - 2026-08-23

### Added
- Structured entry/exit and decision-point logging across volume edit flow



## 0.23.2 - 2026-08-22

### Fixed
- Forward caller's bearer token to assets-web on promote calls



## 0.23.1 - 2026-08-21

### Fixed
- Enable distributed rate limiter, raise standard tier limit



## 0.23.0 - 2026-08-21

### Added
- Add GET /<entity>/search routes for persons, publishers, studios, licenses, systems



## 0.22.0 - 2026-08-21

### Added
- Add bulk-create endpoint (POST /persons/bulk)
- Add missing GET /systems and GET /systems/:id routes



## 0.21.0 - 2026-08-20

### Added
- Resolve volume system references via gamesystems-api



## 0.20.0 - 2026-08-20

### Added
- Add PATCH /publishers/:id/volumes



## 0.19.0 - 2026-08-20

### Added
- Add admin-only DELETE/restore routes for catalog entities
- Invalidate GET response cache on delete/restore


### Fixed
- Add game system association, cache invalidation, studio volume patching
- Invalidate response cache on entity create/patch/accept



## 0.18.0 - 2026-08-19

### Added
- Extend /stats to per-entity-type count/most-recent cards



## 0.17.1 - 2026-08-19

### Fixed
- Fix Deployment fields that never matched ArgoCD's applied manifest



## 0.17.0 - 2026-08-19

### Added
- Add create route, license tags field, license-volumes association



## 0.16.0 - 2026-08-19

### Added
- Add GET /stats endpoint for catalog-wide summary



## 0.15.3 - 2026-08-19

### Fixed
- Scope write-invalidation flush to the response cache DB only



## 0.15.2 - 2026-08-18


## 0.15.2 - 2026-08-18

### Fixed
- Invalidate response cache after a successful write



## 0.15.1 - 2026-08-18

### Fixed
- Bump catalog-data.go to v0.8.2 (QueryVolumes now defaults to title sort, so editing a
  volume can't push it out of the default-limit browse listing)


## 0.15.0 - 2026-08-18

### Added
- Add GET /staged-assets/pending for the reclaim job cross-check


### Documentation
- Note why website field accessors dropped url.Parse


### Fixed
- Drop url.Parse round-trip for publisher/studio/license website



## 0.14.2 - 2026-08-18

### Fixed
- Set AUTH_API_URL and ASSETS_WEB_URL in dev



## 0.14.1 - 2026-08-18

### Fixed
- Propagate trace context to auth-api and assets-web
- Bump api-core.go to v0.1.1



## 0.14.0 - 2026-08-18

### Added
- Version model for all entity types, remove proposed_changes mechanism



## 0.13.0 - 2026-08-17

### Added
- Add debug logging for authorization checks



## 0.12.1 - 2026-08-14

### Fixed
- Filename and date of license



## 0.12.0 - 2026-08-14


## 0.12.0 - 2026-08-14

### Added
- Rewrite volume PATCH/accept/reject against the version model
- Add migrate-volumes command for the version-model cutover



## 0.11.0 - 2026-08-13

### Added
- Allow editors to set properties, publishers, and studios via PATCH
- Add shared contribution-type/property-name/format lists
- Support format and contributor credits on PATCH
- Sample/cover PATCH support, finalize-session, staged-asset promotion
- Submission cap, retract, and pull-back



## 0.10.0 - 2026-08-12

### Added
- Add associated-volumes endpoints for publishers, studios, persons
- Add PATCH and proposed-change review endpoints for entities



## 0.9.0 - 2026-08-12

### Added
- Add role-gated volume editing with submitter review workflow


### Fixed
- Simplify negated OR to De Morgan's form in acceptVolumeProposedChange
- Correct INGRESS_BASE_PATH to match actual Ingress routes



## 0.8.0 - 2026-08-11

### Added
- Gate continuous profiling behind the profiling-enabled feature flag



## 0.7.1 - 2026-08-10

### Fixed
- Feature flag format


## 0.7.0 - 2026-08-10

### Added
- Add slog-gin for JSON HTTP access logging


### Documentation
- Document slog-gin JSON HTTP logging


### Fixed
- Authenticate AtlasDatabaseUser against admin, not app db



## 0.6.8 - 2026-08-06

### Fixed
- Version-prefixed Ingress paths with a latest-alias Service



## 0.6.7 - 2026-08-06

### Fixed
- Point readinessProbe at /status/ping, not /status/health



## 0.6.6 - 2026-08-06

### Fixed
- Widen readinessProbe timeout margin above Mongo's worst case



## 0.6.5 - 2026-08-06

### Fixed
- Run the cache readiness check concurrently, not after Mongo



## 0.6.4 - 2026-08-06

### Fixed
- Live-ping the cache backend instead of caching a boot-time result



## 0.6.3 - 2026-08-06

### Fixed
- Target DB_PASSWORD explicitly in the catalog-api-db rewrite
- Remove startup log dump of the full process environment



## 0.6.2 - 2026-08-05


## 0.6.2 - 2026-08-05

### Fixed
- Point atlas-db-password ExternalSecrets at new Akeyless path/key



## 0.6.1 - 2026-08-05

### Fixed
- Correct dev REDIS_HOST to match Valkey chart's Service name



## 0.6.0 - 2026-08-05

### Added
- Connect via catalog-api's own Atlas database user


### Fixed
- Database name
- Correct catalog-api's actual database name to 'catalog'



## 0.5.1 - 2026-08-05

### Fixed
- Ingress path and middlewares



## 0.5.0 - 2026-08-02


## 0.5.0 - 2026-08-02

### Added
- Add overlays/local for the shared Tailscale front door (#141)


### Documentation
- Add coverage badge to README (#138)
- Fix coverage badge URL to point at GitHub Pages (#140)


### Fixed
- Remove HPA and PDB from dev overlay
- Point local overlay at the shared local MongoDB



## 0.4.0 - 2026-07-26

### Added
- Wire up continuous profiling via Pyroscope



## 0.3.1 - 2026-07-26

### Added
- Add CORS middleware, configurable via ALLOWED_ORIGINS (#122)


### Documentation
- Link deployed Swagger UI and fix coverage report URL (#119)


### Fixed
- Bump api-core.go to v0.0.438 (#113)
- Ingress class name
- Recognize prefix-strip middleware as release-worthy
- Use ClusterIP instead of LoadBalancer for api Service (#120)
- Fix Redis connection - wrong host, port env var collision (#121)
- Update secret path for cache auth
- Tracer provider shuts down before the server ever serves a request
- Point OTLP tracing endpoint at Tempo (missed on develop)



## 0.3.0 - 2026-07-25

### Added
- Add CORS middleware, configurable via ALLOWED_ORIGINS (#122)


### Documentation
- Link deployed Swagger UI and fix coverage report URL (#119)


### Fixed
- Bump api-core.go to v0.0.438 (#113)
- Ingress class name
- Recognize prefix-strip middleware as release-worthy
- Use ClusterIP instead of LoadBalancer for api Service (#120)
- Fix Redis connection - wrong host, port env var collision (#121)



## 0.2.3 - 2026-07-24

### Fixed
- Bump api-core.go to v0.0.438 (#113)
- Ingress class name
- Recognize prefix-strip middleware as release-worthy



## 0.2.2 - 2026-07-24

### Fixed
- Bump api-core.go to v0.0.438 (#113)
- Ingress class name



## 0.2.2 - 2026-07-24

### Fixed
- Bump api-core.go to v0.0.438 (#113)
- Ingress class name



## 0.2.1 - 2026-07-24

### Fixed
- Bump api-core.go to v0.0.437 (#109)



## 0.2.0 - 2026-07-24

### Added
- Migrate from Flux to ArgoCD for deployment (#98)


### Documentation
- Update README


### Fixed
- Repair handler wiring bugs that prevented this service from ever compiling (#93)
- Bump ExternalSecret apiVersion to v1 (#104)


## 0.1.0 - 2024-10-26

# Changelog

All notable changes to this project will be documented in this file.

## 0.1.36 - 2026-07-23

### Documentation
- Update README

### Fixed
- Repair handler wiring bugs that prevented this service from ever compiling (#93)

## [Unreleased]

### Added

- CONTRIBUTING.md, CODE_OF_CONDUCT.md, AGENTS.md/CLAUDE.md repo scaffolding.

### Fixed

- Every list handler (`listContributions`, `listReviews`, `listLicenses`, `listPersons`,
  `listPublishers`, `listStudios`, `listSystems`) called a nonexistent `data.Get<Plural>`
  function - this repo could never actually compile once its dependency chain was otherwise
  working, since these are compile errors, not runtime bugs. Corrected to `data.Query<Plural>`
  (the functions that actually exist in `catalog-data.go`).
- `getLicense` called `data.GetVolume` instead of `data.GetLicense`; `getPerson` called
  `data.GetLicense` instead of `data.GetPerson`. Both cross-entity mix-ups, presumably from
  copy-pasting `volumes.go` as a template without updating every call site.
- `getLicenseVolumes` built its filter with `apiutil.Filter{Operation: bson.D{...}}`, a type
  mismatch (`Operation` is `*string`) that would not compile either. Corrected to set
  `Operation`/`Value` per the actual `Filter` struct shape.
- Every single-item getter (`getContribution`, `getReview`, `getLicense`, `getPerson`,
  `getPublisher`, `getStudio`, `getSystem`, `getVolume`) was missing a `return` after writing
  the 404 response, so a not-found lookup would fall through and also write a (likely broken)
  200-with-nil-body response after the 404 headers were already sent.
- `main.go` imported `github.com/sweetrpg/db.go/database` - that GitHub repo was renamed to
  `mongodb.go`; updated the import path and `go.mod` require accordingly.
- Drops the PR workflow's `golint` step (unconditionally broken - pulls a transitive dep
  requiring Go >=1.25).
- Bumped dependencies to real tagged releases: common.go v0.0.16, mongodb.go v0.0.193,
  api-core.go v0.0.436, model-core.go v0.0.173, catalog-objects.go v0.0.196, catalog-data.go
  v0.0.21. This resolves the previously-known blocker (this service could not build against
  published versions of its dependency chain) - the full chain has now been released and this
  repo builds and tests green against real tags, not local `replace` directives.
