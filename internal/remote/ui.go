package remote

const mobileUIHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8"/>
<meta name="viewport" content="width=device-width,initial-scale=1,maximum-scale=1,viewport-fit=cover"/>
<title>Agent Desk Mobile</title>
<style>
  :root {
    color-scheme: dark;
    --bg:#0d1117; --card:#161b22; --card2:#1c2128; --bd:#30363d;
    --tx:#e6edf3; --sub:#8b949e; --pri:#58a6ff; --pri-bg:#1f6feb;
    --ok:#3fb950; --ok-bg:#238636; --warn:#d29922; --err:#f85149; --err-bg:#da3633;
  }
  * { box-sizing: border-box; font-family: -apple-system, BlinkMacSystemFont, "SF Pro Text", "Segoe UI", sans-serif; }
  html, body { margin:0; height:100%; background:var(--bg); color:var(--tx); }
  body { display:flex; flex-direction:column; max-width:780px; margin:0 auto; }
  header.top {
    position:sticky; top:0; z-index:10; background:rgba(13,17,23,.94); backdrop-filter:blur(10px);
    border-bottom:1px solid var(--bd); padding:10px 14px; display:flex; align-items:center; gap:8px;
  }
  h1 { font-size:16px; margin:0; font-weight:700; flex:1; white-space:nowrap; overflow:hidden; text-overflow:ellipsis; }
  main { flex:1; overflow-y:auto; padding:12px 14px 20px; -webkit-overflow-scrolling:touch; }
  .pill { font-size:11px; padding:2px 8px; border-radius:99px; border:1px solid var(--bd); color:var(--sub); white-space:nowrap; }
  .st-working { color:var(--pri); border-color:var(--pri); }
  .st-waiting { color:var(--warn); border-color:var(--warn); background:rgba(210,153,34,.12); }
  .st-done { color:var(--ok); border-color:var(--ok); }
  .st-failed { color:var(--err); border-color:var(--err); }
  .card { background:var(--card); border:1px solid var(--bd); border-radius:12px; padding:12px; margin-bottom:10px; }
  .card.tap { cursor:pointer; transition:border-color .15s; }
  .card.tap:active { border-color:var(--pri); }
  .row { display:flex; align-items:center; gap:8px; flex-wrap:wrap; }
  .title { font-weight:600; font-size:14px; flex:1; min-width:0; overflow:hidden; text-overflow:ellipsis; white-space:nowrap; }
  .meta { font-size:11.5px; color:var(--sub); margin-top:4px; word-break:break-all; }
  .snippet { font-size:12.5px; color:#b1bac4; margin-top:6px; display:-webkit-box; -webkit-line-clamp:3; -webkit-box-orient:vertical; overflow:hidden; white-space:pre-wrap; }
  button {
    border:1px solid var(--bd); background:#21262d; color:var(--tx);
    border-radius:8px; padding:7px 12px; font-size:13px; cursor:pointer; touch-action:manipulation;
  }
  button.sm { padding:5px 9px; font-size:12px; }
  button.pri { background:var(--pri-bg); border-color:#388bfd; color:#fff; font-weight:600; }
  button.ok { background:var(--ok-bg); border-color:#2ea043; color:#fff; font-weight:600; }
  button.err { background:var(--err-bg); border-color:var(--err); color:#fff; }
  button.active { border-color:var(--pri); color:var(--pri); background:rgba(88,166,255,.12); }
  button:disabled { opacity:.5; cursor:not-allowed; }
  input, select, textarea {
    width:100%; background:#0d1117; color:var(--tx); border:1px solid var(--bd);
    border-radius:8px; padding:8px 10px; font-size:14px; outline:none;
  }
  input:focus, select:focus, textarea:focus { border-color:var(--pri); }
  label.fld { display:block; font-size:12px; color:var(--sub); margin:10px 0 4px; font-weight:600; }
  .tabs { display:flex; gap:6px; margin-bottom:10px; }
  .tabs button { flex:1; }
  /* Conversation view */
  .msg { margin-bottom:10px; max-width:100%; }
  .msg-user {
    background:#1f324d; border:1px solid #2b4c7e; border-radius:12px 12px 4px 12px;
    padding:9px 12px; font-size:13.5px; white-space:pre-wrap; word-break:break-word;
  }
  .msg-agent {
    background:var(--card); border:1px solid var(--bd); border-radius:12px 12px 12px 4px;
    padding:10px 12px; font-size:13.5px; line-height:1.5; white-space:pre-wrap; word-break:break-word;
  }
  .msg-note { font-size:12px; color:var(--sub); padding:6px 10px; border-left:2px solid var(--bd); white-space:pre-wrap; }
  details.tool {
    background:var(--card2); border:1px solid var(--bd); border-radius:8px;
    padding:6px 10px; margin-bottom:8px; font-size:12px;
  }
  details.tool.failed { border-color:var(--err); }
  details.tool summary { cursor:pointer; color:var(--sub); font-family:ui-monospace,SFMono-Regular,Menlo,monospace; white-space:nowrap; overflow:hidden; text-overflow:ellipsis; }
  details.tool pre { margin:8px 0 0; white-space:pre-wrap; word-break:break-all; font-size:11.5px; color:#c9d1d9; max-height:220px; overflow:auto; }
  .live-dot { display:inline-block; width:8px; height:8px; border-radius:50%; background:var(--pri); margin-right:6px; animation:pulse 1.2s infinite; }
  @keyframes pulse { 0%,100%{opacity:1} 50%{opacity:.25} }
  .steps { background:var(--card); border:1px solid var(--bd); border-radius:10px; padding:8px 10px; margin-bottom:10px; font-size:12px; }
  .step-row { display:flex; gap:6px; padding:2px 0; color:var(--sub); }
  .step-row.done { color:var(--ok); }
  .step-row.in_progress { color:var(--pri); font-weight:600; }
  .ap { border:1px solid var(--warn); background:rgba(210,153,34,.09); border-radius:10px; padding:10px 12px; margin:10px 0; }
  .ap pre { margin:6px 0; font-size:12px; white-space:pre-wrap; word-break:break-all; background:#0d1117; padding:8px; border-radius:6px; }
  .q-opt { display:block; width:100%; text-align:left; margin:5px 0; }
  .composer {
    position:sticky; bottom:0; z-index:10; background:rgba(13,17,23,.96); backdrop-filter:blur(10px);
    border-top:1px solid var(--bd); padding:10px 14px calc(10px + env(safe-area-inset-bottom));
    display:flex; gap:8px; align-items:flex-end;
  }
  .composer textarea { flex:1; min-height:40px; max-height:130px; resize:none; line-height:1.35; }
  /* Diff viewer */
  .file-row { display:flex; align-items:center; gap:8px; padding:7px 10px; background:var(--card); border:1px solid var(--bd); border-radius:8px; margin-bottom:6px; font-size:12.5px; font-family:ui-monospace,monospace; }
  .diff-box { background:#0b0f14; border:1px solid var(--bd); border-radius:8px; padding:8px; font-family:ui-monospace,monospace; font-size:11.5px; overflow-x:auto; white-space:pre; line-height:1.45; }
  .d-add { color:#7ee787; background:rgba(46,160,67,.15); display:block; }
  .d-del { color:#ffa198; background:rgba(248,81,73,.15); display:block; }
  .d-hunk { color:#79c0ff; display:block; }
  /* Modal */
  .backdrop { position:fixed; inset:0; background:rgba(0,0,0,.65); z-index:30; display:none; align-items:flex-end; justify-content:center; }
  .backdrop.open { display:flex; }
  .sheet {
    width:100%; max-width:680px; max-height:90vh; overflow-y:auto;
    background:var(--card); border:1px solid var(--bd); border-radius:16px 16px 0 0;
    padding:16px 16px calc(18px + env(safe-area-inset-bottom));
  }
  .chips { display:flex; gap:6px; flex-wrap:wrap; }
  .chk { display:flex; align-items:center; gap:8px; font-size:13px; margin-top:10px; }
  .chk input { width:auto; }
  .toast { position:fixed; bottom:74px; left:50%; transform:translateX(-50%); background:#21262d; border:1px solid var(--pri); color:var(--tx); padding:8px 14px; border-radius:99px; font-size:12.5px; z-index:40; display:none; }
</style>
</head>
<body>
<header class="top" id="hdr">
  <button id="backBtn" class="sm" style="display:none" onclick="goList()">← Back</button>
  <h1 id="hdrTitle">Agent Desk</h1>
  <span id="hdrStatus" class="pill">Connecting…</span>
  <button id="newBtn" class="sm pri" onclick="openNewModal()">+ New</button>
</header>

<main id="main">
  <div id="authBox" class="card" style="display:none">
    <div class="title">Connect to Agent Desk</div>
    <div class="meta">Scan the QR code in Settings → Remote Approval, or paste the access token below.</div>
    <div class="row" style="margin-top:10px">
      <input id="tokInput" type="password" placeholder="Paste bearer token…"/>
      <button class="pri" onclick="saveToken()">Connect</button>
    </div>
  </div>
  <div id="viewList"></div>
  <div id="viewDetail" style="display:none"></div>
</main>

<div id="composerBar" class="composer" style="display:none">
  <textarea id="chatInput" rows="1" placeholder="Send instruction or follow-up…"></textarea>
  <button id="sendBtn" class="pri" onclick="sendDetailMsg()">Send</button>
</div>

<div id="newModal" class="backdrop" onclick="if(event.target===this)closeNewModal()">
  <div class="sheet">
    <div class="row" style="margin-bottom:8px">
      <div class="title" style="font-size:16px">New Remote Task</div>
      <button class="sm" onclick="closeNewModal()">Close</button>
    </div>
    <label class="fld">AI Engine</label>
    <div id="newProviders" class="chips"></div>

    <label class="fld">Project Workspace</label>
    <select id="newWorkspaceSel" onchange="onWorkspacePick()"></select>
    <input id="newCwdInput" style="margin-top:6px" placeholder="/path/to/repository"/>

    <div class="row">
      <label class="chk"><input id="newWorktree" type="checkbox" checked/> Isolated Git Worktree</label>
      <label class="chk"><input id="newPlanMode" type="checkbox"/> Plan Mode (read-only)</label>
    </div>

    <label class="fld">Task Prompt</label>
    <textarea id="newPrompt" rows="4" placeholder="Describe what you want the agent to investigate or implement…"></textarea>
    <div id="newErr" class="meta" style="color:var(--err);margin-top:6px"></div>

    <div class="row" style="margin-top:12px;justify-content:flex-end">
      <button onclick="closeNewModal()">Cancel</button>
      <button id="launchBtn" class="pri" onclick="launchNewTask()">Launch Task</button>
    </div>
  </div>
</div>

<div id="toast" class="toast"></div>

<script>
const params = new URLSearchParams(location.search);
if (params.get('token')) {
  sessionStorage.setItem('ad_token', params.get('token'));
  history.replaceState({}, '', '/');
}
let state = {
  meta: null,
  sessions: [],
  activeID: null,
  detail: null,
  tab: 'chat', // 'chat' | 'changes'
  selectedProvider: '',
  qAnswers: {}, // approvalId -> { qId: [values] }
  lastRenderKey: ''
};

function token() { return sessionStorage.getItem('ad_token') || ''; }
function toast(msg) {
  const el = document.getElementById('toast');
  el.textContent = msg;
  el.style.display = 'block';
  clearTimeout(el._t);
  el._t = setTimeout(() => el.style.display = 'none', 2600);
}
function saveToken() {
  sessionStorage.setItem('ad_token', document.getElementById('tokInput').value.trim());
  document.getElementById('authBox').style.display = 'none';
  loadMeta();
  poll();
}
function esc(s) {
  return (s || '').replace(/[&<>"]/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]));
}
async function api(path, body) {
  const opts = { headers: { 'Authorization': 'Bearer ' + token(), 'Content-Type': 'application/json' } };
  if (body !== undefined) { opts.method = 'POST'; opts.body = JSON.stringify(body); }
  const res = await fetch(path, opts);
  if (res.status === 401) {
    document.getElementById('authBox').style.display = 'block';
    document.getElementById('hdrStatus').textContent = 'Auth needed';
    throw new Error('unauthorized');
  }
  if (!res.ok) {
    const txt = await res.text();
    throw new Error(txt || ('HTTP ' + res.status));
  }
  return res.json();
}

async function loadMeta() {
  if (!token()) return;
  try {
    state.meta = await api('/api/meta');
    if (state.meta.providers && state.meta.providers.length && !state.selectedProvider) {
      state.selectedProvider = state.meta.providers[0].id;
    }
    document.getElementById('newBtn').style.display = state.meta.canCreate ? '' : 'none';
  } catch (e) {}
}

function goList() {
  state.activeID = null;
  state.detail = null;
  state.lastRenderKey = '';
  document.getElementById('backBtn').style.display = 'none';
  document.getElementById('newBtn').style.display = (state.meta && !state.meta.canCreate) ? 'none' : '';
  document.getElementById('viewDetail').style.display = 'none';
  document.getElementById('composerBar').style.display = 'none';
  document.getElementById('viewList').style.display = 'block';
  document.getElementById('hdrTitle').textContent = 'Agent Desk';
  poll();
}

function openSession(id) {
  state.activeID = id;
  state.tab = 'chat';
  state.detail = null;
  state.lastRenderKey = '';
  document.getElementById('backBtn').style.display = '';
  document.getElementById('newBtn').style.display = 'none';
  document.getElementById('viewList').style.display = 'none';
  document.getElementById('viewDetail').style.display = 'block';
  document.getElementById('composerBar').style.display = 'flex';
  document.getElementById('viewDetail').innerHTML = '<div class="card">Loading session…</div>';
  pollDetail(true);
}

async function poll() {
  if (!token()) {
    document.getElementById('authBox').style.display = 'block';
    return;
  }
  if (state.activeID) {
    await pollDetail(false);
    return;
  }
  try {
    const data = await api('/api/sessions');
    state.sessions = data.sessions || [];
    document.getElementById('hdrStatus').textContent = state.sessions.length + ' sessions';
    document.getElementById('hdrStatus').className = 'pill';
    renderList();
  } catch (e) {}
}

function renderList() {
  const root = document.getElementById('viewList');
  if (!state.sessions.length) {
    root.innerHTML = '<div class="card"><div class="title">No active sessions yet</div><div class="meta">Tap "+ New" to launch a coding task on your computer.</div></div>';
    return;
  }
  let html = '';
  const waiting = state.sessions.filter(s => (s.approvals || []).length > 0);
  if (waiting.length) {
    html += '<div class="ap"><div class="title">Waiting for your input (' + waiting.length + ')</div>' +
      waiting.map(s => '<div class="row" style="margin-top:8px"><span class="pill">' + esc(s.provider) + '</span>' +
      '<span class="title">' + esc(s.title || s.id) + '</span>' +
      '<button class="sm ok" onclick="openSession(\'' + esc(s.id) + '\')">Take Over</button></div>').join('') +
      '</div>';
  }
  html += state.sessions.map(s => {
    const apCount = (s.approvals || []).length;
    return '<div class="card tap" onclick="openSession(\'' + esc(s.id) + '\')">' +
      '<div class="row">' +
      '<span class="pill">' + esc(s.provider) + '</span>' +
      (s.planMode ? '<span class="pill">Plan</span>' : '') +
      '<span class="title">' + esc(s.title || s.id) + '</span>' +
      '<span class="pill st-' + esc(s.status) + '">' + esc(s.status) + '</span>' +
      '</div>' +
      '<div class="meta">' + esc(s.branch ? s.branch + ' · ' : '') + esc(s.cwd) +
      (apCount ? ' · <strong style="color:var(--warn)">' + apCount + ' waiting</strong>' : '') + '</div>' +
      (s.lastReply ? '<div class="snippet">' + esc(s.lastReply) + '</div>' : '') +
      '</div>';
  }).join('');
  root.innerHTML = html;
}

async function pollDetail(forceScroll) {
  if (!state.activeID) return;
  try {
    const refresh = state.tab === 'changes' ? '&refreshChanges=1' : '';
    const d = await api('/api/session?id=' + encodeURIComponent(state.activeID) + refresh);
    state.detail = d;
    const s = d.session;
    document.getElementById('hdrTitle').textContent = s.title || s.id;
    const stEl = document.getElementById('hdrStatus');
    stEl.textContent = s.provider + ' · ' + s.status;
    stEl.className = 'pill st-' + s.status;
    renderDetail(forceScroll);
  } catch (e) {}
}

function setDetailTab(tab) {
  state.tab = tab;
  state.lastRenderKey = '';
  renderDetail(false);
  if (tab === 'changes') pollDetail(false);
}

function renderDetail(forceScroll) {
  const d = state.detail;
  if (!d) return;
  const s = d.session;
  const files = (d.changes && d.changes.files) || [];
  const mainEl = document.getElementById('main');
  const nearBottom = (mainEl.scrollHeight - mainEl.scrollTop - mainEl.clientHeight) < 120;

  let html = '<div class="row" style="margin-bottom:10px">' +
    '<span class="meta" style="flex:1;margin:0">' + esc(s.branch ? s.branch + ' · ' : '') + esc(s.cwd) + '</span>' +
    (d.canControl ? '<button class="sm ' + (s.planMode ? 'active' : '') + '" onclick="togglePlanMode()">Plan ' + (s.planMode ? 'ON' : 'OFF') + '</button>' : '') +
    (s.status === 'working' ? '<button class="sm err" onclick="stopActive()">Stop</button>' : '') +
    '</div>';

  html += '<div class="tabs">' +
    '<button class="sm ' + (state.tab === 'chat' ? 'active' : '') + '" onclick="setDetailTab(\'chat\')">Chat</button>' +
    '<button class="sm ' + (state.tab === 'changes' ? 'active' : '') + '" onclick="setDetailTab(\'changes\')">Changes (' + files.length + ')</button>' +
    '</div>';

  if (state.tab === 'changes') {
    html += renderChanges(d.changes);
  } else {
    if (d.steps && d.steps.length) {
      html += '<div class="steps">' + d.steps.map(st => {
        const icon = st.status === 'done' ? '✓' : (st.status === 'in_progress' ? '●' : '○');
        return '<div class="step-row ' + esc(st.status) + '"><span>' + icon + '</span><span>' + esc(st.title) + '</span></div>';
      }).join('') + '</div>';
    }
    const items = d.items || [];
    for (const it of items) {
      html += renderItem(it, false);
    }
    if (d.live) {
      html += renderItem(d.live, true);
    }
    for (const ap of (s.approvals || [])) {
      html += renderApproval(s.id, ap);
    }
    if (!items.length && !d.live) {
      html += '<div class="card"><div class="meta">No messages yet. Send an instruction below to start.</div></div>';
    }
  }

  // Avoid clobbering active typing inside question inputs if nothing changed.
  const key = state.tab + '|' + JSON.stringify([s.status, s.planMode, itemsCount(d), d.live && d.live.text, s.approvals, files.length, d.changes && d.changes.patch && d.changes.patch.length]);
  if (key !== state.lastRenderKey) {
    state.lastRenderKey = key;
    document.getElementById('viewDetail').innerHTML = html;
    if (state.tab === 'chat' && (forceScroll || nearBottom)) {
      mainEl.scrollTop = mainEl.scrollHeight;
    }
  }
}

function itemsCount(d) {
  return (d.items || []).length + ':' + ((d.items || []).map(x => (x.text || '').length).join(','));
}

function renderItem(it, isLive) {
  const pulse = isLive ? '<span class="live-dot"></span>' : '';
  if (it.kind === 'user') {
    return '<div class="msg"><div class="msg-user">' + esc(it.text) + '</div></div>';
  }
  if (it.kind === 'agent') {
    return '<div class="msg"><div class="msg-agent">' + pulse + esc(it.text) + '</div></div>';
  }
  if (it.kind === 'tool' || it.kind === 'thinking') {
    const label = it.kind === 'thinking' ? 'Thinking' : (it.title || 'Tool');
    return '<details class="tool ' + (it.failed ? 'failed' : '') + '"><summary>' + pulse + '▸ ' + esc(label) + '</summary>' +
      (it.text ? '<pre>' + esc(it.text) + '</pre>' : '') + '</details>';
  }
  return '<div class="msg"><div class="msg-note">' + (it.title ? '<strong>' + esc(it.title) + '</strong>\n' : '') + esc(it.text) + '</div></div>';
}

function renderApproval(sid, ap) {
  if (ap.kind === 'question' && ap.questions && ap.questions.length) {
    const qs = ap.questions.map(q => {
      const picked = (state.qAnswers[ap.id] && state.qAnswers[ap.id][q.id]) || [];
      const opts = (q.options || []).map(o => {
        const on = picked.includes(o.label);
        return '<button class="q-opt sm ' + (on ? 'active' : '') + '" onclick="pickQOpt(\'' + esc(ap.id) + '\',\'' + esc(q.id) + '\',' + JSON.stringify(o.label) + ',' + (!!q.multiSelect) + ')">' +
          '<strong>' + esc(o.label) + '</strong>' + (o.description ? ' — <span style="color:var(--sub)">' + esc(o.description) + '</span>' : '') + '</button>';
      }).join('');
      const otherInput = q.allowOther ? '<input style="margin-top:6px" placeholder="Or type custom answer…" onchange="setQOther(\'' + esc(ap.id) + '\',\'' + esc(q.id) + '\',this.value)"/>' : '';
      return '<div style="margin-top:8px"><div style="font-size:13px;font-weight:600">' + esc(q.header ? q.header + ': ' : '') + esc(q.text) + '</div>' + opts + otherInput + '</div>';
    }).join('');
    return '<div class="ap"><div class="title">Agent Question</div>' + qs +
      '<div class="row" style="margin-top:10px"><button class="pri" onclick="submitQuestion(\'' + esc(sid) + '\',\'' + esc(ap.id) + '\')">Submit Answer</button></div></div>';
  }
  return '<div class="ap"><div class="title">Approval: ' + esc(ap.title) + '</div>' +
    (ap.detail ? '<pre>' + esc(ap.detail) + '</pre>' : '') +
    '<div class="row">' +
    '<button class="ok" onclick="approve(\'' + esc(sid) + '\',\'' + esc(ap.id) + '\',\'allow\')">Allow</button>' +
    (ap.canSession ? '<button class="pri" onclick="approve(\'' + esc(sid) + '\',\'' + esc(ap.id) + '\',\'allow_session\')">Allow Session</button>' : '') +
    '<button class="err" onclick="approve(\'' + esc(sid) + '\',\'' + esc(ap.id) + '\',\'deny\')">Deny</button>' +
    '</div></div>';
}

function pickQOpt(aid, qid, label, multi) {
  if (!state.qAnswers[aid]) state.qAnswers[aid] = {};
  let cur = state.qAnswers[aid][qid] || [];
  if (multi) {
    cur = cur.includes(label) ? cur.filter(x => x !== label) : cur.concat([label]);
  } else {
    cur = [label];
  }
  state.qAnswers[aid][qid] = cur;
  state.lastRenderKey = '';
  renderDetail(false);
}
function setQOther(aid, qid, val) {
  if (!state.qAnswers[aid]) state.qAnswers[aid] = {};
  val = (val || '').trim();
  if (val) state.qAnswers[aid][qid] = [val];
}
async function submitQuestion(sid, aid) {
  try {
    await api('/api/answer', { sessionId: sid, approvalId: aid, answers: state.qAnswers[aid] || {} });
    delete state.qAnswers[aid];
    toast('Answer sent');
    pollDetail(true);
  } catch (e) { toast(e.message); }
}

function renderChanges(ch) {
  if (!ch || !ch.files || !ch.files.length) {
    return '<div class="card"><div class="meta">No file changes in this workspace yet.</div></div>';
  }
  let html = ch.files.map(f =>
    '<div class="file-row"><span style="flex:1;overflow:hidden;text-overflow:ellipsis">' + esc(f.path) + '</span>' +
    '<span style="color:var(--ok)">+' + f.added + '</span><span style="color:var(--err)">-' + f.deleted + '</span></div>'
  ).join('');
  if (ch.patch) {
    const lines = ch.patch.split('\n').map(l => {
      if (l.startsWith('+') && !l.startsWith('+++')) return '<span class="d-add">' + esc(l) + '</span>';
      if (l.startsWith('-') && !l.startsWith('---')) return '<span class="d-del">' + esc(l) + '</span>';
      if (l.startsWith('@@') || l.startsWith('diff ')) return '<span class="d-hunk">' + esc(l) + '</span>';
      return esc(l) + '\n';
    }).join('');
    html += '<div class="diff-box">' + lines + '</div>';
  }
  return html;
}

async function approve(sid, aid, decision) {
  try {
    await api('/api/approve', { sessionId: sid, approvalId: aid, decision });
    toast('Decision sent');
    pollDetail(false);
  } catch (e) { toast(e.message); }
}

async function togglePlanMode() {
  if (!state.detail) return;
  const next = !state.detail.session.planMode;
  try {
    await api('/api/mode', { sessionId: state.activeID, planMode: next });
    toast(next ? 'Plan mode enabled' : 'Exited Plan mode');
    pollDetail(false);
  } catch (e) { toast(e.message); }
}

async function stopActive() {
  try {
    await api('/api/interrupt', { sessionId: state.activeID });
    toast('Stop requested');
    pollDetail(false);
  } catch (e) { toast(e.message); }
}

async function sendDetailMsg() {
  const el = document.getElementById('chatInput');
  const text = (el.value || '').trim();
  if (!text || !state.activeID) return;
  el.value = '';
  try {
    await api('/api/send', { sessionId: state.activeID, text });
    pollDetail(true);
  } catch (e) {
    el.value = text;
    toast(e.message);
  }
}

/* New Task Modal */
async function openNewModal() {
  if (!state.meta) await loadMeta();
  const m = state.meta || { providers: [], workspaces: [], defaultWorktree: true };
  if (!state.selectedProvider && m.providers.length) state.selectedProvider = m.providers[0].id;
  renderNewProviders();
  const sel = document.getElementById('newWorkspaceSel');
  sel.innerHTML = (m.workspaces || []).map(w => '<option value="' + esc(w.path) + '">' + esc(w.name + ' — ' + w.path) + '</option>').join('') +
    '<option value="">Custom path…</option>';
  if (m.workspaces && m.workspaces.length) {
    sel.value = m.workspaces[0].path;
    document.getElementById('newCwdInput').value = m.workspaces[0].path;
  }
  document.getElementById('newWorktree').checked = m.defaultWorktree !== false;
  document.getElementById('newPlanMode').checked = false;
  document.getElementById('newErr').textContent = '';
  document.getElementById('newModal').classList.add('open');
}
function closeNewModal() { document.getElementById('newModal').classList.remove('open'); }
function onWorkspacePick() {
  const v = document.getElementById('newWorkspaceSel').value;
  if (v) document.getElementById('newCwdInput').value = v;
}
function renderNewProviders() {
  const ps = (state.meta && state.meta.providers) || [];
  document.getElementById('newProviders').innerHTML = ps.map(p =>
    '<button class="sm ' + (state.selectedProvider === p.id ? 'active' : '') + '" onclick="state.selectedProvider=\'' + esc(p.id) + '\';renderNewProviders()">' + esc(p.name) + '</button>'
  ).join('');
}
async function launchNewTask() {
  const cwd = document.getElementById('newCwdInput').value.trim();
  const prompt = document.getElementById('newPrompt').value.trim();
  const worktree = document.getElementById('newWorktree').checked;
  const planMode = document.getElementById('newPlanMode').checked;
  const errEl = document.getElementById('newErr');
  if (!cwd) { errEl.textContent = 'Please select or enter a workspace path.'; return; }
  errEl.textContent = '';
  const btn = document.getElementById('launchBtn');
  btn.disabled = true;
  try {
    const res = await api('/api/session/new', { provider: state.selectedProvider, cwd, prompt, worktree, planMode });
    document.getElementById('newPrompt').value = '';
    closeNewModal();
    toast('Task started');
    openSession(res.sessionId);
  } catch (e) {
    errEl.textContent = e.message;
  } finally {
    btn.disabled = false;
  }
}

loadMeta();
poll();
setInterval(poll, 2000);
</script>
</body>
</html>`
