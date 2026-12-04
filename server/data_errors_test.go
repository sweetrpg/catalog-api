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
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			writeDataError(c, tt.err, http.StatusTeapot, "fallback")
			if w.Code != tt.status || !strings.Contains(w.Body.String(), `"`+tt.code+`"`) {
				t.Errorf("got %d %s, want %d %s", w.Code, w.Body.String(), tt.status, tt.code)
			}
		})
	}
}

func TestUnreferencedKeepsPublishedImages(t *testing.T) {
	p := newPromotion("v1", "u", []string{"u-1", "u-2"})
	got := unreferenced(p.files, "v1", []string{"v1-0"})
	if len(got) != 1 || got[0].toID != "v1-1" {
		t.Errorf("unreferenced = %+v, want only v1-1", got)
	}
}
