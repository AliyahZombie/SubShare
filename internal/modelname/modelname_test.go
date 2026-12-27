package modelname

import "testing"

func TestBase(t *testing.T) {
	for _, suffix := range []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "thinking"} {
		if got := Base("gemini-4-neon-" + suffix); got != "gemini-4-neon" {
			t.Fatal(got)
		}
	}
	for _, name := range []string{"gemini-4-neon", "claude-sonnet-4-20250514", "gemini-2.5-pro-preview-06-05", "gemini-4-neon-LOW", "gemini-4-neon-low-high", "gemini-4-neon-v2", "low"} {
		if Base(name) != name {
			t.Fatal("unexpected normalization", name)
		}
	}
	if !Equal("google/gemini-4-neon", "gemini-4-neon-low") || Equal("gemini-4-neon-low", "gemini-4-hydrogen-low") || Equal("anthropic/gemini-4-neon", "gemini-4-neon-low") {
		t.Fatal("model isolation")
	}
}
func TestWhitelist(t *testing.T) {
	for _, bad := range []string{"", "*", "x*y", "a**", "a *", "a[0]*"} {
		if ValidRule(bad) || Matcher(nil).Allows([]string{bad}, "xyz") {
			t.Fatal(bad)
		}
	}
	m := Matcher{"alias": "other"}
	for _, name := range []string{"gemini-4-neon-high", "gemini-4-neon-beta", "other", "exact-low"} {
		if !m.Allows([]string{"gemini-4-neon-*", "alias", "exact"}, name) {
			t.Fatal(name)
		}
	}
	for _, name := range []string{"Gemini-4-neon-high", "google/gemini-4-neon-high", "gemini-4-neon-*", "gemini-4-neon"} {
		if m.Allows([]string{"gemini-4-neon-*"}, name) {
			t.Fatal(name)
		}
	}
}
