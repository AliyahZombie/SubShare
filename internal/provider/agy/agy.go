// Package agy exposes the AGY adapter without a provider registration cycle.
package agy

import "github.com/AliyahZombie/SubShare/internal/provider"

type Adapter = provider.AGY

var CanonicalTarget = provider.CanonicalTarget
