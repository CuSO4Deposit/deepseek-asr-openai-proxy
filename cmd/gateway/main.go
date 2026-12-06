package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/cuso4d/openai-asr-gateway/internal/audio"
	"github.com/cuso4d/openai-asr-gateway/internal/config"
	"github.com/cuso4d/openai-asr-gateway/internal/httpapi"
	"github.com/cuso4d/openai-asr-gateway/internal/provider/deepseek"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(os.Args[1:], os.Stdout)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}

	var level slog.Level
	switch strings.ToLower(cfg.LogLevel) {
	case "debug":
		level = slog.LevelDebug
	case "warn", "warning":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}))

	processor := audio.NewProcessor(audio.Config{
		FfmpegPath:       cfg.FfmpegPath,
		FfprobePath:      cfg.FfprobePath,
		MaxAudioDuration: cfg.MaxAudio,
		SegmentDuration:  cfg.SegmentDuration,
	})
	client := deepseek.NewClient(deepseek.Config{
		BaseURL:    cfg.DeepSeekBaseURL,
		HTTPClient: &http.Client{Timeout: cfg.UpstreamTimeout},
	})
	handler := httpapi.New(httpapi.Config{
		DeepSeekAPIKey:  cfg.DeepSeekAPIKey,
		PassthroughAuth: cfg.PassthroughAuth,
		ProxyTokens:     cfg.ProxyTokens,
		PerIPRateLimit:  cfg.PerIPRateLimit,
		MaxConcurrent:   cfg.MaxConcurrent,
		MaxUploadBytes:  cfg.MaxUploadBytes,
		TrustProxy:      cfg.TrustProxy,
		MetricsEnabled:  cfg.MetricsEnabled,
	}, client, processor, logger)

	server := &http.Server{
		Addr:              cfg.Listen,
		Handler:           handler,
		ReadHeaderTimeout: 15 * time.Second,
		ReadTimeout:       12 * time.Minute,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 20,
	}

	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}

	upstream := client.Endpoint()
	if u, err := url.Parse(upstream); err == nil && u.User != nil {
		u.User = nil
		upstream = u.String()
	}

	logger.Info("gateway started",
		"addr", ln.Addr().String(),
		"upstream", upstream,
		"passthrough_auth", cfg.PassthroughAuth,
		"proxy_tokens", len(cfg.ProxyTokens),
		"ffmpeg", processor.FFmpegAvailable(),
		"ffprobe", processor.FFprobeAvailable(),
		"per_ip_rate_limit", cfg.PerIPRateLimit,
		"max_concurrent", cfg.MaxConcurrent,
	)

	errCh := make(chan error, 1)
	go func() {
		if err := server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	select {
	case err := <-errCh:
		return fmt.Errorf("serve: %w", err)
	case sig := <-sigCh:
		logger.Info("shutting down", "signal", sig.String())
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	return nil
}
