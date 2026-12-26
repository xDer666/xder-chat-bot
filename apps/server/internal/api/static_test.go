package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStaticFrontendServesFilesFallbackAndTraversalProtection(t *testing.T) {
	base := t.TempDir()
	webRoot := filepath.Join(base, "web")
	if err := os.MkdirAll(filepath.Join(webRoot, "assets"), 0o755); err != nil {
		t.Fatalf("create assets dir: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(webRoot, "docs"), 0o755); err != nil {
		t.Fatalf("create docs dir: %v", err)
	}
	indexHTML := "<!doctype html><div id=\"root\">INDEX</div>"
	assetJS := "console.log('asset');"
	if err := os.WriteFile(filepath.Join(webRoot, "index.html"), []byte(indexHTML), 0o644); err != nil {
		t.Fatalf("write index: %v", err)
	}
	if err := os.WriteFile(filepath.Join(webRoot, "assets", "app.js"), []byte(assetJS), 0o644); err != nil {
		t.Fatalf("write asset: %v", err)
	}
	if err := os.WriteFile(filepath.Join(base, "secret.txt"), []byte("TOP SECRET"), 0o644); err != nil {
		t.Fatalf("write secret: %v", err)
	}
	a := startTestApp(t, t.TempDir(), func(options *Options) {
		options.WebRoot = webRoot
	})
	webRequest := func(method, path, accept string) *http.Response {
		header := make(http.Header)
		if accept != "" {
			header.Set("Accept", accept)
		}
		return a.do(t, method, path, nil, header, "")
	}

	root := webRequest(http.MethodGet, "/", "text/html")
	if root.StatusCode != http.StatusOK {
		body := readTestBody(t, root)
		t.Fatalf("root status = %d, body = %s", root.StatusCode, body)
	}
	if got := root.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("root Cache-Control = %q, want no-store", got)
	}
	if got := root.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("root X-Content-Type-Options = %q", got)
	}
	if got := root.Header.Get("X-Frame-Options"); got != "DENY" {
		t.Fatalf("root X-Frame-Options = %q", got)
	}
	if !strings.Contains(root.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("root Content-Type = %q", root.Header.Get("Content-Type"))
	}
	if body := string(readTestBody(t, root)); !strings.Contains(body, "INDEX") {
		t.Fatalf("root body = %q", body)
	}

	asset := webRequest(http.MethodGet, "/assets/app.js", "*/*")
	if asset.StatusCode != http.StatusOK {
		body := readTestBody(t, asset)
		t.Fatalf("asset status = %d, body = %s", asset.StatusCode, body)
	}
	if body := string(readTestBody(t, asset)); body != assetJS {
		t.Fatalf("asset body = %q, want %q", body, assetJS)
	}

	fallback := webRequest(http.MethodGet, "/sessions/anything", "text/html,application/xhtml+xml")
	if fallback.StatusCode != http.StatusOK {
		body := readTestBody(t, fallback)
		t.Fatalf("SPA fallback status = %d, body = %s", fallback.StatusCode, body)
	}
	if got := fallback.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("SPA fallback Cache-Control = %q, want no-store", got)
	}
	if body := string(readTestBody(t, fallback)); !strings.Contains(body, "INDEX") {
		t.Fatalf("SPA fallback body = %q", body)
	}

	missingAsset := webRequest(http.MethodGet, "/assets/missing.js", "text/html")
	if missingAsset.StatusCode != http.StatusNotFound {
		_ = missingAsset.Body.Close()
		t.Fatalf("missing asset status = %d, want 404", missingAsset.StatusCode)
	}
	if message := errorMessage(t, missingAsset); message != "Not found" {
		t.Fatalf("missing asset error = %q", message)
	}
	assetDirectory := webRequest(http.MethodGet, "/assets/", "text/html")
	if assetDirectory.StatusCode != http.StatusNotFound {
		_ = assetDirectory.Body.Close()
		t.Fatalf("assets directory status = %d, want 404", assetDirectory.StatusCode)
	}
	_ = assetDirectory.Body.Close()
	missingPlain := webRequest(http.MethodGet, "/missing.txt", "application/json")
	if missingPlain.StatusCode != http.StatusNotFound {
		_ = missingPlain.Body.Close()
		t.Fatalf("missing plain file status = %d, want 404", missingPlain.StatusCode)
	}
	_ = missingPlain.Body.Close()
	existingDirectory := webRequest(http.MethodGet, "/docs", "application/json")
	if existingDirectory.StatusCode != http.StatusNotFound {
		_ = existingDirectory.Body.Close()
		t.Fatalf("directory without HTML accept status = %d, want 404", existingDirectory.StatusCode)
	}
	_ = existingDirectory.Body.Close()

	apiMissing := webRequest(http.MethodGet, "/api/v1/does-not-exist", "text/html")
	if apiMissing.StatusCode != http.StatusNotFound {
		_ = apiMissing.Body.Close()
		t.Fatalf("unknown API status = %d, want 404", apiMissing.StatusCode)
	}
	if message := errorMessage(t, apiMissing); message != "Not found" {
		t.Fatalf("unknown API error = %q", message)
	}
	apiRoot := webRequest(http.MethodGet, "/api/v1", "text/html")
	if apiRoot.StatusCode != http.StatusNotFound {
		_ = apiRoot.Body.Close()
		t.Fatalf("API prefix status = %d, want 404", apiRoot.StatusCode)
	}
	if message := errorMessage(t, apiRoot); message != "Not found" {
		t.Fatalf("API prefix error = %q", message)
	}

	for _, path := range []string{"/assets/..%2f..%2fsecret.txt", "/..%2fsecret.txt", "/assets/%2e%2e/%2e%2e/secret.txt"} {
		response := webRequest(http.MethodGet, path, "application/json")
		body := string(readTestBody(t, response))
		if response.StatusCode != http.StatusNotFound {
			t.Fatalf("traversal %q status = %d, body = %q, want 404", path, response.StatusCode, body)
		}
		if strings.Contains(body, "TOP SECRET") {
			t.Fatalf("traversal %q leaked a file outside WebRoot", path)
		}
	}

	emptyRoot := startTestApp(t, t.TempDir(), func(options *Options) {
		options.WebRoot = t.TempDir()
	})
	noIndex := emptyRoot.do(t, http.MethodGet, "/", nil, http.Header{"Accept": []string{"text/html"}}, "")
	if noIndex.StatusCode != http.StatusNotFound {
		_ = noIndex.Body.Close()
		t.Fatalf("WebRoot without index status = %d, want 404", noIndex.StatusCode)
	}
	if message := errorMessage(t, noIndex); message != "Not found" {
		t.Fatalf("WebRoot without index error = %q", message)
	}
}
