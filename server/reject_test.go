package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/sweetrpg/catalog-api/constants"
)

func TestRejectMode(t *testing.T) {
	tests := []struct {
		gating, requested, want string
	}{
		{"off", "", rejectRemove},
		{"", "", rejectRemove},
		{"off", rejectRemove, rejectRemove},
		{"off", rejectReturn, ""},
		{"on", "", ""},
		{"on", rejectReturn, rejectReturn},
		{"on", rejectRemove, rejectRemove},
		{"on", "other", ""},
	}
	for _, tt := range tests {
		t.Setenv(constants.SUBMISSION_GATING, tt.gating)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		mode, ok := rejectMode(c, tt.requested)
		if mode != tt.want || ok != (tt.want != "") || (!ok && w.Code != http.StatusBadRequest) {
			t.Errorf("gating %q mode %q = %q, %v (%d), want %q", tt.gating, tt.requested, mode, ok, w.Code, tt.want)
		}
	}
}
