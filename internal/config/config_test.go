package config

import (
	"bytes"
	"errors"
	"flag"
	"strings"
	"testing"
)

func TestHelpHidesSecretAndListsEnv(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "super-secret-key")
	var out bytes.Buffer
	_, err := Load([]string{"--help"}, &out)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("err = %v, want flag.ErrHelp", err)
	}
	help := out.String()
	if strings.Contains(help, "super-secret-key") {
		t.Fatal("help output leaked the API key")
	}
	for _, env := range []string{
		"LISTEN_ADDR", "DEEPSEEK_API_KEY", "DEEPSEEK_BASE_URL", "PASSTHROUGH_AUTH",
		"PROXY_TOKENS", "PER_IP_RATE_LIMIT", "MAX_CONCURRENT", "MAX_UPLOAD_MB",
		"MAX_AUDIO_SECONDS", "SEGMENT_SECONDS", "FFMPEG_PATH", "FFPROBE_PATH",
		"UPSTREAM_TIMEOUT", "LOG_LEVEL", "TRUST_PROXY", "METRICS_ENABLED",
	} {
		if !strings.Contains(help, env) {
			t.Errorf("help output is missing %s", env)
		}
	}
}

func TestLoadPassthroughWithoutServerKey(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	t.Setenv("PASSTHROUGH_AUTH", "true")
	cfg, err := Load([]string{"--addr", "127.0.0.1:0"}, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.PassthroughAuth || cfg.DeepSeekAPIKey != "" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}

func TestLoadRequiresServerKeyByDefault(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	t.Setenv("PASSTHROUGH_AUTH", "false")
	_, err := Load(nil, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "DEEPSEEK_API_KEY") {
		t.Fatalf("err = %v, want missing key error", err)
	}
}

func TestLoadFlagsOverrideEnvAndTokens(t *testing.T) {
	t.Setenv("LISTEN_ADDR", "192.0.2.1:9")
	t.Setenv("PROXY_TOKENS", "env-one,env-two")
	cfg, err := Load([]string{
		"--addr", "127.0.0.1:1234",
		"--deepseek-api-key", "flag-key",
		"--proxy-tokens", "a, b,,c",
	}, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Listen != "127.0.0.1:1234" || cfg.DeepSeekAPIKey != "flag-key" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if len(cfg.ProxyTokens) != 3 || cfg.ProxyTokens[0] != "a" || cfg.ProxyTokens[2] != "c" {
		t.Fatalf("proxy tokens = %q", cfg.ProxyTokens)
	}
}

func TestLoadRejectsInvalidLimits(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "key")
	_, err := Load([]string{"--max-audio-seconds", "601"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "MAX_AUDIO_SECONDS") {
		t.Fatalf("err = %v, want MAX_AUDIO_SECONDS error", err)
	}
	_, err = Load([]string{"--segment-seconds", "121"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "SEGMENT_SECONDS") {
		t.Fatalf("err = %v, want SEGMENT_SECONDS error", err)
	}
}
