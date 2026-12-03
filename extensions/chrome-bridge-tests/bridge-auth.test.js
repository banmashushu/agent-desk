// Offline tests for extensions/chrome-bridge/bridge-auth.js (node --test).
// The golden vectors are shared with internal/chromeuse/bridge_auth_test.go
// so both sides of the bridge compute identical proofs.
"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const path = require("node:path");
const Auth = require(path.join(__dirname, "..", "chrome-bridge", "bridge-auth.js"));

const ORIGIN = "chrome-extension://abcdefghijklmnopabcdefghijklmnop";
const INSTANCE = "instance-fixture-0001";
const NS = "server-nonce-fixture-000000000001";
const NC = "client-nonce-fixture-000000000001";
const SECRET = Uint8Array.from({ length: 32 }, (_, i) => i);
const CODE = "ABCD2345";

test("reconnect proofs match the shared golden vectors", async () => {
  assert.equal(
    await Auth.bridgeMAC(SECRET, "client", ORIGIN, INSTANCE, NS, NC),
    "35f8b552a0f4dfcd08e733fe1c3563df7cdb8cd30dc8ccec4fd23dbe1a953869",
  );
  assert.equal(
    await Auth.bridgeMAC(SECRET, "server", ORIGIN, INSTANCE, NS, NC),
    "7d3b9a4033d9dea811daf8837c2dfd78b2994b51ebacf5dc539bf789a41f4965",
  );
});

test("pairing proof and secret unwrap match the shared golden vectors", async () => {
  const codeKey = Auth.encodeText(Auth.normalizePairingCode("abcd-2345"));
  assert.equal(
    await Auth.bridgeMAC(codeKey, "pair-client", ORIGIN, INSTANCE, NS, NC),
    "b632a88520ffbe6edd5ebadce532ed4dade0e08375ae3b4d9c09a2f81a23b330",
  );
  const secret = await Auth.unwrapSecret(codeKey, "dCQ8_O3Lq80pCd452UaUiH_72h7WDVHO4-5JCPhJmB8", ORIGIN, INSTANCE, NS, NC);
  assert.deepEqual(Array.from(secret), Array.from(SECRET));
});

test("server proof from another key or transcript is rejected", async () => {
  const good = await Auth.bridgeMAC(SECRET, "server", ORIGIN, INSTANCE, NS, NC);
  const otherKey = new Uint8Array(32).fill(7);
  assert.equal(Auth.macEqual(good, await Auth.bridgeMAC(otherKey, "server", ORIGIN, INSTANCE, NS, NC)), false);
  // A client proof replayed as a server proof must not verify.
  assert.equal(Auth.macEqual(good, await Auth.bridgeMAC(SECRET, "client", ORIGIN, INSTANCE, NS, NC)), false);
  assert.equal(Auth.macEqual(good, ""), false);
  assert.equal(Auth.macEqual(good, "zz"), false);
  assert.equal(Auth.macEqual(good, good.toUpperCase()), true);
});

test("pairing codes normalize and tokens are base64url", () => {
  assert.equal(Auth.normalizePairingCode(" abcd-2345 "), CODE);
  const tok = Auth.randomToken(24);
  assert.match(tok, /^[A-Za-z0-9_-]{32}$/);
  assert.deepEqual(Array.from(Auth.b64urlDecode(Auth.b64urlEncode(SECRET))), Array.from(SECRET));
});
