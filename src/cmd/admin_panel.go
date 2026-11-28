package cmd

import (
	"embed"
	"fmt"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/gofiber/fiber/v3"
)

//go:embed adminpanel/index.html
var adminPanelFiles embed.FS

// registerAdminPanelRoute mounts the existing panel on the same origin as the
// API. It intentionally requires the project's existing APP_BASIC_AUTH setup;
// without credentials, the panel is not exposed even on a loopback listener.
func registerAdminPanelRoute(apiGroup fiber.Router) {
	requireAdminPanelAuth := func(c fiber.Ctx) error {
		if !basicAuthComplete(config.AppBasicAuthCredential) {
			return c.Status(fiber.StatusServiceUnavailable).SendString(
				"Admin Panel login is not configured. Set APP_BASIC_AUTH=username:strong-password and restart the service.",
			)
		}
		return c.Next()
	}

	servePanel := func(c fiber.Ctx) error {
		content, err := adminPanelFiles.ReadFile("adminpanel/index.html")
		if err != nil {
			return fiber.NewError(fiber.StatusInternalServerError, "Admin Panel asset unavailable")
		}
		basePath := strings.TrimRight(config.AppBasePath, "/")
		content = []byte(strings.ReplaceAll(string(content), "__GOWA_BASE_PATH__", basePath))
		c.Set(fiber.HeaderCacheControl, "no-store")
		c.Type("html", "utf-8")
		return c.Send(content)
	}
	// Serve the panel directly on every spelling of its URL. Do NOT add a
	// redirect from "/admin-panel" to "/admin-panel/": Fiber's default
	// (non-strict) routing treats trailing slashes as equivalent, so the
	// redirect route also matches "/admin-panel/" itself and answers it
	// with a redirect to the same URL — an infinite loop that browsers
	// report as ERR_TOO_MANY_REDIRECTS.
	apiGroup.Get("/admin-panel", requireAdminPanelAuth, servePanel)
	apiGroup.Get("/admin-panel/", requireAdminPanelAuth, servePanel)
	apiGroup.Get("/admin-panel/index.html", requireAdminPanelAuth, servePanel)
}

// injectAdminPanelLink adds a fixed corner link to the downloaded main UI
// without altering its existing navigation or application code.
func injectAdminPanelLink(content []byte) []byte {
	basePath := strings.TrimRight(config.AppBasePath, "/")
	panelURL := basePath + "/admin-panel/"
	if basePath == "" {
		panelURL = "/admin-panel/"
	}
	link := fmt.Sprintf(`<a id="gowa-admin-panel-link" href="%s" aria-label="Open Admin Panel">Admin Panel</a>
<style>#gowa-admin-panel-link{position:fixed;right:18px;bottom:18px;z-index:2147483000;display:inline-flex;align-items:center;justify-content:center;padding:11px 16px;border-radius:12px;background:#5b4bdb;color:#fff;font:600 14px/1.2 system-ui,-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;text-decoration:none;box-shadow:0 6px 22px #0003}#gowa-admin-panel-link:hover{background:#4939c4}#gowa-admin-panel-link:focus-visible{outline:3px solid #fbbf24;outline-offset:3px}</style>
<script>(function(){var a=document.getElementById("gowa-admin-panel-link");var d=new URLSearchParams(location.search).get("device_id");if(a&&d)a.href+="?device_id="+encodeURIComponent(d)})();</script>`, panelURL)

	lower := strings.ToLower(string(content))
	if strings.Contains(lower, `id="gowa-admin-panel-link"`) {
		return content
	}
	if idx := strings.LastIndex(lower, "</body>"); idx >= 0 {
		out := make([]byte, 0, len(content)+len(link))
		out = append(out, content[:idx]...)
		out = append(out, link...)
		out = append(out, content[idx:]...)
		return out
	}
	return append(content, []byte(link)...)
}
