package server

import (
	catalogmodels "github.com/sweetrpg/catalog-objects.go/models"
	"github.com/sweetrpg/catalog-objects.go/vo"
)

// applyLinks replaces the publisher, studio, and license lists req names.
func applyLinks(volume *vo.VolumeVO, req patchVolumeRequest) {
	if req.PublisherIDs != nil {
		volume.Publishers = make([]*vo.PublisherVO, len(*req.PublisherIDs))
		for i, id := range *req.PublisherIDs {
			volume.Publishers[i] = &vo.PublisherVO{ID: id}
		}
	}
	if req.StudioIDs != nil {
		volume.Studios = make([]*vo.StudioVO, len(*req.StudioIDs))
		for i, id := range *req.StudioIDs {
			volume.Studios[i] = &vo.StudioVO{ID: id}
		}
	}
	if req.LicenseIDs != nil {
		volume.Licenses = make([]*vo.LicenseVO, len(*req.LicenseIDs))
		for i, id := range *req.LicenseIDs {
			volume.Licenses[i] = &vo.LicenseVO{ID: id}
		}
	}
}

// submittedCredits is what a submitted edit proposes: nil leaves the credits alone, and an empty
// list removes them all.
func submittedCredits(req patchVolumeRequest) *[]catalogmodels.Credit {
	if req.Credits == nil {
		return nil
	}
	credits := pendingCredits(*req.Credits)
	return &credits
}
