package cmd

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/gofiber/fiber/v3"
)

func TestInjectAdminPanelLink(t *testing.T) {
	prev := config.AppBasePath
	config.AppBasePath = "/api/v1"
	t.Cleanup(func() { config.AppBasePath = prev })

	input := []byte("<html><body><main>Dashboard</main></body></html>")
	got := string(injectAdminPanelLink(input))
	if !strings.Contains(got, `href="/api/v1/admin-panel/"`) {
		t.Fatalf("Admin Panel link missing or has wrong base path: %s", got)
	}
	if strings.Count(got, `id="gowa-admin-panel-link"`) != 1 {
		t.Fatalf("expected one injected link, got: %s", got)
	}
	if again := string(injectAdminPanelLink([]byte(got))); strings.Count(again, `id="gowa-admin-panel-link"`) != 1 {
		t.Fatalf("injection should be idempotent: %s", again)
	}
}

// TestAdminPanelServesWithoutRedirectLoop is a regression test for the
// ERR_TOO_MANY_REDIRECTS failure: the panel used to be served behind a
// redirect from "/admin-panel" to "/admin-panel/", and Fiber's non-strict
// routing matched "/admin-panel/" to that same redirect route, so the
// canonical URL redirected to itself forever. Every spelling of the panel
// URL must now serve the page directly with 200 and no Location header.
func TestAdminPanelServesWithoutRedirectLoop(t *testing.T) {
	prevCred := config.AppBasicAuthCredential
	prevBase := config.AppBasePath
	config.AppBasicAuthCredential = []string{"admin:secret"}
	config.AppBasePath = ""
	t.Cleanup(func() {
		config.AppBasicAuthCredential = prevCred
		config.AppBasePath = prevBase
	})

	app := fiber.New()
	registerAdminPanelRoute(app.Group(""))

	for _, p := range []string{"/admin-panel", "/admin-panel/", "/admin-panel/index.html"} {
		resp, err := app.Test(httptest.NewRequest("GET", p, nil))
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != fiber.StatusOK {
			t.Fatalf("GET %s: expected 200, got %d", p, resp.StatusCode)
		}
		if loc := resp.Header.Get("Location"); loc != "" {
			t.Fatalf("GET %s: unexpected redirect to %q", p, loc)
		}
		resp.Body.Close()
	}
}

// TestAdminPanelServesUnderBasePath checks the same direct serving when the
// panel is mounted under a configured APP_BASE_PATH group.
func TestAdminPanelServesUnderBasePath(t *testing.T) {
	prevCred := config.AppBasicAuthCredential
	prevBase := config.AppBasePath
	config.AppBasicAuthCredential = []string{"admin:secret"}
	config.AppBasePath = "/api/v1"
	t.Cleanup(func() {
		config.AppBasicAuthCredential = prevCred
		config.AppBasePath = prevBase
	})

	app := fiber.New()
	registerAdminPanelRoute(app.Group("/api/v1"))

	for _, p := range []string{"/api/v1/admin-panel", "/api/v1/admin-panel/"} {
		resp, err := app.Test(httptest.NewRequest("GET", p, nil))
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != fiber.StatusOK {
			t.Fatalf("GET %s: expected 200, got %d", p, resp.StatusCode)
		}
		if loc := resp.Header.Get("Location"); loc != "" {
			t.Fatalf("GET %s: unexpected redirect to %q", p, loc)
		}
		resp.Body.Close()
	}
}

func TestAdminPanelRequiresConfiguredBasicAuth(t *testing.T) {
	prev := config.AppBasicAuthCredential
	config.AppBasicAuthCredential = nil
	t.Cleanup(func() { config.AppBasicAuthCredential = prev })

	app := fiber.New()
	registerAdminPanelRoute(app.Group(""))
	resp, err := app.Test(httptest.NewRequest("GET", "/admin-panel/", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != fiber.StatusServiceUnavailable {
		t.Fatalf("expected panel to refuse access without auth config, got %d", resp.StatusCode)
	}
}
