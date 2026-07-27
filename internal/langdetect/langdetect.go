package langdetect

import (
	"strings"

	"github.com/abadojack/whatlanggo"
)

type Detection struct {
	Code       string
	Confidence float64
	Reliable   bool
}

type Detector struct {
	MinConfidence float64
}

func New(minConfidence float64) *Detector {
	return &Detector{MinConfidence: minConfidence}
}

func (d *Detector) Detect(text string) Detection {
	t := text
	if len(t) > 4000 {
		t = t[:4000]
	}
	if len(strings.TrimSpace(t)) == 0 {
		return Detection{}
	}
	info := whatlanggo.Detect(t)
	code := info.Lang.Iso6391()
	rel := info.Confidence >= d.MinConfidence
	return Detection{Code: code, Confidence: info.Confidence, Reliable: rel}
}

func (d *Detector) IsUnknown(det Detection) bool {
	return det.Code == "" || !det.Reliable
}
