package server

import (
	"context"
	"errors"
	"slices"

	"github.com/sweetrpg/catalog-data.go/data"
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

// removalVetoes are what a reviewer refuses while accepting the rest of a submission. A vetoed
// removal stays unless it was already removed from the live volume; a vetoed addition is left off.
// A vetoed person loses every credit the submission adds.
type removalVetoes struct {
	PublisherIDs      []string      `json:"removedPublisherIds,omitempty"`
	StudioIDs         []string      `json:"removedStudioIds,omitempty"`
	LicenseIDs        []string      `json:"removedLicenseIds,omitempty"`
	Credits           []creditEntry `json:"removedCredits,omitempty"`
	AddedPersonIDs    []string      `json:"addedPersonIds,omitempty"`
	AddedPublisherIDs []string      `json:"addedPublisherIds,omitempty"`
	AddedStudioIDs    []string      `json:"addedStudioIds,omitempty"`
	AddedLicenseIDs   []string      `json:"addedLicenseIds,omitempty"`
}

type creditEntry struct {
	PersonID string `json:"personId"`
	Role     string `json:"role"`
}

func (v removalVetoes) empty() bool {
	return len(v.PublisherIDs)+len(v.StudioIDs)+len(v.LicenseIDs)+len(v.Credits)+len(v.AddedPersonIDs)+
		len(v.AddedPublisherIDs)+len(v.AddedStudioIDs)+len(v.AddedLicenseIDs) == 0
}

// check refuses vetoes that can't mean anything: blank names, a removal veto on a new volume, or
// a person veto on an edit (edits don't hold added credits yet).
func (v removalVetoes) check(submitted *vo.VolumeVersionVO) error {
	if v.empty() {
		return nil
	}
	if submitted.BaseVersion == nil && len(v.PublisherIDs)+len(v.StudioIDs)+len(v.LicenseIDs)+len(v.Credits) > 0 {
		return errors.New("a new volume removes nothing")
	}
	if submitted.BaseVersion != nil && len(v.AddedPersonIDs) > 0 {
		return errors.New("only a new volume's persons can be vetoed")
	}
	if slices.Contains(slices.Concat(v.PublisherIDs, v.StudioIDs, v.LicenseIDs, v.AddedPersonIDs,
		v.AddedPublisherIDs, v.AddedStudioIDs, v.AddedLicenseIDs), "") ||
		slices.ContainsFunc(v.Credits, func(c creditEntry) bool { return c.PersonID == "" || c.Role == "" }) {
		return errors.New("a veto needs an id, and a credit veto a person and role")
	}
	return nil
}

// linkReview builds the data layer's link review: the vetoes and the volume's credits now.
func (v removalVetoes) linkReview(ctx context.Context, volumeID string) (data.LinkReview, error) {
	contributions, err := data.QueryContributionsByVolume(ctx, volumeID)
	if err != nil {
		return data.LinkReview{}, err
	}
	current := []catalogmodels.Credit{}
	for _, c := range contributions {
		if c.Person != nil {
			current = append(current, catalogmodels.Credit{PersonID: c.Person.ID, Role: c.Role})
		}
	}
	removed := make([]catalogmodels.Credit, len(v.Credits))
	for i, c := range v.Credits {
		removed[i] = catalogmodels.Credit{PersonID: c.PersonID, Role: c.Role}
	}
	return data.LinkReview{
		CurrentCredits: &current,
		Vetoes: data.LinkVetoes{
			RemovedPublisherIDs: v.PublisherIDs,
			RemovedStudioIDs:    v.StudioIDs,
			RemovedLicenseIDs:   v.LicenseIDs,
			RemovedCredits:      removed,
			AddedPersonIDs:      v.AddedPersonIDs,
			AddedPublisherIDs:   v.AddedPublisherIDs,
			AddedStudioIDs:      v.AddedStudioIDs,
			AddedLicenseIDs:     v.AddedLicenseIDs,
		},
	}, nil
}

// kept lists the vetoed removals that are on the published version, or nil for none.
func (v removalVetoes) kept(published *vo.VolumeVersionVO) *removalVetoes {
	has := func(ids []string, present []string) []string {
		var out []string
		for _, id := range ids {
			if slices.Contains(present, id) {
				out = append(out, id)
			}
		}
		return out
	}
	var publishers, studios, licenses []string
	for _, p := range published.Publishers {
		publishers = append(publishers, p.ID)
	}
	for _, s := range published.Studios {
		studios = append(studios, s.ID)
	}
	for _, l := range published.Licenses {
		licenses = append(licenses, l.ID)
	}
	out := removalVetoes{
		PublisherIDs: has(v.PublisherIDs, publishers),
		StudioIDs:    has(v.StudioIDs, studios),
		LicenseIDs:   has(v.LicenseIDs, licenses),
	}
	for _, c := range v.Credits {
		if slices.ContainsFunc(published.PendingCredits, func(p vo.CreditVO) bool { return p.PersonID == c.PersonID && p.Role == c.Role }) {
			out.Credits = append(out.Credits, c)
		}
	}
	if out.empty() {
		return nil
	}
	return &out
}

// acceptWithVetoes accepts a volume version, reviewing its links only when something is vetoed.
func acceptWithVetoes(ctx context.Context, id string, version int, fields []string, reviewer string, staged promotion, vetoes removalVetoes) (*vo.VolumeVersionVO, []string, error) {
	if vetoes.empty() {
		return data.AcceptVolumeVersion(ctx, id, version, fields, reviewer, nil, staged.coverID, staged.sampleIDs)
	}
	links, err := vetoes.linkReview(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	return data.AcceptVolumeVersionWithLinks(ctx, id, version, fields, reviewer, nil, staged.coverID, staged.sampleIDs, links)
}
