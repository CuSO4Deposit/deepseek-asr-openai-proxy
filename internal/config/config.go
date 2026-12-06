package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Listen          string
	DeepSeekAPIKey  string
	DeepSeekBaseURL string
	PassthroughAuth bool
	ProxyTokens     []string
	PerIPRateLimit  int
	MaxConcurrent   int
	MaxUploadMB     int64
	MaxAudioSeconds int
	SegmentSeconds  int
	FfmpegPath      string
	FfprobePath     string
	UpstreamTimeout time.Duration
	LogLevel        string
	TrustProxy      bool
	MetricsEnabled  bool

	MaxUploadBytes  int64
	MaxAudio        time.Duration
	SegmentDuration time.Duration
}

func Load(args []string, out io.Writer) (Config, error) {
	var cfg Config

	listen, err := envString("LISTEN_ADDR", "127.0.0.1:8080")
	if err != nil {
		return cfg, err
	}
	baseURL, err := envString("DEEPSEEK_BASE_URL", "https://api.deepseek.com")
	if err != nil {
		return cfg, err
	}
	passthrough, err := envBool("PASSTHROUGH_AUTH", false)
	if err != nil {
		return cfg, err
	}
	perIP, err := envInt("PER_IP_RATE_LIMIT", 30)
	if err != nil {
		return cfg, err
	}
	maxConcurrent, err := envInt("MAX_CONCURRENT", 8)
	if err != nil {
		return cfg, err
	}
	maxUpload, err := envInt64("MAX_UPLOAD_MB", 64)
	if err != nil {
		return cfg, err
	}
	maxAudio, err := envInt("MAX_AUDIO_SECONDS", 600)
	if err != nil {
		return cfg, err
	}
	segment, err := envInt("SEGMENT_SECONDS", 110)
	if err != nil {
		return cfg, err
	}
	ffmpeg, err := envPath("FFMPEG_PATH", "ffmpeg")
	if err != nil {
		return cfg, err
	}
	ffprobe, err := envPath("FFPROBE_PATH", "ffprobe")
	if err != nil {
		return cfg, err
	}
	timeout, err := envDuration("UPSTREAM_TIMEOUT", 12*time.Minute)
	if err != nil {
		return cfg, err
	}
	logLevel, err := envString("LOG_LEVEL", "info")
	if err != nil {
		return cfg, err
	}
	trustProxy, err := envBool("TRUST_PROXY", false)
	if err != nil {
		return cfg, err
	}
	metricsEnabled, err := envBool("METRICS_ENABLED", true)
	if err != nil {
		return cfg, err
	}

	fs := flag.NewFlagSet("gateway", flag.ContinueOnError)
	fs.SetOutput(out)
	fs.Usage = func() {
		fmt.Fprintln(out, "OpenAI-compatible ASR gateway for DeepSeek ASR.")
		fmt.Fprintln(out, "Every flag can also be set through the environment variable shown in parentheses.")
		fmt.Fprintln(out)
		fmt.Fprintln(out, "Options:")
		fs.PrintDefaults()
	}

	var apiKey, proxyTokens string
	fs.StringVar(&cfg.Listen, "addr", listen, "listen address (env LISTEN_ADDR)")
	fs.StringVar(&cfg.DeepSeekBaseURL, "deepseek-base-url", baseURL, "DeepSeek API base URL (env DEEPSEEK_BASE_URL)")
	fs.StringVar(&apiKey, "deepseek-api-key", "", "DeepSeek API key; required unless passthrough auth is on (env DEEPSEEK_API_KEY)")
	fs.BoolVar(&cfg.PassthroughAuth, "passthrough-auth", passthrough, "forward the client's Bearer token to DeepSeek instead of using the server key (env PASSTHROUGH_AUTH)")
	fs.StringVar(&proxyTokens, "proxy-tokens", "", "comma-separated client token allowlist (env PROXY_TOKENS)")
	fs.IntVar(&cfg.PerIPRateLimit, "per-ip-rate-limit", perIP, "requests per minute per IP; 0 disables (env PER_IP_RATE_LIMIT)")
	fs.IntVar(&cfg.MaxConcurrent, "max-concurrent", maxConcurrent, "maximum concurrent transcription requests (env MAX_CONCURRENT)")
	fs.Int64Var(&cfg.MaxUploadMB, "max-upload-mb", maxUpload, "maximum request body size in MiB (env MAX_UPLOAD_MB)")
	fs.IntVar(&cfg.MaxAudioSeconds, "max-audio-seconds", maxAudio, "maximum audio duration in seconds, at most 600 (env MAX_AUDIO_SECONDS)")
	fs.IntVar(&cfg.SegmentSeconds, "segment-seconds", segment, "upstream segment length in seconds, at most 120 (env SEGMENT_SECONDS)")
	fs.StringVar(&cfg.FfmpegPath, "ffmpeg", ffmpeg, "ffmpeg executable path; empty disables transcoding (env FFMPEG_PATH)")
	fs.StringVar(&cfg.FfprobePath, "ffprobe", ffprobe, "ffprobe executable path; empty disables probing (env FFPROBE_PATH)")
	fs.DurationVar(&cfg.UpstreamTimeout, "upstream-timeout", timeout, "whole upstream request timeout (env UPSTREAM_TIMEOUT)")
	fs.StringVar(&cfg.LogLevel, "log-level", logLevel, "log level: debug, info, warn, or error (env LOG_LEVEL)")
	fs.BoolVar(&cfg.TrustProxy, "trust-proxy", trustProxy, "trust X-Forwarded-For / X-Real-IP for client IPs (env TRUST_PROXY)")
	fs.BoolVar(&cfg.MetricsEnabled, "metrics-enabled", metricsEnabled, "expose Prometheus metrics at /metrics (env METRICS_ENABLED)")

	if err := fs.Parse(args); err != nil {
		return cfg, err
	}

	visited := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })
	if !visited["deepseek-api-key"] {
		apiKey = os.Getenv("DEEPSEEK_API_KEY")
	}
	if !visited["proxy-tokens"] {
		proxyTokens = os.Getenv("PROXY_TOKENS")
	}
	cfg.Listen = strings.TrimSpace(cfg.Listen)
	cfg.DeepSeekAPIKey = strings.TrimSpace(apiKey)
	cfg.DeepSeekBaseURL = strings.TrimSpace(cfg.DeepSeekBaseURL)
	cfg.FfmpegPath = strings.TrimSpace(cfg.FfmpegPath)
	cfg.FfprobePath = strings.TrimSpace(cfg.FfprobePath)
	cfg.LogLevel = strings.TrimSpace(cfg.LogLevel)
	cfg.ProxyTokens = splitTokens(proxyTokens)
	cfg.MaxUploadBytes = cfg.MaxUploadMB << 20
	cfg.MaxAudio = time.Duration(cfg.MaxAudioSeconds) * time.Second
	cfg.SegmentDuration = time.Duration(cfg.SegmentSeconds) * time.Second

	if err := cfg.validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func (c *Config) validate() error {
	if strings.TrimSpace(c.Listen) == "" {
		return errors.New("listen address must not be empty")
	}
	u, err := url.Parse(c.DeepSeekBaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("DEEPSEEK_BASE_URL must be an http(s) URL, got %q", c.DeepSeekBaseURL)
	}
	if !c.PassthroughAuth && c.DeepSeekAPIKey == "" {
		return errors.New("DEEPSEEK_API_KEY is required unless PASSTHROUGH_AUTH=true")
	}
	if c.PerIPRateLimit < 0 {
		return errors.New("PER_IP_RATE_LIMIT must be >= 0")
	}
	if c.MaxConcurrent <= 0 {
		return errors.New("MAX_CONCURRENT must be > 0")
	}
	if c.MaxUploadMB <= 0 {
		return errors.New("MAX_UPLOAD_MB must be > 0")
	}
	if c.MaxAudioSeconds <= 0 || c.MaxAudioSeconds > 600 {
		return errors.New("MAX_AUDIO_SECONDS must be between 1 and 600")
	}
	if c.SegmentSeconds <= 0 || c.SegmentSeconds > 120 {
		return errors.New("SEGMENT_SECONDS must be between 1 and 120")
	}
	if c.SegmentDuration > c.MaxAudio {
		return errors.New("SEGMENT_SECONDS must not exceed MAX_AUDIO_SECONDS")
	}
	if c.UpstreamTimeout <= 0 {
		return errors.New("UPSTREAM_TIMEOUT must be > 0")
	}
	switch strings.ToLower(strings.TrimSpace(c.LogLevel)) {
	case "debug", "info", "warn", "warning", "error":
	default:
		return fmt.Errorf("LOG_LEVEL must be debug, info, warn, or error, got %q", c.LogLevel)
	}
	return nil
}

func splitTokens(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func envPath(key, def string) (string, error) {
	if v, ok := os.LookupEnv(key); ok {
		return strings.TrimSpace(v), nil
	}
	return def, nil
}

func envString(key, def string) (string, error) {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		return v, nil
	}
	return def, nil
}

func envBool(key string, def bool) (bool, error) {
	v, ok := os.LookupEnv(key)
	if !ok || strings.TrimSpace(v) == "" {
		return def, nil
	}
	parsed, err := strconv.ParseBool(strings.TrimSpace(v))
	if err != nil {
		return false, fmt.Errorf("%s must be true or false: %w", key, err)
	}
	return parsed, nil
}

func envInt(key string, def int) (int, error) {
	v, ok := os.LookupEnv(key)
	if !ok || strings.TrimSpace(v) == "" {
		return def, nil
	}
	parsed, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer: %w", key, err)
	}
	return parsed, nil
}

func envInt64(key string, def int64) (int64, error) {
	v, ok := os.LookupEnv(key)
	if !ok || strings.TrimSpace(v) == "" {
		return def, nil
	}
	parsed, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer: %w", key, err)
	}
	return parsed, nil
}

func envDuration(key string, def time.Duration) (time.Duration, error) {
	v, ok := os.LookupEnv(key)
	if !ok || strings.TrimSpace(v) == "" {
		return def, nil
	}
	parsed, err := time.ParseDuration(strings.TrimSpace(v))
	if err != nil {
		return 0, fmt.Errorf("%s must be a duration such as 5m: %w", key, err)
	}
	return parsed, nil
}
