package server

import (
	"bytes"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/catalog-api/constants"
)

// bodyLimit answers 413 body_too_large for a write request whose body is over
// constants.MaxBodyBytes. It reads the body once, up to the limit, so a chunked request with no
// Content-Length is refused the same way.
func bodyLimit() gin.HandlerFunc {
	return func(c *gin.Context) {
		switch c.Request.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch:
		default:
			c.Next()
			return
		}
		if c.Request.Body == nil || c.Request.Body == http.NoBody {
			c.Next()
			return
		}
		raw, err := io.ReadAll(io.LimitReader(c.Request.Body, constants.MaxBodyBytes+1))
		if err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, apiv.ErrorVO{Error: "invalid_request", Message: "the request body could not be read"})
			return
		}
		if len(raw) > constants.MaxBodyBytes {
			c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, apiv.ErrorVO{Error: "body_too_large",
				Message: "the request body is larger than the limit"})
			return
		}
		c.Request.Body = io.NopCloser(bytes.NewReader(raw))
		c.Next()
	}
}
