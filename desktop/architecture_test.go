package assets_test

import (
	"os/exec"
	"strings"
	"testing"
)

// Check actual transitive production dependencies. Sharing code through a
// reference back to either adapter would defeat standalone distribution.
func TestStandaloneClients(t *testing.T) {
	const root = "github.com/AliyahZombie/SubShare/"
	const library = root + "internal/core"
	const cli = root + "internal/cli"
	const targets = library + "/targets"
	const provider = root + "internal/provider"
	const desktop = root + "internal/desktop"
	const broker = root + "internal/oauthbroker"
	const wails = "github.com/wailsapp/wails"
	const cobra = "github.com/spf13/cobra"
	for _, tt := range []struct {
		pkg                 string
		required, forbidden []string
	}{
		// The registry API must stay independent of concrete application
		// discovery, the server provider stack and account state.
		{"./internal/core/targets", []string{targets}, []string{root + "internal/native", provider, broker, cli, desktop}},
		{"./cmd/subshare", []string{library, cli, cobra}, []string{root + "internal/upstream", root + "internal/httpapi", broker, desktop, root + "desktop", wails}},
		{"./cmd/subshare-desktop", []string{library, desktop, root + "desktop", wails}, []string{root + "internal/upstream", root + "internal/httpapi", broker, cli, cobra, "charm.land"}},
		{"./internal/core/...", []string{library}, []string{root + "internal/upstream", root + "internal/httpapi", broker, desktop, cli, root + "desktop", wails, cobra, "charm.land"}},
	} {
		t.Run(tt.pkg, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "go", "list", "-deps", tt.pkg)
			cmd.Dir = ".."
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%v: %s", err, output)
			}
			if tt.pkg == "./internal/core/targets" {
				for _, dep := range strings.Fields(string(output)) {
					if dep == library || strings.HasPrefix(dep, targets+"/") {
						t.Errorf("application registry depends on %s", dep)
					}
				}
			}
			has := func(prefix string) bool {
				for _, dep := range strings.Fields(string(output)) {
					if dep == prefix || strings.HasPrefix(dep, prefix+"/") {
						return true
					}
				}
				return false
			}
			for _, pkg := range tt.required {
				if !has(pkg) {
					t.Errorf("%s does not include %s", tt.pkg, pkg)
				}
			}
			for _, pkg := range tt.forbidden {
				if has(pkg) {
					t.Errorf("%s unexpectedly depends on %s", tt.pkg, pkg)
				}
			}
		})
	}
}
