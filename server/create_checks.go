package server

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/sweetrpg/catalog-api/vocabularies"
	"github.com/sweetrpg/catalog-data.go/data"
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
)

// errBadReference and errBadValue are caller mistakes in a create. An unknown reference and
// another user's pending one give the same message, so neither reveals that a record exists.
var (
	errBadReference = errors.New("unknown reference")
	errBadValue     = errors.New("value is not in the vocabulary")
)

// referenceKind reads one kind of record a volume links to.
type referenceKind struct {
	name string
	// published reports whether the record is published, and whether it has been soft-deleted.
	published func(ctx context.Context, id string) (found, deleted bool, err error)
	// ownPending reports a never-published record of the reader's that is still open.
	ownPending func(ctx context.Context, id string, reader data.VersionReader) (bool, error)
}

func referenceKindOf[R, V any](name string,
	get func(context.Context, string) (*R, error),
	list func(context.Context, string, data.VersionReader) ([]*V, error),
	deletedAt func(*R) *time.Time,
	lifecycle func(*V) (submittedBy, state string, base *int),
) referenceKind {
	return referenceKind{
		name: name,
		published: func(ctx context.Context, id string) (bool, bool, error) {
			record, err := get(ctx, id)
			return record != nil, record != nil && deletedAt(record) != nil, err
		},
		ownPending: func(ctx context.Context, id string, reader data.VersionReader) (bool, error) {
			versions, err := list(ctx, id, reader)
			return slices.ContainsFunc(versions, func(v *V) bool {
				by, state, base := lifecycle(v)
				return by == reader.UserID && base == nil &&
					(state == string(catalogmodels.VersionStateSubmitted) || state == string(catalogmodels.VersionStateReturned))
			}), err
		},
	}
}

// checkReferences refuses ids that aren't published records. For a pending create, ownerID's own
// pending records count too; a live record may never reference an unpublished one.
func checkReferences(ctx context.Context, kind referenceKind, ids []string, ownerID string) error {
	for _, id := range ids {
		ok, deleted, err := kind.published(ctx, id)
		// A deleted record reads as unknown, whatever versions it has.
		if deleted {
			ok = false
		} else if err == nil && !ok && ownerID != "" {
			ok, err = kind.ownPending(ctx, id, data.VersionReader{UserID: ownerID})
		}
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: %s %q", errBadReference, kind.name, id)
		}
	}
	return nil
}

// checkSystems refuses a system game-systems-api says doesn't exist. As elsewhere, an
// unconfigured or unreachable game-systems-api doesn't block the write.
func checkSystems(ctx context.Context, ids []string) error {
	if data.GameSystemsClient == nil {
		return nil
	}
	for _, id := range ids {
		if system, err := data.GetSystem(ctx, id); err == nil && system == nil {
			return fmt.Errorf("%w: system %q", errBadReference, id)
		}
	}
	return nil
}

// checkVocabulary refuses a submitter's format, property name, or contribution type that isn't already listed.
func checkVocabulary(ctx context.Context, format string, properties []propertyRequest, roles []string) error {
	check := func(vocabType string, values []string) error {
		if len(values) == 0 {
			return nil
		}
		known, err := vocabularies.List(ctx, vocabType)
		if err != nil {
			return err
		}
		for _, v := range values {
			if !slices.Contains(known, v) {
				return fmt.Errorf("%w: %s %q", errBadValue, vocabType, v)
			}
		}
		return nil
	}
	var formats, names []string
	if format != "" {
		formats = []string{format}
	}
	for _, p := range properties {
		names = append(names, p.Name)
	}
	if err := check(vocabularies.TypeFormat, formats); err != nil {
		return err
	}
	if err := check(vocabularies.TypePropertyName, names); err != nil {
		return err
	}
	return check(vocabularies.TypeContributionType, roles)
}
