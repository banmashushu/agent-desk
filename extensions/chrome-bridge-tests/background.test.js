// Offline state-machine tests for extensions/chrome-bridge/background.js.
// chrome.* and WebSocket are mocks; no browser, tab or real socket is used.
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const EXT_DIR = path.join(__dirname, "..", "chrome-bridge");
const EXT_ID = "abcdefghijklmnopabcdefghijklmnop";
const ORIGIN = `chrome-extension://${EXT_ID}`;

function loadBackground() {
  const storage = {};
  const listeners = { message: [], detach: [] };
  const sockets = [];
  const actions = [];
  const noop = () => {};
  const evt = () => ({ addListener: noop });

  class FakeWebSocket {
    static OPEN = 1;
    static CONNECTING = 0;
    static CLOSED = 3;
    constructor(url) {
      this.url = url;
      this.readyState = FakeWebSocket.CONNECTING;
      this.sent = [];
      sockets.push(this);
    }
    send(data) {
      this.sent.push(JSON.parse(data));
    }
    close() {
      if (this.readyState === FakeWebSocket.CLOSED) return;
      this.readyState = FakeWebSocket.CLOSED;
      this.onclose?.();
    }
    // Test helpers acting as the desktop side.
    open() {
      this.readyState = FakeWebSocket.OPEN;
      this.onopen?.();
    }
    deliver(obj) {
      this.onmessage?.({ data: JSON.stringify(obj) });
    }
  }

  const chrome = {
    runtime: {
      id: EXT_ID,
      onMessage: { addListener: (fn) => listeners.message.push(fn) },
      onStartup: evt(),
      onInstalled: evt(),
    },
    storage: {
      local: {
        get: async (keys) => Object.fromEntries(keys.filter((k) => k in storage).map((k) => [k, storage[k]])),
        set: async (obj) => Object.assign(storage, obj),
        remove: async (key) => {
          delete storage[key];
        },
      },
    },
    action: { setBadgeText: noop, setBadgeBackgroundColor: noop },
    alarms: { create: noop, onAlarm: evt() },
    debugger: {
      onEvent: evt(),
      onDetach: { addListener: (fn) => listeners.detach.push(fn) },
      attach: async () => {},
      sendCommand: async () => ({}),
      detach: async () => {},
    },
    tabs: {
      onRemoved: evt(),
      query: async () => {
        actions.push("list_tabs");
        return [{ id: 1, url: "https://example.invalid/", title: "fixture", active: true }];
      },
      create: async () => ({ id: 2 }),
      update: async () => ({}),
    },
    scripting: { executeScript: async () => {} },
    windows: { update: async () => {} },
  };

  const ctx = {
    chrome,
    WebSocket: FakeWebSocket,
    console,
    setTimeout: () => 0, // reconnect timers are not exercised here
    clearTimeout: noop,
    TextEncoder,
    btoa,
    atob,
    crypto: globalThis.crypto,
    Promise,
  };
  ctx.self = ctx;
  ctx.importScripts = (name) => {
    vm.runInContext(fs.readFileSync(path.join(EXT_DIR, name), "utf8"), ctx);
  };
  vm.createContext(ctx);
  vm.runInContext(fs.readFileSync(path.join(EXT_DIR, "background.js"), "utf8"), ctx);
  const Auth = ctx.AgentDeskBridgeAuth;
  const sendFrom = (senderId, msg) =>
    new Promise((resolve) => {
      let handled = false;
      for (const fn of listeners.message) {
        if (fn(msg, { id: senderId }, resolve) === true) handled = true;
      }
      if (!handled) resolve(undefined);
    });
  const popup = (msg) => sendFrom(EXT_ID, msg);
  const userDetach = (tabId) => listeners.detach.forEach((fn) => fn({ tabId }, "canceled_by_user"));
  return { ctx, Auth, storage, sockets, actions, popup, sendFrom, userDetach };
}

const flush = () => new Promise((r) => setImmediate(r));
async function settle() {
  for (let i = 0; i < 20; i++) await flush();
}

test("unpaired extension does not answer requests and asks for pairing", async () => {
  const { sockets, actions, popup } = loadBackground();
  const ws = sockets.at(-1);
  ws.open();
  ws.deliver({ id: 1, action: "list_tabs" }); // request before auth: ignored
  ws.deliver({ event: "auth_challenge", v: 1, nonce: "server-nonce-fixture-000000000001" });
  await settle();
  assert.deepEqual(actions, []);
  assert.equal(ws.sent.length, 0);
  const st = await popup({ type: "status" });
  assert.equal(st.connected, false);
  assert.equal(st.state, "needs_pairing");
});

test("pairing, then mutual auth on reconnect; impostor server is refused", async () => {
  const { Auth, storage, sockets, actions, popup } = loadBackground();
  sockets.at(-1).open();
  sockets.at(-1).deliver({ event: "auth_challenge", v: 1, nonce: "server-nonce-fixture-000000000001" });
  await settle();

  // User types the code shown in Agent Desk.
  const res = await popup({ type: "pair", code: "abcd-2345" });
  assert.equal(res.ok, true);
  const ws = sockets.at(-1);
  ws.open();
  const ns = "server-nonce-fixture-000000000002";
  ws.deliver({ event: "auth_challenge", v: 1, nonce: ns });
  await settle();
  const pair = ws.sent.at(-1).pair;
  assert.ok(pair, "expected a pair message");
  const code = Auth.encodeText("ABCD2345");
  assert.equal(pair.mac, await Auth.bridgeMAC(code, "pair-client", ORIGIN, pair.instanceId, ns, pair.clientNonce));

  // Desktop side: wrap a fresh secret with the code.
  const secret = Uint8Array.from({ length: 32 }, (_, i) => 255 - i);
  const pad = Buffer.from(await Auth.bridgeMAC(code, "pair-wrap", ORIGIN, pair.instanceId, ns, pair.clientNonce), "hex");
  const wrapped = Auth.b64urlEncode(secret.map((b, i) => b ^ pad[i]));
  ws.deliver({
    event: "paired",
    secret: wrapped,
    mac: await Auth.bridgeMAC(code, "pair-server", ORIGIN, pair.instanceId, ns, pair.clientNonce),
  });
  await settle();
  assert.equal(storage.bridgeSecret, Auth.b64urlEncode(secret));
  assert.equal((await popup({ type: "status" })).connected, true);
  // Now requests are served.
  ws.deliver({ id: 7, action: "list_tabs" });
  await settle();
  assert.deepEqual(actions, ["list_tabs"]);
  assert.equal(ws.sent.at(-1).id, 7);

  // Reconnect to an impostor that cannot prove the secret.
  ws.close();
  await popup({ type: "reconnect" });
  const evil = sockets.at(-1);
  assert.notEqual(evil, ws);
  evil.open();
  const ns2 = "server-nonce-fixture-000000000003";
  evil.deliver({ event: "auth_challenge", v: 1, nonce: ns2 });
  await settle();
  const auth = evil.sent.at(-1).auth;
  assert.ok(auth, "expected an auth message");
  assert.equal(auth.mac, await Auth.bridgeMAC(secret, "client", ORIGIN, auth.instanceId, ns2, auth.clientNonce));
  evil.deliver({ event: "auth_ok", mac: "00".repeat(32) });
  evil.deliver({ id: 8, action: "list_tabs" });
  await settle();
  assert.deepEqual(actions, ["list_tabs"], "impostor request must not run");
  const st = await popup({ type: "status" });
  assert.equal(st.connected, false);
  assert.equal(st.error, "server_unverified");

  // Genuine desktop on the next reconnect.
  await popup({ type: "reconnect" });
  const good = sockets.at(-1);
  good.open();
  const ns3 = "server-nonce-fixture-000000000004";
  good.deliver({ event: "auth_challenge", v: 1, nonce: ns3 });
  await settle();
  const a3 = good.sent.at(-1).auth;
  good.deliver({ event: "auth_ok", mac: await Auth.bridgeMAC(secret, "server", ORIGIN, a3.instanceId, ns3, a3.clientNonce) });
  await settle();
  assert.equal((await popup({ type: "status" })).connected, true);
});

test("messages from other extensions are ignored", async () => {
  const { sendFrom, sockets } = loadBackground();
  const before = sockets.length;
  assert.equal(await sendFrom("ponmlkjihgfedcbaponmlkjihgfedcba", { type: "status" }), undefined);
  assert.equal(await sendFrom("ponmlkjihgfedcbaponmlkjihgfedcba", { type: "pair", code: "ABCD-2345" }), undefined);
  assert.equal(sockets.length, before, "a foreign pair request must not open a pairing socket");
});

test("user cancel during re-authentication is delivered once verified", async () => {
  const { Auth, storage, sockets, userDetach } = loadBackground();
  const secret = Uint8Array.from({ length: 32 }, (_, i) => i);
  storage.bridgeInstanceId = "instance-fixture-0001";
  storage.bridgeSecret = Auth.b64urlEncode(secret);
  const ws = sockets.at(-1);
  ws.open();
  userDetach(42); // not yet authenticated: must be held, not sent
  assert.equal(ws.sent.length, 0);
  const ns = "server-nonce-fixture-000000000005";
  ws.deliver({ event: "auth_challenge", v: 1, nonce: ns });
  await settle();
  const a = ws.sent.at(-1).auth;
  ws.deliver({ event: "auth_ok", mac: await Auth.bridgeMAC(secret, "server", ORIGIN, a.instanceId, ns, a.clientNonce) });
  await settle();
  const ev = ws.sent.at(-1);
  assert.equal(ev.event, "user_detached");
  assert.equal(ev.tabId, "42");
});

test("corrupt stored secret falls back to pairing instead of hanging", async () => {
  const { storage, sockets, popup } = loadBackground();
  storage.bridgeInstanceId = "instance-fixture-0001";
  storage.bridgeSecret = "not*base64";
  const ws = sockets.at(-1);
  ws.open();
  ws.deliver({ event: "auth_challenge", v: 1, nonce: "server-nonce-fixture-000000000006" });
  await settle();
  assert.equal(ws.sent.length, 0);
  assert.equal("bridgeSecret" in storage, false);
  assert.equal((await popup({ type: "status" })).state, "needs_pairing");
});

// Replays the desktop's bridge calls for one turn that selected tab 11 then
// tab 22 and was then released. Before the fix only tab 22 was detached and
// the extension kept counting tab 11; now every tab of the turn is detached.
async function authedSocket(env) {
  const { Auth, storage, sockets } = env;
  const secret = Uint8Array.from({ length: 32 }, (_, i) => i);
  storage.bridgeInstanceId = "instance-fixture-0001";
  storage.bridgeSecret = Auth.b64urlEncode(secret);
  const ws = sockets.at(-1);
  ws.open();
  const ns = "server-nonce-fixture-000000000007";
  ws.deliver({ event: "auth_challenge", v: 1, nonce: ns });
  await settle();
  const a = ws.sent.at(-1).auth;
  ws.deliver({ event: "auth_ok", mac: await Auth.bridgeMAC(secret, "server", ORIGIN, a.instanceId, ns, a.clientNonce) });
  await settle();
  return ws;
}

test("replayed release of a two-tab turn leaves no attached tab", async () => {
  const env = loadBackground();
  const ws = await authedSocket(env);
  let id = 100;
  const call = async (action, params) => {
    ws.deliver({ id: ++id, action, params });
    await settle();
  };
  await call("attach_tab", { tabId: "11" });
  await call("attach_tab", { tabId: "22" });
  assert.equal((await env.popup({ type: "status" })).attachedCount, 2);
  // Desktop release now sends detach_tab for every tab of the turn.
  await call("detach_tab", { tabId: "11" });
  await call("detach_tab", { tabId: "22" });
  assert.equal((await env.popup({ type: "status" })).attachedCount, 0);
});

test("release of one session keeps a tab another session still holds", async () => {
  const env = loadBackground();
  const ws = await authedSocket(env);
  let id = 200;
  const call = async (action, params) => {
    ws.deliver({ id: ++id, action, params });
    await settle();
  };
  // A: 11 then 22; B: 11. Releasing A detaches only 22.
  await call("attach_tab", { tabId: "11" });
  await call("attach_tab", { tabId: "22" });
  await call("attach_tab", { tabId: "11" });
  await call("detach_tab", { tabId: "22" });
  assert.equal((await env.popup({ type: "status" })).attachedCount, 1);
  await call("detach_tab", { tabId: "11" }); // B's release
  assert.equal((await env.popup({ type: "status" })).attachedCount, 0);
});
