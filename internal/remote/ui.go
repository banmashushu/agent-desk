package remote

const mobileUIHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8"/>
<meta name="viewport" content="width=device-width,initial-scale=1"/>
<title>Agent Desk Remote</title>
<style>
  :root { color-scheme: dark; --bg:#0d1117; --card:#161b22; --bd:#30363d; --tx:#e6edf3; --sub:#8b949e; --pri:#58a6ff; --ok:#3fb950; --warn:#d29922; --err:#f85149; }
  * { box-sizing: border-box; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; }
  body { margin:0; background:var(--bg); color:var(--tx); padding:14px; max-width:720px; margin:auto; }
  header { display:flex; align-items:center; justify-content:space-between; margin-bottom:14px; }
  h1 { font-size:18px; margin:0; }
  .pill { font-size:11px; padding:2px 8px; border-radius:99px; border:1px solid var(--bd); color:var(--sub); }
  .card { background:var(--card); border:1px solid var(--bd); border-radius:12px; padding:12px; margin-bottom:12px; }
  .row { display:flex; align-items:center; gap:8px; flex-wrap:wrap; }
  .title { font-weight:600; font-size:14px; flex:1; }
  .meta { font-size:12px; color:var(--sub); margin-top:4px; word-break:break-all; }
  .reply { font-size:13px; color:#c9d1d9; background:#0d1117; border-radius:8px; padding:8px; margin-top:8px; white-space:pre-wrap; max-height:160px; overflow:auto; }
  .ap { border:1px solid var(--warn); background:rgba(210,153,34,.08); border-radius:8px; padding:10px; margin-top:10px; }
  .ap pre { margin:6px 0; font-size:12px; white-space:pre-wrap; word-break:break-all; color:var(--tx); }
  button { border:1px solid var(--bd); background:#21262d; color:var(--tx); border-radius:8px; padding:7px 12px; font-size:13px; cursor:pointer; }
  button.pri { background:#1f6feb; border-color:#388bfd; color:#fff; font-weight:600; }
  button.ok { background:#238636; border-color:#2ea043; color:#fff; font-weight:600; }
  button.err { background:#da3633; border-color:#f85149; color:#fff; }
  input { width:100%; background:#0d1117; color:var(--tx); border:1px solid var(--bd); border-radius:8px; padding:8px 10px; font-size:14px; }
  .st-working { color:var(--pri); border-color:var(--pri); }
  .st-waiting { color:var(--warn); border-color:var(--warn); }
  .st-done { color:var(--ok); border-color:var(--ok); }
  .st-failed { color:var(--err); border-color:var(--err); }
</style>
</head>
<body>
<header>
  <h1>Agent Desk Remote</h1>
  <span id="status" class="pill">Connecting…</span>
</header>
<div id="authBox" class="card" style="display:none">
  <div class="title">Enter Remote Token</div>
  <div class="row" style="margin-top:8px">
    <input id="tokInput" type="password" placeholder="Paste bearer token from Settings → Remote Approval"/>
    <button class="pri" onclick="saveToken()">Connect</button>
  </div>
</div>
<div id="list"></div>
<script>
const params = new URLSearchParams(location.search);
if (params.get('token')) {
  sessionStorage.setItem('ad_token', params.get('token'));
  history.replaceState({}, '', '/');
}
function token() { return sessionStorage.getItem('ad_token') || ''; }
function saveToken() {
  sessionStorage.setItem('ad_token', document.getElementById('tokInput').value.trim());
  document.getElementById('authBox').style.display = 'none';
  poll();
}
async function api(path, body) {
  const opts = { headers: { 'Authorization': 'Bearer ' + token(), 'Content-Type': 'application/json' } };
  if (body) { opts.method = 'POST'; opts.body = JSON.stringify(body); }
  const res = await fetch(path, opts);
  if (res.status === 401) {
    document.getElementById('authBox').style.display = 'block';
    document.getElementById('status').textContent = 'Auth needed';
    throw new Error('unauthorized');
  }
  return res.json();
}
async function approve(sid, aid, decision) {
  await api('/api/approve', { sessionId: sid, approvalId: aid, decision });
  poll();
}
async function sendFollowup(sid) {
  const el = document.getElementById('msg-' + sid);
  const text = (el.value || '').trim();
  if (!text) return;
  el.value = '';
  await api('/api/send', { sessionId: sid, text });
  poll();
}
async function stopSession(sid) {
  await api('/api/interrupt', { sessionId: sid });
  poll();
}
function esc(s) { return (s||'').replace(/[&<>"]/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c])); }
async function poll() {
  if (!token()) { document.getElementById('authBox').style.display = 'block'; return; }
  try {
    const data = await api('/api/sessions');
    document.getElementById('status').textContent = 'Live · ' + (data.sessions||[]).length + ' sessions';
    const root = document.getElementById('list');
    root.innerHTML = (data.sessions||[]).map(s => {
      const aps = (s.approvals||[]).map(a =>
        '<div class="ap"><div class="title">Approval: ' + esc(a.title) + '</div>' +
        '<pre>' + esc(a.detail) + '</pre><div class="row">' +
        '<button class="ok" onclick="approve(\'' + esc(s.id) + '\',\'' + esc(a.id) + '\',\'allow\')">Allow</button>' +
        (a.canSession ? '<button class="pri" onclick="approve(\'' + esc(s.id) + '\',\'' + esc(a.id) + '\',\'allow_session\')">Allow Session</button>' : '') +
        '<button class="err" onclick="approve(\'' + esc(s.id) + '\',\'' + esc(a.id) + '\',\'deny\')">Deny</button>' +
        '</div></div>'
      ).join('');
      return '<div class="card"><div class="row">' +
        '<span class="pill">' + esc(s.provider) + '</span>' +
        '<span class="title">' + esc(s.title || s.id) + '</span>' +
        '<span class="pill st-' + esc(s.status) + '">' + esc(s.status) + '</span>' +
        (s.status === 'working' ? '<button class="err" onclick="stopSession(\'' + esc(s.id) + '\')">Stop</button>' : '') +
        '</div><div class="meta">' + esc(s.branch ? s.branch + ' · ' : '') + esc(s.cwd) + '</div>' +
        (s.lastReply ? '<div class="reply">' + esc(s.lastReply) + '</div>' : '') +
        aps +
        '<div class="row" style="margin-top:8px"><input id="msg-' + esc(s.id) + '" placeholder="Send follow-up message…"/>' +
        '<button class="pri" onclick="sendFollowup(\'' + esc(s.id) + '\')">Send</button></div></div>';
    }).join('') || '<div class="card">No active sessions yet.</div>';
  } catch (e) {}
}
poll();
setInterval(poll, 2500);
</script>
</body>
</html>`
