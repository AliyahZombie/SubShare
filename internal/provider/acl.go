package provider

import (
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/jsonsafe"
)

// Duplicate object keys are rejected before inspecting policy-bearing JSON so
// different upstream parsers cannot interpret a different model/resource/action.
func ValidateJSON(b []byte) error {
	if err := jsonsafe.Validate(b); err != nil {
		return fmt.Errorf("%w: strict JSON policy validation failed: %v", ErrRoute, err)
	}
	return nil
}
