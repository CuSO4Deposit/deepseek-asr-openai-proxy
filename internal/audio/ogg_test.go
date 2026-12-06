package audio

import (
	"encoding/binary"
	"errors"
	"testing"
	"time"
)

func makeOggPage(granule int64, serial, sequence uint32, headerType byte, payload []byte) []byte {
	page := make([]byte, 27+1+len(payload))
	copy(page[0:4], "OggS")
	page[4] = 0
	page[5] = headerType
	binary.LittleEndian.PutUint64(page[6:14], uint64(granule))
	binary.LittleEndian.PutUint32(page[14:18], serial)
	binary.LittleEndian.PutUint32(page[18:22], sequence)
	page[26] = 1
	page[27] = byte(len(payload))
	copy(page[28:], payload)
	return page
}

func opusHead(preSkip uint16) []byte {
	p := make([]byte, 19)
	copy(p[0:8], "OpusHead")
	p[8] = 1
	p[9] = 1
	binary.LittleEndian.PutUint16(p[10:12], preSkip)
	binary.LittleEndian.PutUint32(p[12:16], 48000)
	return p
}

func makeOggOpus(duration time.Duration, preSkip uint16) []byte {
	pages := makeOggPage(0, 1, 0, 2, opusHead(preSkip))
	samples := int64(duration) * 48000 / int64(time.Second)
	pages = append(pages, makeOggPage(samples+int64(preSkip), 1, 1, 4, []byte{0xf8, 0xff, 0xfe})...)
	return pages
}

func TestOggOpusSniffAndDuration(t *testing.T) {
	data := makeOggOpus(120*time.Second, 312)
	if got := Sniff(data); got != FormatOggOpus {
		t.Fatalf("Sniff = %v, want Ogg Opus", got)
	}
	duration, err := OggOpusDuration(data)
	if err != nil {
		t.Fatalf("OggOpusDuration: %v", err)
	}
	if duration != 120*time.Second {
		t.Fatalf("duration = %s, want 120s", duration)
	}
}

func TestOggWithoutOpusHeadIsUnknown(t *testing.T) {
	data := makeOggPage(0, 1, 0, 2, []byte("vorbis"))
	if got := Sniff(data); got != FormatUnknown {
		t.Fatalf("Sniff = %v, want unknown", got)
	}
}

func TestPrepareLongOggRequiresFFmpeg(t *testing.T) {
	processor := NewProcessor(Config{
		FfmpegPath:  "/definitely/not/ffmpeg",
		FfprobePath: "/definitely/not/ffprobe",
	})
	_, err := processor.Prepare(t.Context(), makeOggOpus(120*time.Second, 312))
	if !errors.Is(err, ErrFFmpegRequired) {
		t.Fatalf("err = %v, want ErrFFmpegRequired", err)
	}
}

func TestPrepareShortOggPassesThrough(t *testing.T) {
	processor := NewProcessor(Config{
		FfmpegPath:  "/definitely/not/ffmpeg",
		FfprobePath: "/definitely/not/ffprobe",
	})
	prepared, err := processor.Prepare(t.Context(), makeOggOpus(3*time.Second, 312))
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if len(prepared.Segments) != 1 || prepared.Segments[0].ContentType != "audio/ogg" {
		t.Fatalf("prepared = %+v", prepared)
	}
	if prepared.Duration != 3*time.Second {
		t.Fatalf("duration = %s", prepared.Duration)
	}
}
