package openai

// TranscriptionRequest is the subset of OpenAI's transcription request that the
// gateway understands. Unsupported fields are deliberately ignored.
type TranscriptionRequest struct {
	File                   []byte
	Filename               string
	Model                  string
	Language               string
	Prompt                 string
	ResponseFormat         string
	Temperature            float64
	HasTemperature         bool
	TimestampGranularities []string
	Stream                 bool
}

type TranscriptionResponse struct {
	Text string `json:"text"`
}

type VerboseTranscriptionResponse struct {
	Task     string           `json:"task"`
	Language *string          `json:"language"`
	Duration float64          `json:"duration"`
	Text     string           `json:"text"`
	Segments []VerboseSegment `json:"segments"`
}

type VerboseSegment struct {
	ID    int     `json:"id"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Text  string  `json:"text"`
}

type Model struct {
	ID     string `json:"id"`
	Object string `json:"object"`
}

type ModelList struct {
	Data []Model `json:"data"`
}

type ErrorResponse struct {
	Error ErrorDetail `json:"error"`
}

type ErrorDetail struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Param   any    `json:"param"`
	Code    string `json:"code"`
}

const (
	TypeInvalidRequest = "invalid_request_error"
	TypeRateLimit      = "rate_limit_error"
	TypeUpstream       = "upstream_error"
	TypeServer         = "server_error"
)

const (
	CodeModelNotFound            = "model_not_found"
	CodeStreamNotSupported       = "stream_not_supported"
	CodeTranslationsNotSupported = "translations_not_supported"
	CodeInvalidResponseFormat    = "invalid_response_format"
	CodeInvalidAPIKey            = "invalid_api_key"
	CodeRateLimitExceeded        = "rate_limit_exceeded"
	CodeConcurrencyLimit         = "concurrency_limit_exceeded"
	CodeRequestTooLarge          = "request_too_large"
	CodeFileTooLarge             = "file_too_large"
	CodeAudioTooLarge            = "audio_too_large"
	CodeAudioTooLong             = "audio_too_long"
	CodeUnsupportedMedia         = "unsupported_media_type"
	CodeInvalidAudio             = "invalid_audio"
	CodeMissingFile              = "missing_file"
	CodeEmptyFile                = "empty_file"
	CodeInvalidMultipart         = "invalid_multipart"
	CodeInvalidStream            = "invalid_stream"
	CodeUpstreamError            = "upstream_error"
	CodeUpstreamUnavailable      = "upstream_unavailable"
	CodeUpstreamTimeout          = "upstream_timeout"
	CodeInternal                 = "internal_error"
)
