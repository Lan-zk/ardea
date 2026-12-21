// Package assets holds embedded brand assets for Ardea Desktop.
package assets

import _ "embed"

// Icon is the full-bleed 1024x1024 application icon PNG referenced by viva.toml
// and decoded via iconpng for window/Dock/taskbar icons.
//
//go:embed icon.png
var Icon []byte
