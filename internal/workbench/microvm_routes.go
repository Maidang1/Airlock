package workbench

import (
	"strings"
)

// The MicroVM development image is minimal: it carries no cage-claude-desktop
// helper or the vault browser service, and its file-transfer surfaces are not
// wired to the browser yet. These routes always reached those components in
// the Lima Linux guest, so under MicroVM they would only fail with misleading
// maintenance errors. Claude account mutations are deliberately NOT blocked:
// the managed-account kit ships with the image, and older images are refused
// per request with an actionable message instead of a route-level 409.
func microVMUnsupportedRoute(method, path string) bool {
	if !strings.HasPrefix(path, "/api/") {
		return false
	}
	switch {
	case path == "/api/claude-desktop" || strings.HasPrefix(path, "/api/claude-desktop/"),
		path == "/api/vault/browser",
		path == "/api/browser/extensions/upload",
		strings.HasPrefix(path, "/api/browser/files/uploads/"),
		strings.HasPrefix(path, "/api/browser/files/downloads/"):
		return true
	}
	return false
}
