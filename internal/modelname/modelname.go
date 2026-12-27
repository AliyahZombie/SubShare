// Package modelname defines the shared, conservative variant naming convention.
package modelname

import "strings"

// Valid accepts concrete native IDs, including provider-qualified names.
func Valid(name string) bool {
	if len(name) == 0 || len(name) > 256 {
		return false
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._@:/-", c)) {
			return false
		}
	}
	return true
}
func ValidRule(rule string) bool {
	return len(rule) <= 256 && Valid(strings.TrimSuffix(rule, "*"))
}

func (m Matcher) Allows(rules []string, native string) bool {
	if !Valid(native) {
		return false
	}
	for _, rule := range rules {
		if prefix, ok := strings.CutSuffix(rule, "*"); ok {
			if ValidRule(rule) && strings.HasPrefix(native, prefix) {
				return true
			}
		} else if m.Equal(rule, native) {
			return true
		}
	}
	return false
}

func variant(s string) bool {
	switch s {
	case "none", "minimal", "low", "medium", "high", "xhigh", "max", "thinking":
		return true
	}
	return false
}

// Base removes one known terminal effort/thinking suffix. Dates, versions,
// case differences and stacked suffixes are never repaired or guessed.
func Base(name string) string {
	i := strings.LastIndexByte(name, '-')
	if i < 1 || !variant(name[i+1:]) {
		return name
	}
	base := name[:i]
	if j := strings.LastIndexByte(base, '-'); j >= 0 && variant(base[j+1:]) {
		return name
	}
	return base
}

// Manufacturer only qualifies exact, known native naming families.
func Manufacturer(name string) string {
	switch {
	case strings.HasPrefix(name, "gemini-"):
		return "google/" + name
	case strings.HasPrefix(name, "claude-"):
		return "anthropic/" + name
	case strings.HasPrefix(name, "gpt-"):
		return "openai/" + name
	}
	return name
}

func Identity(name string) string { return Base(Manufacturer(name)) }

func Equal(a, b string) bool { return Identity(a) == Identity(b) }
