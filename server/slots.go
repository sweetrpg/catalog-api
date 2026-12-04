package server

import (
	"errors"
	"fmt"
	"os"

	"github.com/gin-gonic/gin"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-api/submissioncap"
	"github.com/sweetrpg/catalog-data.go/data"
)

var errCapLookup = errors.New("the submission cap could not be checked")

// withSlot runs a submitter's submission under their cap for entityType. With gating off it only
// runs submit. Otherwise it refuses at the cap, fails closed if the cap or count can't be read,
// and rechecks after the write, withdrawing the submission if parallel requests went over.
// submit returns the record and version it created.
func withSlot(c *gin.Context, entityType string, submit func() (string, int, error)) error {
	if os.Getenv(constants.SUBMISSION_GATING) != gatingOn {
		_, _, err := submit()
		return err
	}
	ctx, userID := c.Request.Context(), authz.Viewer(c)
	limit, err := submissioncap.CapFor(ctx, userID, entityType)
	if err != nil {
		return fmt.Errorf("%w: %w", errCapLookup, err)
	}
	inUse, err := data.CountSlots(ctx, entityType, userID)
	if err != nil {
		return fmt.Errorf("%w: %w", errCapLookup, err)
	}
	// WithinSlotLimit reads a limit of 0 as unlimited, so a cap of 0 must be refused here.
	if inUse >= int64(limit) {
		return fmt.Errorf("%s: %w", entityType, data.ErrSlotLimit)
	}
	if err := data.WithinSlotLimit(ctx, entityType, userID, limit, submit); err != nil {
		if errors.Is(err, data.ErrSlotLimit) {
			return fmt.Errorf("%s: %w", entityType, err)
		}
		return err
	}
	return nil
}
