const state = {
  tvs: [],
  selectedIds: new Set(),
  server: null,
  casting: false,
  stream: null,
  castWs: null,
  adminWs: null,
  heartbeatTimer: null,
  captureLoopRunning: false,
  bytesSentWindow: 0,
  framesSentWindow: 0,
};

const el = (id) => document.getElementById(id);

function showToast(msg) {
  const t = el("toast");
  t.textContent = msg;
  t.classList.remove("hidden");
  clearTimeout(showToast._timer);
  showToast._timer = setTimeout(() => t.classList.add("hidden"), 3200);
}

el("btnThemeSwitch").onclick = () => {
  const cur = document.documentElement.getAttribute("data-theme") === "dark" ? "dark" : "light";
  const next = cur === "dark" ? "light" : "dark";
  document.documentElement.setAttribute("data-theme", next);
  localStorage.setItem("vexel_theme", next);
};

// Default friendly device label
el("casterLabel").value = localStorage.getItem("vexel_caster_label") || detectDefaultLabel();
el("casterLabel").onchange = (e) => localStorage.setItem("vexel_caster_label", e.target.value.trim());

function detectDefaultLabel() {
  const ua = navigator.userAgent || "";
  if (ua.includes("Macintosh")) return "MacBook Screen";
  if (ua.includes("Windows")) return "Windows PC";
  if (ua.includes("Linux")) return "Linux Desktop";
  return "Device Screen";
}

function checkCaptureSupport(serverInfo) {
  const notice = el("httpsNotice");
  const isLocal = location.hostname === "localhost" || location.hostname === "127.0.0.1" || location.hostname === "::1";
  if (!window.isSecureContext && !isLocal) {
    const target = serverInfo?.tlsCastUrl || `https://${location.hostname}:8443/cast/`;
    notice.innerHTML = `
      <div>
        <strong>HTTPS required for screen capture on LAN:</strong> Browsers only allow screen sharing over <code>https://</code> on non-localhost addresses.
      </div>
      <a class="pill-btn brand xs" href="${escapeAttr(target)}">Switch to HTTPS Cast URL →</a>
    `;
    notice.classList.remove("hidden");
    return false;
  }
  if (!navigator.mediaDevices || typeof navigator.mediaDevices.getDisplayMedia !== "function") {
    notice.innerHTML = `<div><strong>Screen capture unavailable:</strong> Open this page in a desktop browser (Chrome, Edge, Safari, Firefox) to share your screen, window, or tab.</div>`;
    notice.classList.remove("hidden");
    return false;
  }
  notice.classList.add("hidden");
  return true;
}

async function loadState() {
  const res = await fetch("/api/state");
  if (res.status === 401) {
    el("wsStatus").textContent = "Locked";
    el("authModal").classList.remove("hidden");
    return false;
  }
  const data = await res.json();
  state.tvs = data.tvs || [];
  state.server = data.server;
  checkCaptureSupport(state.server);
  renderTVs();
  return true;
}

function connectAdminWS() {
  if (state.adminWs && (state.adminWs.readyState === WebSocket.OPEN || state.adminWs.readyState === WebSocket.CONNECTING)) {
    return;
  }
  const proto = location.protocol === "https:" ? "wss:" : "ws:";
  const ws = new WebSocket(`${proto}//${location.host}/ws/admin`);
  state.adminWs = ws;
  ws.onopen = () => {
    el("wsDot").classList.add("live");
    el("wsStatus").textContent = "Ready";
  };
  ws.onmessage = (ev) => {
    try {
      const msg = JSON.parse(ev.data);
      if (msg.type === "state") {
        state.tvs = msg.tvs || [];
        renderTVs();
      }
    } catch (_) {}
  };
  ws.onclose = () => {
    el("wsDot").classList.remove("live");
    state.adminWs = null;
    if (el("authModal").classList.contains("hidden")) {
      el("wsStatus").textContent = "Reconnecting";
      setTimeout(connectAdminWS, 2000);
    }
  };
}

function renderTVs() {
  const grid = el("tvSelectGrid");
  if (!state.tvs.length) {
    grid.innerHTML = `<div class="empty">No TVs connected yet. Open Vexel on your LG TV or Test Player first.</div>`;
    return;
  }

  grid.innerHTML = state.tvs.map((tv) => {
    const selected = state.selectedIds.has(tv.id) ? "selected" : "";
    const offline = tv.online ? "" : "offline";
    const statusText = tv.online
      ? (tv.status?.state === "casting" ? "Receiving Cast" : "Online")
      : "Offline";

    return `
      <button type="button" class="tv-pick ${selected} ${offline}" data-pick-id="${escapeAttr(tv.id)}">
        <div class="tv-pick-top">
          <span>${escapeHTML(tv.name || tv.id)}</span>
          <span class="tv-pick-pill ${tv.online ? "online" : ""}">${escapeHTML(statusText)}</span>
        </div>
        <div class="tv-pick-meta">${escapeHTML(tv.displayType || "tv")} · ${escapeHTML(tv.ip || "—")}</div>
      </button>
    `;
  }).join("");

  grid.querySelectorAll("[data-pick-id]").forEach((btn) => {
    btn.onclick = () => {
      const id = btn.dataset.pickId;
      if (state.selectedIds.has(id)) state.selectedIds.delete(id);
      else state.selectedIds.add(id);
      renderTVs();
      if (state.casting && state.castWs && state.castWs.readyState === WebSocket.OPEN) {
        sendCastStart();
      }
    };
  });
}

function sendCastStart() {
  if (!state.castWs || state.castWs.readyState !== WebSocket.OPEN) return;
  const targets = Array.from(state.selectedIds);
  const label = el("casterLabel").value.trim() || "Device Screen";
  state.castWs.send(JSON.stringify({ type: "start", label, targets }));
}

async function startCasting() {
  if (!checkCaptureSupport(state.server)) return;
  if (state.selectedIds.size === 0) {
    // Convenience: auto-select all online TVs if none selected yet.
    const online = state.tvs.filter((t) => t.online).map((t) => t.id);
    if (!online.length) {
      showToast("No online TVs available to cast to");
      return;
    }
    online.forEach((id) => state.selectedIds.add(id));
    renderTVs();
  }

  let stream;
  try {
    // Request high ideal resolution without frameRate constraints so Safari/ProMotion
    // captures native display/window resolution instead of falling back to 640x360.
    stream = await navigator.mediaDevices.getDisplayMedia({
      video: {
        width: { ideal: 3840 },
        height: { ideal: 2160 },
      },
      audio: false,
    });
  } catch (err) {
    if (err && err.name !== "NotAllowedError") {
      showToast(`Screen capture failed: ${err.message}`);
    }
    return;
  }

  state.stream = stream;
  const videoTrack = stream.getVideoTracks()[0];
  if (videoTrack) {
    if ("contentHint" in videoTrack) {
      videoTrack.contentHint = "detail";
    }
    const { maxW, maxH } = getProfile();
    videoTrack.applyConstraints({ width: { ideal: maxW }, height: { ideal: maxH } }).catch(() => {});
    videoTrack.onended = () => stopCasting();
  }

  const preview = el("localPreview");
  preview.srcObject = stream;
  preview.classList.remove("hidden");
  el("previewEmpty").classList.add("hidden");
  el("btnStartCast").classList.add("hidden");
  el("btnStopCast").classList.remove("hidden");
  el("streamStats").classList.remove("hidden");

  const proto = location.protocol === "https:" ? "wss:" : "ws:";
  const castWs = new WebSocket(`${proto}//${location.host}/ws/cast`);
  castWs.binaryType = "arraybuffer";
  state.castWs = castWs;

  castWs.onopen = () => {
    state.casting = true;
    sendCastStart();
    state.heartbeatTimer = setInterval(() => {
      if (castWs.readyState === WebSocket.OPEN) {
        castWs.send(JSON.stringify({ type: "ping" }));
      }
    }, 25000);
    runFramePump(preview, castWs);
  };

  castWs.onmessage = (ev) => {
    try {
      const msg = JSON.parse(ev.data);
      if (msg.type === "error") {
        showToast(msg.error || "Cast rejected");
        stopCasting();
      }
    } catch (_) {}
  };

  castWs.onclose = () => {
    if (state.casting) stopCasting();
  };
}

function getProfile() {
  const [maxW, maxH, fps, quality] = el("streamPreset").value.split(",").map(Number);
  return { maxW, maxH, fps, quality };
}

function runFramePump(video, castWs) {
  state.captureLoopRunning = true;
  const canvas = document.createElement("canvas");
  const ctx = canvas.getContext("2d", { alpha: false });
  const mime = supportsWebP() ? "image/webp" : "image/jpeg";
  let statsTimer = setInterval(() => {
    if (!state.captureLoopRunning) {
      clearInterval(statsTimer);
      return;
    }
    const kbps = Math.round((state.bytesSentWindow * 8) / 1000);
    const srcRes = video.videoWidth ? `${video.videoWidth}×${video.videoHeight} → ` : "";
    el("streamStats").textContent = `LIVE · ${srcRes}${canvas.width}×${canvas.height} · ${state.framesSentWindow} fps · ${kbps} kbps`;
    state.bytesSentWindow = 0;
    state.framesSentWindow = 0;
  }, 1000);

  async function tick() {
    if (!state.captureLoopRunning || castWs.readyState !== WebSocket.OPEN) return;
    const startedAt = performance.now();
    const { maxW, maxH, fps, quality } = getProfile();
    const intervalMs = Math.max(35, Math.round(1000 / fps));

    if (video.readyState >= 2 && video.videoWidth > 0 && castWs.bufferedAmount < 2 * 1024 * 1024) {
      const scale = Math.min(1, maxW / video.videoWidth, maxH / video.videoHeight);
      const w = Math.max(2, Math.round(video.videoWidth * scale));
      const h = Math.max(2, Math.round(video.videoHeight * scale));
      if (canvas.width !== w || canvas.height !== h) {
        canvas.width = w;
        canvas.height = h;
      }
      ctx.imageSmoothingEnabled = true;
      ctx.imageSmoothingQuality = "high";
      ctx.drawImage(video, 0, 0, w, h);

      await new Promise((resolve) => {
        canvas.toBlob((blob) => {
          if (blob && castWs.readyState === WebSocket.OPEN && state.captureLoopRunning) {
            castWs.send(blob);
            state.bytesSentWindow += blob.size;
            state.framesSentWindow += 1;
          }
          resolve();
        }, mime, quality);
      });
    }

    const elapsed = performance.now() - startedAt;
    const wait = Math.max(0, intervalMs - elapsed);
    if (state.captureLoopRunning) {
      setTimeout(tick, wait);
    }
  }

  tick();
}

function stopCasting() {
  state.casting = false;
  state.captureLoopRunning = false;

  if (state.heartbeatTimer) {
    clearInterval(state.heartbeatTimer);
    state.heartbeatTimer = null;
  }

  if (state.castWs) {
    try {
      if (state.castWs.readyState === WebSocket.OPEN) {
        state.castWs.send(JSON.stringify({ type: "stop" }));
      }
      state.castWs.close();
    } catch (_) {}
    state.castWs = null;
  }

  if (state.stream) {
    state.stream.getTracks().forEach((t) => t.stop());
    state.stream = null;
  }

  const preview = el("localPreview");
  preview.srcObject = null;
  preview.classList.add("hidden");
  el("previewEmpty").classList.remove("hidden");
  el("streamStats").classList.add("hidden");
  el("btnStartCast").classList.remove("hidden");
  el("btnStopCast").classList.add("hidden");
}

function supportsWebP() {
  if (supportsWebP._cached !== undefined) return supportsWebP._cached;
  const c = document.createElement("canvas");
  supportsWebP._cached = c.toDataURL("image/webp").startsWith("data:image/webp");
  return supportsWebP._cached;
}

el("btnSelectAll").onclick = () => {
  state.tvs.filter((t) => t.online).forEach((t) => state.selectedIds.add(t.id));
  renderTVs();
  if (state.casting) sendCastStart();
};
el("btnClearTargets").onclick = () => {
  state.selectedIds.clear();
  renderTVs();
  if (state.casting) sendCastStart();
};
el("btnStartCast").onclick = startCasting;
el("btnStopCast").onclick = stopCasting;
el("streamPreset").onchange = () => {
  if (!state.stream) return;
  const track = state.stream.getVideoTracks()[0];
  if (track) {
    const { maxW, maxH } = getProfile();
    track.applyConstraints({ width: { ideal: maxW }, height: { ideal: maxH } }).catch(() => {});
  }
};

function escapeHTML(str) {
  return String(str || "").replace(/[&<>"']/g, (c) => ({
    "&": "&amp;", "<": "&lt;", ">": "&gt;", "\"": "&quot;", "'": "&#39;",
  }[c]));
}
function escapeAttr(str) { return escapeHTML(str); }

el("authForm").onsubmit = async (e) => {
  e.preventDefault();
  const username = el("authUsername").value.trim();
  const password = el("authPassword").value;
  const totpCode = el("authTotp").value.trim();
  try {
    const res = await fetch("/api/auth/login", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ username, password, totpCode }),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      if (data.totpRequired) el("authTotp").focus();
      throw new Error(data.error || "Sign in failed");
    }
    el("authModal").classList.add("hidden");
    el("authError").classList.add("hidden");
    el("authPassword").value = "";
    el("authTotp").value = "";
    if (await loadState()) connectAdminWS();
  } catch (err) {
    el("authError").textContent = err.message;
    el("authError").classList.remove("hidden");
  }
};

(async () => {
  const st = await fetch("/api/auth/status").then((r) => r.json()).catch(() => ({}));
  if (st.needsSetup) {
    el("castAuthSub").innerHTML = `Initial admin setup is required. <a href="/">Open Control Centre Setup →</a>`;
    el("authModal").classList.remove("hidden");
    return;
  }
  if (await loadState()) {
    connectAdminWS();
  }
})();
