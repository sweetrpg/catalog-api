package server

import (
	"net/http"
	"reflect"
	"testing"

	"github.com/gin-gonic/gin"
	modelcore "github.com/sweetrpg/model-core.go/vo"

	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

// Covers query parsing (api-core.go) through filtering (catalog-data.go) on GET /volumes.
func TestListVolumesExactFilters(t *testing.T) {
	seed := func(title, tag string) {
		t.Helper()
		volume := &vo.VolumeVO{Title: title, Tags: []modelcore.TagVO{{Name: tag}}}
		if _, err := data.AddVolume(t.Context(), volume); err != nil {
			t.Fatalf("seed volume: %v", err)
		}
	}
	seed("Qpexact, Tome", "qptag")
	seed("Qpexact, Tome Extended", "qptag-extended")

	router := gin.New()
	router.GET("/volumes", listVolumes)
	for name, query := range map[string]string{
		"title with an encoded comma": "filter[title]=Qpexact%2C%20Tome",
		"tag name":                    "filter[tags.name]=qptag",
	} {
		t.Run(name, func(t *testing.T) {
			rec := doGet(t, router, "/volumes?"+query)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}
			titles := entityNames(t, rec.Body.Bytes(), reflect.TypeOf(new(vo.VolumeVO)), func(x any) string {
				return x.(*vo.VolumeVO).Title
			})
			if want := []string{"Qpexact, Tome"}; !reflect.DeepEqual(titles, want) {
				t.Fatalf("titles = %v, want %v", titles, want)
			}
			if got := metaTotal(t, rec.Body.Bytes()); got != 1 {
				t.Fatalf("meta.total = %d, want 1", got)
			}
		})
	}
}
