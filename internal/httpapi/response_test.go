package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cuso4d/openai-asr-gateway/internal/openai"
)

func TestWriteTranscriptionResponse(t *testing.T) {
	const text = "hello world"
	duration := 3200 * time.Millisecond

	t.Run("json", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeTranscriptionResponse(rec, "json", text, duration)
		var got openai.TranscriptionResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.Text != text {
			t.Fatalf("text = %q", got.Text)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Fatalf("content type = %q", ct)
		}
	})

	t.Run("text", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeTranscriptionResponse(rec, "text", text, duration)
		if rec.Body.String() != text {
			t.Fatalf("body = %q", rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
			t.Fatalf("content type = %q", ct)
		}
	})

	t.Run("verbose_json", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeTranscriptionResponse(rec, "verbose_json", text, duration)
		var got openai.VerboseTranscriptionResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.Task != "transcribe" || got.Language != nil || got.Duration != 3.2 || got.Text != text {
			t.Fatalf("unexpected response: %+v", got)
		}
		if len(got.Segments) != 1 {
			t.Fatalf("segments = %d, want 1", len(got.Segments))
		}
		if got.Segments[0].Start != 0 || got.Segments[0].End != 3.2 || got.Segments[0].Text != text {
			t.Fatalf("unexpected segment: %+v", got.Segments[0])
		}
	})

	t.Run("srt", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeTranscriptionResponse(rec, "srt", text, duration)
		body := rec.Body.String()
		if !strings.Contains(body, "00:00:00,000 --> 00:00:03,200") || !strings.Contains(body, text) {
			t.Fatalf("body = %q", body)
		}
	})

	t.Run("vtt", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeTranscriptionResponse(rec, "vtt", text, duration)
		body := rec.Body.String()
		if !strings.HasPrefix(body, "WEBVTT\n") || !strings.Contains(body, "00:00:00.000 --> 00:00:03.200") {
			t.Fatalf("body = %q", body)
		}
	})
}

func TestJoinTranscripts(t *testing.T) {
	cases := []struct {
		parts []string
		want  string
	}{
		{[]string{"hello", "world"}, "hello world"},
		{[]string{"你好", "世界"}, "你好世界"},
		{[]string{" hello ", " world "}, "hello world"},
		{[]string{"", "x"}, "x"},
		{[]string{"你好，", "世界"}, "你好，世界"},
		{[]string{"one"}, "one"},
	}
	for _, tc := range cases {
		if got := joinTranscripts(tc.parts); got != tc.want {
			t.Errorf("joinTranscripts(%q) = %q, want %q", tc.parts, got, tc.want)
		}
	}
}

func TestFormatSubtitleTime(t *testing.T) {
	cases := []struct {
		d    time.Duration
		sep  byte
		want string
	}{
		{0, ',', "00:00:00,000"},
		{3200 * time.Millisecond, ',', "00:00:03,200"},
		{7593688 * time.Microsecond, ',', "00:00:07,594"},
		{time.Hour + 2*time.Minute + 3*time.Second + 4*time.Millisecond, '.', "01:02:03.004"},
	}
	for _, tc := range cases {
		if got := formatSubtitleTime(tc.d, tc.sep); got != tc.want {
			t.Errorf("formatSubtitleTime(%s, %q) = %q, want %q", tc.d, tc.sep, got, tc.want)
		}
	}
}
