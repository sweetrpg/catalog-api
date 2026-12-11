package server

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/sweetrpg/catalog-data.go/data"
)

func TestWriteDataError(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"nothing applies", data.ErrNoChangesAccepted, http.StatusBadRequest, "no_changes_accepted"},
		{"first publication", data.ErrWholeVersionOnly, http.StatusBadRequest, "whole_version_only"},
		{"duplicate tag", &data.DuplicateItemError{Kind: "tag", Name: "x"}, http.StatusBadRequest, "duplicate_item"},
		{"claimed", data.ErrReviewInProgress, http.StatusConflict, "review_in_progress"},
		{"lost race", data.ErrConcurrentAccept, http.StatusConflict, "stale_review"},
		{"wrapped", fmt.Errorf("volume x: %w", data.ErrStaleReview), http.StatusConflict, "stale_review"},
		{"other", errors.New("boom"), http.StatusTeapot, "fallback"},
		{"unmapped 400", errors.New("mongo: bad query"), http.StatusBadRequest, "fallback"},
		{"internal", errors.New("mongo: no reachable servers"), http.StatusInternalServerError, "fallback"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			fallback := http.StatusTeapot
			if tt.name == "internal" || tt.name == "unmapped 400" {
				fallback = tt.status
			}
			c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
			writeDataError(c, tt.err, fallback, "fallback")
			if strings.Contains(w.Body.String(), "mongo") {
				t.Errorf("internal error text sent to the caller: %s", w.Body.String())
			}
			if w.Code != tt.status || !strings.Contains(w.Body.String(), `"`+tt.code+`"`) {
				t.Errorf("got %d %s, want %d %s", w.Code, w.Body.String(), tt.status, tt.code)
			}
		})
	}
}
