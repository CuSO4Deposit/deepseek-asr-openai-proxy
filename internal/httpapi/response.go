package httpapi

import (
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/cuso4d/openai-asr-gateway/internal/openai"
)

func writeTranscriptionResponse(w http.ResponseWriter, format, text string, duration time.Duration) {
	seconds := roundSeconds(duration)
	switch format {
	case "text":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(text))
	case "verbose_json":
		openai.WriteJSON(w, http.StatusOK, openai.VerboseTranscriptionResponse{
			Task:     "transcribe",
			Language: nil,
			Duration: seconds,
			Text:     text,
			Segments: []openai.VerboseSegment{{
				ID:    0,
				Start: 0,
				End:   seconds,
				Text:  text,
			}},
		})
	case "srt":
		w.Header().Set("Content-Type", "application/x-subrip; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "1\n%s --> %s\n%s\n\n", formatSubtitleTime(0, ','), formatSubtitleTime(duration, ','), text)
	case "vtt":
		w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "WEBVTT\n\n%s --> %s\n%s\n", formatSubtitleTime(0, '.'), formatSubtitleTime(duration, '.'), text)
	default:
		openai.WriteJSON(w, http.StatusOK, openai.TranscriptionResponse{Text: text})
	}
}

func roundSeconds(d time.Duration) float64 {
	if d < 0 {
		d = 0
	}
	return math.Round(d.Seconds()*1000) / 1000
}

func formatSubtitleTime(d time.Duration, separator byte) string {
	if d < 0 {
		d = 0
	}
	ms := d.Round(time.Millisecond).Milliseconds()
	hours := ms / 3600000
	ms %= 3600000
	minutes := ms / 60000
	ms %= 60000
	seconds := ms / 1000
	ms %= 1000
	return fmt.Sprintf("%02d:%02d:%02d%c%03d", hours, minutes, seconds, separator, ms)
}

func joinTranscripts(parts []string) string {
	var b strings.Builder
	first := true
	var last rune
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if !first {
			next, _ := utf8.DecodeRuneInString(part)
			if !isCJK(last) && !isCJK(next) {
				b.WriteByte(' ')
			}
		}
		b.WriteString(part)
		last, _ = utf8.DecodeLastRuneInString(part)
		first = false
	}
	return b.String()
}

func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r) ||
		(r >= 0x2E80 && r <= 0x303F) ||
		(r >= 0xFF00 && r <= 0xFFEF)
}
