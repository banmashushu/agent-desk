const BRIDGE_URL = "ws://127.0.0.1:19222/bridge";
const KEEPALIVE_ALARM = "agent-desk-bridge-keepalive";

let ws = null;
let reconnectDelay = 1000;
let reconnectTimer = null;
const attachedTabs = new Set();

function sendJSON(obj) {
  if (ws && ws.readyState === WebSocket.OPEN) {
    ws.send(JSON.stringify(obj));
  }
}

function connect() {
  if (ws && (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING)) {
    return;
  }
  try {
    ws = new WebSocket(BRIDGE_URL);
  } catch (err) {
    scheduleReconnect();
    return;
  }

  ws.onopen = () => {
    reconnectDelay = 1000;
    chrome.action.setBadgeText({ text: "ON" });
    chrome.action.setBadgeBackgroundColor({ color: "#10b981" });
  };

  ws.onmessage = async (event) => {
    let req;
    try {
      req = JSON.parse(event.data);
    } catch {
      return;
    }
    if (!req || !req.id || !req.action) return;
    try {
      const result = await handleAction(req.action, req.params || {});
      sendJSON({ id: req.id, result });
    } catch (err) {
      sendJSON({ id: req.id, error: err?.message || String(err) });
    }
  };

  ws.onclose = () => {
    ws = null;
    chrome.action.setBadgeText({ text: "" });
    scheduleReconnect();
  };

  ws.onerror = () => {
    try {
      ws?.close();
    } catch {}
  };
}

function scheduleReconnect() {
  if (reconnectTimer) return;
  reconnectTimer = setTimeout(() => {
    reconnectTimer = null;
    reconnectDelay = Math.min(reconnectDelay * 1.5, 8000);
    connect();
  }, reconnectDelay);
}

async function handleAction(action, params) {
  switch (action) {
    case "list_tabs": {
      const tabs = await chrome.tabs.query({});
      return tabs
        .filter((t) => t.id != null && t.url && !t.url.startsWith("chrome://") && !t.url.startsWith("chrome-extension://"))
        .map((t) => ({
          targetId: String(t.id),
          title: t.title || "",
          url: t.url || "",
          active: Boolean(t.active),
        }));
    }

    case "new_tab": {
      const tab = await chrome.tabs.create({
        url: params.url || "about:blank",
        active: false, // Never steal the user's active tab focus
      });
      return {
        targetId: String(tab.id),
        title: tab.title || "",
        url: tab.pendingUrl || tab.url || params.url || "about:blank",
        active: false,
      };
    }

    case "attach_tab": {
      const tabId = Number(params.tabId);
      if (!Number.isFinite(tabId)) throw new Error("invalid tabId");
      if (!attachedTabs.has(tabId)) {
        try {
          await chrome.debugger.attach({ tabId }, "1.3");
        } catch (err) {
          if (!String(err?.message || err).includes("Another debugger is already attached")) {
            throw err;
          }
        }
        attachedTabs.add(tabId);
        for (const domain of ["Page.enable", "DOM.enable", "Accessibility.enable", "Runtime.enable", "Log.enable", "Network.enable"]) {
          try {
            await chrome.debugger.sendCommand({ tabId }, domain, {});
          } catch {}
        }
      }
      return { ok: true, tabId: String(tabId) };
    }

    case "cdp_command": {
      const tabId = Number(params.tabId);
      if (!Number.isFinite(tabId)) throw new Error("invalid tabId");
      if (!attachedTabs.has(tabId)) {
        await handleAction("attach_tab", { tabId });
      }
      const res = await chrome.debugger.sendCommand({ tabId }, params.method, params.params || {});
      return res || {};
    }

    case "show_cursor": {
      const tabId = Number(params.tabId);
      if (!Number.isFinite(tabId)) return { ok: false };
      try {
        await chrome.scripting.executeScript({
          target: { tabId },
          func: renderInPageVirtualCursor,
          args: [Number(params.x) || 0, Number(params.y) || 0, String(params.label || ""), Boolean(params.ripple)],
        });
      } catch {
        // Ignore pages where scripting is restricted
      }
      return { ok: true };
    }

    case "detach_all": {
      const ids = Array.from(attachedTabs);
      attachedTabs.clear();
      for (const tabId of ids) {
        try {
          await chrome.debugger.detach({ tabId });
        } catch {}
        try {
          await chrome.scripting.executeScript({
            target: { tabId },
            func: removeInPageVirtualCursor,
          });
        } catch {}
      }
      return { ok: true, detached: ids.length };
    }

    case "focus_tab": {
      const tabId = Number(params.tabId);
      if (!Number.isFinite(tabId)) throw new Error("invalid tabId");
      const tab = await chrome.tabs.update(tabId, { active: true });
      if (tab?.windowId != null) {
        await chrome.windows.update(tab.windowId, { focused: true });
      }
      return { ok: true };
    }

    default:
      throw new Error(`unknown bridge action: ${action}`);
  }
}

// Injected directly into the controlled tab: renders a Codex-style glowing dark
// virtual cursor arrow + expanding click ripple without intercepting user input.
function renderInPageVirtualCursor(x, y, label, ripple) {
  const ROOT_ID = "__agent_desk_virtual_cursor_root";
  let root = document.getElementById(ROOT_ID);
  if (!root) {
    root = document.createElement("div");
    root.id = ROOT_ID;
    root.setAttribute("aria-hidden", "true");
    root.style.cssText =
      "position:fixed;inset:0;pointer-events:none;z-index:2147483647;overflow:hidden;";
    const shadow = root.attachShadow({ mode: "open" });
    shadow.innerHTML = `
      <style>
        .ptr {
          position: fixed;
          top: 0;
          left: 0;
          pointer-events: none;
          transition: transform 220ms cubic-bezier(0.22, 1, 0.36, 1), opacity 200ms ease;
          filter: drop-shadow(0 0 8px rgba(56, 189, 248, 0.78)) drop-shadow(0 2px 6px rgba(0, 0, 0, 0.35));
          will-change: transform, opacity;
        }
        .badge {
          position: absolute;
          left: 18px;
          top: 18px;
          padding: 2px 8px;
          border-radius: 999px;
          background: rgba(15, 23, 42, 0.9);
          color: #f8fafc;
          font: 600 11px/16px -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
          white-space: nowrap;
          border: 1px solid rgba(56, 189, 248, 0.45);
          box-shadow: 0 2px 8px rgba(0,0,0,0.22);
        }
        .ripple {
          position: fixed;
          width: 34px;
          height: 34px;
          margin-left: -17px;
          margin-top: -17px;
          border-radius: 50%;
          border: 2px solid rgba(56, 189, 248, 0.95);
          background: rgba(56, 189, 248, 0.18);
          pointer-events: none;
          animation: ad-ripple 520ms cubic-bezier(0.16, 1, 0.3, 1) forwards;
        }
        @keyframes ad-ripple {
          0% { transform: scale(0.25); opacity: 0.95; }
          100% { transform: scale(2.1); opacity: 0; }
        }
      </style>
      <div class="ptr" id="ptr" style="opacity:0">
        <svg width="24" height="24" viewBox="0 0 24 24" fill="none">
          <path d="M4 2L4 19L8.6 14.8L12.1 21.5L14.8 20.1L11.4 13.6L18.2 13.6L4 2Z"
                fill="#0f172a" stroke="#ffffff" stroke-width="1.6" stroke-linejoin="round"/>
        </svg>
        <div class="badge" id="badge" style="display:none"></div>
      </div>
    `;
    (document.documentElement || document.body).appendChild(root);
  }
  const shadow = root.shadowRoot;
  const ptr = shadow.getElementById("ptr");
  const badge = shadow.getElementById("badge");
  ptr.style.opacity = "1";
  ptr.style.transform = `translate3d(${Math.round(x - 4)}px, ${Math.round(y - 2)}px, 0)`;
  if (label) {
    badge.textContent = label;
    badge.style.display = "block";
  } else {
    badge.style.display = "none";
  }

  if (ripple) {
    const ring = document.createElement("div");
    ring.className = "ripple";
    ring.style.left = `${Math.round(x)}px`;
    ring.style.top = `${Math.round(y)}px`;
    shadow.appendChild(ring);
    setTimeout(() => ring.remove(), 560);
  }

  clearTimeout(window.__agentDeskCursorTimer);
  window.__agentDeskCursorTimer = setTimeout(() => {
    ptr.style.opacity = "0";
  }, 5000);
}

function removeInPageVirtualCursor() {
  const root = document.getElementById("__agent_desk_virtual_cursor_root");
  if (root) root.remove();
}

chrome.debugger.onEvent.addListener((source, method, params) => {
  if (source.tabId == null) return;
  if (
    method === "Runtime.consoleAPICalled" ||
    method === "Log.entryAdded" ||
    method === "Network.responseReceived" ||
    method === "Network.loadingFailed"
  ) {
    sendJSON({
      event: "cdp_event",
      tabId: String(source.tabId),
      method,
      params,
    });
  }
});

chrome.debugger.onDetach.addListener((source, reason) => {
  if (source.tabId == null) return;
  attachedTabs.delete(source.tabId);
  sendJSON({
    event: "user_detached",
    tabId: String(source.tabId),
    reason: reason || "detached",
  });
});

chrome.tabs.onRemoved.addListener((tabId) => {
  attachedTabs.delete(tabId);
});

chrome.runtime.onMessage.addListener((msg, _sender, sendResponse) => {
  if (msg?.type === "status") {
    sendResponse({
      connected: Boolean(ws && ws.readyState === WebSocket.OPEN),
      bridgeUrl: BRIDGE_URL,
      attachedCount: attachedTabs.size,
    });
    return true;
  }
  if (msg?.type === "reconnect") {
    connect();
    sendResponse({ ok: true });
    return true;
  }
  if (msg?.type === "detach_all") {
    handleAction("detach_all", {}).then((res) => sendResponse(res));
    return true;
  }
});

chrome.alarms.create(KEEPALIVE_ALARM, { periodInMinutes: 0.4 });
chrome.alarms.onAlarm.addListener((alarm) => {
  if (alarm.name === KEEPALIVE_ALARM) {
    connect();
  }
});

chrome.runtime.onStartup.addListener(connect);
chrome.runtime.onInstalled.addListener(connect);
connect();
