package server

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
	modelcore "github.com/sweetrpg/model-core.go/vo"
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
	if rec := doPost(t, editor, "/volumes", map[string]any{"title": long(constants.MaxTitleRunes), "description": long(constants.MaxTextRunes), "notes": long(constants.MaxTextRunes)}); rec.Code != http.StatusCreated {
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

func isLimitCode(body string) bool {
	return strings.Contains(body, codeFieldTooLong) || strings.Contains(body, codeTooManyItems)
}

func TestVolumeCreateAcceptsEveryFieldAtItsLimitAndRefusesOneMore(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	long := func(n int) string { return strings.Repeat("a", n) }
	list := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = "x"
		}
		return out
	}
	props := func(n int) []map[string]string {
		out := make([]map[string]string, n)
		for i := range out {
			out[i] = map[string]string{"name": "p", "kind": "string", "value": "v"}
		}
		return out
	}
	credits := func(n int) []map[string]string {
		out := make([]map[string]string, n)
		for i := range out {
			out[i] = map[string]string{"personId": "p", "contributionType": "author"}
		}
		return out
	}
	cases := []struct {
		name     string
		at, over map[string]any
	}{
		{"tag count", map[string]any{"tags": list(constants.MaxTagCount)}, map[string]any{"tags": list(constants.MaxTagCount + 1)}},
		{"tag length", map[string]any{"tags": []string{long(constants.MaxTagRunes)}}, map[string]any{"tags": []string{long(constants.MaxTagRunes + 1)}}},
		{"property count", map[string]any{"properties": props(constants.MaxPropertyCount)}, map[string]any{"properties": props(constants.MaxPropertyCount + 1)}},
		{"property name", map[string]any{"properties": []map[string]string{{"name": long(constants.MaxPropertyNameRunes), "kind": "string", "value": "v"}}},
			map[string]any{"properties": []map[string]string{{"name": long(constants.MaxPropertyNameRunes + 1), "kind": "string", "value": "v"}}}},
		{"property value", map[string]any{"properties": []map[string]string{{"name": "n", "kind": "string", "value": long(constants.MaxPropertyValueRunes)}}},
			map[string]any{"properties": []map[string]string{{"name": "n", "kind": "string", "value": long(constants.MaxPropertyValueRunes + 1)}}}},
		{"credits", map[string]any{"credits": credits(constants.MaxCreditCount)}, map[string]any{"credits": credits(constants.MaxCreditCount + 1)}},
		{"publisher ids", map[string]any{"publisherIds": list(constants.MaxLinkIDCount)}, map[string]any{"publisherIds": list(constants.MaxLinkIDCount + 1)}},
		{"studio ids", map[string]any{"studioIds": list(constants.MaxLinkIDCount)}, map[string]any{"studioIds": list(constants.MaxLinkIDCount + 1)}},
		{"license ids", map[string]any{"licenseIds": list(constants.MaxLinkIDCount)}, map[string]any{"licenseIds": list(constants.MaxLinkIDCount + 1)}},
		{"system ids", map[string]any{"systemIds": list(constants.MaxLinkIDCount)}, map[string]any{"systemIds": list(constants.MaxLinkIDCount + 1)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			at := map[string]any{"title": "Bounds"}
			over := map[string]any{"title": "Bounds"}
			for k, v := range tc.at {
				at[k] = v
			}
			for k, v := range tc.over {
				over[k] = v
			}
			if rec := doPost(t, editor, "/volumes", at); isLimitCode(rec.Body.String()) {
				t.Fatalf("at the limit was refused for size: %.200s", rec.Body.String())
			}
			rec := doPost(t, editor, "/volumes", over)
			if rec.Code != http.StatusBadRequest || !isLimitCode(rec.Body.String()) {
				t.Fatalf("over the limit = %d, want a size refusal: %.200s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestLimitsCountCharactersNotBytes(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	if rec := doPost(t, editor, "/volumes", map[string]any{"title": strings.Repeat("é", constants.MaxTitleRunes)}); rec.Code != http.StatusCreated {
		t.Fatalf("300 multibyte characters = %d, want 201: %.200s", rec.Code, rec.Body.String())
	}
	rec := doPost(t, editor, "/volumes", map[string]any{"title": strings.Repeat("é", constants.MaxTitleRunes+1)})
	if rec.Code != http.StatusBadRequest || !isLimitCode(rec.Body.String()) {
		t.Fatalf("301 multibyte characters = %d, want a size refusal: %.200s", rec.Code, rec.Body.String())
	}
}

func TestVolumePatchKeepsAnOverLimitTagAndPropertyListOnceItHasOne(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	var tags []modelcore.TagVO
	var props []modelcore.PropertyVO
	var tagNames []string
	var propBodies []map[string]string
	for i := 0; i < constants.MaxTagCount+1; i++ {
		name := fmt.Sprintf("tag%d", i)
		tags = append(tags, modelcore.TagVO{Name: name})
		tagNames = append(tagNames, name)
	}
	for i := 0; i < constants.MaxPropertyCount+1; i++ {
		name := fmt.Sprintf("prop%d", i)
		props = append(props, modelcore.PropertyVO{Name: name, Kind: "string", Value: "v"})
		propBodies = append(propBodies, map[string]string{"name": name, "kind": "string", "value": "v"})
	}
	id, err := data.AddVolume(t.Context(), &vo.VolumeVO{Title: "Legacy lists", Tags: tags, Properties: props})
	if err != nil {
		t.Fatal(err)
	}
	path := "/volumes/" + *id

	if rec := doRequest(t, editor, http.MethodPatch, path, map[string]any{"tags": tagNames, "properties": propBodies}); isLimitCode(rec.Body.String()) {
		t.Fatalf("unchanged lists were refused: %.200s", rec.Body.String())
	}
	grownTags := append(append([]string{}, tagNames...), "one-more")
	if rec := doRequest(t, editor, http.MethodPatch, path, map[string]any{"tags": grownTags}); rec.Code != http.StatusBadRequest || !isLimitCode(rec.Body.String()) {
		t.Fatalf("grown tags = %d, want a size refusal: %.200s", rec.Code, rec.Body.String())
	}
	grownProps := append(append([]map[string]string{}, propBodies...), map[string]string{"name": "extra", "kind": "string", "value": "v"})
	if rec := doRequest(t, editor, http.MethodPatch, path, map[string]any{"properties": grownProps}); rec.Code != http.StatusBadRequest || !isLimitCode(rec.Body.String()) {
		t.Fatalf("grown properties = %d, want a size refusal: %.200s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, editor, http.MethodPatch, path, map[string]any{"tags": tagNames[:10]}); rec.Code != http.StatusOK {
		t.Fatalf("shortened tags = %d, want 200: %.200s", rec.Code, rec.Body.String())
	}
}

func TestBulkCreateReportsAnOverLimitEntryAndCreatesTheRest(t *testing.T) {
	editor := newTestRouter(t, []string{authz.RoleEditor})
	rec := doPost(t, editor, "/persons/bulk", []map[string]any{
		{"name": "Bulk fits"}, {"name": strings.Repeat("n", constants.MaxTitleRunes+1)}})
	if rec.Code != http.StatusOK || strings.Count(rec.Body.String(), "longer than") != 1 {
		t.Fatalf("bulk = %d, want 200 with one size error: %.300s", rec.Code, rec.Body.String())
	}
}

func chunkedPost(t *testing.T, router http.Handler, path string, body []byte, auth bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, io.NopCloser(bytes.NewReader(body)))
	req.ContentLength = -1
	req.Header.Set("Content-Type", "application/json")
	if auth {
		req.Header.Set("Authorization", "Bearer some-token")
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestAnOversizeBodyIsRefusedWithoutReadingItWhenTheLengthIsDeclared(t *testing.T) {
	router := newTestRouter(t, []string{authz.RoleEditor})
	body := []byte(`{"title":"` + strings.Repeat("x", constants.MaxBodyBytes) + `"}`)
	req := httptest.NewRequest(http.MethodPost, "/volumes", &failingReader{})
	req.ContentLength = int64(len(body))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), "body_too_large") {
		t.Fatalf("declared length = %d, want 413 body_too_large: %.200s", rec.Code, rec.Body.String())
	}
}

func TestAChunkedOversizeBodyIsRefusedForACallerWithCredentialsOnly(t *testing.T) {
	router := newTestRouter(t, []string{authz.RoleEditor})
	body := []byte(`{"title":"` + strings.Repeat("x", constants.MaxBodyBytes) + `"}`)
	if rec := chunkedPost(t, router, "/volumes", body, true); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("chunked with credentials = %d, want 413: %.200s", rec.Code, rec.Body.String())
	}
	req := httptest.NewRequest(http.MethodPost, "/volumes", &failingReader{})
	req.ContentLength = -1
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code == http.StatusRequestEntityTooLarge || strings.Contains(rec.Body.String(), "could not be read") {
		t.Fatalf("an anonymous chunked body was read: %d %.200s", rec.Code, rec.Body.String())
	}
}

// failingReader fails the test run if anything reads it.
type failingReader struct{}

func (*failingReader) Read([]byte) (int, error) { return 0, errors.New("the body was read") }

func TestVolumeLimitErrorChecksCreditsAndSystemTitlesAgainstTheLiveVolume(t *testing.T) {
	credits := func(n int) *[]creditRequest {
		out := make([]creditRequest, n)
		return &out
	}
	if e, err := volumeLimitError(t.Context(), volumeShape{credits: credits(constants.MaxCreditCount)}, nil, ""); e != nil || err != nil {
		t.Fatalf("credits at the limit = %v, %v", e, err)
	}
	if e, _ := volumeLimitError(t.Context(), volumeShape{credits: credits(constants.MaxCreditCount + 1)}, nil, ""); e == nil || e.code != codeTooManyItems {
		t.Fatalf("credits over the limit = %v", e)
	}
	titles := map[string]string{"a": "A", "b": "B", "c": "C"}
	ids := []string{"a", "b"}
	if e, _ := volumeLimitError(t.Context(), volumeShape{systemTitles: &titles, systemIDs: &ids}, &vo.VolumeVO{}, ""); e == nil || e.code != codeTooManyItems {
		t.Fatalf("more titles than systems = %v", e)
	}
	long := map[string]string{"a": strings.Repeat("t", constants.MaxTitleRunes+1)}
	one := []string{"a"}
	if e, _ := volumeLimitError(t.Context(), volumeShape{systemTitles: &long}, &vo.VolumeVO{Systems: []*vo.SystemVO{{}}}, ""); e == nil || e.code != codeFieldTooLong {
		t.Fatalf("a long title with no systemIds = %v", e)
	}
	if e, _ := volumeLimitError(t.Context(), volumeShape{systemTitles: &long, systemIDs: &one}, &vo.VolumeVO{SystemTitles: long}, ""); e != nil {
		t.Fatalf("a long title the volume already has = %v", e)
	}
}
