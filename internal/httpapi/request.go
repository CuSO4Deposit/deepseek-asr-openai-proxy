package httpapi

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/cuso4d/openai-asr-gateway/internal/openai"
)

type clientError struct {
	status  int
	typ     string
	code    string
	param   string
	message string
}

func (e *clientError) Error() string { return e.message }

func parseTranscriptionRequest(w http.ResponseWriter, r *http.Request, maxBytes int64) (*openai.TranscriptionRequest, error) {
	if maxBytes <= 0 {
		maxBytes = 64 << 20
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)

	mr, err := r.MultipartReader()
	if err != nil {
		return nil, &clientError{
			status:  http.StatusBadRequest,
			typ:     openai.TypeInvalidRequest,
			code:    openai.CodeInvalidMultipart,
			message: "Request Content-Type must be multipart/form-data.",
		}
	}

	req := &openai.TranscriptionRequest{ResponseFormat: "json"}
	var haveFile bool

	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, mapBodyReadError(err)
		}
		name := strings.ToLower(strings.TrimSpace(part.FormName()))

		if name == "file" {
			if haveFile {
				if _, err := io.Copy(io.Discard, part); err != nil {
					_ = part.Close()
					return nil, mapBodyReadError(err)
				}
				_ = part.Close()
				continue
			}
			filename := part.FileName()
			data, err := io.ReadAll(io.LimitReader(part, maxBytes+1))
			_ = part.Close()
			if err != nil {
				return nil, mapBodyReadError(err)
			}
			if int64(len(data)) > maxBytes {
				return nil, fileTooLargeError(maxBytes)
			}
			req.File = data
			req.Filename = filename
			haveFile = true
			continue
		}

		value, err := readPartValue(part, fieldLimit(name))
		_ = part.Close()
		if err != nil {
			return nil, mapBodyReadError(err)
		}
		switch name {
		case "model":
			req.Model = strings.TrimSpace(value)
		case "language":
			req.Language = strings.TrimSpace(value)
		case "prompt":
			req.Prompt = value
		case "response_format":
			req.ResponseFormat = strings.ToLower(strings.TrimSpace(value))
		case "temperature":
			if v, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil {
				req.Temperature = v
				req.HasTemperature = true
			}
		case "stream":
			if strings.TrimSpace(value) == "" {
				continue
			}
			v, err := strconv.ParseBool(strings.TrimSpace(value))
			if err != nil {
				return nil, &clientError{
					status:  http.StatusBadRequest,
					typ:     openai.TypeInvalidRequest,
					code:    openai.CodeInvalidStream,
					param:   "stream",
					message: "The 'stream' field must be true or false.",
				}
			}
			req.Stream = v
		case "timestamp_granularities[]", "timestamp_granularities":
			if strings.TrimSpace(value) != "" && len(req.TimestampGranularities) < 32 {
				req.TimestampGranularities = append(req.TimestampGranularities, strings.TrimSpace(value))
			}
		}
	}

	if !haveFile {
		return nil, &clientError{
			status:  http.StatusBadRequest,
			typ:     openai.TypeInvalidRequest,
			code:    openai.CodeMissingFile,
			param:   "file",
			message: "The 'file' field is required.",
		}
	}
	if len(req.File) == 0 {
		return nil, &clientError{
			status:  http.StatusBadRequest,
			typ:     openai.TypeInvalidRequest,
			code:    openai.CodeEmptyFile,
			param:   "file",
			message: "The uploaded audio file is empty.",
		}
	}
	if req.Filename == "" {
		req.Filename = "audio"
	}
	if req.ResponseFormat == "" {
		req.ResponseFormat = "json"
	}
	return req, nil
}

func fieldLimit(name string) int64 {
	switch name {
	case "model":
		return 256
	case "language", "response_format", "temperature", "stream", "timestamp_granularities[]", "timestamp_granularities":
		return 256
	case "prompt":
		return 1 << 20
	default:
		return 1 << 20
	}
}

func readPartValue(part io.Reader, limit int64) (string, error) {
	b, err := io.ReadAll(io.LimitReader(part, limit+1))
	if err != nil {
		return "", err
	}
	if int64(len(b)) > limit {
		b = b[:limit]
	}
	return string(b), nil
}

func mapBodyReadError(err error) error {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		return &clientError{
			status:  http.StatusRequestEntityTooLarge,
			typ:     openai.TypeInvalidRequest,
			code:    openai.CodeRequestTooLarge,
			message: fmt.Sprintf("Request body exceeds the %d MiB limit.", maxErr.Limit/(1024*1024)),
		}
	}
	return &clientError{
		status:  http.StatusBadRequest,
		typ:     openai.TypeInvalidRequest,
		code:    openai.CodeInvalidMultipart,
		message: "Unable to read multipart form data.",
	}
}

func fileTooLargeError(maxBytes int64) error {
	return &clientError{
		status:  http.StatusRequestEntityTooLarge,
		typ:     openai.TypeInvalidRequest,
		code:    openai.CodeFileTooLarge,
		param:   "file",
		message: fmt.Sprintf("Uploaded file exceeds the %d MiB limit.", maxBytes/(1024*1024)),
	}
}

func modelSupported(model string) bool {
	switch strings.ToLower(strings.TrimSpace(model)) {
	case "", "whisper-1", "deepseek-asr", "deepseek/deepseek-asr":
		return true
	default:
		return false
	}
}

func responseFormatSupported(format string) bool {
	switch format {
	case "json", "text", "verbose_json", "srt", "vtt":
		return true
	default:
		return false
	}
}
