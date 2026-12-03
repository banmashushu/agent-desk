// Agent Desk bridge authentication helpers (protocol v1), shared by the
// service worker (via importScripts) and offline Node tests (via require).
// Must stay byte-for-byte compatible with internal/chromeuse/bridge_auth.go:
//   MAC = hex(HMAC-SHA256(key, "agent-desk-bridge/v1/" + label + "\n" +
//                              origin + "\n" + instanceId + "\n" +
//                              serverNonce + "\n" + clientNonce))
// Secrets, pairing codes and MACs must never be logged.
(function (root) {
  "use strict";

  const MAC_PREFIX = "agent-desk-bridge/v1/";
  const encoder = new TextEncoder();
  const subtle = root.crypto.subtle;

  function b64urlEncode(bytes) {
    let bin = "";
    for (const b of bytes) bin += String.fromCharCode(b);
    return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  }

  function b64urlDecode(str) {
    if (typeof str !== "string" || !/^[A-Za-z0-9_-]*$/.test(str)) {
      throw new Error("invalid base64url");
    }
    let s = str.replace(/-/g, "+").replace(/_/g, "/");
    while (s.length % 4) s += "=";
    const bin = atob(s);
    const out = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
    return out;
  }

  function toHex(bytes) {
    return Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
  }

  function fromHex(str) {
    if (typeof str !== "string" || str.length % 2 || !/^[0-9a-fA-F]*$/.test(str)) {
      return null;
    }
    const out = new Uint8Array(str.length / 2);
    for (let i = 0; i < out.length; i++) out[i] = parseInt(str.substr(i * 2, 2), 16);
    return out;
  }

  function randomToken(size = 32) {
    const bytes = new Uint8Array(size);
    root.crypto.getRandomValues(bytes);
    return b64urlEncode(bytes);
  }

  // Codes are shown as XXXX-XXXX; the MAC key is the bare upper-case code.
  function normalizePairingCode(code) {
    return String(code || "").toUpperCase().replace(/[^A-Z0-9]/g, "");
  }

  async function bridgeMAC(keyBytes, label, origin, instanceId, serverNonce, clientNonce) {
    const key = await subtle.importKey("raw", keyBytes, { name: "HMAC", hash: "SHA-256" }, false, ["sign"]);
    const msg = MAC_PREFIX + label + "\n" + origin + "\n" + instanceId + "\n" + serverNonce + "\n" + clientNonce;
    const sig = await subtle.sign("HMAC", key, encoder.encode(msg));
    return toHex(new Uint8Array(sig));
  }

  // Constant-time comparison of two hex MACs.
  function macEqual(wantHex, gotHex) {
    const a = fromHex(wantHex);
    const b = fromHex(String(gotHex || "").toLowerCase());
    if (!a || !b || a.length !== b.length || a.length === 0) return false;
    let diff = 0;
    for (let i = 0; i < a.length; i++) diff |= a[i] ^ b[i];
    return diff === 0;
  }

  async function unwrapSecret(codeBytes, wrapped, origin, instanceId, serverNonce, clientNonce) {
    const pad = fromHex(await bridgeMAC(codeBytes, "pair-wrap", origin, instanceId, serverNonce, clientNonce));
    const w = b64urlDecode(wrapped);
    if (!pad || w.length !== 32) throw new Error("invalid wrapped secret");
    const out = new Uint8Array(32);
    for (let i = 0; i < 32; i++) out[i] = w[i] ^ pad[i];
    return out;
  }

  const api = {
    b64urlEncode,
    b64urlDecode,
    randomToken,
    normalizePairingCode,
    bridgeMAC,
    macEqual,
    unwrapSecret,
    encodeText: (s) => encoder.encode(s),
  };
  root.AgentDeskBridgeAuth = api;
  if (typeof module !== "undefined" && module.exports) {
    module.exports = api;
  }
})(typeof self !== "undefined" ? self : globalThis);
