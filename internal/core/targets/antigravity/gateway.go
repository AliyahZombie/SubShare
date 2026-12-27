package antigravity

import (
	"github.com/AliyahZombie/SubShare/internal/core/targets"
	"github.com/AliyahZombie/SubShare/internal/native"
)

// The local marker has no authority at Google or SubShare. Only the
// authenticated loopback proxy can forward to the user's selected gateway.
var gatewayProfile = []byte(`{"auth_method":"consumer","id_token_email":"subshare@invalid","token":{"access_token":"subshare-local-placeholder","refresh_token":"subshare-local-placeholder","token_type":"Bearer","expiry":"2099-01-01T00:00:00Z","expires_in":2300000000}}`)

func (cli) Gateway() targets.GatewayPlan {
	return targets.GatewayPlan{Provider: ID, TokenRelative: native.TokenRelative, Profile: gatewayProfile,
		Environment: map[string]string{"AGY_CLI_FORCE_FILE_TOKEN_STORAGE": "true"}}
}
func (desktop) Gateway() targets.GatewayPlan {
	return targets.GatewayPlan{Provider: ID, TokenRelative: native.AppTokenRelative, Profile: gatewayProfile}
}
