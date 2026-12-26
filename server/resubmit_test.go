package server

import (
	"net/http"
	"reflect"
	"testing"

	"github.com/sweetrpg/authz-client.go/authz"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-api/editsession"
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

func TestResubmitAReturnedNewVolumeKeepsEditedFormatAndProperties(t *testing.T) {
	t.Setenv(constants.SUBMISSION_GATING, gatingOn)
	t.Setenv("SUBMISSION_CAP_DEFAULT", "100000")
	submitter := newTestDeps(t, []string{authz.RoleSubmitter})
	create := doPost(t, submitter.Router, "/volumes", map[string]any{"title": "Fresh", "format": "print"})
	var created pendingCreateResponse
	decodeBody(t, create, &created)
	path := "/volumes/" + created.ID + "/versions/1/"
	editor := newTestDeps(t, []string{authz.RoleEditor})
	if got := doPost(t, editor.Router, path+"reject", map[string]any{"mode": "return"}); got.Code != http.StatusOK {
		t.Fatalf("return = %d %s", got.Code, got.Body.String())
	}
	seedEditSession(t, submitter, "auth0|test-reviewer", "volume", editsession.Session{
		RecordID: created.ID,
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
	got, err := data.GetVolumeVersion(t.Context(), created.ID, next.Version, internalReader)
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

			if !reflect.DeepEqual(changes["system_ids"], any(tc.wantIDs)) && !(tc.wantIDs == nil && changes["system_ids"] == nil) {
				t.Errorf("system_ids = %v, want %v", changes["system_ids"], tc.wantIDs)
			}
			if tc.wantTitles == nil {
				if _, set := changes["system_titles"]; set {
					t.Errorf("system_titles = %v, want unset", changes["system_titles"])
				}
				return
			}
			if !reflect.DeepEqual(changes["system_titles"], any(tc.wantTitles)) {
				t.Errorf("system_titles = %v, want %v", changes["system_titles"], tc.wantTitles)
			}
		})
	}
}
