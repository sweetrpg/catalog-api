package server

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

type pendingKind struct {
	path      string
	add       func(ctx context.Context) (*string, error)
	published func(ctx context.Context, id string) bool
}

// pendingKinds are the four entity types; a never-published volume is covered in gating_test.go.
func pendingKinds() []pendingKind {
	const by = "auth0|test-reviewer"
	return []pendingKind{
		{"/publishers", func(ctx context.Context) (*string, error) {
			return data.AddPendingPublisher(ctx, &vo.PublisherVO{Name: "New Press"}, by)
		}, func(ctx context.Context, id string) bool { v, _ := data.GetPublisher(ctx, id); return v != nil }},
		{"/studios", func(ctx context.Context) (*string, error) {
			return data.AddPendingStudio(ctx, &vo.StudioVO{Name: "New Studio"}, by)
		}, func(ctx context.Context, id string) bool { v, _ := data.GetStudio(ctx, id); return v != nil }},
		{"/persons", func(ctx context.Context) (*string, error) {
			return data.AddPendingPerson(ctx, &vo.PersonVO{Name: "New Person"}, by)
		}, func(ctx context.Context, id string) bool { v, _ := data.GetPerson(ctx, id); return v != nil }},
		{"/licenses", func(ctx context.Context) (*string, error) {
			return data.AddPendingLicense(ctx, &vo.LicenseVO{Title: "New License"}, by)
		}, func(ctx context.Context, id string) bool { v, _ := data.GetLicense(ctx, id); return v != nil }},
	}
}

func TestNewEntityIsPublishedOnlyByAWholeVersionAccept(t *testing.T) {
	editor := newCreateRouter(t, authz.RoleEditor)
	for _, kind := range pendingKinds() {
		for _, tc := range []struct {
			action    string
			body      any
			want      int
			published bool
			state     string
		}{
			{"accept", map[string]any{"fields": []string{"name"}}, http.StatusBadRequest, false, "submitted"},
			{"accept", nil, http.StatusOK, true, "live"},
			{"reject", nil, http.StatusOK, false, "rejected"},
			{"retract", nil, http.StatusOK, false, "withdrawn"},
		} {
			id, err := kind.add(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			rec := doRequest(t, editor, http.MethodPost, kind.path+"/"+*id+"/versions/1/"+tc.action, tc.body)
			if rec.Code != tc.want {
				t.Errorf("%s %s = %d, want %d: %s", tc.action, kind.path, rec.Code, tc.want, rec.Body.String())
			}
			if got := kind.published(t.Context(), *id); got != tc.published {
				t.Errorf("%s %s: published = %v, want %v", tc.action, kind.path, got, tc.published)
			}
			_, state, err := entryKinds[strings.TrimSuffix(kind.path[1:], "s")].first(t.Context(), *id)
			if err != nil || state != tc.state {
				t.Errorf("%s %s: state = %q, want %q (%v)", tc.action, kind.path, state, tc.state, err)
			}
		}
	}
}
