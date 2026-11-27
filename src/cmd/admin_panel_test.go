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
