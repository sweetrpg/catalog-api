package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

func codeOf(t *testing.T, body string) string {
	t.Helper()
	for _, code := range []string{codeFieldTooLong, codeTooManyItems, "body_too_large"} {
		if strings.Contains(body, code) {
			return code
		}
	}
	return ""
}

func TestVolumeCreateRefusesOverLimitFields(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	long := func(n int) string { return strings.Repeat("a", n) }
	tags := make([]string, constants.MaxTagCount+1)
	for i := range tags {
		tags[i] = "t"
	}
	ids := make([]string, constants.MaxLinkIDCount+1)
	for i := range ids {
		ids[i] = "x"
	}
	cases := []struct {
		name string
		body map[string]any
		want string
	}{
		{"title", map[string]any{"title": long(constants.MaxTitleRunes + 1)}, codeFieldTooLong},
		{"description", map[string]any{"title": "T", "description": long(constants.MaxTextRunes + 1)}, codeFieldTooLong},
		{"notes", map[string]any{"title": "T", "notes": long(constants.MaxTextRunes + 1)}, codeFieldTooLong},
		{"tag count", map[string]any{"title": "T", "tags": tags}, codeTooManyItems},
		{"tag length", map[string]any{"title": "T", "tags": []string{long(constants.MaxTagRunes + 1)}}, codeFieldTooLong},
		{"property value", map[string]any{"title": "T", "properties": []map[string]string{{"name": "n", "kind": "string", "value": long(constants.MaxPropertyValueRunes + 1)}}}, codeFieldTooLong},
		{"publisher ids", map[string]any{"title": "T", "publisherIds": ids}, codeTooManyItems},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doPost(t, editor, "/volumes", tc.body)
			if rec.Code != http.StatusBadRequest || codeOf(t, rec.Body.String()) != tc.want {
				t.Fatalf("= %d, want 400 %s: %.200s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
	if rec := doPost(t, editor, "/volumes", map[string]any{"title": long(constants.MaxTitleRunes), "description": long(constants.MaxTextRunes)}); rec.Code != http.StatusCreated {
		t.Fatalf("at the limits = %d, want 201: %.200s", rec.Code, rec.Body.String())
	}
}

func TestVolumePatchRefusesAGrowingOverLimitFieldButNotAnUnchangedOne(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	over := strings.Repeat("d", constants.MaxTextRunes+500)
	id, err := data.AddVolume(t.Context(), &vo.VolumeVO{Title: "Legacy", Description: over})
	if err != nil {
		t.Fatal(err)
	}
	path := "/volumes/" + *id

	if rec := doRequest(t, editor, http.MethodPatch, path, map[string]any{"title": "Legacy renamed", "description": over}); rec.Code != http.StatusOK {
		t.Fatalf("unchanged over-limit field = %d, want 200: %.200s", rec.Code, rec.Body.String())
	}
	rec := doRequest(t, editor, http.MethodPatch, path, map[string]any{"description": over + "x"})
	if rec.Code != http.StatusBadRequest || codeOf(t, rec.Body.String()) != codeFieldTooLong {
		t.Fatalf("changed over-limit field = %d, want 400 field_too_long: %.200s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, editor, http.MethodPatch, path, map[string]any{"description": "short again"}); rec.Code != http.StatusOK {
		t.Fatalf("shortening = %d, want 200: %.200s", rec.Code, rec.Body.String())
	}
}

func TestEntityCreateAndPatchRefuseOverLimitNames(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	tooLongName := strings.Repeat("n", constants.MaxTitleRunes+1)
	rec := doPost(t, editor, "/publishers", map[string]any{"name": tooLongName})
	if rec.Code != http.StatusBadRequest || codeOf(t, rec.Body.String()) != codeFieldTooLong {
		t.Fatalf("create = %d, want 400 field_too_long: %.200s", rec.Code, rec.Body.String())
	}
	id := seedPublisher(t, "Limit Publisher")
	rec = doRequest(t, editor, http.MethodPatch, "/publishers/"+id, map[string]any{"name": tooLongName})
	if rec.Code != http.StatusBadRequest || codeOf(t, rec.Body.String()) != codeFieldTooLong {
		t.Fatalf("patch = %d, want 400 field_too_long: %.200s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, editor, http.MethodPatch, "/publishers/"+id, map[string]any{"name": strings.Repeat("n", constants.MaxTitleRunes)}); rec.Code != http.StatusOK {
		t.Fatalf("at the limit = %d, want 200: %.200s", rec.Code, rec.Body.String())
	}
}

func TestWriteBodiesOverTheLimitAreRefusedWith413(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	body := map[string]any{"title": "T", "description": strings.Repeat("x", constants.MaxBodyBytes)}
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/volumes"},
		{http.MethodPost, "/publishers"},
		{http.MethodPatch, "/volumes/any"},
	} {
		rec := doRequest(t, editor, tc.method, tc.path, body)
		if rec.Code != http.StatusRequestEntityTooLarge || codeOf(t, rec.Body.String()) != "body_too_large" {
			t.Fatalf("%s %s = %d, want 413 body_too_large: %.200s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}
