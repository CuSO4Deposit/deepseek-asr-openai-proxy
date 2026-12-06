package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/cuso4d/openai-asr-gateway/internal/audio"
	"github.com/cuso4d/openai-asr-gateway/internal/openai"
	"github.com/cuso4d/openai-asr-gateway/internal/provider/deepseek"
)

type Config struct {
	DeepSeekAPIKey  string
	PassthroughAuth bool
	ProxyTokens     []string
	PerIPRateLimit  int
	MaxConcurrent   int
	MaxUploadBytes  int64
	TrustProxy      bool
	MetricsEnabled  bool
}

type Server struct {
	cfg     Config
	client  *deepseek.Client
	audio   *audio.Processor
	log     *slog.Logger
	mux     *http.ServeMux
	limiter *ipRateLimiter
	sem     chan struct{}
	metrics *metrics
}

func New(cfg Config, client *deepseek.Client, processor *audio.Processor, log *slog.Logger) *Server {
	if cfg.MaxUploadBytes <= 0 {
		cfg.MaxUploadBytes = 64 << 20
	}
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = 8
	}
	cfg.ProxyTokens = cleanTokens(cfg.ProxyTokens)
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	s := &Server{
		cfg:     cfg,
		client:  client,
		audio:   processor,
		log:     log,
		mux:     http.NewServeMux(),
		limiter: newIPRateLimiter(cfg.PerIPRateLimit),
		sem:     make(chan struct{}, cfg.MaxConcurrent),
		metrics: newMetrics(),
	}
	s.routes()
	return s
}

func cleanTokens(tokens []string) []string {
	out := make([]string, 0, len(tokens))
	for _, t := range tokens {
		t = strings.TrimSpace(t)
		if t != "" {
			out = append(out, t)
		}
	}
	return out
}

func (s *Server) routes() {
	s.mux.HandleFunc("POST /v1/audio/transcriptions", s.handleTranscriptions)
	s.mux.HandleFunc("POST /v1/audio/translations", s.handleTranslations)
	s.mux.HandleFunc("GET /v1/models", s.handleModels)
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	if s.cfg.MetricsEnabled {
		s.mux.HandleFunc("GET /metrics", s.handleMetrics)
		s.mux.HandleFunc("/metrics", s.handleMethodNotAllowed)
	}

	s.mux.HandleFunc("/v1/audio/transcriptions", s.handleMethodNotAllowed)
	s.mux.HandleFunc("/v1/audio/translations", s.handleMethodNotAllowed)
	s.mux.HandleFunc("/v1/models", s.handleMethodNotAllowed)
	s.mux.HandleFunc("/healthz", s.handleMethodNotAllowed)
	s.mux.HandleFunc("/", s.handleNotFound)
}

type requestStateKey struct{}

type requestState struct {
	upstreamRequestID string
}

func stateFrom(ctx context.Context) *requestState {
	state, _ := ctx.Value(requestStateKey{}).(*requestState)
	return state
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if cleaned := cleanURLPath(r.URL.Path); cleaned != r.URL.Path {
		r.URL.Path = cleaned
	}
	s.setCORS(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	state := &requestState{}
	r = r.WithContext(context.WithValue(r.Context(), requestStateKey{}, state))
	rw := &statusWriter{ResponseWriter: w}
	start := time.Now()

	defer func() {
		if rec := recover(); rec != nil {
			if !rw.wroteHeader {
				openai.WriteError(rw, http.StatusInternalServerError, openai.TypeServer, openai.CodeInternal, "", "Internal server error.")
			}
		}
		status := rw.Status()
		attrs := []any{
			"method", r.Method,
			"path", r.URL.Path,
			"status", status,
			"duration_ms", time.Since(start).Milliseconds(),
		}
		if state.upstreamRequestID != "" {
			attrs = append(attrs, "upstream_request_id", state.upstreamRequestID)
		}
		s.log.Info("request", attrs...)
		s.metrics.recordHTTP(metricMethod(r.Method), metricPath(r.URL.Path), status)
	}()

	s.mux.ServeHTTP(rw, r)
}

func (s *Server) setCORS(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Accept, Origin, X-Requested-With")
	h.Set("Access-Control-Expose-Headers", "Retry-After")
	h.Set("Access-Control-Max-Age", "86400")
}

type statusWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *statusWriter) WriteHeader(code int) {
	if w.wroteHeader {
		return
	}
	w.status = code
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Status() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, "ok")
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authenticate(w, r); !ok {
		return
	}
	openai.WriteJSON(w, http.StatusOK, openai.ModelList{
		Data: []openai.Model{{ID: "deepseek-asr", Object: "model"}},
	})
}

func (s *Server) handleTranslations(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authenticate(w, r); !ok {
		return
	}
	openai.WriteError(w, http.StatusNotImplemented, openai.TypeInvalidRequest, openai.CodeTranslationsNotSupported, "",
		"DeepSeek ASR does not support translation. Use /v1/audio/transcriptions instead.")
}

func (s *Server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	openai.WriteError(w, http.StatusNotFound, openai.TypeInvalidRequest, "not_found", "", "Not found.")
}

func (s *Server) handleMethodNotAllowed(w http.ResponseWriter, r *http.Request) {
	openai.WriteError(w, http.StatusMethodNotAllowed, openai.TypeInvalidRequest, "method_not_allowed", "", "Method not allowed.")
}

func clientIP(r *http.Request, trustProxy bool) string {
	if trustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			if first, _, ok := strings.Cut(xff, ","); ok {
				return strings.TrimSpace(first)
			}
			return strings.TrimSpace(xff)
		}
		if ip := strings.TrimSpace(r.Header.Get("X-Real-IP")); ip != "" {
			return ip
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func cleanURLPath(p string) string {
	if p == "" {
		return "/"
	}
	cleaned := path.Clean(p)
	if !strings.HasPrefix(cleaned, "/") {
		cleaned = "/" + cleaned
	}
	return cleaned
}
