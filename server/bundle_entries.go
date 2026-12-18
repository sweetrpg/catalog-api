package server

import (
	"context"

	"github.com/sweetrpg/catalog-data.go/data"
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

// entryKind is what a bundle accept needs to decide and change one linked record.
type entryKind struct {
	// first returns the newest version of a record's first submission: 0 and "" if it has none.
	first func(ctx context.Context, id string) (version int, state string, err error)
	// firstNamed is first plus the name (a license's title) of that version.
	firstNamed func(ctx context.Context, id string) (version int, state, name string, err error)
	publish    func(ctx context.Context, id string, version int, reviewer string) error
	reject     func(ctx context.Context, id string, version int, reviewer string, note *string) error
}

func entryKindOf[V, R any](
	list func(context.Context, string, data.VersionReader) ([]*V, error),
	lifecycle func(*V) (version int, state string, base *int),
	name func(*V) string,
	accept func(context.Context, string, int, []string, string, *string) (R, []string, error),
	reject func(context.Context, string, int, string, *string) error,
) entryKind {
	firstNamed := func(ctx context.Context, id string) (int, string, string, error) {
		versions, err := list(ctx, id, internalReader)
		newest, newestState, newestName := 0, "", ""
		for _, v := range versions {
			if version, state, base := lifecycle(v); base == nil && version > newest {
				newest, newestState, newestName = version, state, name(v)
			}
		}
		return newest, newestState, newestName, err
	}
	return entryKind{
		first: func(ctx context.Context, id string) (int, string, error) {
			version, state, _, err := firstNamed(ctx, id)
			return version, state, err
		},
		firstNamed: firstNamed,
		publish: func(ctx context.Context, id string, version int, reviewer string) error {
			_, _, err := accept(ctx, id, version, nil, reviewer, nil)
			return err
		},
		reject: reject,
	}
}

func publisherLifecycle(v *vo.PublisherVersionVO) (int, string, *int) {
	return v.Version, string(v.State), v.BaseVersion
}

func studioLifecycle(v *vo.StudioVersionVO) (int, string, *int) {
	return v.Version, string(v.State), v.BaseVersion
}

func personLifecycle(v *vo.PersonVersionVO) (int, string, *int) {
	return v.Version, string(v.State), v.BaseVersion
}

func licenseLifecycle(v *vo.LicenseVersionVO) (int, string, *int) {
	return v.Version, string(v.State), v.BaseVersion
}

// entryKinds are keyed by the entity type name, as referenceKind.name.
var entryKinds = map[string]entryKind{
	"publisher": entryKindOf(data.ListPublisherVersions, publisherLifecycle, func(v *vo.PublisherVersionVO) string { return v.Name }, data.AcceptPublisherVersion, data.RejectPublisherVersion),
	"studio":    entryKindOf(data.ListStudioVersions, studioLifecycle, func(v *vo.StudioVersionVO) string { return v.Name }, data.AcceptStudioVersion, data.RejectStudioVersion),
	"person":    entryKindOf(data.ListPersonVersions, personLifecycle, func(v *vo.PersonVersionVO) string { return v.Name }, data.AcceptPersonVersion, data.RejectPersonVersion),
	"license":   entryKindOf(data.ListLicenseVersions, licenseLifecycle, func(v *vo.LicenseVersionVO) string { return v.Title }, data.AcceptLicenseVersion, data.RejectLicenseVersion),
}

const (
	stateSubmitted = string(catalogmodels.VersionStateSubmitted)
	stateReturned  = string(catalogmodels.VersionStateReturned)
)

// linkKinds are the referenceKinds by name.
var linkKinds = map[string]referenceKind{
	"publisher": publisherReference, "studio": studioReference, "person": personReference, "license": licenseReference,
}
