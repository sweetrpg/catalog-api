package server

import (
	"reflect"
	"testing"

	modelcore "github.com/sweetrpg/model-core.go/vo"

	"github.com/sweetrpg/catalog-objects.go/vo"
)

func TestPullBackFieldsRestoreEveryValue(t *testing.T) {
	req, err := fieldsToPatchRequest(pullBackFields(&vo.VolumeVersionVO{
		Title: "T", Description: "D", Notes: "N", Format: "pdf",
		Tags:           []modelcore.TagVO{{Name: "osr"}},
		Properties:     []modelcore.PropertyVO{{Name: "pages", Kind: "int", Value: "64"}},
		PendingCredits: []vo.CreditVO{{PersonID: "p1", Role: "Author"}},
		Publishers:     []*vo.PublisherVO{{ID: "pub"}}, Studios: []*vo.StudioVO{{ID: "stu"}},
		Licenses: []*vo.LicenseVO{{ID: "lic"}}, Systems: []*vo.SystemVO{{ID: "sys"}},
		SystemTitles: map[string]string{"sys": "System"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	text := func(s string) *string { return &s }
	list := func(s ...string) *[]string { return &s }
	titles := map[string]string{"sys": "System"}
	want := patchVolumeRequest{
		Title: text("T"), Description: text("D"), Notes: text("N"), Format: text("pdf"),
		Tags:         list("osr"),
		Properties:   &[]propertyRequest{{Name: "pages", Kind: "int", Value: "64"}},
		Credits:      &[]creditRequest{{PersonID: "p1", ContributionType: "Author"}},
		PublisherIDs: list("pub"), StudioIDs: list("stu"), LicenseIDs: list("lic"),
		SystemIDs: list("sys"), SystemTitles: &titles,
	}
	if !reflect.DeepEqual(req, want) {
		t.Fatalf("restored = %+v, want %+v", req, want)
	}
}
