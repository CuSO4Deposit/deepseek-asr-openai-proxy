package audio

import "time"

type Format int

const (
	FormatUnknown Format = iota
	FormatWAV
	FormatOggOpus
)

func (f Format) String() string {
	switch f {
	case FormatWAV:
		return "wav"
	case FormatOggOpus:
		return "ogg_opus"
	default:
		return "unknown"
	}
}

func SegmentCount(total, segment time.Duration) int {
	if total <= 0 || segment <= 0 {
		return 0
	}
	return int((total + segment - 1) / segment)
}
