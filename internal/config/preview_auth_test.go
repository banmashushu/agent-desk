package config

import (
	"path/filepath"
	"testing"
)

func TestParseBrowserAuthImportSupportsJSONCurlCookieAndKV(t *testing.T) {
	// 1. Browser DevTools export JSON bundle.
	jsonIn := `{"origin":"http://localhost:3000/dashboard","cookies":"sid=abc123; theme=dark","localStorage":{"access_token":"jwt_1"},"sessionStorage":{"tab":"1"}}`
	p1, err := ParseBrowserAuthImport(jsonIn, "")
	if err != nil {
		t.Fatalf("parse json: %v", err)
	}
	if p1.Origin != "http://localhost:3000" || p1.Cookies["sid"] != "abc123" || p1.LocalStorage["access_token"] != "jwt_1" || p1.SessionStorage["tab"] != "1" {
		t.Fatalf("p1 = %+v", p1)
	}

	// 2. Copy as cURL from Chrome DevTools.
	curlIn := `curl 'https://staging.example.com/api/me' \
  -H 'Authorization: Bearer tok_999' \
  -H 'x-api-key: key_42' \
  -b 'session=s_xyz; csrf=c_1'`
	p2, err := ParseBrowserAuthImport(curlIn, "")
	if err != nil {
		t.Fatalf("parse curl: %v", err)
	}
	if p2.Origin != "https://staging.example.com" || p2.Cookies["session"] != "s_xyz" || p2.Headers["Authorization"] != "Bearer tok_999" || p2.Headers["x-api-key"] != "key_42" {
		t.Fatalf("p2 = %+v", p2)
	}

	// 3. Raw KEY=VALUE storage lines.
	kvIn := "token=eyJabc\napi_key=sk_123"
	p3, err := ParseBrowserAuthImport(kvIn, "http://localhost:5173/app")
	if err != nil {
		t.Fatalf("parse kv: %v", err)
	}
	if p3.Origin != "http://localhost:5173" || p3.LocalStorage["token"] != "eyJabc" || p3.LocalStorage["api_key"] != "sk_123" {
		t.Fatalf("p3 = %+v", p3)
	}

	// 4. Persistence merge & reload.
	path := filepath.Join(t.TempDir(), "preview_auth.json")
	st, err := OpenPreviewAuth(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Merge(p1); err != nil {
		t.Fatal(err)
	}
	reloaded, err := OpenPreviewAuth(path)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := reloaded.Get("http://localhost:3000/settings")
	if !ok || got.LocalStorage["access_token"] != "jwt_1" || got.Cookies["sid"] != "abc123" {
		t.Fatalf("reloaded = %+v (ok=%v)", got, ok)
	}
}
