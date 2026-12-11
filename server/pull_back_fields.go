package server

import "github.com/sweetrpg/catalog-objects.go/vo"

// pullBackFields is every submitted value of a volume version, keyed as patchVolumeRequest reads
// a session. Empty lists are kept, so a value the submitter cleared stays cleared.
func pullBackFields(v *vo.VolumeVersionVO) map[string]any {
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
	publishers, studios := make([]string, len(v.Publishers)), make([]string, len(v.Studios))
	for i, p := range v.Publishers {
		publishers[i] = p.ID
	}
	for i, s := range v.Studios {
		studios[i] = s.ID
	}
	licenses, systems := make([]string, len(v.Licenses)), make([]string, len(v.Systems))
	for i, l := range v.Licenses {
		licenses[i] = l.ID
	}
	for i, s := range v.Systems {
		systems[i] = s.ID
	}
	return map[string]any{
		"title": v.Title, "description": v.Description, "notes": v.Notes, "format": v.Format,
		"tags": tags, "properties": properties, "credits": credits,
		"publisherIds": publishers, "studioIds": studios, "licenseIds": licenses,
		"systemIds": systems, "systemTitles": v.SystemTitles,
	}
}
