package audio

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultMaxAudioDuration = 10 * time.Minute
	DefaultSegmentDuration  = 110 * time.Second
	DefaultMaxSegmentBytes  = 8 * 1024 * 1024
	transcodedSampleRate    = 16000
	transcodedChannels      = 1
)

var (
	ErrEmptyAudio        = errors.New("audio is empty")
	ErrUnsupportedFormat = errors.New("unsupported audio format")
	ErrFFmpegRequired    = errors.New("ffmpeg is required for this audio")
	ErrAudioTooLong      = errors.New("audio is too long")
	ErrSegmentTooLarge   = errors.New("audio segment is too large")
	ErrInvalidAudio      = errors.New("invalid audio")
)

type Config struct {
	FfmpegPath       string
	FfprobePath      string
	MaxAudioDuration time.Duration
	SegmentDuration  time.Duration
	MaxSegmentBytes  int
}

type Segment struct {
	Data        []byte
	Filename    string
	ContentType string
	Duration    time.Duration
}

type Prepared struct {
	Segments     []Segment
	Duration     time.Duration
	SourceFormat Format
}

type Processor struct {
	ffmpegPath      string
	ffprobePath     string
	hasFFmpeg       bool
	hasFFprobe      bool
	maxAudio        time.Duration
	segment         time.Duration
	maxSegmentBytes int
}

func NewProcessor(cfg Config) *Processor {
	if cfg.MaxAudioDuration <= 0 {
		cfg.MaxAudioDuration = DefaultMaxAudioDuration
	}
	if cfg.SegmentDuration <= 0 {
		cfg.SegmentDuration = DefaultSegmentDuration
	}
	if cfg.MaxSegmentBytes <= 0 {
		cfg.MaxSegmentBytes = DefaultMaxSegmentBytes
	}
	return &Processor{
		ffmpegPath:      cfg.FfmpegPath,
		ffprobePath:     cfg.FfprobePath,
		hasFFmpeg:       lookPath(cfg.FfmpegPath),
		hasFFprobe:      lookPath(cfg.FfprobePath),
		maxAudio:        cfg.MaxAudioDuration,
		segment:         cfg.SegmentDuration,
		maxSegmentBytes: cfg.MaxSegmentBytes,
	}
}

func (p *Processor) FFmpegAvailable() bool { return p.hasFFmpeg }
func (p *Processor) FFprobeAvailable() bool {
	return p.hasFFprobe
}

func lookPath(name string) bool {
	if strings.TrimSpace(name) == "" {
		return false
	}
	_, err := exec.LookPath(name)
	return err == nil
}

func (p *Processor) Prepare(ctx context.Context, data []byte) (Prepared, error) {
	if len(data) == 0 {
		return Prepared{}, ErrEmptyAudio
	}
	switch Sniff(data) {
	case FormatWAV:
		return p.prepareWAV(ctx, data)
	case FormatOggOpus:
		return p.prepareOgg(ctx, data)
	default:
		return p.prepareTranscoded(ctx, data, FormatUnknown)
	}
}

func (p *Processor) prepareWAV(ctx context.Context, data []byte) (Prepared, error) {
	info, err := ParseWAV(data)
	if err == nil && info.IsDeepSeekCompatible() && info.DataSize%int(info.BlockAlign) == 0 {
		return p.prepareDirectWAV(ctx, data, info)
	}
	if !p.hasFFmpeg {
		return Prepared{}, fmt.Errorf("%w: WAV must be 16-bit PCM with a supported sample rate and 1-2 channels; ffmpeg is not available to convert it", ErrUnsupportedFormat)
	}
	return p.prepareTranscoded(ctx, data, FormatWAV)
}

func (p *Processor) prepareDirectWAV(ctx context.Context, data []byte, info WAVInfo) (Prepared, error) {
	if info.DataSize == 0 {
		return Prepared{}, fmt.Errorf("%w: no audio frames", ErrEmptyAudio)
	}
	if info.Duration > p.maxAudio {
		return Prepared{}, fmt.Errorf("%w: audio exceeds %s", ErrAudioTooLong, formatDuration(p.maxAudio))
	}

	if info.Duration <= p.segment {
		if len(data) > p.maxSegmentBytes {
			if p.hasFFmpeg {
				return p.prepareTranscoded(ctx, data, FormatWAV)
			}
			return Prepared{}, fmt.Errorf("%w: audio exceeds %s and ffmpeg is not available to downsample it", ErrSegmentTooLarge, formatBytes(p.maxSegmentBytes))
		}
		return Prepared{
			Segments: []Segment{{
				Data:        data,
				Filename:    "audio.wav",
				ContentType: "audio/wav",
				Duration:    info.Duration,
			}},
			Duration:     info.Duration,
			SourceFormat: FormatWAV,
		}, nil
	}

	chunks, durations, err := SplitWAV(data, info, p.segment)
	if err != nil {
		return Prepared{}, fmt.Errorf("%w: %v", ErrInvalidAudio, err)
	}
	for _, c := range chunks {
		if len(c) > p.maxSegmentBytes {
			if p.hasFFmpeg {
				return p.prepareTranscoded(ctx, data, FormatWAV)
			}
			return Prepared{}, fmt.Errorf("%w: a split segment exceeds %s and ffmpeg is not available to downsample it", ErrSegmentTooLarge, formatBytes(p.maxSegmentBytes))
		}
	}
	return preparedFromChunks(chunks, durations, "audio.wav", "audio/wav", info.Duration, FormatWAV), nil
}

func (p *Processor) prepareOgg(ctx context.Context, data []byte) (Prepared, error) {
	duration, err := p.oggDuration(ctx, data)
	if err != nil {
		return Prepared{}, fmt.Errorf("%w: %v", ErrInvalidAudio, err)
	}
	if duration > p.maxAudio {
		return Prepared{}, fmt.Errorf("%w: audio exceeds %s", ErrAudioTooLong, formatDuration(p.maxAudio))
	}

	if duration <= p.segment {
		if len(data) <= p.maxSegmentBytes {
			return Prepared{
				Segments: []Segment{{
					Data:        data,
					Filename:    "audio.ogg",
					ContentType: "audio/ogg",
					Duration:    duration,
				}},
				Duration:     duration,
				SourceFormat: FormatOggOpus,
			}, nil
		}
		if p.hasFFmpeg {
			return p.prepareTranscoded(ctx, data, FormatOggOpus)
		}
		return Prepared{}, fmt.Errorf("%w: audio exceeds %s and ffmpeg is not available to transcode it", ErrSegmentTooLarge, formatBytes(p.maxSegmentBytes))
	}

	if !p.hasFFmpeg {
		return Prepared{}, fmt.Errorf("%w: Ogg Opus longer than %s must be split with ffmpeg", ErrFFmpegRequired, formatDuration(p.segment))
	}
	return p.prepareTranscoded(ctx, data, FormatOggOpus)
}

func (p *Processor) prepareTranscoded(ctx context.Context, data []byte, source Format) (Prepared, error) {
	if !p.hasFFmpeg {
		return Prepared{}, fmt.Errorf("%w: install ffmpeg or send 16-bit PCM WAV / Ogg Opus", ErrUnsupportedFormat)
	}
	if p.hasFFprobe {
		if duration, err := p.probeDuration(ctx, data); err == nil && duration > p.maxAudio {
			return Prepared{}, fmt.Errorf("%w: audio exceeds %s", ErrAudioTooLong, formatDuration(p.maxAudio))
		}
	}

	raw, err := p.transcodeToPCM(ctx, data)
	if err != nil {
		if ctx.Err() != nil {
			return Prepared{}, ctx.Err()
		}
		return Prepared{}, fmt.Errorf("%w: ffmpeg could not decode the audio", ErrInvalidAudio)
	}
	duration := pcmDuration(len(raw))
	if duration > p.maxAudio {
		return Prepared{}, fmt.Errorf("%w: audio exceeds %s", ErrAudioTooLong, formatDuration(p.maxAudio))
	}
	chunks, durations, err := SplitPCM16(raw, transcodedSampleRate, transcodedChannels, p.segment)
	if err != nil {
		return Prepared{}, fmt.Errorf("%w: %v", ErrInvalidAudio, err)
	}
	for _, c := range chunks {
		if len(c) > p.maxSegmentBytes {
			return Prepared{}, fmt.Errorf("%w: a transcoded segment exceeds %s", ErrSegmentTooLarge, formatBytes(p.maxSegmentBytes))
		}
	}
	return preparedFromChunks(chunks, durations, "audio.wav", "audio/wav", duration, source), nil
}

func (p *Processor) oggDuration(ctx context.Context, data []byte) (time.Duration, error) {
	if p.hasFFprobe {
		if d, err := p.probeDuration(ctx, data); err == nil && d > 0 {
			return d, nil
		}
	}
	return OggOpusDuration(data)
}

func (p *Processor) probeDuration(ctx context.Context, data []byte) (time.Duration, error) {
	cmd := exec.CommandContext(ctx, p.ffprobePath,
		"-v", "error",
		"-protocol_whitelist", "pipe",
		"-select_streams", "a:0",
		"-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1",
		"-i", "pipe:0",
	)
	cmd.Env = subprocessEnv()
	cmd.Stdin = bytes.NewReader(data)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return 0, fmt.Errorf("ffprobe: %w", err)
	}
	value := strings.TrimSpace(stdout.String())
	seconds, err := strconv.ParseFloat(value, 64)
	if err != nil || seconds <= 0 {
		return 0, fmt.Errorf("ffprobe: invalid duration %q", value)
	}
	return time.Duration(seconds * float64(time.Second)), nil
}

func (p *Processor) transcodeToPCM(ctx context.Context, data []byte) ([]byte, error) {
	capSeconds := p.maxAudio.Seconds() + 1
	args := []string{
		"-hide_banner",
		"-nostdin",
		"-loglevel", "error",
		"-protocol_whitelist", "pipe",
		"-i", "pipe:0",
		"-map", "0:a:0",
		"-vn", "-sn", "-dn",
		"-ac", strconv.Itoa(transcodedChannels),
		"-ar", strconv.Itoa(transcodedSampleRate),
		"-t", strconv.FormatFloat(capSeconds, 'f', 3, 64),
		"-f", "s16le",
		"pipe:1",
	}
	cmd := exec.CommandContext(ctx, p.ffmpegPath, args...)
	cmd.Env = subprocessEnv()
	cmd.Stdin = bytes.NewReader(data)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffmpeg: %w", err)
	}
	if stdout.Len() == 0 {
		return nil, fmt.Errorf("ffmpeg produced no audio")
	}
	return stdout.Bytes(), nil
}

func preparedFromChunks(chunks [][]byte, durations []time.Duration, filename, contentType string, total time.Duration, source Format) Prepared {
	segments := make([]Segment, 0, len(chunks))
	for i, c := range chunks {
		var d time.Duration
		if i < len(durations) {
			d = durations[i]
		}
		segments = append(segments, Segment{
			Data:        c,
			Filename:    filename,
			ContentType: contentType,
			Duration:    d,
		})
	}
	return Prepared{Segments: segments, Duration: total, SourceFormat: source}
}

func pcmDuration(n int) time.Duration {
	frames := int64(n / (transcodedChannels * 2))
	return time.Duration(frames) * time.Second / transcodedSampleRate
}

func formatDuration(d time.Duration) string {
	if d%time.Minute == 0 {
		return fmt.Sprintf("%d minutes", int(d/time.Minute))
	}
	return d.String()
}

func formatBytes(n int) string {
	if n%(1024*1024) == 0 {
		return fmt.Sprintf("%d MiB", n/(1024*1024))
	}
	return fmt.Sprintf("%d bytes", n)
}

func (p *Processor) MaxAudioDuration() time.Duration { return p.maxAudio }
func (p *Processor) SegmentDuration() time.Duration  { return p.segment }
func (p *Processor) MaxSegmentBytes() int            { return p.maxSegmentBytes }

func subprocessEnv() []string {
	env := []string{"PATH=" + os.Getenv("PATH")}
	for _, key := range []string{"TMPDIR", "TEMP", "TMP"} {
		if v := os.Getenv(key); v != "" {
			env = append(env, key+"="+v)
		}
	}
	return env
}
