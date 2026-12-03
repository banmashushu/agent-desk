function refresh() {
  chrome.runtime.sendMessage({ type: "status" }, (res) => {
    const dot = document.getElementById("dot");
    const status = document.getElementById("statusText");
    const meta = document.getElementById("meta");
    if (!res || !res.connected) {
      dot.classList.remove("on");
      status.textContent = "未连接到 Agent Desk";
      meta.textContent = "请确保 Agent Desk 正在运行并已开启 Chrome Use";
      return;
    }
    dot.classList.add("on");
    status.textContent = "已连接 Agent Desk";
    meta.textContent = `${res.bridgeUrl} · 已接管 ${res.attachedCount || 0} 个标签页`;
  });
}

document.getElementById("reconnect").addEventListener("click", () => {
  chrome.runtime.sendMessage({ type: "reconnect" }, () => setTimeout(refresh, 300));
});

document.getElementById("detach").addEventListener("click", () => {
  chrome.runtime.sendMessage({ type: "detach_all" }, () => setTimeout(refresh, 200));
});

refresh();
