package server

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"

	"github.com/getsentry/sentry-go"
	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/common.go/logging"
)

func setupStagedAssetHandlers(g *gin.Engine) {
	logging.Logger.Info("Setting up staged-asset endpoint handlers...")
	g.GET("/staged-assets/pending", listPendingStagedAssets)
}

// pendingStagedAssetsResponse carries SHA-256 hashes of the asset IDs, not the IDs: the endpoint
// is unauthenticated, and a raw staged ID would let any caller read or claim another
// submitter's staged file.
type pendingStagedAssetsResponse struct {
	CoverAssetHashes  []string `json:"coverAssetHashes"`
	SampleAssetHashes []string `json:"sampleAssetHashes"`
}

// hashAssetIDs returns the lowercase hex SHA-256 of each ID, in order. It never returns nil, so
// an empty list encodes as [] and not null.
func hashAssetIDs(ids []string) []string {
	hashes := make([]string, len(ids))
	for i, id := range ids {
		sum := sha256.Sum256([]byte(id))
		hashes[i] = hex.EncodeToString(sum[:])
	}
	return hashes
}

// List staged asset ids a pending submission still references.
//
//	@Summary		List staged asset ids referenced by a pending submission
//	@Description	Internal, unauthenticated (matches other GET list endpoints) - called by
//					assets-web's periodic reclaim job so it never deletes a staged cover/sample
//					still needed by a pending volume version. Returns SHA-256 hashes of the
//					asset IDs, not the IDs.
//	@Tags			staged-assets
//	@Produce		json
//	@Success		200	{object}	pendingStagedAssetsResponse
//	@Failure		500	{object}	apiv.ErrorVO
//	@Router			/staged-assets/pending [get]
func listPendingStagedAssets(c *gin.Context) {
	logging.Logger.Debug("listPendingStagedAssets: enter")
	pending, err := data.ListPendingStagedAssetIds(c.Request.Context())
	if err != nil {
		logging.Logger.Error("listPendingStagedAssets: query failed", "error", err)
		sentry.CaptureException(err)
		c.JSON(http.StatusInternalServerError, apiv.ErrorVO{Error: "query_failed", Message: internalMessage(c, err)})
		return
	}
	logging.Logger.Debug("listPendingStagedAssets: exit", "covers", len(pending.CoverAssetIds), "samples", len(pending.SampleAssetIds))

	c.JSON(http.StatusOK, pendingStagedAssetsResponse{
		CoverAssetHashes:  hashAssetIDs(pending.CoverAssetIds),
		SampleAssetHashes: hashAssetIDs(pending.SampleAssetIds),
	})
}
