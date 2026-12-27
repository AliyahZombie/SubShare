package upstream

import (
	"context"

	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/AliyahZombie/SubShare/internal/apierr"
	"github.com/AliyahZombie/SubShare/internal/modelname"
	"github.com/AliyahZombie/SubShare/internal/pricing"
	"github.com/AliyahZombie/SubShare/internal/provider"
	"github.com/AliyahZombie/SubShare/internal/telemetry"
)

const (
	maxModels            = 100
	catalogResponseLimit = 1 << 20
)

var ErrModelLimit = errors.New("model_limit_exceeded")
var ErrModels = errors.New("upstream_models_unavailable")

// DiscoverAvailableModels is read-only and bounded. Its private transport uses
// account egress, never environment proxy variables; raw responses aren't logged.
func DiscoverAvailableModels(ctx context.Context, c Credential, s Secret) ([]string, error) {
	f := NewFactory()
	defer f.Close()
	return discoverAvailableModels(ctx, f, c, s)
}

func discoverAvailableModels(ctx context.Context, f *Factory, c Credential, s Secret) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	adapter, err := provider.Resolve(c.Provider)
	if err != nil {
		return nil, err
	}
	client, err := f.Client(c, s)
	if err != nil {
		return nil, fmt.Errorf("%w: failed initializing account egress client for model discovery: %v", ErrModels, err)
	}
	for _, host := range []string{"daily-cloudcode-pa.googleapis.com", "cloudcode-pa.googleapis.com"} {
		target, err := adapter.ClassifyRoute("POST", "https://"+host+"/v1internal:fetchAvailableModels")
		if err != nil {
			continue
		}
		origin, err := f.Origin(target)
		if err != nil {
			continue
		}
		req, err := http.NewRequestWithContext(ctx, "POST", origin.String(), strings.NewReader(`{}`))
		if err != nil {
			continue
		}
		req.Header.Set("Authorization", "Bearer "+s.AccessToken)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept-Encoding", "identity")
		req.Header.Set("User-Agent", agyDiscoveryUserAgent(telemetry.CredentialProfile(c.ID)))
		resp, err := client.Do(req)
		if err != nil {
			kind, detail := apierr.ClassifyTransport(err, s.AccessToken, s.RefreshToken, s.ProxyURL)
			slog.Warn("credential_model_discovery_probe_failed", "credential_id", c.ID, "provider", c.Provider, "host", host, "reason", kind, "detail", detail)
			continue
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, catalogResponseLimit+1))
		resp.Body.Close()
		if readErr != nil {
			slog.Warn("credential_model_discovery_probe_failed", "credential_id", c.ID, "provider", c.Provider, "host", host, "status", resp.StatusCode, "reason", "read_error")
			continue
		}
		if len(raw) > catalogResponseLimit {
			slog.Warn("credential_model_discovery_probe_failed", "credential_id", c.ID, "provider", c.Provider, "host", host, "status", resp.StatusCode, "reason", "response_too_large")
			continue
		}
		if resp.StatusCode != 200 {
			slog.Warn("credential_model_discovery_probe_failed", "credential_id", c.ID, "provider", c.Provider, "host", host, "status", resp.StatusCode, "reason", "non_200_status")
			continue
		}
		names, err := adapter.ParseModels(raw)
		if err != nil {
			slog.Warn("credential_model_discovery_probe_failed", "credential_id", c.ID, "provider", c.Provider, "host", host, "status", resp.StatusCode, "reason", "parse_error", "detail", apierr.DetailFromSentinel(err, provider.ErrRoute))
			continue
		}
		if names, err = cleanModels(names); err != nil || len(names) > 0 {
			return names, err
		}
		slog.Warn("credential_model_discovery_probe_failed", "credential_id", c.ID, "provider", c.Provider, "host", host, "status", resp.StatusCode, "reason", "empty_valid_models")
	}
	return nil, fmt.Errorf("%w: fetchAvailableModels probe failed on both daily and standard CloudCode hosts for provider %q", ErrModels, c.Provider)
}

func cleanModels(names []string) ([]string, error) {
	out := []string{}
	for _, name := range names {
		name = strings.TrimSpace(name)
		if modelname.Valid(name) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) > maxModels {
		return nil, fmt.Errorf("%w: discovered or configured %d distinct valid models exceeds maximum of %d", ErrModelLimit, len(out), maxModels)
	}
	return out, nil
}

func (r *Repository) defaultModels(ctx context.Context, c Credential, secret Secret) ([]string, error) {
	prices := pricing.Repository{Store: r.Store}
	if r.DiscoverModels != nil {
		probe, cancel := context.WithTimeout(ctx, 5*time.Second)
		names, err := r.DiscoverModels(probe, c, secret)
		cancel()
		if errors.Is(err, ErrModelLimit) {
			return nil, err
		}
		if err == nil {
			if names, err = cleanModels(names); err != nil {
				return nil, err
			}
			if len(names) > 0 {
				resolve, err := prices.Resolver(ctx, false)
				if err != nil {
					return nil, err
				}
				priced := names[:0]
				for _, name := range names {
					_, err := resolve(name)
					if errors.Is(err, pricing.ErrPrice) {
						continue
					}
					if err != nil {
						return nil, err
					}
					priced = append(priced, name)
				}
				return priced, nil
			}
			slog.Warn("credential_model_discovery_empty", "credential_id", c.ID, "provider", c.Provider)
		} else {
			slog.Warn("credential_model_discovery_failed", "credential_id", c.ID, "provider", c.Provider, "error", apierr.DetailFromSentinel(err, ErrModels))
		}
	}
	names := []string{}
	if directory, err := prices.Directory(ctx, false); err == nil {
		for _, snap := range directory {
			names = append(names, snap.Mapping.Native)
		}
	}
	if catalog, err := prices.Latest(ctx); err == nil {
		resolve, err := prices.Resolver(ctx, false)
		if err != nil {
			return nil, err
		}
		for name := range catalog.Models {
			// Only known AGY manufacturer families (google/gemini-* and anthropic/claude-*); never unrelated reseller names.
			native := strings.TrimPrefix(strings.TrimPrefix(name, "google/"), "anthropic/")
			if native == name || modelname.Manufacturer(native) != name {
				continue
			}
			if _, err := resolve(native); err == nil {
				names = append(names, native)
			}
		}
	}
	names, err := cleanModels(names)
	// Empty fallback remains deny-all. Never manufacture a wildcard or a price.
	slog.Warn("credential model discovery unavailable; using configured priced models", "credential_id", c.ID, "model_count", len(names))
	return names, err
}

func (r *Repository) modelMatcher(ctx context.Context) (modelname.Matcher, error) {
	return modelname.LoadMatcher(ctx, r.Store.Query)
}
