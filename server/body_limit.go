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
// constants.MaxBodyBytes. A declared Content-Length over the limit is refused without reading.
// A body of unknown length is read once, up to the limit, but only when the request carries
// credentials: the routes refuse an anonymous write before looking at its body.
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
		if c.Request.ContentLength > constants.MaxBodyBytes {
			c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, apiv.ErrorVO{Error: "body_too_large",
				Message: "the request body is larger than the limit"})
			return
		}
		if c.Request.ContentLength < 0 && c.GetHeader("Authorization") == "" {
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
