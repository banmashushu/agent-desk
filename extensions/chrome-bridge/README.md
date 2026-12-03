# Agent Desk Chrome Bridge

Zero-dependency Manifest V3 Chrome extension that connects your **existing main Chrome browser** (including already-open tabs and SSO / Okta login sessions) to Agent Desk over loopback WebSocket (`ws://127.0.0.1:19222/bridge`).

## Install (10 seconds)
1. Open `chrome://extensions` in your main Chrome browser.
2. Enable **Developer mode** (top-right toggle).
3. Click **Load unpacked** and select this folder (`extensions/chrome-bridge`).
4. Once loaded, the extension badge turns green (`ON`). Any Chrome Use tool in Agent Desk automatically attaches to your main Chrome tabs, shows Chrome's native **“Agent Desk” started debugging this browser [Cancel]** bar, renders a glowing virtual pointer inside the controlled tab, and streams a live preview card into Agent Desk.
