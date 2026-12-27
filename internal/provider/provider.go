// Package provider defines the shared upstream contract and AGY protocol adapter.
package provider

import (
	"context"
	"errors"
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/metering"
	"github.com/AliyahZombie/SubShare/internal/telemetry"
	"net/http"
)

var ErrUnsupportedProvider = errors.New("unsupported_provider")

type Route struct {
	Name, Host, Method, Path, Kind, Auth string
	Inference, ReadOnly                  bool
}
type ParsedRequest struct {
	Model           string
	Body            []byte
	MaxOutputTokens *int64
}
type Identity struct {
	Subject, AliasEmail, DisplayName string
	AllowedModels                    map[string]bool
}

// Adapter handles protocol data only. Credential selection and dispatch belong to the gateway.
type Adapter interface {
	ID() string
	Routes() []Route
	ClassifyRoute(method, raw string) (Target, error)
	ParseModels([]byte) ([]string, error)
	ParseRequest(context.Context, Route, *http.Request) (ParsedRequest, error)
	RewriteResponse(context.Context, *http.Response, Identity) error
	ReduceUsage(*metering.Reducer, []byte, bool) (metering.Progress, error)
	NormalizeTelemetry(Route, []byte, telemetry.Profile) ([]byte, telemetry.Summary, error)
}

func Resolve(id string) (Adapter, error) {
	switch id {
	case "agy":
		return &AGY{}, nil
	default:
		return nil, fmt.Errorf("%w: provider %q is not supported (supported: agy)", ErrUnsupportedProvider, id)
	}
}
