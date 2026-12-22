package server

import (
	"context"

	"github.com/gin-gonic/gin"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-data.go/data"
)

// submitterContext makes the verified caller and their profile name (the submitted_by_name
// snapshot, from the caller's own /profile; see PADR-0029 and PADR-0037) visible to catalog-data
// through the request context.
//
// It has to be registered before the routes, but the role middleware that resolves the caller
// runs per route after it, so the lookup is lazy: the first Value call that finds the caller
// resolved builds the data-layer context from them. A caller who isn't resolved yields nothing.
func submitterContext() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request = c.Request.WithContext(&lazySubmitterContext{Context: c.Request.Context(), gin: c})
		c.Next()
	}
}

type lazySubmitterContext struct {
	context.Context
	gin *gin.Context
}

func (l *lazySubmitterContext) Value(key any) any {
	if v := l.Context.Value(key); v != nil {
		return v
	}
	id := authz.Viewer(l.gin)
	if id == "" {
		return nil
	}
	return data.WithSubmitter(l.Context, id, authz.ViewerName(l.gin)).Value(key)
}
