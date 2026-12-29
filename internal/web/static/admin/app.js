const state = {
  view: "displays",
  user: null,
  tvs: [],
  pendingTvs: [],
  media: [],
  users: [],
  defaultContent: null,
  server: null,
  settings: null,
  schedules: [],
  metaFor: null, // display the identity form was filled for
  metaDirty: false,
  selectedTvId: null,
  editingUserId: null,
  tvFilter: "all",
  tvSearch: "",
  mediaFilter: "all",
  mediaSearch: "",
  defaultOrder: [],
  castMediaId: null,
  authenticated: false,
  adminSocket: null,
  reconnectTimer: null,
};

const el = (id) => document.getElementById(id);

const ICONS = {
  play: `<svg viewBox="0 0 24 24" width="12" height="12" fill="currentColor"><polygon points="6 4 20 12 6 20 6 4"></polygon></svg>`,
  pause: `<svg viewBox="0 0 24 24" width="12" height="12" fill="currentColor"><rect x="6" y="4" width="4" height="16"></rect><rect x="14" y="4" width="4" height="16"></rect></svg>`,
  next: `<svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2"><polygon points="5 4 15 12 5 20 5 4"></polygon><line x1="19" y1="5" x2="19" y2="19"></line></svg>`,
  mute: `<svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2"><polygon points="11 5 6 9 2 9 2 15 6 15 11 19 11 5"></polygon><line x1="23" y1="9" x2="17" y2="15"></line><line x1="17" y1="9" x2="23" y2="15"></line></svg>`,
  unmute: `<svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2"><polygon points="11 5 6 9 2 9 2 15 6 15 11 19 11 5"></polygon><path d="M15.54 8.46a5 5 0 0 1 0 7.07"></path></svg>`,
  stop: `<svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2"><rect x="6" y="6" width="12" height="12" rx="2"></rect></svg>`,
  revert: `<svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2"><polyline points="1 4 1 10 7 10"></polyline><path d="M3.51 15a9 9 0 1 0 2.13-9.36L1 10"></path></svg>`,
  gear: `<svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.8"><circle cx="12" cy="12" r="3"></circle><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9c.26.6.85 1 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"></path></svg>`,
  check: `<svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2.2"><polyline points="20 6 9 17 4 12"></polyline></svg>`,
  x: `<svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2.2"><line x1="18" y1="6" x2="6" y2="18"></line><line x1="6" y1="6" x2="18" y2="18"></line></svg>`,
  cast: `<svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2"><path d="M2 16.1A5 5 0 0 1 5.9 20M2 12.05A9 9 0 0 1 9.95 20M2 8V6a2 2 0 0 1 2-2h16a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2h-6"></path><circle cx="2" cy="20" r="1"></circle></svg>`,
  trash: `<svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2"><polyline points="3 6 5 6 21 6"></polyline><path d="M19 6l-1 14H6L5 6"></path></svg>`,
  edit: `<svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2"><path d="M11 4H4a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-7"></path><path d="M18.5 2.5a2.121 2.121 0 0 1 3 3L12 15l-4 1 1-4 9.5-9.5z"></path></svg>`,
  key: `<svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2"><path d="M21 2l-2 2m-7.61 7.61a5.5 5.5 0 1 1-7.778 7.778 5.5 5.5 0 0 1 7.777-7.777zm0 0L15.5 7.5m0 0l3 3L22 7l-3-3m-3.5 3.5L19 4"></path></svg>`,
  copy: `<svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2"><rect x="9" y="9" width="13" height="13" rx="2"></rect><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"></path></svg>`,
  up: `<svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2.2"><polyline points="18 15 12 9 6 15"></polyline></svg>`,
  down: `<svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2.2"><polyline points="6 9 12 15 18 9"></polyline></svg>`,
};

function isAdmin() {
  return state.user?.role === "admin";
}
function isManager() {
  return state.user?.role === "manager";
}
function isCastOnly() {
  return state.user?.role === "cast";
}

function showToast(msg) {
  const t = el("toast");
  t.textContent = msg;
  t.classList.remove("hidden");
  clearTimeout(showToast._timer);
  showToast._timer = setTimeout(() => t.classList.add("hidden"), 3200);
}

function showSetupModal() {
  state.authenticated = false;
  el("authModal").classList.add("hidden");
  el("setupModal").classList.remove("hidden");
  el("setupForm1").classList.remove("hidden");
  el("setupForm2").classList.add("hidden");
  el("setupErr1").classList.add("hidden");
  el("setupErr2").classList.add("hidden");
  el("setupUsername").focus();
}

// Sign-in steps: "password", "code", or "enroll" (code plus QR).
function setAuthStep(step, data = {}) {
  const onCode = step !== "password";
  el("authStepPassword").classList.toggle("hidden", onCode);
  el("authStepCode").classList.toggle("hidden", !onCode);
  el("authBack").classList.toggle("hidden", !onCode);
  el("authEnroll").classList.toggle("hidden", step !== "enroll");
  el("authTotp").required = onCode;
  el("authTotp").value = "";
  el("authTitle").textContent = step === "enroll" ? "Set up two-factor" : onCode ? "Enter your code" : "Sign in";
  el("authSubmit").textContent = step === "password" ? "Continue" : "Verify";
  el("authHint").textContent = step === "enroll"
    ? "Scan this with your authenticator app, then enter the code it shows."
    : "Open your authenticator app and enter the current code.";
  if (step === "enroll") {
    el("authQrImg").src = `data:image/svg+xml;utf8,${encodeURIComponent(data.qrSvg)}`;
    el("authSecretText").textContent = `Manual key: ${data.secret}`;
  }
  state.authStep = step;
  if (onCode) el("authTotp").focus();
}

function showAuthModal(msg) {
  state.authenticated = false;
  state.user = null;
  el("setupModal").classList.add("hidden");
  el("btnLogout").classList.add("hidden");
  el("userBadge").classList.add("hidden");
  if (state.reconnectTimer) {
    clearTimeout(state.reconnectTimer);
    state.reconnectTimer = null;
  }
  if (state.adminSocket) {
    try { state.adminSocket.close(); } catch (_) {}
    state.adminSocket = null;
  }
  const errEl = el("authError");
  if (msg) {
    errEl.textContent = msg;
    errEl.classList.remove("hidden");
  } else {
    errEl.classList.add("hidden");
  }
  el("authPassword").value = "";
  el("authModal").classList.remove("hidden");
  setAuthStep("password");
  el("authUsername").focus();
}

function hideAuthModals(user) {
  state.authenticated = true;
  state.user = user || state.user;
  el("setupModal").classList.add("hidden");
  el("authModal").classList.add("hidden");
  el("authError").classList.add("hidden");
  el("authPassword").value = "";
  el("authTotp").value = "";
  el("setupPassword").value = "";
  el("setupPassword2").value = "";
  el("btnLogout").classList.remove("hidden");
  if (state.user) {
    el("userBadgeText").textContent = `${state.user.username} · ${state.user.role}`;
    el("userBadge").classList.remove("hidden");
  }
  applyRoleUI();
}

function applyRoleUI() {
  const admin = isAdmin();
  const manager = isManager();
  const canMedia = admin || manager;

  const setVis = (selector, show) => {
    document.querySelectorAll(selector).forEach((node) => node.classList.toggle("hidden", !show));
  };

  setVis('[data-view="media"]', canMedia);
  setVis('[data-view="default"]', admin);
  setVis('[data-view="schedule"]', admin);
  setVis('[data-view="users"]', admin);
  setVis('[data-view="deploy"]', admin);
  setVis('[data-view="settings"]', admin);
  el("btnTestPlayer").classList.toggle("hidden", !admin);
  el("btnAddTV").classList.toggle("hidden", !admin);
  el("btnDiscover").classList.toggle("hidden", !admin);
  el("btnQuickUploadJump").classList.toggle("hidden", !canMedia);
  el("btnRescan").classList.toggle("hidden", !admin);
  el("bottomDock").classList.toggle("hidden", !canMedia);
  el("inspIdentitySection").classList.toggle("hidden", !admin);
  el("inspHardwareSection").classList.toggle("hidden", !admin);

  if (isCastOnly()) {
    state.selectedTvId = null;
    if (state.view !== "displays") switchView("displays");
  } else if (!admin && (state.view === "default" || state.view === "schedule" || state.view === "users" || state.view === "deploy" || state.view === "settings")) {
    switchView("displays");
  }
}

async function api(path, opts = {}) {
  const res = await fetch(path, opts);
  const data = await res.json().catch(() => ({}));
  if (res.status === 401 && !path.startsWith("/api/auth/")) {
    showAuthModal("Session expired. Please sign in.");
    throw new Error(data.error || "Authentication required");
  }
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data;
}

// Theme Switcher (Light / Dark)
function toggleTheme() {
  const cur = document.documentElement.getAttribute("data-theme") === "dark" ? "dark" : "light";
  const next = cur === "dark" ? "light" : "dark";
  document.documentElement.setAttribute("data-theme", next);
  localStorage.setItem("vexel_theme", next);
}

function connectAdminWS() {
  if (!state.authenticated) return;
  if (state.adminSocket && (state.adminSocket.readyState === WebSocket.OPEN || state.adminSocket.readyState === WebSocket.CONNECTING)) {
    return;
  }
  const proto = location.protocol === "https:" ? "wss:" : "ws:";
  const socket = new WebSocket(`${proto}//${location.host}/ws/admin`);
  state.adminSocket = socket;
  socket.onopen = () => {
    el("wsDot").classList.add("live");
    el("wsStatus").textContent = "Live Sync";
  };
  socket.onmessage = (ev) => {
    try {
      const msg = JSON.parse(ev.data);
      if (msg.type === "state") {
        const prevErrors = new Map(state.tvs.map((t) => [t.id, t.status?.error || ""]));
        state.tvs = msg.tvs || [];
        for (const tv of state.tvs) {
          const errMsg = tv.status?.error || "";
          if (errMsg && errMsg !== prevErrors.get(tv.id)) {
            showToast(`${tv.name || tv.id}: ${errMsg}`);
          }
        }
        if (msg.pendingTvs !== undefined) state.pendingTvs = msg.pendingTvs || [];
        if (msg.media !== undefined) state.media = msg.media || [];
        if (msg.users !== undefined) state.users = msg.users || [];
        if (msg.schedules !== undefined) state.schedules = msg.schedules || [];
        if (msg.defaultContent) state.defaultContent = msg.defaultContent;
        syncDefaultOrder();
        renderAll();
      }
    } catch (_) {}
  };
  socket.onclose = () => {
    el("wsDot").classList.remove("live");
    el("wsStatus").textContent = state.authenticated ? "Reconnecting" : "Signed Out";
    state.adminSocket = null;
    if (state.authenticated) {
      state.reconnectTimer = setTimeout(connectAdminWS, 2000);
    }
  };
}

async function loadInitial() {
  const data = await api("/api/state");
  if (data.user) state.user = data.user;
  state.tvs = data.tvs || [];
  state.pendingTvs = data.pendingTvs || [];
  state.media = data.media || [];
  state.users = data.users || [];
  state.defaultContent = data.defaultContent || null;
  state.server = data.server || null;
  state.settings = data.settings || null;
  state.schedules = data.schedules || [];
  applyRoleUI();
  syncDefaultOrder();
  renderAll();
}

function syncDefaultOrder() {
  const available = new Set(state.media.map((m) => m.id));
  const saved = (state.defaultContent?.mediaIds || []).filter((id) => available.has(id));
  const inOrder = new Set(saved);
  const rest = state.media.map((m) => m.id).filter((id) => !inOrder.has(id));
  state.defaultOrder = [...saved, ...rest];
}

function switchView(viewName) {
  if (!viewName) return;
  state.view = viewName;
  document.querySelectorAll(".nav-pill-btn[data-view]").forEach((b) => {
    b.classList.toggle("active", b.dataset.view === viewName);
  });
  document.querySelectorAll(".view").forEach((v) => {
    v.classList.toggle("active", v.id === `view-${viewName}`);
  });
  const titles = {
    displays: "Vexel",
    media: "Media",
    default: "Default Loop",
    schedule: "Schedules",
    users: "Users",
    deploy: "Deploy",
    settings: "Settings",
  };
  el("viewTitle").textContent = titles[viewName] || "Vexel";
  if (viewName === "schedule") openScheduleView();
  if (viewName === "settings") {
    showServerSettings();
    window.applyBranding().then((b) => {
      el("brandName").value = b.customName;
      showColor(b.color);
    }).catch(() => {});
  }
  el("contextFilterBar").classList.toggle("hidden", viewName !== "displays");
}

function renderAll() {
  const onlineCount = state.tvs.filter((t) => t.online).length;
  el("kpiOnline").textContent = onlineCount;
  el("kpiTotal").textContent = `/${state.tvs.length}`;
  el("kpiMedia").textContent = isCastOnly() ? "—" : state.media.length;
  el("kpiSlide").textContent = state.defaultContent?.slideDurationSec || 8;
  el("kpiMode").textContent = isCastOnly() ? "Cast Only" : formatMode(state.defaultContent?.mode);
  el("kpiHost").textContent = state.settings?.publicHost || state.server?.lanIPs?.[0] || state.server?.host || location.host;
  el("dockTvCount").textContent = state.tvs.length;
  el("railSummary").textContent = `${onlineCount} of ${state.tvs.length} permitted display(s) connected`;

  renderPendingTVs();
  renderTVGrid();
  renderInspector();
  renderMediaGrid();
  renderDefaultBuilder();
  renderScheduleList();
  renderUsersView();
  renderDeployView();
}

function formatMode(mode) {
  if (mode === "slideshow") return "Slideshow";
  if (mode === "video") return "Video Loop";
  return "Mixed Loop";
}

function renderPendingTVs() {
  const sec = el("pendingSection");
  const grid = el("pendingGrid");
  if (!isAdmin() || !state.pendingTvs.length) {
    sec.classList.add("hidden");
    grid.innerHTML = "";
    return;
  }
  sec.classList.remove("hidden");
  grid.innerHTML = state.pendingTvs.map((p) => `
    <div class="pending-card" data-pending-id="${escapeAttr(p.tempId)}">
      <div class="tv-card-top">
        <div>
          <div class="pending-code">Code: ${escapeHTML(p.pairingCode)}</div>
          ${p.knownAs ? `<div>Reconnects as <strong>${escapeHTML(p.knownAs)}</strong></div>` : ""}
          <div class="mono muted">${escapeHTML(p.ip)} · ${escapeHTML(p.displayType || "unknown")}${p.model ? " · " + escapeHTML(p.model) : ""}</div>
        </div>
      </div>
      <div class="pending-inputs">
        <input type="text" class="pend-name" placeholder="${p.knownAs ? "Keep name" : "Name (e.g. OPD Lobby)"}" />
        <input type="text" class="pend-group" placeholder="${p.knownAs ? "Keep group" : "Group (e.g. OPD)"}" value="${p.knownAs ? "" : "Default"}" />
      </div>
      <div class="btn-row">
        <button type="button" class="pill-btn volt xs" data-approve-tv="${escapeAttr(p.tempId)}">${ICONS.check}<span>Approve</span></button>
        <button type="button" class="pill-btn danger xs" data-reject-tv="${escapeAttr(p.tempId)}">${ICONS.x}<span>Reject</span></button>
      </div>
    </div>
  `).join("");

  grid.querySelectorAll("[data-approve-tv]").forEach((btn) => {
    btn.onclick = async () => {
      const card = btn.closest(".pending-card");
      const name = card.querySelector(".pend-name").value.trim();
      const group = card.querySelector(".pend-group").value.trim();
      try {
        await api(`/api/tvs/pending/${encodeURIComponent(btn.dataset.approveTv)}/approve`, {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ name, group }),
        });
        showToast("Display approved & admitted");
      } catch (err) {
        showToast(err.message);
      }
    };
  });

  grid.querySelectorAll("[data-reject-tv]").forEach((btn) => {
    btn.onclick = async () => {
      try {
        await api(`/api/tvs/pending/${encodeURIComponent(btn.dataset.rejectTv)}/reject`, {
          method: "POST",
        });
        showToast("Display rejected");
      } catch (err) {
        showToast(err.message);
      }
    };
  });
}

function filteredTVs() {
  const q = state.tvSearch.trim().toLowerCase();
  return state.tvs.filter((tv) => {
    if (state.tvFilter === "online" && !tv.online) return false;
    if (state.tvFilter === "offline" && tv.online) return false;
    if (state.tvFilter === "consumer" && tv.displayType !== "consumer") return false;
    if (state.tvFilter === "signage" && tv.displayType !== "signage") return false;
    if (!q) return true;
    return (
      (tv.name || "").toLowerCase().includes(q) ||
      (tv.group || "").toLowerCase().includes(q) ||
      (tv.ip || "").toLowerCase().includes(q) ||
      (tv.mac || "").toLowerCase().includes(q) ||
      (tv.id || "").toLowerCase().includes(q)
    );
  });
}

function renderTVGrid() {
  const grid = el("tvGrid");
  const list = filteredTVs();
  if (!list.length) {
    const hint = isAdmin()
      ? `No matching displays. Connect a display to approve it, or click <strong>▶</strong> to open a Test Player.`
      : `No displays assigned to your account yet. Contact an administrator to grant access.`;
    grid.innerHTML = `<div class="empty">${hint}</div>`;
    return;
  }

  const canControl = isAdmin() || isManager();
  grid.innerHTML = list.map((tv) => {
    const selectedCls = tv.id === state.selectedTvId ? "selected" : "";
    const isPaused = tv.status?.state === "paused";
    const isError = tv.status?.state === "error";
    const isCasting = tv.status?.state === "casting";
    const isMuted = !!tv.status?.muted;
    const stateLabel = tv.online
      ? (isError ? "Error" : (isCasting ? "Live Cast" : (isPaused ? "Paused" : (tv.status?.currentTitle ? "Playing" : "Standby"))))
      : (tv.ssdpVisible ? "App closed" : "Offline");
    // Drives the card's colour, so state is readable without the text.
    const tone = !tv.online ? "offline"
      : isError ? "error"
      : isCasting ? "casting"
      : isPaused ? "paused"
      : tv.status?.currentTitle ? "playing" : "standby";
    const offAttr = tv.online ? "" : `disabled`;
    const fileLabel = tv.online
      ? (isError && tv.status?.error ? tv.status.error : (tv.status?.currentTitle || "Waiting for media"))
      : (tv.ssdpVisible ? "Found on network" : "Disconnected");

    return `
      <div class="tv-node-wrap">
        <div class="node-tag-row">
          <span class="node-icon-circle ${tv.online ? "volt" : ""}" title="${escapeAttr(tv.displayType || "unknown")}">
            <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.8"><rect x="3" y="5" width="18" height="12" rx="2"></rect><path d="M8 20h8"></path></svg>
          </span>
          <span class="node-capsule">${escapeHTML(tv.displayType || "tv")} · ${tv.override ? "custom" : "default"}</span>
          <span class="node-connector"></span>
        </div>

        <div class="tv-card tone-${tone} ${selectedCls}" data-tv-id="${escapeAttr(tv.id)}">
          <div class="tv-card-top">
            <div>
              <div class="tv-name">${escapeHTML(tv.name || tv.id)}</div>
              <div class="tv-group">${escapeHTML(tv.group || "Default")}${tv.activeSchedule ? ` · Schedule: ${escapeHTML(tv.activeSchedule)}` : ""}</div>
            </div>
            ${canControl ? `<button class="circle-btn" title="Inspect display">${ICONS.gear}</button>` : ""}
          </div>

          <div class="playback-band ${isError ? "error" : ""}">
            <span class="playback-file" title="${escapeAttr(fileLabel)}">${escapeHTML(fileLabel)}</span>
            <span class="playback-pill ${isError ? "error" : ""}">${escapeHTML(stateLabel)}</span>
          </div>

          <div class="tv-card-foot">
            <span class="mono">${escapeHTML(tv.ip || "—")}</span>
            <div class="tv-quick-actions">
              ${canControl ? `
                <button ${offAttr} class="pill-btn soft xs icon-only" title="${isPaused ? "Resume" : "Pause"}" data-qcmd="${isPaused ? "resume" : "pause"}" data-qid="${escapeAttr(tv.id)}">${isPaused ? ICONS.play : ICONS.pause}</button>
                <button ${offAttr} class="pill-btn soft xs icon-only" title="Next" data-qcmd="next" data-qid="${escapeAttr(tv.id)}">${ICONS.next}</button>
                <button ${offAttr} class="pill-btn soft xs icon-only" title="${isMuted ? "Unmute" : "Mute"}" aria-label="${isMuted ? "Unmute" : "Mute"}" data-qcmd="${isMuted ? "unmute" : "mute"}" data-qid="${escapeAttr(tv.id)}">${isMuted ? ICONS.unmute : ICONS.mute}</button>
              ` : ""}
              ${isCasting ? `<button class="pill-btn volt xs" data-qcmd="stop_cast" data-qid="${escapeAttr(tv.id)}">${ICONS.stop}<span>Stop Cast</span></button>` : ""}
              ${canControl && tv.override ? `<button class="pill-btn volt xs" data-qdefault="${escapeAttr(tv.id)}">${ICONS.revert}<span>Default</span></button>` : ""}
            </div>
          </div>
        </div>
      </div>
    `;
  }).join("");

  grid.querySelectorAll(".tv-card").forEach((card) => {
    card.onclick = (e) => {
      if (!canControl || e.target.closest("[data-qcmd],[data-qdefault]")) return;
      state.selectedTvId = card.dataset.tvId;
      renderTVGrid();
      renderInspector();
    };
  });

  grid.querySelectorAll("[data-qcmd]").forEach((btn) => {
    btn.onclick = (e) => {
      e.stopPropagation();
      sendTVCommand(btn.dataset.qid, btn.dataset.qcmd);
    };
  });

  grid.querySelectorAll("[data-qdefault]").forEach((btn) => {
    btn.onclick = async (e) => {
      e.stopPropagation();
      await api(`/api/tvs/${encodeURIComponent(btn.dataset.qdefault)}/default`, { method: "POST" });
      showToast("Reverted display to Default Loop");
    };
  });
}

function renderInspector() {
  const layout = el("displaysLayout");
  const box = el("tvInspector");
  const tv = state.tvs.find((t) => t.id === state.selectedTvId);
  if (!tv || isCastOnly()) {
    box.classList.add("hidden");
    layout.classList.remove("with-inspector", "with-remote");
    renderRemote(null);
    return;
  }

  box.classList.remove("hidden");
  layout.classList.add("with-inspector");
  el("inspTitle").textContent = tv.name || tv.id;
  el("inspSub").textContent = tv.status?.error
    ? `${tv.id} · ${tv.ip || "no IP"} · ${tv.status.error}`
    : `${tv.id} · ${tv.ip || "no IP"}`;
  // Live updates arrive every few seconds; they must not wipe what is being typed.
  if (state.metaFor !== tv.id || !state.metaDirty) {
    state.metaFor = tv.id;
    state.metaDirty = false;
    el("metaName").value = tv.name || "";
    el("metaGroup").value = tv.group || "Default";
    el("metaType").value = tv.displayType || "unknown";
    el("metaMAC").value = tv.mac || "";
    el("metaIP").value = tv.ip || "";
    el("metaAutoLaunch").checked = !!tv.autoLaunch;
  }
  el("metaIPHint").textContent = tv.ipManual
    ? "Set by hand. Clear it to detect the address automatically."
    : "Detected automatically. Enter an address to fix it.";
  el("metaLaunchNote").textContent = tv.autoLaunchNote || "";
  el("metaLaunchNote").classList.toggle("hidden", !tv.autoLaunchNote);
  layout.classList.toggle("with-remote", isAdmin());
  renderRemote(isAdmin() ? tv : null);

  // Live controls need a connected player. Cast and revert are saved and apply
  // on reconnect; wake and launch are how an offline TV is brought back.
  const liveCmds = ["resume", "pause", "prev", "next", "mute", "unmute", "stop_cast", "reload"];
  box.querySelectorAll("[data-tv-cmd]").forEach((b) => {
    b.disabled = !tv.online && liveCmds.includes(b.dataset.tvCmd);
  });
  el("inspVolume").disabled = !tv.online;
  el("inspOfflineNote").classList.toggle("hidden", tv.online);

  const sel = el("inspMediaSelect");
  const prev = sel.value;
  if (!state.media.length) {
    sel.innerHTML = `<option value="">Upload media first</option>`;
  } else {
    sel.innerHTML = state.media.map((m) => `<option value="${escapeAttr(m.id)}">${escapeHTML(m.filename)} (${m.type})</option>`).join("");
    if (prev && state.media.some((m) => m.id === prev)) sel.value = prev;
  }
}

function renderMediaGrid() {
  if (isCastOnly()) return;
  const grid = el("mediaGrid");
  const q = state.mediaSearch.trim().toLowerCase();
  const items = state.media.filter((m) => {
    if (state.mediaFilter !== "all" && m.type !== state.mediaFilter) return false;
    if (q && !m.filename.toLowerCase().includes(q)) return false;
    return true;
  });

  if (!items.length) {
    grid.innerHTML = `<div class="empty">No media found. Drop videos or photos above to populate Vexel.</div>`;
    return;
  }

  grid.innerHTML = items.map((m) => {
    const src = `/media/${encodeURIComponent(m.filename)}`;
    const thumb = m.type === "image"
      ? `<img src="${src}" alt="${escapeAttr(m.filename)}" loading="lazy" />`
      : `<video src="${src}#t=0.5" muted preload="metadata"></video>`;
    const canDelete = isAdmin() || (isManager() && m.uploadedBy && m.uploadedBy === state.user?.id);

    return `
      <div class="media-card">
        <div class="media-thumb">
          ${thumb}
          <span class="media-type-pill">${escapeHTML(m.type)}</span>
        </div>
        <div class="media-body">
          <div class="media-name" title="${escapeAttr(m.filename)}">${escapeHTML(m.filename)}</div>
          <div class="media-sub">${formatBytes(m.size)}</div>
          <div class="btn-row">
            <button class="pill-btn dark xs" data-cast-modal="${escapeAttr(m.id)}">${ICONS.cast}<span>Cast...</span></button>
            <button class="pill-btn soft xs" data-cast-all="${escapeAttr(m.id)}">${ICONS.play}<span>Play All</span></button>
            ${canDelete ? `<button class="pill-btn danger xs" data-del-media="${escapeAttr(m.id)}">${ICONS.trash}<span>Delete</span></button>` : ""}
          </div>
        </div>
      </div>
    `;
  }).join("");

  grid.querySelectorAll("[data-cast-all]").forEach((b) => {
    b.onclick = () => playMediaOnTarget("all", b.dataset.castAll);
  });
  grid.querySelectorAll("[data-cast-modal]").forEach((b) => {
    b.onclick = () => openCastModal(b.dataset.castModal);
  });
  grid.querySelectorAll("[data-del-media]").forEach((b) => {
    b.onclick = async () => {
      try {
        await api(`/api/media/${encodeURIComponent(b.dataset.delMedia)}`, { method: "DELETE" });
        showToast("Media removed");
      } catch (err) {
        showToast(err.message);
      }
    };
  });
}

function renderDefaultBuilder() {
  const def = state.defaultContent;
  if (!def || !isAdmin()) return;
  const activeMode = def.mode || "playlist";
  document.querySelectorAll(".mode-card").forEach((c) => {
    c.classList.toggle("active", c.dataset.mode === activeMode);
  });
  el("defSlideSec").value = def.slideDurationSec || 8;
  el("defLoop").checked = def.loop !== false;
  el("defMuted").checked = !!def.muted;

  const selected = new Set(def.mediaIds || []);
  const box = el("defaultOrderList");
  const byId = new Map(state.media.map((m) => [m.id, m]));
  const ordered = state.defaultOrder.map((id) => byId.get(id)).filter(Boolean);

  if (!ordered.length) {
    box.innerHTML = `<div class="empty">Upload media in the Media Library first.</div>`;
    return;
  }

  box.innerHTML = ordered.map((m, idx) => `
    <div class="order-item">
      <label class="check">
        <input type="checkbox" value="${escapeAttr(m.id)}" ${selected.has(m.id) ? "checked" : ""} />
        <span>${escapeHTML(m.filename)}</span>
        <span class="node-capsule" style="margin-left:4px;border-radius:999px;padding:2px 8px;">${escapeHTML(m.type)}</span>
      </label>
      <div class="inline-actions">
        <button type="button" class="pill-btn soft xs icon-only" title="Move up" data-move-up="${idx}" ${idx === 0 ? "disabled" : ""}>${ICONS.up}</button>
        <button type="button" class="pill-btn soft xs icon-only" title="Move down" data-move-down="${idx}" ${idx === ordered.length - 1 ? "disabled" : ""}>${ICONS.down}</button>
      </div>
    </div>
  `).join("");

  box.querySelectorAll("[data-move-up]").forEach((b) => {
    b.onclick = () => moveDefaultItem(Number(b.dataset.moveUp), -1);
  });
  box.querySelectorAll("[data-move-down]").forEach((b) => {
    b.onclick = () => moveDefaultItem(Number(b.dataset.moveDown), 1);
  });
}

function moveDefaultItem(idx, delta) {
  const target = idx + delta;
  if (target < 0 || target >= state.defaultOrder.length) return;
  const copy = [...state.defaultOrder];
  const [item] = copy.splice(idx, 1);
  copy.splice(target, 0, item);
  state.defaultOrder = copy;
  renderDefaultBuilder();
}

function renderUsersView() {
  if (!isAdmin()) return;
  const editing = state.users.find((u) => u.id === state.editingUserId);
  const selectedTVs = new Set(editing?.allowedTvs || []);
  const tvBox = el("uTvCheckboxes");
  if (!state.tvs.length) {
    tvBox.innerHTML = `<span class="muted">No admitted TVs yet.</span>`;
  } else {
    tvBox.innerHTML = state.tvs.map((tv) => `
      <label class="check">
        <input type="checkbox" value="${escapeAttr(tv.id)}" ${selectedTVs.has(tv.id) ? "checked" : ""} />
        <span>${escapeHTML(tv.name || tv.id)}</span>
      </label>
    `).join("");
  }

  const showScopes = el("uRole").value !== "admin";
  el("uTvsWrap").classList.toggle("hidden", !showScopes);

  const listBox = el("usersList");
  if (!state.users.length) {
    listBox.innerHTML = `<div class="empty">No users loaded.</div>`;
    return;
  }
  listBox.innerHTML = state.users.map((u) => {
    const scope = u.role === "admin"
      ? "All TVs · TOTP required"
      : `TVs: ${(u.allowedTvs || []).length} · Groups: ${(u.allowedGroups || []).join(", ") || "none"}`;
    const isSelf = u.id === state.user?.id;
    return `
      <div class="kv-row">
        <div>
          <div class="kv-val">${escapeHTML(u.username)} <span class="node-capsule" style="margin-left:6px;border-radius:999px;padding:2px 8px;">${escapeHTML(u.role)}</span></div>
          <div class="kv-key">${escapeHTML(scope)}</div>
        </div>
        <div class="inline-actions">
          <button type="button" class="pill-btn soft xs" data-edit-user="${escapeAttr(u.id)}">${ICONS.edit}<span>Edit</span></button>
          ${u.role === "admin" ? `<button type="button" class="pill-btn soft xs" data-rotate-totp="${escapeAttr(u.id)}">${ICONS.key}<span>Reset TOTP</span></button>` : ""}
          ${!isSelf ? `<button type="button" class="pill-btn danger xs" data-del-user="${escapeAttr(u.id)}">${ICONS.trash}<span>Delete</span></button>` : ""}
        </div>
      </div>
    `;
  }).join("");

  listBox.querySelectorAll("[data-edit-user]").forEach((btn) => {
    btn.onclick = () => startEditUser(btn.dataset.editUser);
  });
  listBox.querySelectorAll("[data-rotate-totp]").forEach((btn) => {
    btn.onclick = async () => {
      try {
        await api(`/api/users/${encodeURIComponent(btn.dataset.rotateTotp)}`, {
          method: "PATCH",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ rotateTotp: true }),
        });
        showToast("Two-factor reset. A new one is set up at next sign-in.");
      } catch (err) {
        showToast(err.message);
      }
    };
  });
  listBox.querySelectorAll("[data-del-user]").forEach((btn) => {
    btn.onclick = async () => {
      try {
        await api(`/api/users/${encodeURIComponent(btn.dataset.delUser)}`, { method: "DELETE" });
        if (state.editingUserId === btn.dataset.delUser) resetUserForm();
        showToast("User deleted");
      } catch (err) {
        showToast(err.message);
      }
    };
  });
}

function startEditUser(userId) {
  const u = state.users.find((x) => x.id === userId);
  if (!u) return;
  state.editingUserId = u.id;
  el("userFormTitle").textContent = `Edit ${u.username}`;
  el("uUsername").value = u.username;
  el("uUsername").disabled = true;
  el("uRole").value = u.role;
  el("uPassword").value = "";
  el("uGroups").value = (u.allowedGroups || []).join(", ");
  el("btnSaveUserText").textContent = "Save Changes";
  el("btnCancelEditUser").classList.remove("hidden");
  renderUsersView();
}

function resetUserForm() {
  state.editingUserId = null;
  el("userFormTitle").textContent = "Add User";
  el("uUsername").value = "";
  el("uUsername").disabled = false;
  el("uRole").value = "cast";
  el("uPassword").value = "";
  el("uGroups").value = "";
  el("btnSaveUserText").textContent = "Create User";
  el("btnCancelEditUser").classList.add("hidden");
  renderUsersView();
}


function renderDeployView() {
  if (!state.server || !isAdmin()) return;
  const ips = (state.server.lanIPs || []).join(", ") || state.server.host;
  const wsProto = location.protocol === "https:" ? "wss" : "ws";
  const rows = [
    { key: "Server LAN IP(s)", val: ips },
    { key: "Device Screen Cast (LAN HTTPS)", val: state.server.tlsCastUrl || state.server.castUrl },
    { key: "Device Screen Cast (Localhost)", val: state.server.castUrl },
    { key: "WebSocket Endpoint (TVs)", val: `${wsProto}://${state.server.host}/ws/tv` },
    { key: "LG Signage SI Server (.ipk)", val: state.server.siUrl + (state.server.ipkReady ? "" : " (run package-ipk.sh)") },
    { key: "Browser Player URL", val: state.server.playerUrl },
  ];

  el("deployEndpoints").innerHTML = rows.map((r) => `
    <div class="kv-row">
      <div>
        <div class="kv-key">${escapeHTML(r.key)}</div>
        <div class="kv-val">${escapeHTML(r.val)}</div>
      </div>
      <button class="pill-btn soft xs" data-copy="${escapeAttr(r.val)}">${ICONS.copy}<span>Copy</span></button>
    </div>
  `).join("");

  el("deployEndpoints").querySelectorAll("[data-copy]").forEach((b) => {
    b.onclick = async () => {
      try {
        await navigator.clipboard.writeText(b.dataset.copy);
        showToast("Copied to clipboard");
      } catch (_) {
        showToast(b.dataset.copy);
      }
    };
  });
}

function openCastModal(mediaId) {
  state.castMediaId = mediaId;
  const item = state.media.find((m) => m.id === mediaId);
  el("castModalTitle").textContent = item ? `Cast "${item.filename}"` : "Cast Media";
  const box = el("castTargets");
  if (!state.tvs.length) {
    box.innerHTML = `<div class="empty">No permitted TVs available.</div>`;
  } else {
    box.innerHTML = `
      <button class="pill-btn volt full" data-cast-target="all">Cast to ALL Permitted Displays (${state.tvs.length})</button>
      ${tvGroups().map((g) => `
        <button class="pill-btn soft full" data-cast-target="${escapeAttr("group:" + g.name)}">Group: ${escapeHTML(g.name)} (${g.count})</button>
      `).join("")}
      ${state.tvs.map((tv) => `
        <button class="pill-btn soft full" data-cast-target="${escapeAttr(tv.id)}">
          ${escapeHTML(tv.name || tv.id)} (${tv.online ? "Online" : "Offline"} · ${escapeHTML(tv.ip || "—")})
        </button>
      `).join("")}
    `;
    box.querySelectorAll("[data-cast-target]").forEach((b) => {
      b.onclick = async () => {
        await playMediaOnTarget(b.dataset.castTarget, state.castMediaId);
        el("castModal").classList.add("hidden");
      };
    });
  }
  el("castModal").classList.remove("hidden");
}

async function playMediaOnTarget(targetId, mediaId) {
  if (!targetId || !mediaId) return;
  const item = state.media.find((m) => m.id === mediaId);
  if (!item) return;
  try {
    await api(`/api/tvs/${encodeURIComponent(targetId)}/play`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        mode: item.type === "image" ? "slideshow" : "video",
        mediaIds: [mediaId],
        slideDurationSec: Number(el("defSlideSec").value) || 8,
        loop: true,
        muted: false,
      }),
    });
    showToast(`Casting ${item.filename} to ${targetName(targetId)}`);
  } catch (err) {
    showToast(err.message);
  }
}

async function sendTVCommand(targetId, action, value) {
  try {
    const res = await api(`/api/tvs/${encodeURIComponent(targetId)}/command`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ action, value }),
    });
    const results = res.results || [];
    const done = results.filter((r) => r.ok).length;
    const failed = results.find((r) => !r.ok);
    if (failed && !done) showToast(`${action} failed: ${failed.error || "display not reachable"}`);
    else if (results.length > 1) showToast(`Sent ${action} to ${done} of ${results.length} displays`);
    else showToast(`Sent ${action}`);
  } catch (err) {
    showToast(err.message);
  }
}

// Targets: a display ID, "group:<name>" or "all".
function tvGroups() {
  const groups = new Map(); // group names ignore case, as on the server
  for (const tv of state.tvs) {
    const name = tv.group || "Default";
    const key = name.toLowerCase();
    groups.set(key, { name: groups.get(key)?.name || name, count: (groups.get(key)?.count || 0) + 1 });
  }
  return [...groups.values()].sort((a, b) => a.name.localeCompare(b.name));
}

function targetName(target) {
  if (target === "all") return "all displays";
  if (target.startsWith("group:")) return `group ${target.slice(6)}`;
  return state.tvs.find((t) => t.id === target)?.name || "a removed display";
}

function fillTargetSelect(select, value) {
  const options = [["all", `All displays (${state.tvs.length})`]]
    .concat(tvGroups().map((g) => [`group:${g.name}`, `Group: ${g.name} (${g.count})`]))
    .concat(state.tvs.map((tv) => [tv.id, tv.name || tv.id]));
  if (value && !options.some(([v]) => v === value)) options.push([value, targetName(value)]);
  select.replaceChildren(...options.map(([v, text]) => new Option(text, v)));
  select.value = value || "all";
}

// An ordered list of the library with checkboxes. Returns a function that gives
// the ticked IDs in order.
function mediaPicker(box, chosen = []) {
  const known = new Set(state.media.map((m) => m.id));
  const ticked = new Set(chosen.filter((id) => known.has(id)));
  const order = [...ticked, ...state.media.map((m) => m.id).filter((id) => !ticked.has(id))];
  const names = new Map(state.media.map((m) => [m.id, m.filename]));

  const button = (label, icon, disabled, onclick) => {
    const b = document.createElement("button");
    b.type = "button";
    b.className = "pill-btn soft xs icon-only";
    b.innerHTML = icon;
    b.setAttribute("aria-label", label);
    b.disabled = disabled;
    b.onclick = onclick;
    return b;
  };
  const move = (from, to) => {
    order.splice(to, 0, order.splice(from, 1)[0]);
    draw();
  };
  const draw = () => {
    if (!order.length) {
      box.innerHTML = `<div class="empty">Upload media in the Media Library first.</div>`;
      return;
    }
    box.replaceChildren(...order.map((id, i) => {
      const row = document.createElement("div");
      row.className = "order-item";
      const label = document.createElement("label");
      label.className = "check";
      const input = document.createElement("input");
      input.type = "checkbox";
      input.checked = ticked.has(id);
      input.onchange = () => (input.checked ? ticked.add(id) : ticked.delete(id));
      const name = document.createElement("span");
      name.textContent = names.get(id);
      label.append(input, name);
      const actions = document.createElement("div");
      actions.className = "inline-actions";
      actions.append(
        button("Move up", ICONS.up, i === 0, () => move(i, i - 1)),
        button("Move down", ICONS.down, i === order.length - 1, () => move(i, i + 1)),
      );
      row.append(label, actions);
      return row;
    }));
  };
  draw();
  return () => order.filter((id) => ticked.has(id));
}

let playlistIds = () => [];

function openPlaylistModal(target) {
  const now = state.tvs.find((t) => t.id === target)?.override;
  fillTargetSelect(el("plTarget"), target);
  playlistIds = mediaPicker(el("plMedia"), now?.mediaIds);
  el("plSlideSec").value = now?.slideDurationSec || state.defaultContent?.slideDurationSec || 8;
  el("plLoop").checked = now ? now.loop : true;
  el("plMuted").checked = !!now?.muted;
  el("playlistModal").classList.remove("hidden");
}

async function uploadFiles(fileList) {
  if (!fileList || !fileList.length) return;
  const prog = el("uploadProgress");
  prog.classList.remove("hidden");
  prog.textContent = `Uploading ${fileList.length} file(s)...`;
  const fd = new FormData();
  for (const f of fileList) fd.append("files", f);
  try {
    await api("/api/media/upload", { method: "POST", body: fd });
    showToast(`Uploaded ${fileList.length} file(s)`);
  } catch (err) {
    showToast(err.message);
  } finally {
    prog.classList.add("hidden");
  }
}

// Event Wiring
el("btnThemeSwitch").onclick = toggleTheme;
el("btnQuickUploadJump").onclick = () => switchView("media");

document.querySelectorAll(".nav-pill-btn[data-view]").forEach((b) => {
  b.onclick = () => switchView(b.dataset.view);
});

el("tvFilterChips").querySelectorAll(".chip").forEach((c) => {
  c.onclick = () => {
    state.tvFilter = c.dataset.filter;
    el("tvFilterChips").querySelectorAll(".chip").forEach((x) => x.classList.toggle("active", x === c));
    renderTVGrid();
  };
});
el("tvSearch").oninput = (e) => { state.tvSearch = e.target.value; renderTVGrid(); };

el("mediaFilterChips").querySelectorAll(".chip").forEach((c) => {
  c.onclick = () => {
    state.mediaFilter = c.dataset.mfilter;
    el("mediaFilterChips").querySelectorAll(".chip").forEach((x) => x.classList.toggle("active", x === c));
    renderMediaGrid();
  };
});
el("mediaSearch").oninput = (e) => { state.mediaSearch = e.target.value; renderMediaGrid(); };

el("btnDiscover").onclick = async () => {
  try {
    showToast("Scanning Wi-Fi LAN for LG TVs...");
    const data = await api("/api/discover", { method: "POST" });
    showToast(`Discovered ${(data.discovered || []).length} LG display(s)`);
  } catch (err) {
    showToast(err.message);
  }
};

el("btnAllDefault").onclick = async () => {
  try {
    await api("/api/tvs/all/default", { method: "POST" });
    showToast("Permitted displays reverted to Default Loop");
  } catch (err) {
    showToast(err.message);
  }
};

document.querySelectorAll("[data-all-cmd]").forEach((b) => {
  b.onclick = () => sendTVCommand("all", b.dataset.allCmd);
});

el("btnCloseInspector").onclick = () => {
  state.selectedTvId = null;
  renderTVGrid();
  renderInspector();
};

el("btnInspPlaySelected").onclick = () => {
  if (!state.selectedTvId) return;
  playMediaOnTarget(state.selectedTvId, el("inspMediaSelect").value);
};

el("btnTVPlaylist").onclick = () => openPlaylistModal(state.selectedTvId);
el("playlistForm").onsubmit = async (e) => {
  e.preventDefault();
  const mediaIds = playlistIds();
  if (!mediaIds.length) {
    showToast("Tick at least one video or photo");
    return;
  }
  const target = el("plTarget").value;
  try {
    await api(`/api/tvs/${encodeURIComponent(target)}/play`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        mode: "playlist",
        mediaIds,
        slideDurationSec: Number(el("plSlideSec").value) || 8,
        loop: el("plLoop").checked,
        muted: el("plMuted").checked,
      }),
    });
    el("playlistModal").classList.add("hidden");
    showToast(`Playlist sent to ${targetName(target)}`);
  } catch (err) {
    showToast(err.message);
  }
};

document.querySelectorAll("[data-close-modal]").forEach((b) => {
  b.onclick = () => b.closest(".modal-backdrop").classList.add("hidden");
});

el("btnAddTV").onclick = () => {
  el("addTVForm").reset();
  el("addTVModal").classList.remove("hidden");
  el("addIP").focus();
};
el("addTVForm").onsubmit = async (e) => {
  e.preventDefault();
  try {
    const { tv } = await api("/api/tvs", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        ip: el("addIP").value.trim(),
        name: el("addName").value.trim(),
        group: el("addGroup").value.trim(),
        mac: el("addMAC").value.trim(),
      }),
    });
    el("addTVModal").classList.add("hidden");
    state.selectedTvId = tv.id;
    if (!state.tvs.some((t) => t.id === tv.id)) state.tvs.push(tv);
    renderAll();
    showToast("TV added. Pair it from the remote to control it.");
  } catch (err) {
    showToast(err.message);
  }
};

el("btnTVDefault").onclick = async () => {
  if (!state.selectedTvId) return;
  try {
    await api(`/api/tvs/${encodeURIComponent(state.selectedTvId)}/default`, { method: "POST" });
    showToast("Reverted display to Default Loop");
  } catch (err) {
    showToast(err.message);
  }
};

el("inspVolume").oninput = (e) => {
  el("inspVolVal").textContent = `${e.target.value}%`;
};
el("inspVolume").onchange = (e) => {
  if (!state.selectedTvId) return;
  sendTVCommand(state.selectedTvId, "volume", Number(e.target.value));
};

document.querySelectorAll("[data-tv-cmd]").forEach((b) => {
  b.onclick = () => {
    if (!state.selectedTvId) return;
    sendTVCommand(state.selectedTvId, b.dataset.tvCmd);
  };
});

el("tvMetaForm").addEventListener("input", () => { state.metaDirty = true; });
el("tvMetaForm").addEventListener("change", () => { state.metaDirty = true; });
el("tvMetaForm").onsubmit = async (e) => {
  e.preventDefault();
  if (!state.selectedTvId) return;
  const tv = state.tvs.find((t) => t.id === state.selectedTvId);
  const ip = el("metaIP").value.trim();
  try {
    await api(`/api/tvs/${encodeURIComponent(state.selectedTvId)}`, {
      method: "PATCH",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        name: el("metaName").value.trim(),
        group: el("metaGroup").value.trim(),
        displayType: el("metaType").value,
        mac: el("metaMAC").value.trim(),
        autoLaunch: el("metaAutoLaunch").checked,
        ip: ip === (tv?.ip || "") ? undefined : ip,
      }),
    });
    state.metaDirty = false;
    showToast("Display saved");
  } catch (err) {
    showToast(err.message);
  }
};

el("btnDeleteTV").onclick = async () => {
  if (!state.selectedTvId) return;
  try {
    await api(`/api/tvs/${encodeURIComponent(state.selectedTvId)}`, { method: "DELETE" });
    state.selectedTvId = null;
    renderTVGrid();
    renderInspector();
    showToast("Display removed");
  } catch (err) {
    showToast(err.message);
  }
};

el("btnRescan").onclick = async () => {
  try {
    await api("/api/media/rescan", { method: "POST" });
    showToast("Media folder rescanned");
  } catch (err) {
    showToast(err.message);
  }
};

el("btnUploadMedia").onclick = () => el("fileInput").click();
el("fileInput").onchange = (e) => uploadFiles(e.target.files);
const dz = el("uploadDropzone");
dz.ondragover = (e) => { e.preventDefault(); dz.classList.add("dragover"); };
dz.ondragleave = () => dz.classList.remove("dragover");
dz.ondrop = (e) => {
  e.preventDefault();
  dz.classList.remove("dragover");
  uploadFiles(e.dataTransfer.files);
};

document.querySelectorAll(".mode-card").forEach((card) => {
  card.onclick = () => {
    if (!state.defaultContent) state.defaultContent = {};
    state.defaultContent.mode = card.dataset.mode;
    renderDefaultBuilder();
  };
});

el("btnSaveDefault").onclick = async () => {
  const checked = Array.from(el("defaultOrderList").querySelectorAll("input:checked")).map((i) => i.value);
  const spec = {
    mode: state.defaultContent?.mode || "playlist",
    slideDurationSec: Number(el("defSlideSec").value) || 8,
    loop: el("defLoop").checked,
    muted: el("defMuted").checked,
    mediaIds: checked,
  };
  try {
    await api("/api/default-content", {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(spec),
    });
    showToast("Default Loop saved & pushed to displays");
  } catch (err) {
    showToast(err.message);
  }
};

el("uRole").onchange = () => {
  el("uTvsWrap").classList.toggle("hidden", el("uRole").value === "admin");
};
el("btnCancelEditUser").onclick = resetUserForm;

el("userForm").onsubmit = async (e) => {
  e.preventDefault();
  const role = el("uRole").value;
  const password = el("uPassword").value;
  const allowedTvs = Array.from(el("uTvCheckboxes").querySelectorAll("input:checked")).map((c) => c.value);
  const allowedGroups = el("uGroups").value.split(",").map((s) => s.trim()).filter(Boolean);

  try {
    if (state.editingUserId) {
      await api(`/api/users/${encodeURIComponent(state.editingUserId)}`, {
        method: "PATCH",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ role, password, allowedTvs, allowedGroups }),
      });
      resetUserForm();
      showToast("User updated");
    } else {
      if (!password) {
        showToast("Password is required for a new user");
        return;
      }
      await api("/api/users", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          username: el("uUsername").value.trim(),
          password,
          role,
          allowedTvs,
          allowedGroups,
        }),
      });
      resetUserForm();
      showToast("User created");
    }
  } catch (err) {
    showToast(err.message);
  }
};

el("btnCloseCastModal").onclick = () => el("castModal").classList.add("hidden");
el("castModal").onclick = (e) => {
  if (e.target === el("castModal")) el("castModal").classList.add("hidden");
};
function formatBytes(bytes) {
  if (!bytes) return "0 B";
  const units = ["B", "KB", "MB", "GB"];
  let i = 0;
  let val = bytes;
  while (val >= 1024 && i < units.length - 1) {
    val /= 1024;
    i++;
  }
  return `${val.toFixed(i === 0 ? 0 : 1)} ${units[i]}`;
}

function escapeHTML(str) {
  return String(str || "").replace(/[&<>"']/g, (c) => ({
    "&": "&amp;", "<": "&lt;", ">": "&gt;", "\"": "&quot;", "'": "&#39;",
  }[c]));
}

function escapeAttr(str) {
  return escapeHTML(str);
}

// Settings: server address and time zone
function showServerSettings() {
  const s = state.settings;
  if (!s) return;
  el("setPublicHost").value = s.publicHost;
  el("setTimeZone").value = s.timeZone;
  el("setPublicHostHint").textContent = s.publicHost
    ? `TVs open http://${s.publicHost}/player/`
    : `Blank: ${s.publicHostFlag ? "using the startup setting" : "worked out automatically"}, currently ${state.server?.host || "unknown"}`;
  el("setTimeZoneHint").textContent = `Schedules see ${s.serverTime} (${s.zone})`;
}

el("timeZones").append(...(Intl.supportedValuesOf?.("timeZone") || []).map((z) => new Option(z, z)));
el("serverForm").onsubmit = async (e) => {
  e.preventDefault();
  try {
    await api("/api/settings", {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ publicHost: el("setPublicHost").value, timeZone: el("setTimeZone").value }),
    });
    await loadInitial();
    showServerSettings();
    showToast("Server settings saved");
  } catch (err) {
    showToast(err.message);
  }
};

// Settings: white-label
async function saveBranding(path, opts, done) {
  try {
    await api(path, opts);
    await window.applyBranding();
    showToast(done);
  } catch (err) {
    showToast(err.message);
  }
}

el("brandForm").onsubmit = (e) => {
  e.preventDefault();
  saveBranding("/api/branding", {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ name: el("brandName").value }),
  }, "Name saved");
};
let logoTheme = "light";
document.querySelectorAll("[data-logo-upload]").forEach((b) => {
  b.onclick = () => {
    logoTheme = b.dataset.logoUpload;
    el("brandFile").click();
  };
});
el("brandFile").onchange = async (e) => {
  const file = e.target.files[0];
  if (file) await saveBranding(`/api/branding/logo?theme=${logoTheme}`, { method: "PUT", body: file }, "Logo saved");
  e.target.value = "";
};
document.querySelectorAll("[data-logo-remove]").forEach((b) => {
  b.onclick = () => saveBranding(`/api/branding/logo?theme=${b.dataset.logoRemove}`, { method: "DELETE" }, "Logo removed");
});

// Settings: primary colour. Presets match Sutra UI's accents.
const ACCENTS = {
  Cobalt: "#0f62fe", Indigo: "#3f51b5", Teal: "#00897b", Green: "#2e7d32",
  Orange: "#ef6c00", Purple: "#6a1b9a", Slate: "#455a64", Crimson: "#c62828",
};

function showColor(color) {
  el("brandColor").value = color;
  const current = color || ACCENTS.Cobalt;
  el("colorSwatches").querySelectorAll("button").forEach((b) => {
    b.setAttribute("aria-pressed", String(b.dataset.color === current));
  });
}

async function saveColor(color) {
  await saveBranding("/api/branding/color", {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ color }),
  }, color ? "Colour saved" : "Default colour restored");
  const saved = await window.applyBranding();
  showColor(saved.color);
}

el("colorSwatches").replaceChildren(...Object.entries(ACCENTS).map(([name, color]) => {
  const b = document.createElement("button");
  b.type = "button";
  b.className = "swatch";
  b.title = name;
  b.setAttribute("aria-label", name);
  b.dataset.color = color;
  b.style.background = color;
  b.onclick = () => saveColor(color);
  return b;
}));
el("colorForm").onsubmit = (e) => {
  e.preventDefault();
  saveColor(el("brandColor").value);
};
el("btnColorReset").onclick = () => saveColor("");

// The most common saturated colour in the logo; white, black and grey are ignored.
function dominantColor(img) {
  const size = 96;
  const canvas = document.createElement("canvas");
  canvas.width = canvas.height = size;
  const ctx = canvas.getContext("2d");
  ctx.drawImage(img, 0, 0, size, size);
  const data = ctx.getImageData(0, 0, size, size).data;
  const buckets = new Map();
  for (let i = 0; i < data.length; i += 4) {
    const [r, g, b, a] = data.slice(i, i + 4);
    if (a < 200 || Math.max(r, g, b) - Math.min(r, g, b) < 40) continue;
    const key = `${r >> 5},${g >> 5},${b >> 5}`;
    const sum = buckets.get(key) || [0, 0, 0, 0];
    buckets.set(key, [sum[0] + r, sum[1] + g, sum[2] + b, sum[3] + 1]);
  }
  const top = [...buckets.values()].sort((x, y) => y[3] - x[3])[0];
  if (!top) return "";
  return "#" + top.slice(0, 3).map((v) => Math.round(v / top[3]).toString(16).padStart(2, "0")).join("");
}

el("btnColorFromLogo").onclick = async () => {
  const img = new Image();
  img.src = `/brand/logo?v=${Date.now()}`;
  try {
    await img.decode();
  } catch (_) {
    showToast("Upload a logo first");
    return;
  }
  const color = dominantColor(img);
  if (color) await saveColor(color);
  else showToast("The logo has no distinct colour; pick one instead");
};

// Setup & Login Wiring
el("setupForm1").onsubmit = async (e) => {
  e.preventDefault();
  const username = el("setupUsername").value.trim();
  const pw1 = el("setupPassword").value;
  const pw2 = el("setupPassword2").value;
  if (pw1 !== pw2) {
    el("setupErr1").textContent = "Passwords do not match";
    el("setupErr1").classList.remove("hidden");
    return;
  }
  try {
    const res = await api("/api/auth/setup", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ username, password: pw1 }),
    });
    el("setupErr1").classList.add("hidden");
    el("setupQrImg").src = `data:image/svg+xml;utf8,${encodeURIComponent(res.qrSvg)}`;
    el("setupSecretText").textContent = `Manual key: ${res.secret}`;
    state.setupToken = res.setupToken;
    el("setupTotpCode").value = "";
    el("setupForm1").classList.add("hidden");
    el("setupForm2").classList.remove("hidden");
    el("setupTotpCode").focus();
  } catch (err) {
    el("setupErr1").textContent = err.message;
    el("setupErr1").classList.remove("hidden");
  }
};

el("setupForm2").onsubmit = async (e) => {
  e.preventDefault();
  const totpCode = el("setupTotpCode").value.trim();
  try {
    const res = await api("/api/auth/setup/verify", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ setupToken: state.setupToken, totpCode }),
    });
    hideAuthModals(res.user);
    await loadInitial();
    connectAdminWS();
    showToast("Admin account activated");
  } catch (err) {
    el("setupErr2").textContent = err.message;
    el("setupErr2").classList.remove("hidden");
  }
};

el("authForm").onsubmit = async (e) => {
  e.preventDefault();
  const username = el("authUsername").value.trim();
  const password = el("authPassword").value;
  const totpCode = state.authStep === "password" ? "" : el("authTotp").value.trim();
  el("authError").classList.add("hidden");
  el("authSubmit").disabled = true;
  try {
    const res = await fetch("/api/auth/login", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ username, password, totpCode }),
    });
    const data = await res.json().catch(() => ({}));
    if (data.enrollRequired) {
      setAuthStep("enroll", data);
      return;
    }
    if (data.totpRequired) {
      setAuthStep("code");
      return;
    }
    if (!res.ok) {
      if (state.authStep !== "password") el("authTotp").select();
      el("authError").textContent = data.error || "Sign in failed";
      el("authError").classList.remove("hidden");
      return;
    }
    hideAuthModals(data.user);
    await loadInitial();
    connectAdminWS();
    showToast(`Signed in as ${data.user?.username || username}`);
  } catch (err) {
    el("authError").textContent = err.message || "Sign in failed";
    el("authError").classList.remove("hidden");
  } finally {
    el("authSubmit").disabled = false;
  }
};

el("authBack").onclick = () => {
  el("authError").classList.add("hidden");
  el("authPassword").value = "";
  setAuthStep("password");
  el("authPassword").focus();
};

el("btnSetupBack").onclick = showSetupModal;

el("btnLogout").onclick = async () => {
  await fetch("/api/auth/logout", { method: "POST" }).catch(() => {});
  showAuthModal();
  el("wsDot").classList.remove("live");
  el("wsStatus").textContent = "Signed Out";
};

async function init() {
  try {
    const status = await api("/api/auth/status");
    if (status.needsSetup) {
      el("wsStatus").textContent = "Setup Required";
      showSetupModal();
    } else if (status.authenticated) {
      hideAuthModals(status.user);
      await loadInitial();
      connectAdminWS();
    } else {
      el("wsStatus").textContent = "Sign In";
      showAuthModal();
    }
  } catch (_) {
    el("wsStatus").textContent = "Sign In";
    showAuthModal();
  }
}

init();
