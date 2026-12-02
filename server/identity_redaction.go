package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/common.go/logging"
)

// identityFields are the audit attributes only an admin may see on a live record.
var identityFields = []string{"created_by", "updated_by", "deleted_by"}

// redactIdentity strips identityFields from every successful JSON:API GET response unless the
// caller is a verified admin. It wraps the response cache, so a cached body, which holds the
// full record, is redacted per caller on its way out. A caller whose token can't be verified
// gets the redacted view.
func redactIdentity(client *authz.Client) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method != http.MethodGet {
			c.Next()
			return
		}
		c.Header("Vary", "Authorization")
		if isAdminCaller(c, client) {
			c.Next()
			return
		}
		w := &redactingWriter{ResponseWriter: c.Writer, status: http.StatusOK}
		c.Writer = w
		c.Next()
		w.finish()
	}
}

func isAdminCaller(c *gin.Context, client *authz.Client) bool {
	token, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	if !ok || token == "" {
		return false
	}
	result, err := client.Check(c.Request.Context(), token, constants.ServiceName)
	if err != nil {
		logging.Logger.Warn("identity redaction: caller not verified, redacting", "error", err.Error())
		return false
	}
	return result.Allowed && authz.HasRole(result.Roles, authz.RoleAdmin)
}

// redactingWriter holds the response until the handler chain finishes, so the body can be
// rewritten before any byte reaches the client.
type redactingWriter struct {
	gin.ResponseWriter
	status  int
	body    bytes.Buffer
	written bool
}

func (w *redactingWriter) WriteHeader(code int) { w.status = code }
func (w *redactingWriter) WriteHeaderNow()      { w.written = true }
func (w *redactingWriter) Status() int          { return w.status }
func (w *redactingWriter) Size() int            { return w.body.Len() }
func (w *redactingWriter) Written() bool        { return w.written }

func (w *redactingWriter) Write(b []byte) (int, error) {
	w.written = true
	return w.body.Write(b)
}

func (w *redactingWriter) WriteString(s string) (int, error) {
	w.written = true
	return w.body.WriteString(s)
}

// finish sends the held response, redacted when it is a successful JSON:API body.
func (w *redactingWriter) finish() {
	body := w.body.Bytes()
	if w.status == http.StatusOK && strings.HasPrefix(w.Header().Get("Content-Type"), "application/vnd.api+json") {
		if redacted, ok := stripIdentityFields(body); ok {
			body = redacted
		} else {
			// An unreadable body can't be proven free of identity fields; send none of it.
			logging.Logger.Error("identity redaction: unparseable JSON:API body withheld")
			w.ResponseWriter.WriteHeader(http.StatusBadGateway)
			return
		}
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.ResponseWriter.WriteHeader(w.status)
	_, _ = w.ResponseWriter.Write(body)
}

// stripIdentityFields removes identityFields from the attributes of every resource in data and
// included.
func stripIdentityFields(body []byte) ([]byte, bool) {
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, false
	}
	for _, key := range []string{"data", "included"} {
		switch v := doc[key].(type) {
		case []any:
			for _, resource := range v {
				stripResource(resource)
			}
		case map[string]any:
			stripResource(v)
		}
	}
	out, err := json.Marshal(doc)
	return out, err == nil
}

func stripResource(resource any) {
	r, ok := resource.(map[string]any)
	if !ok {
		return
	}
	attrs, ok := r["attributes"].(map[string]any)
	if !ok {
		return
	}
	for _, field := range identityFields {
		delete(attrs, field)
	}
}
