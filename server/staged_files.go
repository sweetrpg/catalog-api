package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"

	"github.com/getsentry/sentry-go"
	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/assets"
	"github.com/sweetrpg/catalog-data.go/data"
)

// stagedDigests are the SHA-256 hex digests of a submission's staged files. A review verifies
// them, so what's published is what was submitted.
type stagedDigests struct {
	cover   *string
	samples []string
}

func (d stagedDigests) context(ctx context.Context) context.Context {
	return data.ContextWithStagedDigests(ctx, d.cover, d.samples)
}

func digestOf(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// checkStagedFiles requires every named staged file to be the caller's own upload and to exist,
// so a submission can't wait for review pointing at nothing, and returns their digests. It writes
// the response when ok is false.
func checkStagedFiles(c *gin.Context, client *assets.Client, coverID string, sampleIDs []string) (digests stagedDigests, ok bool) {
	if err := validateStagedIDs(authz.Subject(c), coverID, sampleIDs); err != nil {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_staged_asset", Message: err.Error()})
		return digests, false
	}
	digests, err := readStagedDigests(c.Request.Context(), client, authz.Token(c), coverID, sampleIDs)
	var missing assets.NotFoundError
	switch {
	case errors.As(err, &missing):
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_staged_asset", Message: "a staged file is missing; upload it again"})
	case err != nil:
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "staged_asset_check_failed", Message: "uploads could not be checked"})
	}
	return digests, err == nil
}

func readStagedDigests(ctx context.Context, client *assets.Client, token, coverID string, sampleIDs []string) (stagedDigests, error) {
	var digests stagedDigests
	get := func(kind, id string) (string, error) {
		content, _, err := client.Get(ctx, token, kind, id)
		if err != nil {
			return "", fmt.Errorf("check staged file: %w", err)
		}
		return digestOf(content), nil
	}
	if coverID != "" {
		digest, err := get(stagedCoverKind, coverID)
		if err != nil {
			return digests, err
		}
		digests.cover = &digest
	}
	for _, id := range sampleIDs {
		digest, err := get(stagedSampleKind, id)
		if err != nil {
			return digests, err
		}
		digests.samples = append(digests.samples, digest)
	}
	return digests, nil
}
