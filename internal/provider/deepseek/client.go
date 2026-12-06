package deepseek

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
)

var (
	ErrInvalidResponse = errors.New("invalid response from DeepSeek ASR")
	ErrTransport       = errors.New("DeepSeek ASR request failed")
)

type Config struct {
	BaseURL    string
	HTTPClient *http.Client
	UserAgent  string
}

type Client struct {
	endpoint   string
	httpClient *http.Client
	userAgent  string
}

type Audio struct {
	Data        []byte
	Filename    string
	ContentType string
}

type Result struct {
	RequestID  string
	Text       string
	DurationMS int64
}

type UpstreamError struct {
	StatusCode int
	Message    string
	RequestID  string
}

func (e *UpstreamError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("DeepSeek ASR returned HTTP %d", e.StatusCode)
	}
	return fmt.Sprintf("DeepSeek ASR returned HTTP %d: %s", e.StatusCode, e.Message)
}

func NewClient(cfg Config) *Client {
	base := strings.TrimRight(cfg.BaseURL, "/")
	if base == "" {
		base = "https://api.deepseek.com"
	}
	endpoint := base + "/v1/tools/asr"
	switch {
	case strings.HasSuffix(base, "/v1/tools/asr"):
		endpoint = base
	case strings.HasSuffix(base, "/v1"):
		endpoint = base + "/tools/asr"
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = http.DefaultClient
	}
	ua := cfg.UserAgent
	if ua == "" {
		ua = "openai-asr-gateway/1.0"
	}
	return &Client{endpoint: endpoint, httpClient: hc, userAgent: ua}
}

func (c *Client) Endpoint() string { return c.endpoint }

func (c *Client) Transcribe(ctx context.Context, apiKey string, audio Audio) (*Result, error) {
	body, contentType, err := buildMultipart(audio)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrTransport, err)
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrTransport, err)
	}
	defer resp.Body.Close()

	requestID := firstHeader(resp.Header, "X-Request-Id", "X-DeepSeek-Request-Id")
	payload, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("%w: read response: %w", ErrTransport, err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		ue := &UpstreamError{StatusCode: resp.StatusCode, RequestID: requestID}
		var parsed errorEnvelope
		if json.Unmarshal(payload, &parsed) == nil {
			ue.Message = strings.TrimSpace(parsed.Error.Message)
			if ue.Message == "" {
				ue.Message = strings.TrimSpace(parsed.Message)
			}
			if ue.RequestID == "" {
				ue.RequestID = parsed.RequestID
			}
		}
		if ue.Message == "" {
			ue.Message = shortBody(payload)
		}
		return nil, ue
	}

	var out asrResponse
	if err := json.Unmarshal(payload, &out); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidResponse, err)
	}
	if out.RequestID == "" {
		out.RequestID = requestID
	}
	return &Result{RequestID: out.RequestID, Text: out.Text, DurationMS: out.DurationMS}, nil
}

type asrResponse struct {
	RequestID  string `json:"request_id"`
	Text       string `json:"text"`
	DurationMS int64  `json:"duration_ms"`
}

type errorEnvelope struct {
	Error struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    any    `json:"code"`
	} `json:"error"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
}

func buildMultipart(audio Audio) ([]byte, string, error) {
	filename := audio.Filename
	if filename == "" {
		filename = "audio.wav"
	}
	contentType := audio.ContentType
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	disposition := mime.FormatMediaType("form-data", map[string]string{
		"name":     "file",
		"filename": filename,
	})
	if disposition == "" {
		return nil, "", fmt.Errorf("build multipart: invalid filename")
	}
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", disposition)
	header.Set("Content-Type", contentType)
	part, err := mw.CreatePart(header)
	if err != nil {
		return nil, "", fmt.Errorf("build multipart: %w", err)
	}
	if _, err := part.Write(audio.Data); err != nil {
		return nil, "", fmt.Errorf("build multipart: %w", err)
	}
	if err := mw.Close(); err != nil {
		return nil, "", fmt.Errorf("build multipart: %w", err)
	}
	return buf.Bytes(), mw.FormDataContentType(), nil
}

func firstHeader(h http.Header, names ...string) string {
	for _, name := range names {
		if v := strings.TrimSpace(h.Get(name)); v != "" {
			return v
		}
	}
	return ""
}

func shortBody(payload []byte) string {
	s := strings.TrimSpace(string(payload))
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 300 {
		s = s[:300] + "..."
	}
	return s
}
