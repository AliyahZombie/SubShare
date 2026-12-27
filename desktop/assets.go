// Package assets provides the embedded desktop application. The marker makes
// Go package discovery possible before generating bindings or building Vite.
package assets

import "embed"

//go:embed all:frontend/dist
var Frontend embed.FS

//go:embed icon.png
var Icon []byte
