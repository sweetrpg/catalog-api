package server

import (
	"github.com/sweetrpg/catalog-data.go/data"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

// pullBackFields is every submitted value of a volume version, keyed as patchVolumeRequest reads
// a session. Empty lists are kept, so a value the submitter cleared stays cleared. Links come from the
// stored IDs: the version's hydrated lists drop records that aren't published yet.
func pullBackFields(v *vo.VolumeVersionVO, links *data.StoredVolumeLinks) map[string]any {
	tags := make([]string, len(v.Tags))
	for i, tag := range v.Tags {
		tags[i] = tag.Name
	}
	properties := make([]propertyRequest, len(v.Properties))
	for i, p := range v.Properties {
		properties[i] = propertyRequest{Name: p.Name, Kind: p.Kind, Value: p.Value}
	}
	credits := make([]creditRequest, len(v.PendingCredits))
	for i, credit := range v.PendingCredits {
		credits[i] = creditRequest{PersonID: credit.PersonID, ContributionType: credit.Role}
	}
	systems := make([]string, len(v.Systems))
	for i, system := range v.Systems {
		systems[i] = system.ID
	}
	return map[string]any{
		"title": v.Title, "description": v.Description, "notes": v.Notes, "format": v.Format,
		"tags": tags, "properties": properties, "credits": credits,
		"publisherIds": links.PublisherIDs, "studioIds": links.StudioIDs, "licenseIds": links.LicenseIDs,
		"systemIds": systems, "systemTitles": v.SystemTitles,
	}
}
