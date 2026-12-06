package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cuso4d/openai-asr-gateway/internal/audio"
	"github.com/cuso4d/openai-asr-gateway/internal/openai"
	"github.com/cuso4d/openai-asr-gateway/internal/provider/deepseek"
)

func (s *Server) handleTranscriptions(w http.ResponseWriter, r *http.Request) {
	apiKey, ok := s.authenticate(w, r)
	if !ok {
		return
	}

	if allowed, retry := s.limiter.allow(clientIP(r, s.cfg.TrustProxy)); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		openai.WriteError(w, http.StatusTooManyRequests, openai.TypeRateLimit, openai.CodeRateLimitExceeded, "",
			fmt.Sprintf("Too many requests from this IP. Retry after %d seconds.", retry))
		return
	}

	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	default:
		w.Header().Set("Retry-After", "1")
		openai.WriteError(w, http.StatusTooManyRequests, openai.TypeRateLimit, openai.CodeConcurrencyLimit, "",
			"The gateway is busy with other transcriptions. Retry shortly.")
		return
	}
	s.metrics.addInflight(1)
	defer s.metrics.addInflight(-1)

	req, err := parseTranscriptionRequest(w, r, s.cfg.MaxUploadBytes)
	if err != nil {
		s.writeRequestError(w, err)
		return
	}

	if !modelSupported(req.Model) {
		openai.WriteError(w, http.StatusNotFound, openai.TypeInvalidRequest, openai.CodeModelNotFound, "model",
			fmt.Sprintf("The model '%s' does not exist or is not supported by this gateway.", req.Model))
		return
	}
	if req.Stream {
		openai.WriteError(w, http.StatusBadRequest, openai.TypeInvalidRequest, openai.CodeStreamNotSupported, "stream",
			"DeepSeek ASR only supports a single complete response; streaming (stream=true) is not supported.")
		return
	}
	if !responseFormatSupported(req.ResponseFormat) {
		openai.WriteError(w, http.StatusBadRequest, openai.TypeInvalidRequest, openai.CodeInvalidResponseFormat, "response_format",
			fmt.Sprintf("Unsupported response_format '%s'. Use json, text, verbose_json, srt, or vtt.", req.ResponseFormat))
		return
	}

	prepared, err := s.audio.Prepare(r.Context(), req.File)
	if err != nil {
		s.writeAudioError(w, err)
		return
	}

	result, err := s.transcribeSegments(r.Context(), apiKey, prepared)
	if err != nil {
		s.writeUpstreamError(w, err)
		return
	}

	s.metrics.recordTranscription(req.ResponseFormat, "success", prepared.Duration.Seconds())
	writeTranscriptionResponse(w, req.ResponseFormat, result.Text, result.Duration)
}

type transcriptionResult struct {
	Text     string
	Duration time.Duration
}

func (s *Server) transcribeSegments(ctx context.Context, apiKey string, prepared audio.Prepared) (transcriptionResult, error) {
	var texts []string
	var requestIDs []string
	var upstreamDuration time.Duration
	state := stateFrom(ctx)

	for _, segment := range prepared.Segments {
		res, err := s.client.Transcribe(ctx, apiKey, deepseek.Audio{
			Data:        segment.Data,
			Filename:    segment.Filename,
			ContentType: segment.ContentType,
		})
		if err != nil {
			s.metrics.recordUpstream(upstreamStatus(err))
			var ue *deepseek.UpstreamError
			if errors.As(err, &ue) && ue.RequestID != "" {
				requestIDs = append(requestIDs, ue.RequestID)
			}
			if state != nil {
				state.upstreamRequestID = strings.Join(requestIDs, ",")
			}
			return transcriptionResult{}, err
		}
		s.metrics.recordUpstream(http.StatusOK)
		if res.RequestID != "" {
			requestIDs = append(requestIDs, res.RequestID)
			if state != nil {
				state.upstreamRequestID = strings.Join(requestIDs, ",")
			}
		}
		texts = append(texts, res.Text)
		if res.DurationMS > 0 {
			upstreamDuration += time.Duration(res.DurationMS) * time.Millisecond
		}
	}

	duration := prepared.Duration
	if duration <= 0 {
		duration = upstreamDuration
	}
	return transcriptionResult{Text: joinTranscripts(texts), Duration: duration}, nil
}

func upstreamStatus(err error) int {
	var ue *deepseek.UpstreamError
	if errors.As(err, &ue) {
		return ue.StatusCode
	}
	return 0
}

func (s *Server) writeRequestError(w http.ResponseWriter, err error) {
	var ce *clientError
	if errors.As(err, &ce) {
		openai.WriteError(w, ce.status, ce.typ, ce.code, ce.param, ce.message)
		return
	}
	openai.WriteError(w, http.StatusInternalServerError, openai.TypeServer, openai.CodeInternal, "", "Internal server error.")
}

func (s *Server) writeAudioError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, context.Canceled):
		w.WriteHeader(499)
	case errors.Is(err, audio.ErrAudioTooLong):
		openai.WriteError(w, http.StatusRequestEntityTooLarge, openai.TypeInvalidRequest, openai.CodeAudioTooLong, "file", err.Error())
	case errors.Is(err, audio.ErrSegmentTooLarge):
		openai.WriteError(w, http.StatusRequestEntityTooLarge, openai.TypeInvalidRequest, openai.CodeAudioTooLarge, "file", err.Error())
	case errors.Is(err, audio.ErrUnsupportedFormat), errors.Is(err, audio.ErrFFmpegRequired):
		openai.WriteError(w, http.StatusUnsupportedMediaType, openai.TypeInvalidRequest, openai.CodeUnsupportedMedia, "file", err.Error())
	case errors.Is(err, audio.ErrEmptyAudio), errors.Is(err, audio.ErrInvalidAudio):
		openai.WriteError(w, http.StatusBadRequest, openai.TypeInvalidRequest, openai.CodeInvalidAudio, "file", err.Error())
	default:
		openai.WriteError(w, http.StatusInternalServerError, openai.TypeServer, openai.CodeInternal, "", "Unable to process the audio.")
	}
}

func (s *Server) writeUpstreamError(w http.ResponseWriter, err error) {
	var ue *deepseek.UpstreamError
	if errors.As(err, &ue) {
		message := ue.Message
		if message == "" {
			message = http.StatusText(ue.StatusCode)
		}
		switch ue.StatusCode {
		case http.StatusBadRequest:
			openai.WriteError(w, http.StatusBadRequest, openai.TypeInvalidRequest, openai.CodeInvalidAudio, "",
				"DeepSeek ASR rejected the audio: "+message)
		case http.StatusRequestEntityTooLarge:
			openai.WriteError(w, http.StatusRequestEntityTooLarge, openai.TypeInvalidRequest, openai.CodeAudioTooLarge, "",
				"DeepSeek ASR rejected the audio as too large: "+message)
		case http.StatusRequestTimeout:
			openai.WriteError(w, http.StatusGatewayTimeout, openai.TypeUpstream, openai.CodeUpstreamTimeout, "",
				fmt.Sprintf("DeepSeek ASR upstream returned HTTP %d: %s", ue.StatusCode, message))
		case http.StatusTooManyRequests:
			w.Header().Set("Retry-After", "1")
			openai.WriteError(w, http.StatusTooManyRequests, openai.TypeRateLimit, openai.CodeRateLimitExceeded, "",
				"DeepSeek ASR rate limit exceeded: "+message)
		case http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			code := openai.CodeUpstreamUnavailable
			if ue.StatusCode == http.StatusGatewayTimeout {
				code = openai.CodeUpstreamTimeout
			}
			openai.WriteError(w, http.StatusBadGateway, openai.TypeUpstream, code, "",
				fmt.Sprintf("DeepSeek ASR upstream returned HTTP %d: %s", ue.StatusCode, message))
		case http.StatusUnauthorized, http.StatusForbidden:
			if s.cfg.PassthroughAuth {
				openai.WriteError(w, ue.StatusCode, openai.TypeInvalidRequest, openai.CodeInvalidAPIKey, "",
					"DeepSeek ASR rejected the API key.")
			} else {
				openai.WriteError(w, http.StatusBadGateway, openai.TypeUpstream, openai.CodeUpstreamError, "",
					fmt.Sprintf("DeepSeek ASR upstream returned HTTP %d: %s", ue.StatusCode, message))
			}
		default:
			openai.WriteError(w, http.StatusBadGateway, openai.TypeUpstream, openai.CodeUpstreamError, "",
				fmt.Sprintf("DeepSeek ASR upstream returned HTTP %d: %s", ue.StatusCode, message))
		}
		return
	}

	if errors.Is(err, context.Canceled) {
		w.WriteHeader(499)
		return
	}
	if errors.Is(err, context.DeadlineExceeded) {
		openai.WriteError(w, http.StatusGatewayTimeout, openai.TypeUpstream, openai.CodeUpstreamTimeout, "",
			"DeepSeek ASR request timed out.")
		return
	}
	if errors.Is(err, deepseek.ErrInvalidResponse) {
		openai.WriteError(w, http.StatusBadGateway, openai.TypeUpstream, openai.CodeUpstreamError, "",
			"DeepSeek ASR returned an invalid response.")
		return
	}
	openai.WriteError(w, http.StatusBadGateway, openai.TypeUpstream, openai.CodeUpstreamUnavailable, "",
		"DeepSeek ASR is unreachable.")
}
