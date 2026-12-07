package desktop

import (
	"github.com/egoist/mygo/native"

	"agent-desk/internal/config"
	"agent-desk/internal/view"
	"agent-desk/modules/webpreview"
)

type nativeWebPreviewBrowser struct {
	b webpreview.Browser
}

func newNativeWebPreview() (view.WebPreviewBrowser, error) {
	b, err := webpreview.NewBrowser()
	if err != nil {
		return nil, err
	}
	return &nativeWebPreviewBrowser{b: b}, nil
}

func (n *nativeWebPreviewBrowser) View() native.View     { return n.b }
func (n *nativeWebPreviewBrowser) Navigate(url string)   { n.b.Navigate(url) }
func (n *nativeWebPreviewBrowser) Reload()               { n.b.Reload() }
func (n *nativeWebPreviewBrowser) GoBack()               { n.b.GoBack() }
func (n *nativeWebPreviewBrowser) GoForward()            { n.b.GoForward() }
func (n *nativeWebPreviewBrowser) SetInspecting(on bool) { n.b.SetInspecting(on) }
func (n *nativeWebPreviewBrowser) ClearAuth(origin string) {
	n.b.ClearAuth(origin)
}

func (n *nativeWebPreviewBrowser) ApplyAuth(p config.BrowserAuthProfile) {
	n.b.ApplyAuth(webpreview.AuthPayload{
		Origin:         p.Origin,
		Cookies:        p.Cookies,
		LocalStorage:   p.LocalStorage,
		SessionStorage: p.SessionStorage,
		Headers:        p.Headers,
	})
}

var _ view.WebPreviewConsoleSource = (*nativeWebPreviewBrowser)(nil)

func (n *nativeWebPreviewBrowser) SetCallbacks(onURL func(url string), onPick func(el view.WebPreviewElement)) {
	var pickFn func(el webpreview.PickedElement)
	if onPick != nil {
		pickFn = func(el webpreview.PickedElement) {
			onPick(view.WebPreviewElement{
				URL:      el.URL,
				Selector: el.Selector,
				Tag:      el.Tag,
				ID:       el.ID,
				Classes:  el.Classes,
				Text:     el.Text,
				Width:    el.Width,
				Height:   el.Height,
				Styles:   el.Styles,
				HTML:     el.HTML,
				PNG:      el.PNG,
			})
		}
	}
	n.b.SetCallbacks(onURL, pickFn)
}

func (n *nativeWebPreviewBrowser) SetConsoleCallback(onLog func(entry view.WebPreviewConsoleEntry)) {
	var fn func(entry webpreview.ConsoleEntry)
	if onLog != nil {
		fn = func(entry webpreview.ConsoleEntry) {
			onLog(view.WebPreviewConsoleEntry{
				Level:     entry.Level,
				Message:   entry.Message,
				Source:    entry.Source,
				Timestamp: entry.Timestamp,
			})
		}
	}
	n.b.SetConsoleCallback(fn)
}
