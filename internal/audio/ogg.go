package audio

import (
	"encoding/binary"
	"errors"
	"fmt"
	"time"
)

var ErrInvalidOgg = errors.New("invalid Ogg file")

type oggPage struct {
	granule int64
	serial  uint32
	payload []byte
}

func Sniff(data []byte) Format {
	if len(data) >= 12 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WAVE" {
		return FormatWAV
	}
	if looksLikeOggOpus(data) {
		return FormatOggOpus
	}
	return FormatUnknown
}

func looksLikeOggOpus(data []byte) bool {
	pages, err := parseOggPages(data)
	if err != nil || len(pages) == 0 {
		return false
	}
	return len(pages[0].payload) >= 8 && string(pages[0].payload[:8]) == "OpusHead"
}

func OggOpusDuration(data []byte) (time.Duration, error) {
	pages, err := parseOggPages(data)
	if err != nil {
		return 0, err
	}
	if len(pages) == 0 {
		return 0, ErrInvalidOgg
	}

	lastGranule := make(map[uint32]int64)
	preSkip := make(map[uint32]uint16)
	for _, p := range pages {
		if len(p.payload) >= 19 && string(p.payload[:8]) == "OpusHead" {
			preSkip[p.serial] = binary.LittleEndian.Uint16(p.payload[10:12])
		}
		if p.granule >= 0 {
			lastGranule[p.serial] = p.granule
		}
	}
	if len(lastGranule) == 0 {
		return 0, fmt.Errorf("%w: no granule positions", ErrInvalidOgg)
	}

	var total int64
	for serial, granule := range lastGranule {
		samples := granule - int64(preSkip[serial])
		if samples > 0 {
			total += samples
		}
	}
	if total <= 0 {
		return 0, fmt.Errorf("%w: zero duration", ErrInvalidOgg)
	}
	return time.Duration(total) * time.Second / 48000, nil
}

func parseOggPages(data []byte) ([]oggPage, error) {
	var pages []oggPage
	off := 0
	for off < len(data) {
		if len(data)-off < 27 {
			return nil, fmt.Errorf("%w: truncated page header", ErrInvalidOgg)
		}
		if string(data[off:off+4]) != "OggS" {
			return nil, fmt.Errorf("%w: missing capture pattern", ErrInvalidOgg)
		}
		if data[off+4] != 0 {
			return nil, fmt.Errorf("%w: unsupported version", ErrInvalidOgg)
		}
		granule := int64(binary.LittleEndian.Uint64(data[off+6 : off+14]))
		serial := binary.LittleEndian.Uint32(data[off+14 : off+18])
		segments := int(data[off+26])
		headerLen := 27 + segments
		if len(data)-off < headerLen {
			return nil, fmt.Errorf("%w: truncated lacing table", ErrInvalidOgg)
		}
		payloadLen := 0
		for _, l := range data[off+27 : off+headerLen] {
			payloadLen += int(l)
		}
		pageLen := headerLen + payloadLen
		if len(data)-off < pageLen {
			return nil, fmt.Errorf("%w: truncated page payload", ErrInvalidOgg)
		}
		pages = append(pages, oggPage{
			granule: granule,
			serial:  serial,
			payload: data[off+headerLen : off+pageLen],
		})
		off += pageLen
	}
	return pages, nil
}
