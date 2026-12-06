package audio

import (
	"encoding/binary"
	"errors"
	"testing"
	"time"
)

func makeWAV(t *testing.T, sampleRate uint32, channels uint16, duration time.Duration) []byte {
	t.Helper()
	frames := int64(duration) * int64(sampleRate) / int64(time.Second)
	dataSize := int(frames) * int(channels) * 2
	data := make([]byte, WAVHeaderSize+dataSize)
	copy(data[:WAVHeaderSize], BuildWAVHeader(dataSize, sampleRate, channels, 16))
	for i := WAVHeaderSize; i < len(data); i += 2 {
		binary.LittleEndian.PutUint16(data[i:i+2], uint16((i/2)%200-100))
	}
	return data
}

func TestBuildWAVHeader(t *testing.T) {
	header := BuildWAVHeader(32000, 16000, 1, 16)
	if len(header) != WAVHeaderSize {
		t.Fatalf("header length = %d, want %d", len(header), WAVHeaderSize)
	}
	if string(header[0:4]) != "RIFF" || string(header[8:12]) != "WAVE" {
		t.Fatalf("invalid RIFF/WAVE markers: %q %q", header[0:4], header[8:12])
	}
	if string(header[12:16]) != "fmt " || string(header[36:40]) != "data" {
		t.Fatalf("invalid chunk markers")
	}
	if got := binary.LittleEndian.Uint32(header[4:8]); got != 36+32000 {
		t.Errorf("RIFF size = %d", got)
	}
	if got := binary.LittleEndian.Uint16(header[20:22]); got != 1 {
		t.Errorf("format = %d, want PCM", got)
	}
	if got := binary.LittleEndian.Uint16(header[22:24]); got != 1 {
		t.Errorf("channels = %d", got)
	}
	if got := binary.LittleEndian.Uint32(header[24:28]); got != 16000 {
		t.Errorf("sample rate = %d", got)
	}
	if got := binary.LittleEndian.Uint32(header[28:32]); got != 32000 {
		t.Errorf("byte rate = %d", got)
	}
	if got := binary.LittleEndian.Uint16(header[32:34]); got != 2 {
		t.Errorf("block align = %d", got)
	}
	if got := binary.LittleEndian.Uint32(header[40:44]); got != 32000 {
		t.Errorf("data size = %d", got)
	}

	info, err := ParseWAV(append(header, make([]byte, 32000)...))
	if err != nil {
		t.Fatalf("ParseWAV: %v", err)
	}
	if !info.IsDeepSeekCompatible() {
		t.Fatalf("expected DeepSeek-compatible WAV, got %+v", info)
	}
	if info.Duration != time.Second {
		t.Fatalf("duration = %s, want 1s", info.Duration)
	}
}

func TestSplitWAVThreeMinutes(t *testing.T) {
	data := makeWAV(t, 8000, 1, 3*time.Minute)
	info, err := ParseWAV(data)
	if err != nil {
		t.Fatalf("ParseWAV: %v", err)
	}
	chunks, durations, err := SplitWAV(data, info, 110*time.Second)
	if err != nil {
		t.Fatalf("SplitWAV: %v", err)
	}
	if len(chunks) != 2 {
		t.Fatalf("chunks = %d, want 2", len(chunks))
	}
	if durations[0] != 110*time.Second || durations[1] != 70*time.Second {
		t.Fatalf("durations = %v, want [110s 70s]", durations)
	}
	for i, chunk := range chunks {
		part, err := ParseWAV(chunk)
		if err != nil {
			t.Fatalf("segment %d: %v", i, err)
		}
		if part.SampleRate != 8000 || part.Channels != 1 {
			t.Fatalf("segment %d format changed: %+v", i, part)
		}
	}
}

func TestSegmentCount(t *testing.T) {
	cases := []struct {
		total   time.Duration
		segment time.Duration
		want    int
	}{
		{3 * time.Minute, 110 * time.Second, 2},
		{110 * time.Second, 110 * time.Second, 1},
		{110*time.Second + time.Millisecond, 110 * time.Second, 2},
		{0, 110 * time.Second, 0},
	}
	for _, tc := range cases {
		if got := SegmentCount(tc.total, tc.segment); got != tc.want {
			t.Errorf("SegmentCount(%s, %s) = %d, want %d", tc.total, tc.segment, got, tc.want)
		}
	}
}

func TestPrepareThreeMinuteWAV(t *testing.T) {
	processor := NewProcessor(Config{
		FfmpegPath:       "/definitely/not/ffmpeg",
		FfprobePath:      "/definitely/not/ffprobe",
		MaxAudioDuration: 10 * time.Minute,
		SegmentDuration:  110 * time.Second,
	})
	prepared, err := processor.Prepare(t.Context(), makeWAV(t, 8000, 1, 3*time.Minute))
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if len(prepared.Segments) != 2 {
		t.Fatalf("segments = %d, want 2", len(prepared.Segments))
	}
	if prepared.Duration != 3*time.Minute {
		t.Fatalf("duration = %s", prepared.Duration)
	}
	if prepared.Segments[0].Duration != 110*time.Second || prepared.Segments[1].Duration != 70*time.Second {
		t.Fatalf("segment durations = %s, %s", prepared.Segments[0].Duration, prepared.Segments[1].Duration)
	}
}

func TestPrepareUnsupportedWithoutFFmpeg(t *testing.T) {
	processor := NewProcessor(Config{FfmpegPath: "/definitely/not/ffmpeg", FfprobePath: "/definitely/not/ffprobe"})
	_, err := processor.Prepare(t.Context(), []byte{0x1a, 0x45, 0xdf, 0xa3, 0, 0, 0, 0})
	if !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("err = %v, want ErrUnsupportedFormat", err)
	}
}

func TestPrepareTooLong(t *testing.T) {
	processor := NewProcessor(Config{
		FfmpegPath:       "/definitely/not/ffmpeg",
		FfprobePath:      "/definitely/not/ffprobe",
		MaxAudioDuration: 2 * time.Second,
		SegmentDuration:  1 * time.Second,
	})
	_, err := processor.Prepare(t.Context(), makeWAV(t, 8000, 1, 3*time.Second))
	if !errors.Is(err, ErrAudioTooLong) {
		t.Fatalf("err = %v, want ErrAudioTooLong", err)
	}
}

func TestPrepareSegmentTooLargeWithoutFFmpeg(t *testing.T) {
	processor := NewProcessor(Config{
		FfmpegPath:  "/definitely/not/ffmpeg",
		FfprobePath: "/definitely/not/ffprobe",
	})
	data := make([]byte, DefaultMaxSegmentBytes+1)
	info := WAVInfo{
		FormatTag:     1,
		Channels:      1,
		SampleRate:    16000,
		ByteRate:      32000,
		BlockAlign:    2,
		BitsPerSample: 16,
		DataOffset:    WAVHeaderSize,
		DataSize:      len(data) - WAVHeaderSize,
		Duration:      time.Second,
	}
	_, err := processor.prepareDirectWAV(t.Context(), data, info)
	if !errors.Is(err, ErrSegmentTooLarge) {
		t.Fatalf("err = %v, want ErrSegmentTooLarge", err)
	}
}

func TestPrepareWAVOverTenMinutes(t *testing.T) {
	processor := NewProcessor(Config{
		FfmpegPath:       "/definitely/not/ffmpeg",
		FfprobePath:      "/definitely/not/ffprobe",
		MaxAudioDuration: 10 * time.Minute,
		SegmentDuration:  110 * time.Second,
	})
	data := makeWAV(t, 8000, 1, time.Second)
	info, err := ParseWAV(data)
	if err != nil {
		t.Fatal(err)
	}
	info.Duration = 11 * time.Minute
	_, err = processor.prepareDirectWAV(t.Context(), data, info)
	if !errors.Is(err, ErrAudioTooLong) {
		t.Fatalf("err = %v, want ErrAudioTooLong", err)
	}
}

func TestPrepareWAVUnsupportedRate(t *testing.T) {
	processor := NewProcessor(Config{FfmpegPath: "/definitely/not/ffmpeg", FfprobePath: "/definitely/not/ffprobe"})
	_, err := processor.Prepare(t.Context(), makeWAV(t, 11025, 1, time.Second))
	if !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("err = %v, want ErrUnsupportedFormat", err)
	}
}
