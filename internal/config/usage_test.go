package config

import (
	"testing"
	"time"
)

// loadWorkerEnv sets the minimum env LoadWorker needs.
func loadWorkerEnv(t *testing.T, every, retention string) (Config, error) {
	t.Helper()
	t.Setenv("FORGE_DATABASE_URL", "postgres://forge:forge@127.0.0.1:5432/forge?sslmode=disable")
	t.Setenv("FORGE_REDIS_URL", "redis://127.0.0.1:6379/0")
	t.Setenv("FORGE_USAGE_SAMPLE_EVERY", every)
	t.Setenv("FORGE_USAGE_RETENTION", retention)
	return LoadWorker()
}

func TestUsageDefaultsAre30sAnd7Days(t *testing.T) {
	cfg, err := loadWorkerEnv(t, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UsageSampleEvery != 30*time.Second || cfg.UsageRetention != 7*24*time.Hour {
		t.Fatalf("every=%v retention=%v", cfg.UsageSampleEvery, cfg.UsageRetention)
	}
}

func TestUsageCanBeTurnedOff(t *testing.T) {
	cfg, err := loadWorkerEnv(t, "off", "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UsageSampleEvery != 0 {
		t.Fatalf("off must disable sampling, got %v", cfg.UsageSampleEvery)
	}
}

func TestUsageOverridesAndBounds(t *testing.T) {
	cfg, err := loadWorkerEnv(t, "1m", "72h")
	if err != nil || cfg.UsageSampleEvery != time.Minute || cfg.UsageRetention != 72*time.Hour {
		t.Fatalf("%+v %v", cfg, err)
	}
	for _, c := range [][2]string{
		{"5s", ""},      // below the 10s floor: docker stats is not free
		{"soon", ""},    // not a duration
		{"-30s", ""},    // negative
		{"", "30m"},     // retention under an hour
		{"", "10000h"},  // retention over 90 days
		{"", "forever"}, // not a duration
	} {
		if _, err := loadWorkerEnv(t, c[0], c[1]); err == nil {
			t.Errorf("every=%q retention=%q was accepted", c[0], c[1])
		}
	}
}
