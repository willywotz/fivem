package main

import (
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
)

func TestWallPageServed(t *testing.T) {
	rec := httptest.NewRecorder()
	serveStaticHTML(rec, "static/wall.html")
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "View-only") || !strings.Contains(body, `id="wallGrid"`) {
		t.Fatalf("code=%d bodyLen=%d", rec.Code, len(body))
	}
}

func TestWallPageAutomation(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	out, err := exec.Command("node", "testdata/wall_page_test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("wall page test failed: %v\n%s", err, out)
	}
}
