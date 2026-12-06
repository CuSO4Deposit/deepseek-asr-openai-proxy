package httpapi

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

type httpMetricKey struct {
	method string
	path   string
	status int
}

type transcriptionMetricKey struct {
	format string
	result string
}

type metrics struct {
	mu             sync.Mutex
	http           map[httpMetricKey]int64
	transcriptions map[transcriptionMetricKey]int64
	upstream       map[int]int64
	audioSeconds   float64
	inflight       atomic.Int64
}

func newMetrics() *metrics {
	return &metrics{
		http:           make(map[httpMetricKey]int64),
		transcriptions: make(map[transcriptionMetricKey]int64),
		upstream:       make(map[int]int64),
	}
}

func (m *metrics) recordHTTP(method, path string, status int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.http[httpMetricKey{method: method, path: path, status: status}]++
}

func (m *metrics) recordTranscription(format, result string, seconds float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.transcriptions[transcriptionMetricKey{format: format, result: result}]++
	if seconds > 0 {
		m.audioSeconds += seconds
	}
}

func (m *metrics) recordUpstream(status int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.upstream[status]++
}

func (m *metrics) addInflight(delta int64) {
	m.inflight.Add(delta)
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(s.metrics.render()))
}

func (m *metrics) render() string {
	m.mu.Lock()
	defer m.mu.Unlock()

	var b strings.Builder
	b.WriteString("# HELP asr_gateway_http_requests_total HTTP requests handled by the gateway.\n")
	b.WriteString("# TYPE asr_gateway_http_requests_total counter\n")
	httpKeys := make([]httpMetricKey, 0, len(m.http))
	for k := range m.http {
		httpKeys = append(httpKeys, k)
	}
	sort.Slice(httpKeys, func(i, j int) bool {
		if httpKeys[i].path != httpKeys[j].path {
			return httpKeys[i].path < httpKeys[j].path
		}
		if httpKeys[i].method != httpKeys[j].method {
			return httpKeys[i].method < httpKeys[j].method
		}
		return httpKeys[i].status < httpKeys[j].status
	})
	for _, k := range httpKeys {
		fmt.Fprintf(&b, "asr_gateway_http_requests_total{method=\"%s\",path=\"%s\",status=\"%s\"} %d\n",
			metricLabel(k.method), metricLabel(k.path), strconv.Itoa(k.status), m.http[k])
	}

	b.WriteString("# HELP asr_gateway_transcriptions_total Transcription requests by response format and result.\n")
	b.WriteString("# TYPE asr_gateway_transcriptions_total counter\n")
	tKeys := make([]transcriptionMetricKey, 0, len(m.transcriptions))
	for k := range m.transcriptions {
		tKeys = append(tKeys, k)
	}
	sort.Slice(tKeys, func(i, j int) bool {
		if tKeys[i].format != tKeys[j].format {
			return tKeys[i].format < tKeys[j].format
		}
		return tKeys[i].result < tKeys[j].result
	})
	for _, k := range tKeys {
		fmt.Fprintf(&b, "asr_gateway_transcriptions_total{format=\"%s\",result=\"%s\"} %d\n",
			metricLabel(k.format), metricLabel(k.result), m.transcriptions[k])
	}

	b.WriteString("# HELP asr_gateway_audio_seconds_total Audio seconds successfully transcribed.\n")
	b.WriteString("# TYPE asr_gateway_audio_seconds_total counter\n")
	fmt.Fprintf(&b, "asr_gateway_audio_seconds_total %s\n", strconv.FormatFloat(m.audioSeconds, 'f', 3, 64))

	b.WriteString("# HELP asr_gateway_upstream_requests_total DeepSeek ASR requests by upstream status (0 = transport error).\n")
	b.WriteString("# TYPE asr_gateway_upstream_requests_total counter\n")
	statuses := make([]int, 0, len(m.upstream))
	for status := range m.upstream {
		statuses = append(statuses, status)
	}
	sort.Ints(statuses)
	for _, status := range statuses {
		fmt.Fprintf(&b, "asr_gateway_upstream_requests_total{status=\"%s\"} %d\n", strconv.Itoa(status), m.upstream[status])
	}

	b.WriteString("# HELP asr_gateway_inflight_transcriptions In-flight transcription requests.\n")
	b.WriteString("# TYPE asr_gateway_inflight_transcriptions gauge\n")
	fmt.Fprintf(&b, "asr_gateway_inflight_transcriptions %d\n", m.inflight.Load())
	return b.String()
}

func metricMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodHead, http.MethodOptions:
		return method
	default:
		return "other"
	}
}

func metricPath(path string) string {
	switch path {
	case "/healthz", "/metrics", "/v1/models", "/v1/audio/transcriptions", "/v1/audio/translations":
		return path
	default:
		return "other"
	}
}

func metricLabel(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}
