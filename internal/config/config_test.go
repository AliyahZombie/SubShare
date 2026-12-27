package config

import (
	"testing"
	"time"
)

func TestValidation(t *testing.T) {
	c := Config{Driver: "sqlite", DSN: "x", Currency: "CNY", Listen: "127.0.0.1:8080", Origin: "http://127.0.0.1:8080"}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	c.Currency = "EUR"
	if c.Validate() == nil {
		t.Fatal("accepted unsupported currency")
	}
	c.Currency = "CNY"
	c.Driver = "secret-dsn"
	if c.Validate() == nil {
		t.Fatal("accepted invalid driver")
	}
}
func TestQuotaScheduleConfig(t *testing.T) {
	t.Setenv("SUBSHARE_QUOTA_INTERVAL", "17m")
	t.Setenv("SUBSHARE_QUOTA_JITTER", "2m")
	c, e := Load()
	if e != nil || c.QuotaInterval != 17*time.Minute || c.QuotaJitter != 2*time.Minute {
		t.Fatal(c, e)
	}
	t.Setenv("SUBSHARE_QUOTA_INTERVAL", "30s")
	if _, e = Load(); e == nil {
		t.Fatal("accepted too frequent quota polling")
	}
	t.Setenv("SUBSHARE_QUOTA_INTERVAL", "10m")
	t.Setenv("SUBSHARE_QUOTA_JITTER", "10m")
	if _, e = Load(); e == nil {
		t.Fatal("accepted jitter covering interval")
	}
}
