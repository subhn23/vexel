// Weekly schedules: content windows and power on/off times.
const DAY_NAMES = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];
const KIND_NAMES = { content: "Play content", power_on: "Turn on", power_off: "Turn off" };
let scheduleIds = null; // reads the playlist; null until the form is first shown
let editingSchedule = null;

el("schDays").replaceChildren(...[1, 2, 3, 4, 5, 6, 0].map((day) => {
  const b = document.createElement("button");
  b.type = "button";
  b.className = "chip";
  b.dataset.day = day;
  b.textContent = DAY_NAMES[day];
  b.onclick = () => setDay(b, !b.classList.contains("active"));
  return b;
}));

function setDay(button, on) {
  button.classList.toggle("active", on);
  button.setAttribute("aria-pressed", String(on));
}

function showScheduleKind() {
  const content = el("schKind").value === "content";
  document.querySelectorAll("[data-content-only]").forEach((n) => n.classList.toggle("hidden", !content));
}

function fillScheduleForm(sc) {
  editingSchedule = sc || null;
  el("schFormTitle").textContent = sc ? "Edit schedule" : "Add schedule";
  el("btnSaveSchedule").textContent = sc ? "Save changes" : "Add schedule";
  el("btnCancelSchedule").classList.toggle("hidden", !sc);
  el("schName").value = sc?.name || "";
  el("schKind").value = sc?.kind || "content";
  fillTargetSelect(el("schTarget"), sc?.target);
  const days = sc?.days || [1, 2, 3, 4, 5, 6, 0];
  el("schDays").querySelectorAll("button").forEach((b) => setDay(b, days.includes(Number(b.dataset.day))));
  el("schStart").value = sc?.start || "09:00";
  el("schEnd").value = sc?.end || "17:00";
  el("schSlideSec").value = sc?.spec?.slideDurationSec || state.defaultContent?.slideDurationSec || 8;
  el("schMuted").checked = !!sc?.spec?.muted;
  scheduleIds = mediaPicker(el("schMedia"), sc?.spec?.mediaIds);
  showScheduleKind();
}

// Refreshes the form's choices on opening the view, unless an edit is under way.
function openScheduleView() {
  const s = state.settings;
  el("schClock").textContent = s ? `Times are ${s.timeZone || "server time"} (${s.zone}). Change this in Settings.` : "";
  if (!editingSchedule && !el("schName").value) fillScheduleForm(null);
}

async function saveSchedule(sc, message) {
  try {
    await api(sc.id ? `/api/schedules/${encodeURIComponent(sc.id)}` : "/api/schedules", {
      method: sc.id ? "PUT" : "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(sc),
    });
    showToast(message);
    return true;
  } catch (err) {
    showToast(err.message);
    return false;
  }
}

function renderScheduleList() {
  if (!isAdmin()) return;
  const box = el("scheduleList");
  if (!state.schedules.length) {
    box.innerHTML = `<div class="empty">No schedules yet.</div>`;
    return;
  }
  const running = new Set(state.tvs.map((t) => t.activeSchedule).filter(Boolean));
  box.innerHTML = state.schedules.map((sc) => {
    const days = sc.days.length === 7 ? "Every day" : [1, 2, 3, 4, 5, 6, 0].filter((d) => sc.days.includes(d)).map((d) => DAY_NAMES[d]).join(", ");
    const time = sc.kind !== "content" ? sc.start
      : sc.start === sc.end ? `24 hours from ${sc.start}`
      : `${sc.start}–${sc.end}${sc.end < sc.start ? " next day" : ""}`;
    const what = sc.kind === "content" ? `${sc.spec.mediaIds.length} item(s)` : KIND_NAMES[sc.kind];
    const tag = !sc.enabled ? "Off" : sc.kind === "content" && running.has(sc.name) ? "Playing now" : "";
    return `
      <div class="kv-row">
        <div>
          <div class="kv-val">${escapeHTML(sc.name)}${tag ? ` <span class="node-capsule sch-tag">${tag}</span>` : ""}</div>
          <div class="kv-key">${escapeHTML(`${days} · ${time} · ${what} · ${targetName(sc.target)}`)}</div>
        </div>
        <div class="inline-actions">
          <button type="button" class="pill-btn soft xs" data-sch-toggle="${escapeAttr(sc.id)}">${sc.enabled ? "Turn off" : "Turn on"}</button>
          <button type="button" class="pill-btn soft xs" data-sch-edit="${escapeAttr(sc.id)}">Edit</button>
          <button type="button" class="pill-btn danger xs" data-sch-delete="${escapeAttr(sc.id)}">Delete</button>
        </div>
      </div>`;
  }).join("");

  const find = (id) => state.schedules.find((s) => s.id === id);
  box.querySelectorAll("[data-sch-toggle]").forEach((b) => {
    b.onclick = () => {
      const sc = find(b.dataset.schToggle);
      saveSchedule({ ...sc, enabled: !sc.enabled }, sc.enabled ? "Schedule turned off" : "Schedule turned on");
    };
  });
  box.querySelectorAll("[data-sch-edit]").forEach((b) => {
    b.onclick = () => fillScheduleForm(find(b.dataset.schEdit));
  });
  box.querySelectorAll("[data-sch-delete]").forEach((b) => {
    b.onclick = async () => {
      try {
        await api(`/api/schedules/${encodeURIComponent(b.dataset.schDelete)}`, { method: "DELETE" });
        if (editingSchedule?.id === b.dataset.schDelete) fillScheduleForm(null);
        showToast("Schedule deleted");
      } catch (err) {
        showToast(err.message);
      }
    };
  });
}

el("schKind").onchange = showScheduleKind;
el("btnCancelSchedule").onclick = () => fillScheduleForm(null);
el("scheduleForm").onsubmit = async (e) => {
  e.preventDefault();
  const kind = el("schKind").value;
  const sc = {
    id: editingSchedule?.id,
    name: el("schName").value.trim(),
    kind,
    target: el("schTarget").value,
    days: [...el("schDays").querySelectorAll(".active")].map((b) => Number(b.dataset.day)),
    start: el("schStart").value,
    enabled: editingSchedule ? editingSchedule.enabled : true,
  };
  if (kind === "content") {
    sc.end = el("schEnd").value;
    sc.spec = {
      mode: "playlist",
      mediaIds: scheduleIds(),
      slideDurationSec: Number(el("schSlideSec").value) || 8,
      loop: true,
      muted: el("schMuted").checked,
    };
  }
  if (await saveSchedule(sc, "Schedule saved")) fillScheduleForm(null);
};
