package server

import (
	"fmt"
	"strconv"

	"github.com/sweetrpg/catalog-data.go/data"
)

type previewContent struct {
	Field   string `json:"field"`
	Key     string `json:"key,omitempty"`
	Content any    `json:"content"`
}

type previewChange struct {
	Field    string `json:"field"`
	Key      string `json:"key,omitempty"`
	Proposed any    `json:"proposed"`
	// Outcome is applied, replaced, or not_applied.
	Outcome string `json:"outcome"`
	Result  any    `json:"result"`
}

type previewSubmission struct {
	Version int `json:"version"`
	// State is what the submission becomes: partially_accepted, returned, rejected, live (it goes
	// live as it is), or needs_mode (nothing applied and the request has no mode for it).
	State   string          `json:"state"`
	Changes []previewChange `json:"changes"`
}

type combinedPreviewResponse struct {
	Current        int  `json:"current"`
	ChangesCurrent bool `json:"changesCurrent"`
	// PromotedVersion is the submission that goes live as it is. With changesCurrent true and no
	// promotedVersion, the review makes a derived version; its number is taken at publication.
	PromotedVersion *int             `json:"promotedVersion,omitempty"`
	CreditsChanged  bool             `json:"creditsChanged"`
	Result          []previewContent `json:"result"`
	// CoverFrom and SamplesFrom are the staged files the decision publishes; Result shows the
	// live IDs they get.
	CoverFrom   string              `json:"coverFrom,omitempty"`
	SamplesFrom []string            `json:"samplesFrom,omitempty"`
	Submissions []previewSubmission `json:"submissions"`
}

func toPreviewResponse(p *data.CombinedPreview) (combinedPreviewResponse, error) {
	out := combinedPreviewResponse{Current: p.Current, ChangesCurrent: p.ChangesCurrent, CreditsChanged: p.CreditsChanged,
		Result: []previewContent{}, CoverFrom: p.CoverFrom, SamplesFrom: p.SamplesFrom, Submissions: []previewSubmission{}}
	if p.Promoted != 0 {
		out.PromotedVersion = &p.Promoted
	}
	for _, r := range p.Result {
		out.Result = append(out.Result, previewContent{Field: r.Field, Key: r.Key, Content: slotContent(r.Content)})
	}
	for _, s := range p.Submissions {
		version, err := strconv.Atoi(s.ID)
		if err != nil {
			return combinedPreviewResponse{}, fmt.Errorf("submission id %q is not a version: %w", s.ID, err)
		}
		sub := previewSubmission{Version: version, State: string(s.State), Changes: []previewChange{}}
		for _, r := range s.Records {
			sub.Changes = append(sub.Changes, previewChange{Field: r.Field, Key: r.Key, Proposed: slotContent(r.Proposed),
				Outcome: string(r.Outcome), Result: slotContent(r.Result)})
		}
		out.Submissions = append(out.Submissions, sub)
	}
	return out, nil
}
