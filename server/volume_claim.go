package server

import (
	"context"
	"net/http"

	"github.com/getsentry/sentry-go"
	"github.com/gin-gonic/gin"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/common.go/logging"
)

// volumeClaim is the record claim a caller holds while it may overwrite a volume's live images:
// take it, validate under it, copy, write, release.
type volumeClaim struct{ id, token string }

// claimVolume claims the volume. It writes the response when it returns false.
func claimVolume(c *gin.Context, id string) (volumeClaim, bool) {
	token, err := data.ClaimRecord(c.Request.Context(), recordTypeVolume, id, authz.Viewer(c))
	if err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "claim_failed")
		return volumeClaim{}, false
	}
	return volumeClaim{id: id, token: token}, true
}

// renew restarts the lease after a slow step. False means the claim is lost, so nothing more may
// be written; the response is already written.
func (v volumeClaim) renew(c *gin.Context) bool {
	if err := data.RenewRecordClaim(c.Request.Context(), recordTypeVolume, v.id, v.token); err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "claim_failed")
		return false
	}
	return true
}

// release frees the claim even if the request was canceled; a failure only delays the next
// reviewer until the lease ends.
func (v volumeClaim) release(c *gin.Context) {
	if err := data.ReleaseRecordClaim(context.WithoutCancel(c.Request.Context()), recordTypeVolume, v.id, v.token); err != nil {
		logging.Logger.Warn("volume claim: release failed", "volumeId", v.id, "error", err)
		sentry.CaptureException(err)
	}
}
