package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/getsentry/sentry-go"
	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/assets"
)

// checkStagedFiles requires every named staged file to be the caller's own upload and to exist,
// so a submission can't wait for review pointing at nothing. It writes the response when it
// returns false.
func checkStagedFiles(c *gin.Context, client *assets.Client, coverID string, sampleIDs []string) bool {
	if err := validateStagedIDs(authz.Subject(c), coverID, sampleIDs); err != nil {
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_staged_asset", Message: err.Error()})
		return false
	}
	err := stagedFilesExist(c.Request.Context(), client, authz.Token(c), coverID, sampleIDs)
	var missing assets.NotFoundError
	switch {
	case errors.As(err, &missing):
		c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_staged_asset", Message: "a staged file is missing; upload it again"})
	case err != nil:
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "staged_asset_check_failed", Message: "uploads could not be checked"})
	}
	return err == nil
}

func stagedFilesExist(ctx context.Context, client *assets.Client, token, coverID string, sampleIDs []string) error {
	get := func(kind, id string) error {
		if _, _, err := client.Get(ctx, token, kind, id); err != nil {
			return fmt.Errorf("check staged file: %w", err)
		}
		return nil
	}
	if coverID != "" {
		if err := get(stagedCoverKind, coverID); err != nil {
			return err
		}
	}
	for _, id := range sampleIDs {
		if err := get(stagedSampleKind, id); err != nil {
			return err
		}
	}
	return nil
}
