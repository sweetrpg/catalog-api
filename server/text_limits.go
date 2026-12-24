package server

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	apiv "github.com/sweetrpg/api-core.go/vo"
	"github.com/sweetrpg/catalog-api/constants"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

// A value over its limit is refused only when it is new: records written before the limits
// existed may already exceed them, and an edit that leaves such a field alone must still go through.

const (
	codeFieldTooLong = "field_too_long"
	codeTooManyItems = "too_many_items"
)

type limitError struct{ code, message string }

func tooLong(field string, max int) *limitError {
	return &limitError{codeFieldTooLong, fmt.Sprintf("%s is longer than %d characters", field, max)}
}

func tooMany(field string, max int) *limitError {
	return &limitError{codeTooManyItems, fmt.Sprintf("%s has more than %d items", field, max)}
}

func writeLimitError(c *gin.Context, e *limitError) {
	c.JSON(http.StatusBadRequest, apiv.ErrorVO{Error: e.code, Message: e.message})
}

func runesOver(s string, max int) bool {
	return len(s) > max && utf8.RuneCountInString(s) > max
}

// checkText refuses v when it is over max and differs from current.
func checkText(field, v string, max int, current string) *limitError {
	if runesOver(v, max) && v != current {
		return tooLong(field, max)
	}
	return nil
}

// checkCount refuses a list over max that is also longer than the current one.
func checkCount(field string, n, max, current int) *limitError {
	if n > max && n > current {
		return tooMany(field, max)
	}
	return nil
}

// checkStrings is checkCount, and each item over maxLen must already be in current.
func checkStrings(field string, items []string, maxCount, maxLen int, current []string) *limitError {
	if e := checkCount(field, len(items), maxCount, len(current)); e != nil {
		return e
	}
	for _, item := range items {
		if runesOver(item, maxLen) && !containsString(current, item) {
			return tooLong(field+" item", maxLen)
		}
	}
	return nil
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// volumeShape is what a create or an edit would set; nil is absent. A create has no baseline.
type volumeShape struct {
	title, description, notes *string
	tags                      *[]string
	properties                *[]propertyRequest
	credits                   *[]creditRequest
	publisherIDs              *[]string
	studioIDs                 *[]string
	licenseIDs                *[]string
	systemIDs                 *[]string
	systemTitles              *map[string]string
}

func (r patchVolumeRequest) shape() volumeShape {
	return volumeShape{r.Title, r.Description, r.Notes, r.Tags, r.Properties, r.Credits,
		r.PublisherIDs, r.StudioIDs, r.LicenseIDs, r.SystemIDs, r.SystemTitles}
}

func (r createVolumeRequest) shape() volumeShape {
	return volumeShape{&r.Title, &r.Description, &r.Notes, &r.Tags, &r.Properties, &r.Credits,
		&r.PublisherIDs, &r.StudioIDs, &r.LicenseIDs, &r.SystemIDs, nil}
}

// volumeLimitError is the first limit the shape breaks against the live volume (nil for a create).
// currentCredits is only called when the credit list is over its limit.
func volumeLimitError(ctx context.Context, s volumeShape, live *vo.VolumeVO, volumeID string) (*limitError, error) {
	if live == nil {
		live = &vo.VolumeVO{}
	}
	checks := []func() *limitError{
		func() *limitError { return optText("title", s.title, constants.MaxTitleRunes, live.Title) },
		func() *limitError {
			return optText("description", s.description, constants.MaxTextRunes, live.Description)
		},
		func() *limitError { return optText("notes", s.notes, constants.MaxTextRunes, live.Notes) },
		func() *limitError { return tagLimit(s.tags, live) },
		func() *limitError { return propertyLimit(s.properties, live) },
		func() *limitError {
			return optCount("publisherIds", s.publisherIDs, constants.MaxLinkIDCount, len(live.Publishers))
		},
		func() *limitError {
			return optCount("studioIds", s.studioIDs, constants.MaxLinkIDCount, len(live.Studios))
		},
		func() *limitError {
			return optCount("licenseIds", s.licenseIDs, constants.MaxLinkIDCount, len(live.Licenses))
		},
		func() *limitError {
			return optCount("systemIds", s.systemIDs, constants.MaxLinkIDCount, len(live.Systems))
		},
		func() *limitError { return systemTitlesLimit(s, live) },
	}
	for _, check := range checks {
		if e := check(); e != nil {
			return e, nil
		}
	}
	if s.credits != nil && len(*s.credits) > constants.MaxCreditCount {
		current := 0
		if volumeID != "" {
			existing, err := currentCredits(ctx, volumeID)
			if err != nil {
				return nil, err
			}
			current = len(*existing)
		}
		return checkCount("credits", len(*s.credits), constants.MaxCreditCount, current), nil
	}
	return nil, nil
}

func optText(field string, v *string, max int, current string) *limitError {
	if v == nil {
		return nil
	}
	return checkText(field, *v, max, current)
}

func optCount(field string, v *[]string, max, current int) *limitError {
	if v == nil {
		return nil
	}
	return checkCount(field, len(*v), max, current)
}

func tagLimit(tags *[]string, live *vo.VolumeVO) *limitError {
	if tags == nil {
		return nil
	}
	current := make([]string, len(live.Tags))
	for i, t := range live.Tags {
		current[i] = t.Name
	}
	return checkStrings("tags", *tags, constants.MaxTagCount, constants.MaxTagRunes, current)
}

func propertyLimit(props *[]propertyRequest, live *vo.VolumeVO) *limitError {
	if props == nil {
		return nil
	}
	if e := checkCount("properties", len(*props), constants.MaxPropertyCount, len(live.Properties)); e != nil {
		return e
	}
	existing := map[[2]string]bool{}
	for _, p := range live.Properties {
		existing[[2]string{p.Name, p.Value}] = true
	}
	for _, p := range *props {
		if existing[[2]string{p.Name, p.Value}] {
			continue
		}
		if runesOver(p.Name, constants.MaxPropertyNameRunes) {
			return tooLong("property name", constants.MaxPropertyNameRunes)
		}
		if runesOver(p.Value, constants.MaxPropertyValueRunes) {
			return tooLong("property value", constants.MaxPropertyValueRunes)
		}
	}
	return nil
}

// systemTitlesLimit bounds the advisory title hints: no more than the systems the volume has or
// the request names, and no title over the title limit that the volume doesn't already carry.
func systemTitlesLimit(s volumeShape, live *vo.VolumeVO) *limitError {
	if s.systemTitles == nil {
		return nil
	}
	systems := len(live.Systems)
	if s.systemIDs != nil {
		systems = max(systems, len(*s.systemIDs))
	}
	if len(*s.systemTitles) > systems {
		return tooMany("systemTitles", systems)
	}
	known := map[string]bool{}
	for _, title := range live.SystemTitles {
		known[title] = true
	}
	for _, title := range *s.systemTitles {
		if runesOver(title, constants.MaxTitleRunes) && !known[title] {
			return tooLong("systemTitles item", constants.MaxTitleRunes)
		}
	}
	return nil
}

// checkVolumeLimits writes the response and returns false when the shape breaks a limit.
func checkVolumeLimits(c *gin.Context, s volumeShape, live *vo.VolumeVO, volumeID string) bool {
	e, err := volumeLimitError(c.Request.Context(), s, live, volumeID)
	if err != nil {
		writeDataError(c, err, http.StatusInternalServerError, "query_failed")
		return false
	}
	if e != nil {
		writeLimitError(c, e)
		return false
	}
	return true
}

// entityLimitError checks a record's string and list fields against the live one (nil for a
// create). A field named name or title takes the title limit, any other the text limit.
func entityLimitError[T any, V any](cfg entityVersionAPIConfig[T, V], candidate, live *T) *limitError {
	for _, field := range slices.Sorted(maps.Keys(cfg.fields)) {
		accessor := cfg.fields[field]
		max := entityFieldMax(field)
		current := ""
		if live != nil {
			current = accessor.get(live)
		}
		if e := checkText(field, accessor.get(candidate), max, current); e != nil {
			return e
		}
	}
	for _, field := range slices.Sorted(maps.Keys(cfg.arrayFields)) {
		accessor := cfg.arrayFields[field]
		var current []string
		if live != nil {
			current = accessor.get(live)
		}
		if e := checkStrings(field, accessor.get(candidate), constants.MaxTagCount, constants.MaxTagRunes, current); e != nil {
			return e
		}
	}
	return nil
}

// entityFieldMax is a record field's limit by name; names and titles are short, URLs and
// addresses a line, and any other field free text.
func entityFieldMax(field string) int {
	switch field {
	case "name", "title", "short_title":
		return constants.MaxTitleRunes
	case "version":
		return constants.MaxVersionRunes
	case "address", "website", "deed":
		return constants.MaxLineRunes
	}
	return constants.MaxTextRunes
}
