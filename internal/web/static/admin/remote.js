// The on-screen remote. It follows the selected display but can be pointed at
// any other one. It talks to the TV itself, so it works without the player.
const remote = {
  id: null,
  selected: null, // the inspector's display when last drawn
  status: null,
  details: null,
  error: "",
  loading: false,
  pairing: false,
};

function remoteTVNow() {
  return state.tvs.find((t) => t.id === remote.id);
}

function pointRemoteAt(id) {
  remote.id = id;
  remote.status = remote.details = null;
  remote.error = "";
  drawRemote();
  refreshRemote();
}

// Called by the inspector on every update; tv is null when the remote is hidden.
function renderRemote(tv) {
  el("tvRemote").classList.toggle("hidden", !tv);
  if (!tv) {
    remote.id = remote.selected = null;
    return;
  }
  if (remote.selected !== tv.id || !remoteTVNow()) {
    remote.selected = tv.id;
    pointRemoteAt(tv.id);
  } else {
    drawRemote();
  }
}

// Rebuilds a list only when it changed, so an open menu is left alone.
function setOptions(select, options, value) {
  const key = JSON.stringify(options);
  if (select.dataset.key !== key) {
    select.dataset.key = key;
    select.replaceChildren(...options.map(([v, text]) => new Option(text, v)));
  }
  if (select.value !== value) select.value = value;
}

function appTitle(id) {
  const inputs = remote.details?.inputs || [];
  return remote.details?.apps.find((a) => a.id === id)?.title
    || inputs.find((i) => i.appId === id)?.label
    || (id === "com.webos.app.home" ? "Home" : id);
}

function remoteStatusText(tv) {
  if (remote.pairing) return "Accept the request on the TV screen…";
  if (!tv.ip) return "No IP address. Enter one under Display Identity.";
  if (!tv.paired) return "Not paired. Turn the TV on, then pair it once.";
  if (remote.error) return remote.error;
  const st = remote.status;
  if (!st) return "Connecting…";
  if (st.power === "Screen Off") return "Screen is off, TV is on";
  if (st.power && st.power !== "Active" && st.power !== "Screen Saver") return `TV: ${st.power}`;
  const sound = st.volume === undefined ? "" : ` · Volume ${st.volume}${st.muted ? " (muted)" : ""}`;
  return `On screen: ${appTitle(st.appId) || "nothing"}${sound}`;
}

function drawRemote() {
  const tv = remoteTVNow();
  if (!tv) return;
  setOptions(el("remoteTV"), state.tvs.map((t) => [t.id, t.name || t.id]), tv.id);
  el("remoteStatus").textContent = remoteStatusText(tv);
  el("btnRemotePair").classList.toggle("hidden", tv.paired);
  el("btnRemotePair").disabled = remote.pairing || !tv.ip;
  el("btnRemoteRepair").classList.toggle("hidden", !tv.paired);
  el("btnRemoteRepair").disabled = remote.pairing;
  el("remoteKeys").disabled = !tv.paired || remote.pairing;
  el("btnRemoteScreen").disabled = !tv.paired || remote.pairing;
  el("btnRemoteScreen").textContent = remote.status?.power === "Screen Off" ? "Screen on" : "Screen off";
  el("btnRemoteMute").textContent = remote.status?.muted ? "Unmute" : "Mute";
  document.querySelector('[data-remote="wake"]').title = tv.mac ? "" : "Needs the TV's MAC address";

  const d = remote.details;
  const current = d?.inputs.find((i) => i.appId === remote.status?.appId)?.id || "";
  setOptions(el("remoteInput"), [["", d ? "Choose an input" : "—"]]
    .concat((d?.inputs || []).map((i) => [i.id, i.connected ? i.label : `${i.label} (nothing connected)`])), current);
  const apps = (d?.apps || []).map((a) => [a.id, a.title || a.id]).sort((a, b) => a[1].localeCompare(b[1]));
  setOptions(el("remoteApp"), [["", d ? "Choose an app" : "—"]].concat(apps), el("remoteApp").value);
  el("remoteInput").disabled = el("remoteApp").disabled = !d || !tv.paired;
  el("remoteInfo").textContent = d ? [d.model, d.webos].filter(Boolean).join(" · ") : "";
}

async function refreshRemote() {
  const tv = remoteTVNow();
  if (!tv?.paired || !tv.ip || remote.loading) return;
  remote.loading = true;
  const id = tv.id;
  try {
    const res = await api(`/api/tvs/${encodeURIComponent(id)}/remote${remote.details ? "" : "?details=1"}`);
    if (remote.id !== id) return;
    remote.status = res.status;
    remote.details = res.details || remote.details;
    remote.error = "";
  } catch (err) {
    if (remote.id === id) {
      remote.status = null;
      remote.error = err.message.startsWith("cannot reach") ? "TV is off or not reachable" : err.message;
    }
  } finally {
    remote.loading = false;
    if (remote.id === id) drawRemote();
    else refreshRemote(); // pointed elsewhere while this was in flight
  }
}

async function remoteSend(action, extra = {}) {
  const id = remote.id;
  if (!id) return false;
  try {
    const res = await api(`/api/tvs/${encodeURIComponent(id)}/command`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ action, ...extra }),
    });
    const result = res.results[0];
    if (!result.ok) showToast(result.error || "The TV did not respond");
    clearTimeout(remoteSend.timer);
    remoteSend.timer = setTimeout(refreshRemote, 1200); // the TV needs a moment to change
    return result.ok;
  } catch (err) {
    showToast(err.message);
    return false;
  }
}

async function pairRemote() {
  const id = remote.id;
  remote.pairing = true;
  drawRemote();
  const ok = await remoteSend("pair");
  remote.pairing = false;
  if (ok) {
    showToast("TV paired");
    const tv = state.tvs.find((t) => t.id === id);
    if (tv) tv.paired = true;
    remote.details = null;
    remote.error = "";
    refreshRemote();
  }
  drawRemote();
}

el("remoteDigits").innerHTML = [1, 2, 3, 4, 5, 6, 7, 8, 9, 0]
  .map((n) => `<button type="button" class="pill-btn soft" data-key="${n}">${n}</button>`).join("");
document.querySelectorAll("#tvRemote [data-key]").forEach((b) => {
  b.onclick = () => remoteSend("button", { value: b.dataset.key });
});
document.querySelectorAll("#tvRemote [data-remote]").forEach((b) => {
  b.onclick = async () => {
    if (await remoteSend(b.dataset.remote)) showToast(b.dataset.remote === "wake" ? "Wake signal sent" : "Turning off");
  };
});
el("btnRemoteScreen").onclick = () => remoteSend(remote.status?.power === "Screen Off" ? "screen_on" : "screen_off");
el("btnRemoteMute").onclick = () => remoteSend(remote.status?.muted ? "tv_unmute" : "tv_mute");
el("btnRemotePair").onclick = el("btnRemoteRepair").onclick = pairRemote;
el("remoteTV").onchange = (e) => pointRemoteAt(e.target.value);
el("remoteInput").onchange = (e) => {
  if (e.target.value) remoteSend("switch_input", { value: e.target.value });
};
el("btnRemoteLaunch").onclick = () => {
  const appId = el("remoteApp").value;
  if (appId) remoteSend("launch_app", { appId });
  else showToast("Choose an app first");
};
el("btnRemoteClose").onclick = () => {
  const appId = remote.status?.appId;
  if (appId) remoteSend("close_app", { appId });
  else showToast("Nothing to close");
};
// Arrow keys work once any key on the pad has focus.
el("remotePad").onkeydown = (e) => {
  const key = { ArrowUp: "UP", ArrowDown: "DOWN", ArrowLeft: "LEFT", ArrowRight: "RIGHT", Backspace: "BACK" }[e.key];
  if (!key) return;
  e.preventDefault();
  remoteSend("button", { value: key });
};
setInterval(() => {
  if (remote.id && state.view === "displays" && !document.hidden && !remote.pairing) refreshRemote();
}, 10000);
