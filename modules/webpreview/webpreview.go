// Package webpreview embeds a native macOS WKWebView with external browser
// auth injection (cookies, localStorage, sessionStorage, headers) and a
// visual click-to-inspect DOM picker with screenshot capture.
package webpreview

import "github.com/egoist/mygo/native"

// PickedElement describes a DOM node selected in the embedded web preview.
type PickedElement struct {
	URL      string
	Selector string
	Tag      string
	ID       string
	Classes  string
	Text     string
	Width    int
	Height   int
	Styles   string
	HTML     string
	PNG      []byte
}

// AuthPayload carries external browser cookies, storage keys, and HTTP headers
// to inject into WKWebView for Origin (e.g. "http://localhost:3000").
type AuthPayload struct {
	Origin         string
	Cookies        map[string]string
	LocalStorage   map[string]string
	SessionStorage map[string]string
	Headers        map[string]string
}

// ConsoleEntry represents a captured console message, uncaught JS error,
// or failed network request (fetch/XHR) from the embedded web preview.
type ConsoleEntry struct {
	Level     string // "error", "warn", "network", "log"
	Message   string
	Source    string // URL, filename:line, or HTTP method + URL
	Timestamp int64  // Unix milliseconds
}

// Browser is an embedded native WKWebView view.
//
//mygo:native
type Browser interface {
	native.View
	Navigate(rawURL string)
	Reload()
	GoBack()
	GoForward()
	SetInspecting(enabled bool)
	ApplyAuth(auth AuthPayload)
	ClearAuth(origin string)
	SetCallbacks(onURL func(url string), onPick func(el PickedElement))
	SetConsoleCallback(onLog func(entry ConsoleEntry))
}
