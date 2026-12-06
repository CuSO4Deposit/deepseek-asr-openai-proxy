package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuso4d/openai-asr-gateway/internal/audio"
	"github.com/cuso4d/openai-asr-gateway/internal/openai"
	"github.com/cuso4d/openai-asr-gateway/internal/provider/deepseek"
)

type fakeUpstream struct {
	mu           sync.Mutex
	status       int
	statusMsg    string
	text         string
	texts        []string
	requestID    string
	calls        int
	auths        []string
	filenames    []string
	contentTypes []string
	sizes        []int
	firstBytes   [][]byte
}

func (f *fakeUpstream) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status = 0
	f.statusMsg = ""
	f.texts = nil
	f.calls = 0
	f.auths = nil
	f.filenames = nil
	f.contentTypes = nil
	f.sizes = nil
	f.firstBytes = nil
}

func (f *fakeUpstream) setStatus(status int, message string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status = status
	f.statusMsg = message
}

func (f *fakeUpstream) serveHTTP(w http.ResponseWriter, r *http.Request) {
	data, filename, contentType, err := readUploadedFile(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	f.mu.Lock()
	f.calls++
	call := f.calls
	f.auths = append(f.auths, r.Header.Get("Authorization"))
	f.filenames = append(f.filenames, filename)
	f.contentTypes = append(f.contentTypes, contentType)
	f.sizes = append(f.sizes, len(data))
	prefix := data
	if len(prefix) > 4 {
		prefix = prefix[:4]
	}
	f.firstBytes = append(f.firstBytes, append([]byte(nil), prefix...))
	status := f.status
	statusMsg := f.statusMsg
	text := f.text
	if len(f.texts) > 0 {
		if call-1 < len(f.texts) {
			text = f.texts[call-1]
		} else {
			text = f.texts[len(f.texts)-1]
		}
	}
	requestID := f.requestID
	f.mu.Unlock()

	if requestID == "" {
		requestID = "req_test"
	}
	w.Header().Set("X-Request-Id", requestID)
	if status != 0 && (status < 200 || status >= 300) {
		if statusMsg == "" {
			statusMsg = "upstream said no"
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		fmt.Fprintf(w, `{"error":{"message":%q}}`, statusMsg)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"request_id":  requestID,
		"text":        text,
		"duration_ms": 1000,
	})
}

func (f *fakeUpstream) snapshot() (calls int, auths, filenames, contentTypes []string, sizes []int, firstBytes [][]byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, append([]string(nil), f.auths...), append([]string(nil), f.filenames...),
		append([]string(nil), f.contentTypes...), append([]int(nil), f.sizes...), append([][]byte(nil), f.firstBytes...)
}

func readUploadedFile(r *http.Request) ([]byte, string, string, error) {
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, "", "", err
	}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			return nil, "", "", fmt.Errorf("file field not found")
		}
		if err != nil {
			return nil, "", "", err
		}
		if part.FormName() != "file" {
			continue
		}
		data, err := io.ReadAll(part)
		if err != nil {
			return nil, "", "", err
		}
		return data, part.FileName(), part.Header.Get("Content-Type"), nil
	}
}

func newTestGateway(t *testing.T, upstreamURL string, mutate func(*Config), processor *audio.Processor) *httptest.Server {
	t.Helper()
	cfg := Config{
		DeepSeekAPIKey: "server-key",
		PerIPRateLimit: 0,
		MaxConcurrent:  4,
		MaxUploadBytes: 64 << 20,
		MetricsEnabled: true,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	client := deepseek.NewClient(deepseek.Config{BaseURL: upstreamURL})
	if processor == nil {
		processor = audio.NewProcessor(audio.Config{
			FfmpegPath:  "/definitely/not/ffmpeg",
			FfprobePath: "/definitely/not/ffprobe",
		})
	}
	handler := New(cfg, client, processor, nil)
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func multipartBody(t *testing.T, filename string, data []byte, fields map[string]string) (*bytes.Buffer, string) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return &body, mw.FormDataContentType()
}

func doTranscription(t *testing.T, baseURL, authorization, query, filename string, data []byte, fields map[string]string) (*http.Response, []byte) {
	t.Helper()
	body, contentType := multipartBody(t, filename, data, fields)
	url := baseURL + "/v1/audio/transcriptions"
	if query != "" {
		url += "?" + query
	}
	req, err := http.NewRequest(http.MethodPost, url, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", contentType)
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return resp, payload
}

func decodeError(t *testing.T, payload []byte) openai.ErrorResponse {
	t.Helper()
	var e openai.ErrorResponse
	if err := json.Unmarshal(payload, &e); err != nil {
		t.Fatalf("decode error %q: %v", payload, err)
	}
	return e
}

func TestIntegrationResponseFormats(t *testing.T) {
	fake := &fakeUpstream{text: "hello world"}
	upstream := httptest.NewServer(http.HandlerFunc(fake.serveHTTP))
	defer upstream.Close()
	gateway := newTestGateway(t, upstream.URL, nil, nil)
	wav := makeTestWAV(16000, time.Second)

	t.Run("json", func(t *testing.T) {
		resp, payload := doTranscription(t, gateway.URL, "Bearer client-token", "", "audio.wav", wav, map[string]string{"response_format": "json"})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body = %s", resp.StatusCode, payload)
		}
		var got openai.TranscriptionResponse
		if err := json.Unmarshal(payload, &got); err != nil {
			t.Fatal(err)
		}
		if got.Text != "hello world" {
			t.Fatalf("text = %q", got.Text)
		}
	})

	t.Run("text", func(t *testing.T) {
		resp, payload := doTranscription(t, gateway.URL, "Bearer client-token", "", "audio.wav", wav, map[string]string{"response_format": "text"})
		if resp.StatusCode != http.StatusOK || string(payload) != "hello world" {
			t.Fatalf("status = %d, body = %q", resp.StatusCode, payload)
		}
	})

	t.Run("srt", func(t *testing.T) {
		resp, payload := doTranscription(t, gateway.URL, "Bearer client-token", "", "audio.wav", wav, map[string]string{"response_format": "srt"})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body = %s", resp.StatusCode, payload)
		}
		if !strings.Contains(string(payload), "00:00:00,000 --> 00:00:01,000") {
			t.Fatalf("body = %q", payload)
		}
	})

	t.Run("verbose_json", func(t *testing.T) {
		resp, payload := doTranscription(t, gateway.URL, "Bearer client-token", "", "audio.wav", wav, map[string]string{"response_format": "verbose_json"})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body = %s", resp.StatusCode, payload)
		}
		var got openai.VerboseTranscriptionResponse
		if err := json.Unmarshal(payload, &got); err != nil {
			t.Fatal(err)
		}
		if got.Duration != 1 || len(got.Segments) != 1 || got.Segments[0].End != 1 {
			t.Fatalf("unexpected verbose response: %+v", got)
		}
	})

	calls, auths, filenames, _, sizes, _ := fake.snapshot()
	if calls != 4 {
		t.Fatalf("upstream calls = %d, want 4", calls)
	}
	for i := range auths {
		if auths[i] != "Bearer server-key" {
			t.Fatalf("authorization[%d] = %q, want server key", i, auths[i])
		}
		if filenames[i] != "audio.wav" || sizes[i] == 0 {
			t.Fatalf("request %d filename=%q size=%d", i, filenames[i], sizes[i])
		}
	}
}

func TestIntegrationStatusMapping(t *testing.T) {
	fake := &fakeUpstream{text: "hello"}
	upstream := httptest.NewServer(http.HandlerFunc(fake.serveHTTP))
	defer upstream.Close()
	gateway := newTestGateway(t, upstream.URL, nil, nil)
	wav := makeTestWAV(16000, time.Second)

	cases := []struct {
		upstreamStatus int
		wantStatus     int
		wantCode       string
		messagePart    string
	}{
		{http.StatusBadRequest, http.StatusBadRequest, openai.CodeInvalidAudio, "upstream said no"},
		{http.StatusRequestEntityTooLarge, http.StatusRequestEntityTooLarge, openai.CodeAudioTooLarge, "upstream said no"},
		{http.StatusTooManyRequests, http.StatusTooManyRequests, openai.CodeRateLimitExceeded, "upstream said no"},
		{http.StatusServiceUnavailable, http.StatusBadGateway, openai.CodeUpstreamUnavailable, "503"},
		{http.StatusGatewayTimeout, http.StatusBadGateway, openai.CodeUpstreamTimeout, "504"},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%d", tc.upstreamStatus), func(t *testing.T) {
			fake.reset()
			fake.setStatus(tc.upstreamStatus, "upstream said no")
			resp, payload := doTranscription(t, gateway.URL, "Bearer client-token", "", "audio.wav", wav, map[string]string{"response_format": "json"})
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, tc.wantStatus, payload)
			}
			e := decodeError(t, payload)
			if e.Error.Code != tc.wantCode {
				t.Fatalf("code = %q, want %q", e.Error.Code, tc.wantCode)
			}
			if !strings.Contains(e.Error.Message, tc.messagePart) {
				t.Fatalf("message = %q, want it to contain %q", e.Error.Message, tc.messagePart)
			}
			if tc.upstreamStatus == http.StatusTooManyRequests {
				if got := resp.Header.Get("Retry-After"); got != "1" {
					t.Fatalf("Retry-After = %q, want 1", got)
				}
			}
		})
	}
}

func TestIntegrationStreamAndModelValidation(t *testing.T) {
	fake := &fakeUpstream{text: "hello"}
	upstream := httptest.NewServer(http.HandlerFunc(fake.serveHTTP))
	defer upstream.Close()
	gateway := newTestGateway(t, upstream.URL, nil, nil)
	wav := makeTestWAV(16000, time.Second)

	resp, payload := doTranscription(t, gateway.URL, "Bearer client-token", "", "audio.wav", wav, map[string]string{"stream": "true"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("stream status = %d", resp.StatusCode)
	}
	if e := decodeError(t, payload); e.Error.Code != openai.CodeStreamNotSupported {
		t.Fatalf("stream code = %q", e.Error.Code)
	}

	resp, payload = doTranscription(t, gateway.URL, "Bearer client-token", "", "audio.wav", wav, map[string]string{"model": "gpt-4o-transcribe"})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("model status = %d", resp.StatusCode)
	}
	if e := decodeError(t, payload); e.Error.Code != openai.CodeModelNotFound {
		t.Fatalf("model code = %q", e.Error.Code)
	}

	resp, payload = doTranscription(t, gateway.URL, "Bearer client-token", "", "audio.wav", wav, map[string]string{"response_format": "diarized_json"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("format status = %d", resp.StatusCode)
	}
	if e := decodeError(t, payload); e.Error.Code != openai.CodeInvalidResponseFormat {
		t.Fatalf("format code = %q", e.Error.Code)
	}

	if calls, _, _, _, _, _ := fake.snapshot(); calls != 0 {
		t.Fatalf("upstream calls = %d, want 0", calls)
	}
}

func TestIntegrationThreeMinuteAudioIsSplit(t *testing.T) {
	fake := &fakeUpstream{texts: []string{"first part", "second part"}}
	upstream := httptest.NewServer(http.HandlerFunc(fake.serveHTTP))
	defer upstream.Close()
	gateway := newTestGateway(t, upstream.URL, nil, nil)
	wav := makeTestWAV(8000, 3*time.Minute)

	resp, payload := doTranscription(t, gateway.URL, "Bearer client-token", "", "audio.wav", wav, map[string]string{"response_format": "json"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, payload)
	}
	var got openai.TranscriptionResponse
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatal(err)
	}
	if got.Text != "first part second part" {
		t.Fatalf("text = %q", got.Text)
	}
	calls, _, _, _, sizes, _ := fake.snapshot()
	if calls != 2 {
		t.Fatalf("upstream calls = %d, want 2", calls)
	}
	wantFirst := audio.WAVHeaderSize + 110*8000*2
	if sizes[0] != wantFirst {
		t.Fatalf("first segment size = %d, want %d", sizes[0], wantFirst)
	}
}

func TestIntegrationWebMRequiresAndUsesFFmpeg(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	webm := makeWebM(t, ffmpeg)

	fake := &fakeUpstream{text: "from webm"}
	upstream := httptest.NewServer(http.HandlerFunc(fake.serveHTTP))
	defer upstream.Close()

	processor := audio.NewProcessor(audio.Config{
		FfmpegPath:  ffmpeg,
		FfprobePath: "ffprobe",
	})
	gateway := newTestGateway(t, upstream.URL, nil, processor)
	resp, payload := doTranscription(t, gateway.URL, "Bearer client-token", "", "audio.webm", webm, map[string]string{"response_format": "json"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, payload)
	}
	calls, _, filenames, contentTypes, _, firstBytes := fake.snapshot()
	if calls != 1 {
		t.Fatalf("upstream calls = %d", calls)
	}
	if filenames[0] != "audio.wav" || contentTypes[0] != "audio/wav" {
		t.Fatalf("upstream got filename=%q content-type=%q", filenames[0], contentTypes[0])
	}
	if string(firstBytes[0]) != "RIFF" {
		t.Fatalf("upstream first bytes = %q, want RIFF", firstBytes[0])
	}

	noFFmpegGateway := newTestGateway(t, upstream.URL, nil, nil)
	resp, payload = doTranscription(t, noFFmpegGateway.URL, "Bearer client-token", "", "audio.webm", webm, map[string]string{"response_format": "json"})
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("without ffmpeg status = %d, body = %s", resp.StatusCode, payload)
	}
	if e := decodeError(t, payload); e.Error.Code != openai.CodeUnsupportedMedia {
		t.Fatalf("without ffmpeg code = %q", e.Error.Code)
	}
}

func TestIntegrationAuthModes(t *testing.T) {
	fake := &fakeUpstream{text: "hello"}
	upstream := httptest.NewServer(http.HandlerFunc(fake.serveHTTP))
	defer upstream.Close()
	wav := makeTestWAV(16000, time.Second)

	passthrough := newTestGateway(t, upstream.URL, func(c *Config) {
		c.PassthroughAuth = true
		c.DeepSeekAPIKey = ""
	}, nil)
	resp, payload := doTranscription(t, passthrough.URL, "Bearer client-key", "", "audio.wav", wav, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("passthrough status = %d, body = %s", resp.StatusCode, payload)
	}
	_, auths, _, _, _, _ := fake.snapshot()
	if len(auths) != 1 || auths[0] != "Bearer client-key" {
		t.Fatalf("passthrough auths = %q", auths)
	}

	fake.reset()
	resp, payload = doTranscription(t, passthrough.URL, "", "", "audio.wav", wav, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing key status = %d", resp.StatusCode)
	}
	if e := decodeError(t, payload); e.Error.Code != openai.CodeInvalidAPIKey {
		t.Fatalf("missing key code = %q", e.Error.Code)
	}

	fake.reset()
	layered := newTestGateway(t, upstream.URL, func(c *Config) {
		c.PassthroughAuth = true
		c.DeepSeekAPIKey = ""
		c.ProxyTokens = []string{"allowed"}
	}, nil)
	resp, payload = doTranscription(t, layered.URL, "Bearer denied", "", "audio.wav", wav, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("denied status = %d, body = %s", resp.StatusCode, payload)
	}
	if calls, _, _, _, _, _ := fake.snapshot(); calls != 0 {
		t.Fatalf("denied request reached upstream")
	}

	resp, _ = doTranscription(t, layered.URL, "Bearer allowed", "", "audio.wav", wav, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("allowed header status = %d", resp.StatusCode)
	}
	resp, _ = doTranscription(t, layered.URL, "", "api_key=allowed", "audio.wav", wav, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("allowed query status = %d", resp.StatusCode)
	}
}

func TestIntegrationDefaultProxyTokenUsesServerKey(t *testing.T) {
	fake := &fakeUpstream{text: "hello"}
	upstream := httptest.NewServer(http.HandlerFunc(fake.serveHTTP))
	defer upstream.Close()
	gateway := newTestGateway(t, upstream.URL, func(c *Config) {
		c.ProxyTokens = []string{"proxy-secret"}
	}, nil)
	wav := makeTestWAV(16000, time.Second)

	resp, payload := doTranscription(t, gateway.URL, "Bearer wrong", "", "audio.wav", wav, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong proxy token status = %d, body = %s", resp.StatusCode, payload)
	}
	resp, payload = doTranscription(t, gateway.URL, "Bearer proxy-secret", "", "audio.wav", wav, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid proxy token status = %d, body = %s", resp.StatusCode, payload)
	}
	_, auths, _, _, _, _ := fake.snapshot()
	if len(auths) != 1 || auths[0] != "Bearer server-key" {
		t.Fatalf("auths = %q", auths)
	}
}

func TestIntegrationHealthModelsTranslationsAndMetrics(t *testing.T) {
	fake := &fakeUpstream{text: "hello"}
	upstream := httptest.NewServer(http.HandlerFunc(fake.serveHTTP))
	defer upstream.Close()
	gateway := newTestGateway(t, upstream.URL, nil, nil)

	req, err := http.NewRequest(http.MethodOptions, gateway.URL+"/v1/audio/transcriptions", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("preflight status=%d origin=%q", resp.StatusCode, resp.Header.Get("Access-Control-Allow-Origin"))
	}

	resp, err = http.Get(gateway.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatalf("health status=%d body=%q", resp.StatusCode, body)
	}

	resp, err = http.Get(gateway.URL + "/v1/models")
	if err != nil {
		t.Fatal(err)
	}
	var models openai.ModelList
	if err := json.NewDecoder(resp.Body).Decode(&models); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if len(models.Data) != 1 || models.Data[0].ID != "deepseek-asr" || models.Data[0].Object != "model" {
		t.Fatalf("models = %+v", models)
	}

	formBody, contentType := multipartBody(t, "audio.wav", makeTestWAV(16000, time.Second), nil)
	req, err = http.NewRequest(http.MethodPost, gateway.URL+"/v1/audio/translations", formBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", contentType)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotImplemented {
		t.Fatalf("translations status = %d", resp.StatusCode)
	}
	if e := decodeError(t, payload); e.Error.Code != openai.CodeTranslationsNotSupported {
		t.Fatalf("translations code = %q", e.Error.Code)
	}

	resp, err = http.Get(gateway.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	metricsBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(metricsBody), "asr_gateway_http_requests_total") {
		t.Fatalf("metrics body = %s", metricsBody)
	}
}

func TestIntegrationPerIPRateLimit(t *testing.T) {
	fake := &fakeUpstream{text: "hello"}
	upstream := httptest.NewServer(http.HandlerFunc(fake.serveHTTP))
	defer upstream.Close()
	gateway := newTestGateway(t, upstream.URL, func(c *Config) {
		c.PerIPRateLimit = 1
	}, nil)
	wav := makeTestWAV(16000, time.Second)

	resp, payload := doTranscription(t, gateway.URL, "Bearer client-token", "", "audio.wav", wav, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first status = %d, body = %s", resp.StatusCode, payload)
	}
	resp, payload = doTranscription(t, gateway.URL, "Bearer client-token", "", "audio.wav", wav, nil)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second status = %d, body = %s", resp.StatusCode, payload)
	}
	if got := resp.Header.Get("Retry-After"); got == "" {
		t.Fatal("missing Retry-After")
	}
	if e := decodeError(t, payload); e.Error.Code != openai.CodeRateLimitExceeded {
		t.Fatalf("code = %q", e.Error.Code)
	}
}

func makeTestWAV(sampleRate uint32, duration time.Duration) []byte {
	frames := int64(duration) * int64(sampleRate) / int64(time.Second)
	dataSize := int(frames) * 2
	data := make([]byte, audio.WAVHeaderSize+dataSize)
	copy(data[:audio.WAVHeaderSize], audio.BuildWAVHeader(dataSize, sampleRate, 1, 16))
	return data
}

func makeWebM(t *testing.T, ffmpeg string) []byte {
	t.Helper()
	cmd := exec.Command(ffmpeg,
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=1",
		"-ac", "1", "-ar", "48000", "-c:a", "libopus",
		"-f", "webm", "pipe:1",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Skipf("ffmpeg cannot generate webm: %v (%s)", err, stderr.String())
	}
	return stdout.Bytes()
}
