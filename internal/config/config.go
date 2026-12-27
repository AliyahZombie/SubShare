package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"time"
)

type Config struct {
	Driver, DSN, Listen, Currency, Origin string
	Registration, SecureCookies           bool
	QuotaInterval, QuotaJitter            time.Duration
}

func Load() (Config, error) {
	c := Config{Driver: env("SUBSHARE_DB_DRIVER", "sqlite"), DSN: env("SUBSHARE_DB_DSN", "subshare.db"), Listen: env("SUBSHARE_LISTEN", "127.0.0.1:8080"), Currency: env("SUBSHARE_CURRENCY", "CNY"), Origin: env("SUBSHARE_ORIGIN", "http://127.0.0.1:8080"), QuotaInterval: 10 * time.Minute}
	var err error
	if v, ok := os.LookupEnv("SUBSHARE_QUOTA_INTERVAL"); ok {
		c.QuotaInterval, err = time.ParseDuration(v)
		if err != nil {
			return c, fmt.Errorf("config SUBSHARE_QUOTA_INTERVAL=%q is not a valid Go duration: %w", v, err)
		}
		if c.QuotaInterval < time.Minute || c.QuotaInterval > 24*time.Hour {
			return c, fmt.Errorf("config SUBSHARE_QUOTA_INTERVAL=%s out of allowed range [1m, 24h]", c.QuotaInterval)
		}
	}
	if v, ok := os.LookupEnv("SUBSHARE_QUOTA_JITTER"); ok {
		c.QuotaJitter, err = time.ParseDuration(v)
		if err != nil {
			return c, fmt.Errorf("config SUBSHARE_QUOTA_JITTER=%q is not a valid Go duration: %w", v, err)
		}
		if c.QuotaJitter < 0 || c.QuotaJitter > time.Hour || c.QuotaJitter >= c.QuotaInterval {
			return c, fmt.Errorf("config SUBSHARE_QUOTA_JITTER=%s must be in [0, 1h] and less than SUBSHARE_QUOTA_INTERVAL=%s", c.QuotaJitter, c.QuotaInterval)
		}
	}
	regRaw := env("SUBSHARE_REGISTRATION", "false")
	c.Registration, err = strconv.ParseBool(regRaw)
	if err != nil {
		return c, fmt.Errorf("config SUBSHARE_REGISTRATION=%q must be a boolean (true/false): %w", regRaw, err)
	}
	cookieRaw := env("SUBSHARE_SECURE_COOKIES", "true")
	c.SecureCookies, err = strconv.ParseBool(cookieRaw)
	if err != nil {
		return c, fmt.Errorf("config SUBSHARE_SECURE_COOKIES=%q must be a boolean (true/false): %w", cookieRaw, err)
	}
	return c, c.Validate()
}
func (c Config) Validate() error {
	if c.Driver != "sqlite" && c.Driver != "postgres" {
		return fmt.Errorf("config SUBSHARE_DB_DRIVER=%q unsupported (expected sqlite or postgres)", c.Driver)
	}
	if c.DSN == "" {
		return fmt.Errorf("config SUBSHARE_DB_DSN must not be empty for driver %q", c.Driver)
	}
	if c.Currency != "CNY" && c.Currency != "USD" {
		return fmt.Errorf("config SUBSHARE_CURRENCY=%q unsupported (expected CNY or USD)", c.Currency)
	}
	if _, _, err := net.SplitHostPort(c.Listen); err != nil {
		return fmt.Errorf("config SUBSHARE_LISTEN=%q is not a valid host:port address: %w", c.Listen, err)
	}
	u, err := url.Parse(c.Origin)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
		return fmt.Errorf("config SUBSHARE_ORIGIN=%q must be a bare http(s) origin without path, query, fragment, or credentials", c.Origin)
	}
	if !c.SecureCookies && u.Scheme != "http" {
		return fmt.Errorf("config SUBSHARE_SECURE_COOKIES=false is only permitted with http:// loopback origin (got %q)", c.Origin)
	}
	if !c.SecureCookies {
		h := u.Hostname()
		if h != "localhost" && h != "127.0.0.1" && h != "::1" {
			return fmt.Errorf("config SUBSHARE_SECURE_COOKIES=false requires loopback host localhost/127.0.0.1/::1 (got %q)", h)
		}
	}
	return nil
}
func env(k, fallback string) string {
	if s, ok := os.LookupEnv(k); ok {
		return s
	}
	return fallback
}
