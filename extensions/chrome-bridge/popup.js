const STATE_TEXT = {
  needs_pairing: "需要配对：在 Agent Desk 设置中生成配对码",
  authenticating: "正在验证 Agent Desk…",
  failed: "验证失败，请重新配对",
  disconnected: "未连接到 Agent Desk",
};

function refresh() {
  chrome.runtime.sendMessage({ type: "status" }, (res) => {
    const dot = document.getElementById("dot");
    const status = document.getElementById("statusText");
    const meta = document.getElementById("meta");
    if (!res || !res.connected) {
      dot.classList.remove("on");
      const state = res?.state || "disconnected";
      status.textContent = STATE_TEXT[state] || STATE_TEXT.disconnected;
      if (state === "failed" && res?.error) {
        meta.textContent = `原因：${res.error}`;
      } else if (!res?.paired) {
        meta.textContent = "Agent Desk → 设置 → 自动化 → 生成配对码，然后在上方输入";
      } else {
        meta.textContent = "请确保 Agent Desk 正在运行并已开启 Chrome Use";
      }
      return;
    }
    dot.classList.add("on");
    status.textContent = "已连接并验证 Agent Desk";
    meta.textContent = `${res.bridgeUrl} · 已接管 ${res.attachedCount || 0} 个标签页`;
  });
}

document.getElementById("pair").addEventListener("click", () => {
  const input = document.getElementById("pairCode");
  chrome.runtime.sendMessage({ type: "pair", code: input.value }, (res) => {
    if (res?.ok) {
      input.value = "";
    } else {
      document.getElementById("meta").textContent = "配对码格式应为 XXXX-XXXX";
    }
    setTimeout(refresh, 600);
  });
});

document.getElementById("reconnect").addEventListener("click", () => {
  chrome.runtime.sendMessage({ type: "reconnect" }, () => setTimeout(refresh, 300));
});

document.getElementById("detach").addEventListener("click", () => {
  chrome.runtime.sendMessage({ type: "detach_all" }, () => setTimeout(refresh, 200));
});

refresh();
