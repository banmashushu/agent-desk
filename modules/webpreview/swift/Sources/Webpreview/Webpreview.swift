import Foundation
import AppKit
import WebKit

@MainActor
func makeBrowser() throws -> any Browser {
    WebPreviewView()
}

@MainActor
final class WebPreviewView: NSView, Browser, WKNavigationDelegate, WKUIDelegate, WKScriptMessageHandler {
    private let webView: WKWebView
    private let contentController: WKUserContentController
    private var authByOrigin: [String: AuthPayload] = [:]
    private var inspecting = false
    private var onURLCallback: ((String) -> Void)?
    private var onPickCallback: ((PickedElement) -> Void)?
    private var onConsoleCallback: (@Sendable (ConsoleEntry) -> Void)?

    override init(frame frameRect: NSRect) {
        let ucc = WKUserContentController()
        let config = WKWebViewConfiguration()
        config.userContentController = ucc
        config.websiteDataStore = .default()

        let wv = WKWebView(frame: frameRect, configuration: config)
        wv.autoresizingMask = [.width, .height]
        if #available(macOS 13.3, *) {
            wv.isInspectable = true
        }
        self.contentController = ucc
        self.webView = wv
        super.init(frame: frameRect)

        wv.navigationDelegate = self
        wv.uiDelegate = self
        ucc.add(WeakScriptHandler(target: self), name: "agentDeskPick")
        ucc.add(WeakScriptHandler(target: self), name: "agentDeskConsole")
        rebuildStorageScripts()
        addSubview(wv)
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) not supported")
    }

    deinit {
        contentController.removeScriptMessageHandler(forName: "agentDeskPick")
        contentController.removeScriptMessageHandler(forName: "agentDeskConsole")
    }

    func setCallbacks(onURL: @escaping (String) -> Void, onPick: @escaping (PickedElement) -> Void) {
        self.onURLCallback = onURL
        self.onPickCallback = onPick
    }

    func setConsoleCallback(onLog: @escaping @Sendable (ConsoleEntry) -> Void) {
        self.onConsoleCallback = onLog
    }

    func navigate(rawURL: String) {
        let trimmed = rawURL.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        if trimmed.hasPrefix("/") {
            let fileURL = URL(fileURLWithPath: trimmed)
            webView.loadFileURL(fileURL, allowingReadAccessTo: fileURL.deletingLastPathComponent())
            return
        }
        let normalized = trimmed.contains("://") ? trimmed : "http://" + trimmed
        guard let url = URL(string: normalized) else { return }
        if url.isFileURL {
            webView.loadFileURL(url, allowingReadAccessTo: url.deletingLastPathComponent())
            return
        }

        var req = URLRequest(url: url)
        if let origin = originOf(url), let auth = authByOrigin[origin] {
            for (k, v) in auth.headers {
                req.setValue(v, forHTTPHeaderField: k)
            }
            injectCookies(auth: auth, url: url) { [weak self] in
                self?.webView.load(req)
            }
            return
        }
        webView.load(req)
    }

    func reload() {
        if let url = webView.url {
            navigate(rawURL: url.absoluteString)
        } else {
            webView.reload()
        }
    }

    func goBack() {
        if webView.canGoBack {
            webView.goBack()
        }
    }

    func goForward() {
        if webView.canGoForward {
            webView.goForward()
        }
    }

    func setInspecting(enabled: Bool) {
        inspecting = enabled
        applyInspectorScript()
    }

    func applyAuth(auth: AuthPayload) {
        let norm = normalizeOrigin(auth.origin)
        guard !norm.isEmpty else { return }
        var stored = auth
        stored.origin = norm
        authByOrigin[norm] = stored
        rebuildStorageScripts()

        if let url = URL(string: norm) {
            injectCookies(auth: stored, url: url) { [weak self] in
                guard let self = self else { return }
                if let cur = self.webView.url, self.originOf(cur) == norm {
                    self.navigate(rawURL: cur.absoluteString)
                }
            }
        }
    }

    func clearAuth(origin: String) {
        let norm = normalizeOrigin(origin)
        authByOrigin.removeValue(forKey: norm)
        rebuildStorageScripts()
    }

    // MARK: - WKNavigationDelegate & WKUIDelegate

    func webView(_ webView: WKWebView, didCommit navigation: WKNavigation!) {
        if let u = webView.url?.absoluteString {
            onURLCallback?(u)
        }
    }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        if let u = webView.url?.absoluteString {
            onURLCallback?(u)
        }
        if inspecting {
            applyInspectorScript()
        }
    }

    func webView(_ webView: WKWebView, decidePolicyFor navigationAction: WKNavigationAction, decisionHandler: @escaping @MainActor (WKNavigationActionPolicy) -> Void) {
        if navigationAction.navigationType == .linkActivated,
           navigationAction.modifierFlags.contains(.command),
           let url = navigationAction.request.url {
            NSWorkspace.shared.open(url)
            decisionHandler(.cancel)
            return
        }
        decisionHandler(.allow)
    }

    func webView(_ webView: WKWebView, createWebViewWith configuration: WKWebViewConfiguration, for navigationAction: WKNavigationAction, windowFeatures: WKWindowFeatures) -> WKWebView? {
        if navigationAction.targetFrame == nil, let url = navigationAction.request.url {
            if navigationAction.modifierFlags.contains(.command) {
                NSWorkspace.shared.open(url)
            } else {
                webView.load(URLRequest(url: url))
            }
        }
        return nil
    }

    // MARK: - WKScriptMessageHandler

    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage) {
        if message.name == "agentDeskConsole" {
            guard let dict = message.body as? [String: Any] else { return }
            let level = (dict["level"] as? String) ?? "log"
            let msg = (dict["message"] as? String) ?? ""
            let src = (dict["source"] as? String) ?? webView.url?.absoluteString ?? ""
            let ts: Int64
            if let d = dict["timestamp"] as? Double {
                ts = Int64(d)
            } else if let n = dict["timestamp"] as? Int64 {
                ts = n
            } else if let i = dict["timestamp"] as? Int {
                ts = Int64(i)
            } else {
                ts = Int64(Date().timeIntervalSince1970 * 1000)
            }
            let entry = ConsoleEntry(level: level, message: msg, source: src, timestamp: ts)
            onConsoleCallback?(entry)
            return
        }
        guard message.name == "agentDeskPick", let dict = message.body as? [String: Any] else { return }
        inspecting = false

        let url = (dict["url"] as? String) ?? webView.url?.absoluteString ?? ""
        let selector = (dict["selector"] as? String) ?? ""
        let tag = (dict["tag"] as? String) ?? ""
        let id = (dict["id"] as? String) ?? ""
        let classes = (dict["classes"] as? String) ?? ""
        let text = (dict["text"] as? String) ?? ""
        let width = Int((dict["width"] as? Double) ?? 0)
        let height = Int((dict["height"] as? Double) ?? 0)
        let styles = (dict["styles"] as? String) ?? ""
        let html = (dict["html"] as? String) ?? ""

        let rx = (dict["x"] as? Double) ?? 0
        let ry = (dict["y"] as? Double) ?? 0
        let rw = (dict["width"] as? Double) ?? 0
        let rh = (dict["height"] as? Double) ?? 0

        let snapCfg = WKSnapshotConfiguration()
        if rw > 4 && rh > 4 {
            let pad = 16.0
            let bx = max(0.0, rx - pad)
            let by = max(0.0, ry - pad)
            let bw = min(Double(webView.bounds.width) - bx, rw + pad * 2)
            let bh = min(Double(webView.bounds.height) - by, rh + pad * 2)
            if bw > 8 && bh > 8 {
                snapCfg.rect = CGRect(x: bx, y: by, width: bw, height: bh)
            }
        }

        webView.takeSnapshot(with: snapCfg) { [weak self] image, _ in
            var pngData = Data()
            if let img = image,
               let tiff = img.tiffRepresentation,
               let rep = NSBitmapImageRep(data: tiff),
               let png = rep.representation(using: .png, properties: [:]) {
                pngData = png
            }
            let el = PickedElement(
                url: url,
                selector: selector,
                tag: tag,
                id: id,
                classes: classes,
                text: text,
                width: width,
                height: height,
                styles: styles,
                html: html,
                png: pngData
            )
            self?.onPickCallback?(el)
        }
    }

    // MARK: - Auth & Inspector Helpers

    private func originOf(_ url: URL) -> String? {
        guard let scheme = url.scheme?.lowercased(), let host = url.host?.lowercased() else { return nil }
        if let port = url.port {
            return "\(scheme)://\(host):\(port)"
        }
        return "\(scheme)://\(host)"
    }

    private func normalizeOrigin(_ raw: String) -> String {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return "" }
        let s = trimmed.contains("://") ? trimmed : "http://" + trimmed
        guard let u = URL(string: s), let orig = originOf(u) else { return "" }
        return orig
    }

    private func injectCookies(auth: AuthPayload, url: URL, completion: @escaping () -> Void) {
        guard !auth.cookies.isEmpty, let host = url.host else {
            completion()
            return
        }
        let store = webView.configuration.websiteDataStore.httpCookieStore
        let isSecure = url.scheme?.lowercased() == "https"
        let group = DispatchGroup()
        for (name, value) in auth.cookies {
            var props: [HTTPCookiePropertyKey: Any] = [
                .domain: host,
                .path: "/",
                .name: name,
                .value: value,
            ]
            if isSecure {
                props[.secure] = "TRUE"
            }
            if let cookie = HTTPCookie(properties: props) {
                group.enter()
                store.setCookie(cookie) {
                    group.leave()
                }
            }
        }
        group.notify(queue: .main) {
            completion()
        }
    }

    private func rebuildStorageScripts() {
        contentController.removeAllUserScripts()
        let consoleScript = WKUserScript(source: Self.consoleCaptureJS, injectionTime: .atDocumentStart, forMainFrameOnly: false)
        contentController.addUserScript(consoleScript)
        var parts: [String] = []
        for (origin, auth) in authByOrigin {
            if auth.localStorage.isEmpty && auth.sessionStorage.isEmpty {
                continue
            }
            let lsJSON = encodeJSONStringMap(auth.localStorage)
            let ssJSON = encodeJSONStringMap(auth.sessionStorage)
            let originJSON = encodeJSONString(origin)
            let js = """
            (function(){
              try {
                if (window.location.origin !== \(originJSON)) return;
                var ls = \(lsJSON);
                for (var k in ls) { if (Object.prototype.hasOwnProperty.call(ls, k)) localStorage.setItem(k, ls[k]); }
                var ss = \(ssJSON);
                for (var k in ss) { if (Object.prototype.hasOwnProperty.call(ss, k)) sessionStorage.setItem(k, ss[k]); }
              } catch (e) {}
            })();
            """
            parts.append(js)
        }
        if !parts.isEmpty {
            let script = WKUserScript(source: parts.joined(separator: "\n"), injectionTime: .atDocumentStart, forMainFrameOnly: false)
            contentController.addUserScript(script)
        }
    }

    private func encodeJSONStringMap(_ dict: [String: String]) -> String {
        guard let data = try? JSONSerialization.data(withJSONObject: dict, options: []),
              let str = String(data: data, encoding: .utf8) else {
            return "{}"
        }
        return str
    }

    private func encodeJSONString(_ s: String) -> String {
        guard let data = try? JSONSerialization.data(withJSONObject: [s], options: []),
              let str = String(data: data, encoding: .utf8),
              str.count >= 2 else {
            return "\"\""
        }
        return String(str.dropFirst().dropLast())
    }

    private func applyInspectorScript() {
        let js: String
        if inspecting {
            js = Self.enableInspectorJS
        } else {
            js = "window.__agentDeskInspector && window.__agentDeskInspector.disable();"
        }
        webView.evaluateJavaScript(js, completionHandler: nil)
    }

    private static let consoleCaptureJS = """
    (function(){
      if (window.__agentDeskConsoleInstalled) return;
      window.__agentDeskConsoleInstalled = true;
      function emit(level, message, source) {
        try {
          if (window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.agentDeskConsole) {
            window.webkit.messageHandlers.agentDeskConsole.postMessage({
              level: String(level || 'log'),
              message: String(message == null ? '' : message).slice(0, 2000),
              source: String(source == null ? '' : source).slice(0, 500),
              timestamp: Date.now()
            });
          }
        } catch (_) {}
      }
      function formatArg(a) {
        if (a === null) return 'null';
        if (a === undefined) return 'undefined';
        if (typeof a === 'string') return a;
        if (a instanceof Error) return a.stack || (a.name + ': ' + a.message);
        if (typeof a === 'object') {
          try { return JSON.stringify(a); } catch (_) { return String(a); }
        }
        return String(a);
      }
      function formatArgs(args) {
        var out = [];
        for (var i = 0; i < args.length; i++) {
          out.push(formatArg(args[i]));
        }
        return out.join(' ').slice(0, 2000);
      }
      if (typeof console !== 'undefined') {
        var origError = console.error;
        var origWarn = console.warn;
        console.error = function() {
          emit('error', formatArgs(arguments), window.location ? window.location.href : '');
          if (origError) return origError.apply(console, arguments);
        };
        console.warn = function() {
          emit('warn', formatArgs(arguments), window.location ? window.location.href : '');
          if (origWarn) return origWarn.apply(console, arguments);
        };
      }
      window.addEventListener('error', function(e) {
        if (!e) return;
        var msg = (e.error && (e.error.stack || e.error.message)) || e.message;
        if (!msg) return;
        var src = e.filename ? (e.filename + (e.lineno ? ':' + e.lineno + (e.colno ? ':' + e.colno : '') : '')) : (window.location ? window.location.href : '');
        emit('error', msg, src);
      });
      window.addEventListener('unhandledrejection', function(e) {
        var reason = e ? e.reason : undefined;
        emit('error', 'Unhandled Promise Rejection: ' + formatArg(reason), window.location ? window.location.href : '');
      });
      if (typeof window.fetch === 'function') {
        var origFetch = window.fetch;
        window.fetch = function(input, init) {
          var method = 'GET';
          var url = '';
          try {
            if (init && init.method) method = String(init.method).toUpperCase();
            else if (input && typeof input === 'object' && input.method) method = String(input.method).toUpperCase();
            if (typeof input === 'string') url = input;
            else if (input && typeof input === 'object' && input.url) url = String(input.url);
            else if (input != null) url = String(input);
          } catch (_) {}
          var p = origFetch.apply(this, arguments);
          if (p && typeof p.then === 'function') {
            p.then(function(res) {
              try {
                if (res && !res.ok) {
                  var st = res.statusText ? (' ' + res.statusText) : '';
                  var finalURL = res.url || url;
                  emit('network', 'HTTP ' + res.status + st + ' (' + method + ' ' + finalURL + ')', method + ' ' + finalURL);
                }
              } catch (_) {}
            }, function(err) {
              try {
                emit('network', 'Fetch failed: ' + formatArg(err), method + ' ' + url);
              } catch (_) {}
            });
          }
          return p;
        };
      }
      if (window.XMLHttpRequest && window.XMLHttpRequest.prototype) {
        var origOpen = window.XMLHttpRequest.prototype.open;
        var origSend = window.XMLHttpRequest.prototype.send;
        window.XMLHttpRequest.prototype.open = function(method, url) {
          try {
            this.__adMethod = String(method || 'GET').toUpperCase();
            this.__adURL = String(url || '');
          } catch (_) {}
          return origOpen.apply(this, arguments);
        };
        window.XMLHttpRequest.prototype.send = function() {
          var xhr = this;
          var reported = false;
          function reportOnce(msg) {
            if (reported) return;
            reported = true;
            var m = xhr.__adMethod || 'GET';
            var u = xhr.responseURL || xhr.__adURL || '';
            emit('network', msg, m + ' ' + u);
          }
          try {
            xhr.addEventListener('load', function() {
              if (xhr.status >= 400) {
                var st = xhr.statusText ? (' ' + xhr.statusText) : '';
                var m = xhr.__adMethod || 'GET';
                var u = xhr.responseURL || xhr.__adURL || '';
                reportOnce('HTTP ' + xhr.status + st + ' (' + m + ' ' + u + ')');
              }
            });
            xhr.addEventListener('error', function() {
              reportOnce('XHR network error');
            });
            xhr.addEventListener('timeout', function() {
              reportOnce('XHR request timed out');
            });
          } catch (_) {}
          return origSend.apply(this, arguments);
        };
      }
    })();
    """

    private static let enableInspectorJS = """
    (function(){
      if (!window.__agentDeskInspector) {
        var box = document.createElement('div');
        box.style.cssText = 'position:fixed;z-index:2147483647;pointer-events:none;border:2px solid #2563eb;background:rgba(37,99,235,0.12);border-radius:4px;display:none;box-sizing:border-box;';
        var tag = document.createElement('div');
        tag.style.cssText = 'position:fixed;z-index:2147483647;pointer-events:none;background:#111827;color:#fff;font:11px/1.3 -apple-system,monospace;padding:2px 6px;border-radius:4px;display:none;white-space:nowrap;';
        function ensureNodes() {
          if (!box.parentNode && document.documentElement) document.documentElement.appendChild(box);
          if (!tag.parentNode && document.documentElement) document.documentElement.appendChild(tag);
        }
        function cssPath(el) {
          if (!el || el.nodeType !== 1) return '';
          if (el.id) return '#' + el.id;
          var parts = [];
          var cur = el;
          while (cur && cur.nodeType === 1 && parts.length < 5) {
            var seg = cur.tagName.toLowerCase();
            if (cur.id) { parts.unshift('#' + cur.id); break; }
            if (cur.classList && cur.classList.length > 0) {
              var cls = Array.prototype.slice.call(cur.classList, 0, 2).join('.');
              if (cls) seg += '.' + cls;
            }
            parts.unshift(seg);
            cur = cur.parentElement;
          }
          return parts.join(' > ');
        }
        function onMove(e) {
          if (!state.active) return;
          ensureNodes();
          var el = document.elementFromPoint(e.clientX, e.clientY);
          if (!el || el === box || el === tag) return;
          var r = el.getBoundingClientRect();
          box.style.display = 'block';
          box.style.left = r.left + 'px';
          box.style.top = r.top + 'px';
          box.style.width = r.width + 'px';
          box.style.height = r.height + 'px';
          var label = el.tagName.toLowerCase();
          if (el.id) label += '#' + el.id;
          else if (el.classList && el.classList.length) label += '.' + el.classList[0];
          label += ' · ' + Math.round(r.width) + '×' + Math.round(r.height);
          tag.textContent = label;
          tag.style.display = 'block';
          tag.style.left = Math.max(4, Math.min(window.innerWidth - 180, r.left)) + 'px';
          tag.style.top = Math.max(4, r.top - 22) + 'px';
        }
        function onClick(e) {
          if (!state.active) return;
          e.preventDefault();
          e.stopPropagation();
          e.stopImmediatePropagation();
          var el = document.elementFromPoint(e.clientX, e.clientY);
          state.disable();
          if (!el) return;
          var r = el.getBoundingClientRect();
          var cs = window.getComputedStyle(el);
          var keys = ['display','position','font-size','font-weight','color','background-color','padding','margin','gap','border-radius'];
          var styles = keys.map(function(k){ return k + ': ' + cs.getPropertyValue(k); }).join('; ');
          var html = (el.outerHTML || '').slice(0, 600);
          var txt = (el.innerText || el.textContent || '').trim().replace(/\\s+/g, ' ').slice(0, 200);
          if (window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.agentDeskPick) {
            window.webkit.messageHandlers.agentDeskPick.postMessage({
              url: window.location.href,
              selector: cssPath(el),
              tag: el.tagName.toLowerCase(),
              id: el.id || '',
              classes: typeof el.className === 'string' ? el.className.trim() : '',
              text: txt,
              x: r.left, y: r.top, width: r.width, height: r.height,
              styles: styles,
              html: html
            });
          }
        }
        var state = {
          active: false,
          enable: function() {
            if (state.active) return;
            state.active = true;
            ensureNodes();
            document.addEventListener('mousemove', onMove, true);
            document.addEventListener('click', onClick, true);
          },
          disable: function() {
            state.active = false;
            box.style.display = 'none';
            tag.style.display = 'none';
            document.removeEventListener('mousemove', onMove, true);
            document.removeEventListener('click', onClick, true);
          }
        };
        window.__agentDeskInspector = state;
      }
      window.__agentDeskInspector.enable();
    })();
    """
}

private final class WeakScriptHandler: NSObject, WKScriptMessageHandler {
    weak var target: WKScriptMessageHandler?
    init(target: WKScriptMessageHandler) { self.target = target }
    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage) {
        target?.userContentController(userContentController, didReceive: message)
    }
}
