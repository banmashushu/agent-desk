# Agent Desk Chrome Bridge

Zero-dependency Manifest V3 Chrome extension that connects your **existing main Chrome browser** (including already-open tabs and SSO / Okta login sessions) to Agent Desk over loopback WebSocket (`ws://127.0.0.1:19222/bridge`).

## Install (10 seconds)
1. Open `chrome://extensions` in your main Chrome browser.
2. Enable **Developer mode** (top-right toggle).
3. Click **Load unpacked** and select this folder (`extensions/chrome-bridge`).
4. Once loaded, the extension badge turns green (`ON`). Any Chrome Use tool in Agent Desk automatically attaches to your main Chrome tabs, shows Chrome's native **“Agent Desk” started debugging this browser [Cancel]** bar, renders a glowing virtual pointer inside the controlled tab, and streams a live preview card into Agent Desk.

## Pairing (required once per extension instance)
The bridge only accepts the extension instance you authorize, and the extension only obeys a desktop that proves the same pairing:

1. In Agent Desk open **Settings → Automation → Chrome Use** and click **Pair Extension**; a one-time code `XXXX-XXXX` (valid 5 minutes) appears.
2. Click the Agent Desk extension icon, type the code, and press **配对**. The badge turns green (`ON`) once both sides verify each other.
3. Later reconnects authenticate automatically with the stored per-instance secret (HMAC-SHA256 challenge/response over fresh nonces, bound to this extension's `chrome-extension://<id>` origin). A connection that has not authenticated never replaces the current one.
4. **Unpair** in Agent Desk revokes the instance. Re-pair after reinstalling the extension or loading it from a different folder (its extension ID changes).

The badge shows `PAIR` when pairing is needed or verification failed. Credentials and codes are never logged. Offline protocol tests: `node --test extensions/chrome-bridge-tests/*.test.js`.
