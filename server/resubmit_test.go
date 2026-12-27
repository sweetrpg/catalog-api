package server

import (
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-api/editsession"
	"github.com/sweetrpg/catalog-api/vocabularies"
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
	modelcore "github.com/sweetrpg/model-core.go/models"
	"go.mongodb.org/mongo-driver/bson"
)

// returnedPublisher is a pending publisher a reviewer has returned.
func returnedPublisher(t *testing.T) string {
	t.Helper()
	t.Setenv(constants.SUBMISSION_GATING, gatingOn)
	t.Setenv("SUBMISSION_CAP_DEFAULT_PUBLISHER", "100000")
	rec := doPost(t, newCreateRouter(t, authz.RoleSubmitter), "/publishers", map[string]any{"name": "First"})
	var created pendingCreateResponse
	decodeBody(t, rec, &created)
	path := "/publishers/" + created.ID + "/versions/1/reject"
	if got := doPost(t, newCreateRouter(t, authz.RoleEditor), path, map[string]any{"mode": "return"}); got.Code != http.StatusOK {
		t.Fatalf("return = %d %s", got.Code, got.Body.String())
	}
	return created.ID
}

func TestResubmitAReturnedPublisher(t *testing.T) {
	id := returnedPublisher(t)
	r := newCreateRouter(t, authz.RoleSubmitter)

	rec := doPost(t, r, "/publishers/"+id+"/versions/1/resubmit", map[string]any{"name": "Second", "website": "https://example.com"})

	var got submittedVersionResponse
	decodeBody(t, rec, &got)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("resubmit = %d %s", rec.Code, rec.Body.String())
	}
	version, err := data.GetPublisherVersion(t.Context(), id, got.Version, internalReader)
	if err != nil || version == nil || version.Name != "Second" || version.Website != "https://example.com" || version.State != "submitted" {
		t.Errorf("version = %+v, err = %v", version, err)
	}
}

func TestWithdrawAReturnedPublisher(t *testing.T) {
	id := returnedPublisher(t)
	r := newCreateRouter(t, authz.RoleSubmitter)
	before, err := data.CountSlots(t.Context(), "publisher", "auth0|test-reviewer")
	if err != nil {
		t.Fatalf("CountSlots() error = %v", err)
	}

	rec := doPost(t, r, "/publishers/"+id+"/versions/1/retract", nil)

	if rec.Code != http.StatusOK {
		t.Fatalf("retract = %d %s", rec.Code, rec.Body.String())
	}
	if after, _ := data.CountSlots(t.Context(), "publisher", "auth0|test-reviewer"); after != before-1 {
		t.Errorf("slots = %d, want %d", after, before-1)
	}
}

func TestResubmitRefusesDuplicateTags(t *testing.T) {
	if _, err := entityChanges(nil, map[string][]string{"tags": {"a", " A "}}); err == nil {
		t.Error("duplicate tags accepted")
	}
}

func TestRepeatResubmitDoesNotDropEdits(t *testing.T) {
	id := returnedPublisher(t)
	r := newCreateRouter(t, authz.RoleSubmitter)
	path := "/publishers/" + id + "/versions/1/resubmit"
	if first := doPost(t, r, path, map[string]any{"name": "Second"}); first.Code != http.StatusAccepted {
		t.Fatalf("resubmit = %d %s", first.Code, first.Body.String())
	}

	stale := doPost(t, r, path, map[string]any{"name": "Lost"})

	if stale.Code != http.StatusConflict {
		t.Errorf("stale edit = %d %s, want 409", stale.Code, stale.Body.String())
	}
	if repeat := doPost(t, r, path, nil); repeat.Code != http.StatusAccepted {
		t.Errorf("bodyless repeat = %d %s", repeat.Code, repeat.Body.String())
	}
}

func TestTakesEdits(t *testing.T) {
	returned := versionRef{1, "a", "s", "returned"}
	if !takesEdits([]versionRef{returned}, 1) {
		t.Error("a returned version with no resubmission takes edits")
	}
	if takesEdits([]versionRef{returned, {2, "b", "s", "submitted"}}, 1) {
		t.Error("an unsettled resubmission would drop edits")
	}
}

func TestNewRecordChangesMapFormatAndProperties(t *testing.T) {
	format := "pdf"
	req := patchVolumeRequest{Format: &format, Properties: &[]propertyRequest{{Name: "pages", Kind: "int", Value: "64"}}}
	changes := bson.M{}

	newRecordChanges(t.Context(), req, changes)

	want := bson.M{"format": "pdf", "properties": []modelcore.Property{{Name: "pages", Kind: "int", Value: "64"}}}
	if !reflect.DeepEqual(changes, want) {
		t.Errorf("changes = %v, want %v", changes, want)
	}
}

func TestNewRecordChangesLeavesUnsetFieldsAlone(t *testing.T) {
	changes := bson.M{}

	newRecordChanges(t.Context(), patchVolumeRequest{}, changes)

	if len(changes) != 0 {
		t.Errorf("changes = %v, want none", changes)
	}
}

func TestSessionChangesTakeEditorFieldsOnlyForANewRecord(t *testing.T) {
	session := &editsession.Session{Fields: map[string]any{"title": "T", "format": "pdf"}}
	cases := []struct {
		name      string
		newRecord bool
		want      bool
	}{{"new record", true, true}, {"published volume", false, false}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			changes, err := sessionChanges(t.Context(), "sub", session, tc.newRecord)
			if err != nil {
				t.Fatal(err)
			}
			if _, got := changes["format"]; got != tc.want {
				t.Errorf("format mapped = %v, want %v", got, tc.want)
			}
			if changes["title"] != "T" {
				t.Errorf("title = %v, want T", changes["title"])
			}
		})
	}
}

func TestIsNewRecord(t *testing.T) {
	base := 2
	versions := []*vo.VolumeVersionVO{{Version: 1}, {Version: 2, BaseVersion: &base}}
	cases := []struct {
		version int
		want    bool
	}{{1, true}, {2, false}, {9, false}}
	for _, tc := range cases {
		if got := isNewRecord(versions, tc.version); got != tc.want {
			t.Errorf("isNewRecord(%d) = %v, want %v", tc.version, got, tc.want)
		}
	}
}

// returnedNewVolume is a never-published volume its submitter created and a reviewer returned.
// It returns the submitter's deps and the volume's version path.
func returnedNewVolume(t *testing.T) (testDeps, string, string) {
	t.Helper()
	t.Setenv(constants.SUBMISSION_GATING, gatingOn)
	t.Setenv("SUBMISSION_CAP_DEFAULT", "100000")
	submitter := newTestDeps(t, []string{authz.RoleSubmitter})
	create := doPost(t, submitter.Router, "/volumes", map[string]any{"title": "Fresh"})
	if create.Code != http.StatusAccepted {
		t.Fatalf("create = %d %s", create.Code, create.Body.String())
	}
	var created pendingCreateResponse
	decodeBody(t, create, &created)
	path := "/volumes/" + created.ID + "/versions/1/"
	editor := newTestDeps(t, []string{authz.RoleEditor})
	if got := doPost(t, editor.Router, path+"reject", map[string]any{"mode": "return"}); got.Code != http.StatusOK {
		t.Fatalf("return = %d %s", got.Code, got.Body.String())
	}
	return submitter, created.ID, path
}

func TestResubmitAReturnedNewVolumeKeepsEditedFormatAndProperties(t *testing.T) {
	for vocabType, value := range map[string]string{vocabularies.TypeFormat: "pdf", vocabularies.TypePropertyName: "pages"} {
		if _, err := vocabularies.Add(t.Context(), vocabType, value); err != nil {
			t.Fatal(err)
		}
	}
	submitter, id, path := returnedNewVolume(t)
	seedEditSession(t, submitter, "auth0|test-reviewer", "volume", editsession.Session{
		RecordID: id,
		Fields: map[string]any{
			"title": "Fresh", "format": "pdf",
			"properties": []map[string]string{{"name": "pages", "kind": "int", "value": "64"}},
		},
	})

	rec := doPost(t, submitter.Router, path+"resubmit", nil)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("resubmit = %d %s", rec.Code, rec.Body.String())
	}
	var next submittedVersionResponse
	decodeBody(t, rec, &next)
	got, err := data.GetVolumeVersion(t.Context(), id, next.Version, internalReader)
	if err != nil || got == nil {
		t.Fatalf("GetVolumeVersion() = %v, %v", got, err)
	}
	if got.Format != "pdf" {
		t.Errorf("format = %q, want pdf", got.Format)
	}
	if len(got.Properties) != 1 || got.Properties[0].Name != "pages" {
		t.Errorf("properties = %+v, want pages", got.Properties)
	}
}

func TestResubmitAReturnedNewVolumeRefusesUnlistedVocabulary(t *testing.T) {
	cases := []struct {
		name   string
		fields map[string]any
	}{
		{"format", map[string]any{"format": "never-listed"}},
		{"property name", map[string]any{"properties": []map[string]string{{"name": "never-listed", "kind": "int", "value": "1"}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			submitter, id, path := returnedNewVolume(t)
			tc.fields["title"] = "Fresh"
			seedEditSession(t, submitter, "auth0|test-reviewer", "volume", editsession.Session{RecordID: id, Fields: tc.fields})

			rec := doPost(t, submitter.Router, path+"resubmit", nil)

			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "unknown_vocabulary_value") {
				t.Errorf("resubmit = %d %s, want 400 unknown_vocabulary_value", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestNewRecordChangesMapSystems(t *testing.T) {
	withGameSystemsClient(t, fakeGameSystemsAPI(t, "slug-a", "Numenera", http.StatusNotFound))
	ids := func(s ...string) *[]string { return &s }
	hint := map[string]string{"unknown": "Hinted"}
	cases := []struct {
		name       string
		req        patchVolumeRequest
		wantIDs    []string
		wantTitles map[string]string
	}{
		{"no systems in the session", patchVolumeRequest{}, nil, nil},
		{"known system keeps its resolved id and title", patchVolumeRequest{SystemIDs: ids("slug-a")},
			[]string{"meta-slug-a"}, map[string]string{"meta-slug-a": "Numenera"}},
		{"unknown system falls back to the title hint", patchVolumeRequest{SystemIDs: ids("unknown"), SystemTitles: &hint},
			[]string{"unknown"}, map[string]string{"unknown": "Hinted"}},
		{"unknown system without a hint has no title", patchVolumeRequest{SystemIDs: ids("unknown")},
			[]string{"unknown"}, map[string]string{}},
		{"cleared systems stay cleared", patchVolumeRequest{SystemIDs: ids()}, []string{}, map[string]string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			changes := bson.M{}

			newRecordChanges(t.Context(), tc.req, changes)

			if tc.wantTitles == nil {
				if len(changes) != 0 {
					t.Errorf("changes = %v, want none", changes)
				}
				return
			}
			if !reflect.DeepEqual(changes["system_ids"], any(tc.wantIDs)) {
				t.Errorf("system_ids = %v, want %v", changes["system_ids"], tc.wantIDs)
			}
			if !reflect.DeepEqual(changes["system_titles"], any(tc.wantTitles)) {
				t.Errorf("system_titles = %v, want %v", changes["system_titles"], tc.wantTitles)
			}
		})
	}
}

func TestResubmitAReturnedNewVolumeWithoutFormatOrPropertiesPasses(t *testing.T) {
	submitter, id, path := returnedNewVolume(t)
	seedEditSession(t, submitter, "auth0|test-reviewer", "volume", editsession.Session{
		RecordID: id, Fields: map[string]any{"title": "Retitled"},
	})

	rec := doPost(t, submitter.Router, path+"resubmit", nil)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("resubmit = %d %s", rec.Code, rec.Body.String())
	}
	var next submittedVersionResponse
	decodeBody(t, rec, &next)
	got, err := data.GetVolumeVersion(t.Context(), id, next.Version, internalReader)
	if err != nil || got == nil {
		t.Fatalf("GetVolumeVersion() = %v, %v", got, err)
	}
	if got.Title != "Retitled" || got.Format != "" || len(got.Properties) != 0 {
		t.Errorf("version = title %q format %q properties %+v, want Retitled with neither", got.Title, got.Format, got.Properties)
	}
}

func TestResubmitAReturnedPublishedVolumeIgnoresAnUnlistedFormat(t *testing.T) {
	t.Setenv(constants.SUBMISSION_GATING, gatingOn)
	t.Setenv("SUBMISSION_CAP_DEFAULT", "100000")
	seed := seedVolume(t, "Published")
	submitter := newTestDeps(t, []string{authz.RoleSubmitter})
	seedEditSession(t, submitter, "auth0|test-reviewer", "volume", editsession.Session{
		RecordID: seed.ID, Fields: map[string]any{"title": "Edited"},
	})
	finalize := doPost(t, submitter.Router, "/volumes/"+seed.ID+"/finalize-session", nil)
	if finalize.Code != http.StatusAccepted {
		t.Fatalf("finalize = %d %s", finalize.Code, finalize.Body.String())
	}
	var submitted submittedVersionResponse
	decodeBody(t, finalize, &submitted)
	path := "/volumes/" + seed.ID + "/versions/" + strconv.Itoa(submitted.Version) + "/"
	editor := newTestDeps(t, []string{authz.RoleEditor})
	if got := doPost(t, editor.Router, path+"reject", map[string]any{"mode": "return"}); got.Code != http.StatusOK {
		t.Fatalf("return = %d %s", got.Code, got.Body.String())
	}
	seedEditSession(t, submitter, "auth0|test-reviewer", "volume", editsession.Session{
		RecordID: seed.ID, Fields: map[string]any{"title": "Edited Again", "format": "never-listed"},
	})

	rec := doPost(t, submitter.Router, path+"resubmit", nil)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("resubmit = %d %s", rec.Code, rec.Body.String())
	}
	var next submittedVersionResponse
	decodeBody(t, rec, &next)
	got, err := data.GetVolumeVersion(t.Context(), seed.ID, next.Version, internalReader)
	if err != nil || got == nil {
		t.Fatalf("GetVolumeVersion() = %v, %v", got, err)
	}
	if got.Title != "Edited Again" || got.Format == "never-listed" {
		t.Errorf("version = title %q format %q, want the title kept and the editor-only format ignored", got.Title, got.Format)
	}
}
