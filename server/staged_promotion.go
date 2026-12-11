package server

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/getsentry/sentry-go"
	"github.com/sweetrpg/catalog-api/assets"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
	"github.com/sweetrpg/common.go/logging"
)

const (
	stagedCoverKind  = "cover-staged"
	stagedSampleKind = "sample-staged"
)

// stagedOwner is the owner part of a staged asset id. It mirrors catalog-web's
// sanitizedAssetUserID and assets-web's ownership rule.
func stagedOwner(subject string) string {
	return strings.ReplaceAll(subject, "|", "-")
}

// validateStagedIDs accepts only the forms assets-web lets this subject write:
// cover-staged/<owner>, cover-staged/<owner>-<n>, and sample-staged/<owner>-<n>.
func validateStagedIDs(subject, coverID string, sampleIDs []string) error {
	if len(sampleIDs) > maxSampleAssetIds {
		return fmt.Errorf("a volume may have at most %d samples", maxSampleAssetIds)
	}
	owner := stagedOwner(subject)
	numbered := func(id string) bool {
		index, found := strings.CutPrefix(id, owner+"-")
		_, err := strconv.ParseUint(index, 10, 64)
		return found && err == nil
	}
	if coverID != "" && (owner == "" || (coverID != owner && !numbered(coverID))) {
		return fmt.Errorf("staged cover is not one of your uploads")
	}
	for _, id := range sampleIDs {
		if owner == "" || !numbered(id) {
			return fmt.Errorf("staged sample is not one of your uploads")
		}
	}
	return nil
}

// promotion is the set of staged files one publication moves to live ids. Callers copy
// everything, publish, and only then delete the staged files, so a failure at either of the
// first two steps leaves every upload in place for a retry.
type promotion struct {
	files []promotedFile
	// coverID and sampleIDs are the live ids; nil when nothing of that kind is staged.
	coverID   *string
	sampleIDs []string
}

type promotedFile struct {
	fromKind, fromID, toKind, toID string
	// digest is the file's SHA-256 at submit, empty for a submission made before digests.
	digest string
}

var errStagedChanged = errors.New("a staged file changed or is gone since it was submitted")

// expect records the digests v holds for the files it names.
func (p promotion) expect(v *vo.VolumeVersionVO) {
	for i, f := range p.files {
		if f.fromKind == stagedCoverKind {
			if v.StagedCoverDigest != nil && v.StagedCoverAssetId != nil && *v.StagedCoverAssetId == f.fromID {
				p.files[i].digest = *v.StagedCoverDigest
			}
			continue
		}
		if j := slices.Index(v.StagedSampleAssetIds, f.fromID); j >= 0 && j < len(v.StagedSampleDigests) {
			p.files[i].digest = v.StagedSampleDigests[j]
		}
	}
}

func newPromotion(volumeID, stagedCoverID string, stagedSampleIDs []string) promotion {
	var p promotion
	if stagedCoverID != "" {
		p.coverID = &volumeID
		p.files = append(p.files, promotedFile{fromKind: stagedCoverKind, fromID: stagedCoverID, toKind: "cover", toID: volumeID})
	}
	for i, stagedID := range stagedSampleIDs {
		liveID := fmt.Sprintf("%s-%d", volumeID, i)
		p.sampleIDs = append(p.sampleIDs, liveID)
		p.files = append(p.files, promotedFile{fromKind: stagedSampleKind, fromID: stagedID, toKind: "sample", toID: liveID})
	}
	return p
}

type stagedContent struct {
	data        []byte
	contentType string
}

// load reads every staged file and verifies its digest. On failure it also returns the API error
// code.
func (p promotion) load(ctx context.Context, client *assets.Client, token string) ([]stagedContent, string, error) {
	loaded := make([]stagedContent, len(p.files))
	for i, f := range p.files {
		content, contentType, err := client.Get(ctx, token, f.fromKind, f.fromID)
		var missing assets.NotFoundError
		if f.digest != "" && (errors.As(err, &missing) || (err == nil && digestOf(content) != f.digest)) {
			return nil, "staged_asset_changed", errStagedChanged
		}
		if err != nil {
			return nil, f.failureCode(), err
		}
		loaded[i] = stagedContent{content, contentType}
	}
	return loaded, "", nil
}

// store writes the loaded files to their live ids: the verified bytes, not a second read.
func (p promotion) store(ctx context.Context, client *assets.Client, token string, loaded []stagedContent) (string, error) {
	for i, f := range p.files {
		if err := client.Store(ctx, token, f.toKind, f.toID, loaded[i].data, loaded[i].contentType); err != nil {
			return f.failureCode(), err
		}
	}
	return "", nil
}

func (f promotedFile) failureCode() string {
	if f.fromKind == stagedCoverKind {
		return "cover_promote_failed"
	}
	return "sample_promote_failed"
}

// copy copies every staged file to its live id, once all of them have been verified.
func (p promotion) copy(ctx context.Context, client *assets.Client, token string) (string, error) {
	loaded, code, err := p.load(ctx, client, token)
	if err == nil {
		code, err = p.store(ctx, client, token, loaded)
	}
	if err != nil {
		logging.Logger.Error("promotion: copy failed", "code", code, "error", err)
		sentry.CaptureException(err)
	}
	return code, err
}

// deleteStaged removes the staged files after publication, sparing any that a pending or returned
// submission of any volume still names. A failure is only logged: the publication stands, and
// assets-web's reclaim job removes what's left.
func (p promotion) deleteStaged(ctx context.Context, client *assets.Client, token string) {
	if len(p.files) == 0 {
		return
	}
	// A client that hangs up after publication shouldn't leave the files behind.
	ctx = context.WithoutCancel(ctx)
	pending, err := data.ListPendingStagedAssetIds(ctx)
	if err != nil {
		logging.Logger.Warn("promotion: staged cleanup skipped", "error", err)
		sentry.CaptureException(err)
		return
	}
	for _, f := range p.files {
		kept := pending.SampleAssetIds
		if f.fromKind == stagedCoverKind {
			kept = pending.CoverAssetIds
		}
		if slices.Contains(kept, f.fromID) {
			continue
		}
		if err := client.Delete(ctx, token, f.fromKind, f.fromID); err != nil {
			logging.Logger.Warn("promotion: staged delete failed", "fromKind", f.fromKind, "toId", f.toID, "error", err)
			sentry.CaptureException(err)
		}
	}
}
