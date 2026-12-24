package server

import (
	"context"
	"net/http"
	"strconv"

	"github.com/getsentry/sentry-go"
	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/common.go/logging"
)

// usedByLimit caps the volumes listed for one pending record; usedByTotal has the full count.
const usedByLimit = 20

type pendingReference struct {
	Type    string `json:"type"`
	ID      string `json:"id"`
	State   string `json:"state"`
	Name    string `json:"name"` // the entry's name; a license's title
	Version int    `json:"version"`
}

type pendingUse struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
	Title   string `json:"title"`
}

type pendingItem struct {
	Record any `json:"record"`
	// References are a volume's unpublished links; UsedBy are the pending volumes using a record.
	References  []pendingReference `json:"references,omitempty"`
	UsedBy      []pendingUse       `json:"usedBy,omitempty"`
	UsedByTotal int64              `json:"usedByTotal,omitempty"`
	// Duplicates are other records with the same name, shown to reviewers only.
	Duplicates []nameMatch `json:"duplicates,omitempty"`
}

type pendingListResponse struct {
	Items []pendingItem `json:"items"`
	Total int64         `json:"total"`
}

// pendingLister lists one type's pending items; a non-empty id narrows it to that record, which
// only volumes support.
type pendingLister func(ctx context.Context, reader data.VersionReader, id string, start int64, limit int) ([]pendingItem, int64, error)

var pendingListers = map[string]pendingLister{
	recordTypeVolume: listPendingVolumeItems,
	"publisher": listPendingEntries("publisher", data.ListPendingPublishers,
		func(v *vo.PublisherVersionVO) (string, string) { return v.RecordID, v.Name }),
	"studio": listPendingEntries("studio", data.ListPendingStudios,
		func(v *vo.StudioVersionVO) (string, string) { return v.RecordID, v.Name }),
	"person": listPendingEntries("person", data.ListPendingPersons,
		func(v *vo.PersonVersionVO) (string, string) { return v.RecordID, v.Name }),
	"license": listPendingEntries("license", data.ListPendingLicenses,
		func(v *vo.LicenseVersionVO) (string, string) { return v.RecordID, v.Title }),
}

func listPendingVolumeItems(ctx context.Context, reader data.VersionReader, id string, start int64, limit int) ([]pendingItem, int64, error) {
	versions, total, err := pendingVolumeVersions(ctx, reader, id, start, limit)
	if err != nil {
		return nil, 0, err
	}
	items := []pendingItem{}
	for _, v := range versions {
		links, err := blockedLinks(ctx, v, nil, removalVetoes{})
		if err != nil {
			return nil, 0, err
		}
		item := pendingItem{Record: v}
		for _, link := range links {
			version, state, name, err := entryKinds[link.Type].firstNamed(ctx, link.ID)
			if err != nil {
				return nil, 0, err
			}
			item.References = append(item.References, pendingReference{link.Type, link.ID, state, name, version})
		}
		items = append(items, item)
	}
	return items, total, nil
}

// pendingVolumeVersions pages the pending new volumes, or with an id returns that record's
// pending new version if the reader may see one.
func pendingVolumeVersions(ctx context.Context, reader data.VersionReader, id string, start int64, limit int) ([]*vo.VolumeVersionVO, int64, error) {
	if id == "" {
		return data.ListPendingVolumes(ctx, reader, start, limit)
	}
	if !reader.Reviewer && reader.UserID == "" {
		return nil, 0, data.ErrSubmitterRequired
	}
	versions, err := data.ListVolumeVersions(ctx, id, reader)
	if err != nil {
		return nil, 0, err
	}
	// The reader scope already limits a non-reviewer to published versions and their own.
	for _, v := range versions { // newest first
		if v.State == vo.VersionStateSubmitted && v.BaseVersion == nil {
			return []*vo.VolumeVersionVO{v}, 1, nil
		}
	}
	return nil, 0, nil
}

func listPendingEntries[V any](kind string,
	list func(context.Context, data.VersionReader, int64, int) ([]*V, int64, error),
	identify func(*V) (recordID, name string)) pendingLister {
	return func(ctx context.Context, reader data.VersionReader, _ string, start int64, limit int) ([]pendingItem, int64, error) {
		versions, total, err := list(ctx, reader, start, limit)
		if err != nil {
			return nil, 0, err
		}
		items := []pendingItem{}
		for _, v := range versions {
			recordID, name := identify(v)
			volumes, used, err := data.ListPendingVolumesReferencing(ctx, reader, kind, recordID, 0, usedByLimit)
			if err != nil {
				return nil, 0, err
			}
			item := pendingItem{Record: v, UsedByTotal: used}
			if reader.Reviewer {
				if item.Duplicates, err = duplicatesOf(ctx, reader, kind, recordID, name); err != nil {
					return nil, 0, err
				}
			}
			for _, volume := range volumes {
				item.UsedBy = append(item.UsedBy, pendingUse{volume.RecordID, volume.Version, volume.Title})
			}
			items = append(items, item)
		}
		return items, total, nil
	}
}

// duplicatesOf lists the other records that share a pending record's name.
func duplicatesOf(ctx context.Context, reader data.VersionReader, kind, recordID, name string) ([]nameMatch, error) {
	matches, _, err := nameMatchers[kind](ctx, reader, name)
	var others []nameMatch
	for _, m := range matches {
		if m.ID != recordID {
			others = append(others, m)
		}
	}
	return others, err
}

// List new records awaiting review.
//
//	@Summary		List pending new records
//	@Description	editor/admin see all; a submitter sees their own. Each item carries its associated submissions, and for editor/admin the other records with the same name.
//	@Tags			review
//	@Produce		json
//	@Param			type	query		string	true	"volume, publisher, studio, person, or license"
//	@Param			id		query		string	false	"Return only this volume record's pending submission (type=volume)"
//	@Param			owner	query		string	false	"me: only the caller's own submissions, with a matching total (already the case for a submitter)"
//	@Param			start	query		int		false	"Offset"
//	@Param			limit	query		int		false	"Page size"
//	@Success		200		{object}	pendingListResponse
//	@Failure		400		{object}	apiv.ErrorVO
//	@Failure		500		{object}	apiv.ErrorVO
//	@Router			/review-queue/pending [get]
func listPendingSubmissions(c *gin.Context) {
	list, known := pendingListers[c.Query("type")]
	start, startErr := strconv.ParseInt(c.DefaultQuery("start", "0"), 10, 64)
	limit, limitErr := strconv.Atoi(c.DefaultQuery("limit", "0"))
	if !known || startErr != nil || limitErr != nil {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: "a known type and numeric start and limit are required"})
		return
	}
	id := c.Query("id")
	if id != "" && c.Query("type") != recordTypeVolume {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: "id is only supported for type=volume"})
		return
	}
	reader := roleReader(c)
	switch c.Query("owner") {
	case "":
	case "me":
		// A non-reviewer reader is scoped to the caller's own submissions; duplicates, which only
		// reviewers see, are left out of an own-only list.
		reader.Reviewer = false
	default:
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: "owner can only be me"})
		return
	}
	items, total, err := list(c.Request.Context(), reader, id, start, limit)
	if err != nil {
		// The caller may be a submitter, so the error stays in the log.
		logging.Logger.Error("listPendingSubmissions: query failed", "type", c.Query("type"), "error", err)
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "query_failed", Message: "pending submissions could not be listed"})
		return
	}
	c.JSON(http.StatusOK, pendingListResponse{Items: items, Total: total})
}

type pendingCountResponse struct {
	Volume    int64 `json:"volume"`
	Publisher int64 `json:"publisher"`
	Studio    int64 `json:"studio"`
	Person    int64 `json:"person"`
	License   int64 `json:"license"`
	// Edits counts published records of each type that have submitted edits.
	Edits editedCountResponse `json:"edits"`
}

type editedCountResponse struct {
	Volume    int64 `json:"volume"`
	Publisher int64 `json:"publisher"`
	Studio    int64 `json:"studio"`
	Person    int64 `json:"person"`
	License   int64 `json:"license"`
}

// Count new records awaiting review.
//
//	@Summary		Count pending new records
//	@Description	editor/admin only. How many new records of each type await review, and under edits how many published records of each type have submitted edits, without the records themselves.
//	@Tags			review
//	@Produce		json
//	@Success		200	{object}	pendingCountResponse
//	@Failure		500	{object}	apiv.ErrorVO
//	@Router			/review-queue/pending-count [get]
func countPendingSubmissions(c *gin.Context) {
	counts, err := data.CountPending(c.Request.Context(), roleReader(c))
	if err != nil {
		logging.Logger.Error("countPendingSubmissions: query failed", "error", err)
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "query_failed", Message: "pending submissions could not be counted"})
		return
	}
	edits, err := data.CountEditedRecords(c.Request.Context())
	if err != nil {
		logging.Logger.Error("countPendingSubmissions: edited count failed", "error", err)
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "query_failed", Message: "pending submissions could not be counted"})
		return
	}
	c.JSON(http.StatusOK, pendingCountResponse{
		Volume: counts.Volume, Publisher: counts.Publisher, Studio: counts.Studio, Person: counts.Person, License: counts.License,
		Edits: editedCountResponse{Volume: edits.Volume, Publisher: edits.Publisher, Studio: edits.Studio, Person: edits.Person, License: edits.License},
	})
}
