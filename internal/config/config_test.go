package config

import (
	"testing"
	"time"
)

func TestLoadSessionTTLDefault(t *testing.T) {
	t.Setenv("DEBUG", "true")
	t.Setenv("SECRET_KEY", "test-secret")
	t.Setenv("SESSION_TTL", "")

	cfg := Load()
	if cfg.SessionTTL != DefaultSessionTTL {
		t.Fatalf("SessionTTL = %v, want %v", cfg.SessionTTL, DefaultSessionTTL)
	}
	if DefaultSessionTTL != 2160*time.Hour {
		t.Fatalf("DefaultSessionTTL = %v, want 2160h", DefaultSessionTTL)
	}
}

func TestLoadSessionTTLFromEnv(t *testing.T) {
	t.Setenv("DEBUG", "true")
	t.Setenv("SECRET_KEY", "test-secret")
	t.Setenv("SESSION_TTL", "720h")

	cfg := Load()
	if cfg.SessionTTL != 720*time.Hour {
		t.Fatalf("SessionTTL = %v, want 720h", cfg.SessionTTL)
	}
}

func TestLoadSessionTTLInvalidFallsBack(t *testing.T) {
	cases := []string{"not-a-duration", "0s", "-1h", "90d"}
	for _, value := range cases {
		t.Run(value, func(t *testing.T) {
			t.Setenv("DEBUG", "true")
			t.Setenv("SECRET_KEY", "test-secret")
			t.Setenv("SESSION_TTL", value)

			cfg := Load()
			if cfg.SessionTTL != DefaultSessionTTL {
				t.Fatalf("SESSION_TTL=%q gave %v, want fallback %v", value, cfg.SessionTTL, DefaultSessionTTL)
			}
		})
	}
}

func TestEnvDurationTrimsWhitespace(t *testing.T) {
	t.Setenv("SESSION_TTL", " 48h ")
	if got := envDuration("SESSION_TTL", DefaultSessionTTL); got != 48*time.Hour {
		t.Fatalf("envDuration = %v, want 48h", got)
	}
}
