package constants

// Bounds on what a write request may carry. Dev-era defaults; the title and text limits match
// catalog-web's own, the item limits are proposals to tune. Counts are items, lengths are runes.
const (
	// MaxBodyBytes bounds a JSON write request.
	MaxBodyBytes = 1 << 20

	// MaxTitleRunes bounds a title or name.
	MaxTitleRunes = 300
	// MaxTextRunes bounds a description, notes, or any other free text.
	MaxTextRunes = 20000

	// MaxVersionRunes bounds a license's version string; MaxLineRunes a URL or address.
	MaxVersionRunes = 100
	MaxLineRunes    = 2000

	MaxTagCount = 50
	MaxTagRunes = 64

	MaxPropertyCount      = 100
	MaxPropertyNameRunes  = 100
	MaxPropertyValueRunes = 1000

	MaxCreditCount = 200
	// MaxLinkIDCount bounds each of a volume's publisher, studio, license, and system ID lists.
	MaxLinkIDCount = 100
)
