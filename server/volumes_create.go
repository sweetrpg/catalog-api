package server

import (
	"context"
	"errors"
	"fmt"
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
	"net/http"
	"net/url"
	"strings"

	"github.com/getsentry/sentry-go"
	"github.com/gin-contrib/cache/persistence"
	"github.com/gin-gonic/gin"
	"github.com/google/jsonapi"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/assets"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/common.go/logging"
	modelcore "github.com/sweetrpg/model-core.go/vo"
)

// createVolumeRequest is the POST /volumes body. It mirrors patchVolumeRequest's field set and
// wire names, but title is required and every field is a value, not a presence-pointer - a
// create has no "field omitted vs field set empty" distinction to preserve.
type createVolumeRequest struct {
	Title          string            `json:"title"`
	Description    string            `json:"description"`
	Notes          string            `json:"notes"`
	Format         string            `json:"format"`
	Tags           []string          `json:"tags"`
	Properties     []propertyRequest `json:"properties"`
	PublisherIDs   []string          `json:"publisherIds"`
	StudioIDs      []string          `json:"studioIds"`
	SystemIDs      []string          `json:"systemIds"`
	LicenseIDs     []string          `json:"licenseIds"`
	CoverAssetId   string            `json:"coverAssetId"`
	SampleAssetIds []string          `json:"sampleAssetIds"`
	Credits        []creditRequest   `json:"credits"`
	// ReservationID is the submitter's "new" draft reservation, whose slot the volume takes.
	ReservationID string `json:"reservationId"`
}

// Create a volume.
//
//	@Summary		Create a volume
//	@Description	Creates a new volume. editor/admin: live (201). submitter: pending review (202) when SUBMISSION_GATING is on, live when off, 503 otherwise. Title is required.
//	@Description	coverAssetId and sampleAssetIds name the caller's staged uploads. A live volume has them promoted after it is saved; any that could not be attached come back as X-Unattached-Asset headers on the 201 ("cover:<urlescaped id>", "sample:<urlescaped id>").
//	@Description	A credit without personId or contributionType fails for every role. If saving credits fails on a live create, the credits that may not have been saved (all requested credits when the save fails) come back as X-Missing-Credit headers on the 201 ("<personId>:<urlescaped contributionType>"); the volume is still created.
//	@Tags			volumes
//	@Accept			json
//	@Produce		application/vnd.api+json
//	@Produce		json
//	@Param			request	body		createVolumeRequest	true	"Volume to create"
//	@Success		201		{object}	object	"Live volume as a JSON:API document (application/vnd.api+json): data.type, data.id, data.attributes and relationships for the volume resource. Headers: X-Missing-Credit (repeated; credits that may not have been saved, <personId>:<urlescaped contributionType>), X-Unattached-Asset (repeated; cover:<urlescaped id> or sample:<urlescaped id>)"
//	@Success		202		{object}	pendingCreateResponse	"Submitted for review; body is {id, version: 1, state: submitted}"
//	@Failure		400		{object}	apiv.ErrorVO	"error: invalid_request, invalid_staged_asset, sample_limit_exceeded (more than 5 samples), field_too_long, too_many_items, unknown_reference, unknown_vocabulary_value (vocabulary checks on pending creates only; a credit missing personId or contributionType fails for every role); submission_cap_reached on pending creates only"
//	@Failure		401		{object}	apiv.ErrorVO	"Missing or invalid bearer token"
//	@Failure		403		{object}	apiv.ErrorVO	"Caller lacks the admin, editor, or submitter role"
//	@Failure		413		{object}	apiv.ErrorVO	"error: body_too_large (JSON body over 1 MiB)"
//	@Failure		409		{object}	apiv.ErrorVO	"Submitter-pending path only; error: draft_exists, draft_invalid, draft_busy, staged_asset_changed"
//	@Failure		500		{object}	apiv.ErrorVO	"error: staged_asset_check_failed, cap_lookup_failed, query_failed, create_failed"
//	@Failure		503		{object}	apiv.ErrorVO	"error: submission_gating_unset (submitter with SUBMISSION_GATING neither on nor off); authz_unavailable or user_resolution_unavailable from the auth check"
//	@Router			/volumes [post]
func createVolume(c *gin.Context, assetsClient *assets.Client, store persistence.CacheStore) {
	var req createVolumeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: err.Error()})
		return
	}
	if strings.TrimSpace(req.Title) == "" {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: "title is required"})
		return
	}
	if len(req.SampleAssetIds) > maxSampleAssetIds {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{
			Error:   "sample_limit_exceeded",
			Message: fmt.Sprintf("a volume may have at most %d samples", maxSampleAssetIds),
		})
		return
	}

	if !checkVolumeLimits(c, req.shape(), nil, "") {
		return
	}

	pending, ok := createsPending(c)
	if !ok {
		return
	}
	// Uploads are promoted at accept, or right after a live create, so they must be the caller's own.
	digests, ok := checkStagedFiles(c, assetsClient, req.CoverAssetId, req.SampleAssetIds)
	if !ok {
		return
	}

	subject := authz.Viewer(c)
	owner := ""
	if pending {
		owner = subject
	}
	if err := checkCreate(c.Request.Context(), req, owner); err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "query_failed")
		return
	}
	newVolume := vo.VolumeVO{
		Title:       req.Title,
		Description: req.Description,
		Notes:       req.Notes,
		Format:      req.Format,
		Tags:        createVolumeTags(req.Tags),
		Properties:  createVolumeProperties(req.Properties),
	}
	for _, id := range req.PublisherIDs {
		newVolume.Publishers = append(newVolume.Publishers, &vo.PublisherVO{ID: id})
	}
	for _, id := range req.StudioIDs {
		newVolume.Studios = append(newVolume.Studios, &vo.StudioVO{ID: id})
	}
	for _, id := range req.LicenseIDs {
		newVolume.Licenses = append(newVolume.Licenses, &vo.LicenseVO{ID: id})
	}
	for _, id := range req.SystemIDs {
		newVolume.Systems = append(newVolume.Systems, &vo.SystemVO{ID: id})
	}
	newVolume.Systems, newVolume.SystemTitles = resolveSystemRefs(c.Request.Context(), newVolume.Systems, nil)
	newVolume.CreatedBy = subject
	newVolume.UpdatedBy = subject

	var id *string
	var err error
	if pending {
		var cover *string
		if req.CoverAssetId != "" {
			cover = &req.CoverAssetId
		}
		err = submitVolume(c, req.ReservationID, data.NewRecord, func(ctx context.Context) (string, int, error) {
			created, err := data.AddPendingVolumeWithCredits(digests.context(ctx), &newVolume, subject, cover, req.SampleAssetIds, pendingCredits(req.Credits))
			if err != nil || created == nil {
				return "", 0, err
			}
			id = created
			return *created, 1, nil
		})
	} else {
		id, err = data.AddVolume(c.Request.Context(), &newVolume)
	}
	if err != nil {
		logging.Logger.Error("createVolume: add failed", "error", err)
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
		logging.Logger.Info("createVolume: submitted", "id", *id, "submittedBy", subject)
		writePendingCreate(c, *id)
		return
	}
	unattached := attachStaged(c, assetsClient, *id, req.CoverAssetId, req.SampleAssetIds)
	missing := publishCredits(c, store, *id, req.Credits, subject)
	volumeEventPublisher.PublishEntityCreated(c.Request.Context(), "volume", *id, 1, map[string]interface{}{
		"title": req.Title,
	})
	invalidateCachedPaths(store, "/volumes", "/volumes/"+*id, "/publishers", "/studios", "/systems")

	result, err := data.GetVolume(c.Request.Context(), *id)
	if err != nil {
		logging.Logger.Error("createVolume: post-create query failed", "id", *id, "error", err)
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "query_failed", Message: internalMessage(c, err)})
		return
	}

	logging.Logger.Info("createVolume: created", "id", *id, "createdBy", subject)
	// The volume is published whatever happens to its credits; the header names the ones that
	// didn't save, since the JSON:API body is the record.
	for _, credit := range missing {
		c.Writer.Header().Add("X-Missing-Credit", credit.PersonID+":"+url.QueryEscape(credit.ContributionType))
	}
	for _, asset := range unattached {
		c.Writer.Header().Add("X-Unattached-Asset", asset)
	}
	c.Writer.Header().Set("Content-type", jsonapi.MediaType)
	c.Writer.WriteHeader(http.StatusCreated)
	if err := jsonapi.MarshalPayload(c.Writer, result); err != nil {
		sentry.CaptureException(err)
	}
}

// attachStaged promotes a new live volume's staged cover and samples and attaches them. The volume
// is saved either way, so a failure returns the assets that weren't attached ("cover:<id>" and
// "sample:<id>") instead of undoing the create.
func attachStaged(c *gin.Context, assetsClient *assets.Client, id, cover string, samples []string) []string {
	if cover == "" && len(samples) == 0 {
		return nil
	}
	failed := func(err error) []string {
		logging.Logger.Error("createVolume: staged assets not attached", "id", id, "error", err)
		sentry.CaptureException(err)
		var out []string
		if cover != "" {
			out = append(out, "cover:"+url.QueryEscape(cover))
		}
		for _, sample := range samples {
			out = append(out, "sample:"+url.QueryEscape(sample))
		}
		return out
	}
	staged := newPromotion(id, cover, samples)
	if _, err := staged.copy(c.Request.Context(), assetsClient, authz.Token(c)); err != nil {
		return failed(err)
	}
	volume, err := data.GetVolume(c.Request.Context(), id)
	if err != nil || volume == nil {
		return failed(errors.Join(err, data.ErrVersionNotFound))
	}
	if staged.coverID != nil {
		volume.CoverAssetId = *staged.coverID
	}
	if staged.sampleIDs != nil {
		volume.SampleAssetIds = staged.sampleIDs
	}
	volume.UpdatedBy = authz.Viewer(c)
	if _, err := data.UpdateVolume(c.Request.Context(), id, volume, catalogmodels.VersionStateLive); err != nil {
		return failed(err)
	}
	staged.deleteStaged(c.Request.Context(), assetsClient, authz.Token(c))
	return nil
}

func createVolumeTags(names []string) []modelcore.TagVO {
	if len(names) == 0 {
		return nil
	}
	out := make([]modelcore.TagVO, len(names))
	for i, name := range names {
		out[i] = modelcore.TagVO{Name: name}
	}
	return out
}

func createVolumeProperties(props []propertyRequest) []modelcore.PropertyVO {
	if len(props) == 0 {
		return nil
	}
	out := make([]modelcore.PropertyVO, len(props))
	for i, p := range props {
		out[i] = modelcore.PropertyVO{Name: p.Name, Kind: p.Kind, Value: p.Value}
	}
	return out
}
