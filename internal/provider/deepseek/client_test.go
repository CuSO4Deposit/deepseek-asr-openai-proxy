package deepseek

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBuildMultipart(t *testing.T) {
	payload := []byte("RIFF....WAVE")
	body, contentType, err := buildMultipart(Audio{
		Data:        payload,
		Filename:    "clip.ogg",
		ContentType: "audio/ogg",
	})
	if err != nil {
		t.Fatalf("buildMultipart: %v", err)
	}
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		t.Fatalf("parse content type: %v", err)
	}
	if mediaType != "multipart/form-data" || params["boundary"] == "" {
		t.Fatalf("unexpected content type %q", contentType)
	}

	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	part, err := reader.NextPart()
	if err != nil {
		t.Fatalf("NextPart: %v", err)
	}
	if part.FormName() != "file" {
		t.Fatalf("form name = %q, want file", part.FormName())
	}
	if part.FileName() != "clip.ogg" {
		t.Fatalf("filename = %q, want clip.ogg", part.FileName())
	}
	if got := part.Header.Get("Content-Type"); got != "audio/ogg" {
		t.Fatalf("content type = %q, want audio/ogg", got)
	}
	got, err := io.ReadAll(part)
	if err != nil {
		t.Fatalf("read part: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("payload = %q, want %q", got, payload)
	}
	if _, err := reader.NextPart(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected a single part, got %v", err)
	}
}

func TestTranscribeSuccess(t *testing.T) {
	var gotAuth, gotField, gotFilename, gotContentType string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		mr, err := r.MultipartReader()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		part, err := mr.NextPart()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gotField = part.FormName()
		gotFilename = part.FileName()
		gotContentType = part.Header.Get("Content-Type")
		gotBody, _ = io.ReadAll(part)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"request_id":"req_123","text":"hello","duration_ms":3200}`)
	}))
	defer srv.Close()

	client := NewClient(Config{BaseURL: srv.URL})
	result, err := client.Transcribe(t.Context(), "sk-test", Audio{
		Data:        []byte("audio-bytes"),
		Filename:    "audio.wav",
		ContentType: "audio/wav",
	})
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if result.Text != "hello" || result.RequestID != "req_123" || result.DurationMS != 3200 {
		t.Fatalf("unexpected result: %+v", result)
	}
	if gotAuth != "Bearer sk-test" {
		t.Fatalf("authorization = %q", gotAuth)
	}
	if gotField != "file" || gotFilename != "audio.wav" || gotContentType != "audio/wav" {
		t.Fatalf("multipart field=%q filename=%q content-type=%q", gotField, gotFilename, gotContentType)
	}
	if string(gotBody) != "audio-bytes" {
		t.Fatalf("body = %q", gotBody)
	}
}

func TestTranscribeUpstreamError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Request-Id", "header_req")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"message":"too many in flight","type":"rate_limit_error"}}`)
	}))
	defer srv.Close()

	client := NewClient(Config{BaseURL: srv.URL})
	_, err := client.Transcribe(t.Context(), "sk-test", Audio{Data: []byte("x")})
	var ue *UpstreamError
	if !errors.As(err, &ue) {
		t.Fatalf("err = %v, want UpstreamError", err)
	}
	if ue.StatusCode != http.StatusTooManyRequests || ue.Message != "too many in flight" || ue.RequestID != "header_req" {
		t.Fatalf("unexpected upstream error: %+v", ue)
	}
}

func TestTranscribeInvalidJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "not json")
	}))
	defer srv.Close()

	client := NewClient(Config{BaseURL: srv.URL})
	_, err := client.Transcribe(t.Context(), "sk-test", Audio{Data: []byte("x")})
	if !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("err = %v, want ErrInvalidResponse", err)
	}
}

func TestErrorEnvelopeParsing(t *testing.T) {
	var envelope errorEnvelope
	if err := json.Unmarshal([]byte(`{"error":{"message":"bad"}}`), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Error.Message != "bad" {
		t.Fatalf("message = %q", envelope.Error.Message)
	}
}
