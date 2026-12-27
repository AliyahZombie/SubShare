package targets

// GatewayExecutable opts an executable into a provider protocol. Local-only
// applications do not inherit another application's credentials or routing.
type GatewayExecutable interface {
	Gateway() GatewayPlan
}

type GatewayPlan struct {
	Provider      string
	TokenRelative string
	Profile       []byte
	Environment   map[string]string
}

func (t *Target) Gateway(kind string) (GatewayPlan, bool) {
	exe, err := t.executable(kind)
	if err != nil {
		return GatewayPlan{}, false
	}
	gateway, ok := exe.(GatewayExecutable)
	if !ok {
		return GatewayPlan{}, false
	}
	return gateway.Gateway(), true
}
