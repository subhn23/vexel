(function () {
  const qs = new URLSearchParams(location.search);
  const config = window.TVCTRL_CONFIG || {};

  function resolveServerHttp() {
    const rawOverride = qs.get("server");
    if (rawOverride) {
      try {
        const parsed = new URL(rawOverride, location.origin);
        if (config.allowServerOverride === true || parsed.origin === location.origin) {
          return parsed.origin.replace(/\/$/, "");
        }
      } catch (_) {}
    }
    return (config.serverUrl || location.origin).replace(/\/$/, "");
  }

  function resolveInitialToken() {
    const fromQuery = qs.get("token");
    if (fromQuery) {
      try {
        if ((location.protocol === "http:" || location.protocol === "https:") && window.history && window.history.replaceState) {
          const clean = new URL(location.href);
          clean.searchParams.delete("token");
          window.history.replaceState({}, "", clean.toString());
        }
      } catch (_) {}
      return fromQuery;
    }
    return config.playerToken || localStorage.getItem("tvctrl_device_token") || "";
  }

  const serverHttp = resolveServerHttp();
  const serverWs = serverHttp.replace(/^http/, "ws");
  let deviceToken = resolveInitialToken();

  function getDeviceId() {
    const fromQuery = qs.get("id");
    if (fromQuery) return fromQuery;
    let id = localStorage.getItem("tvctrl_device_id");
    if (!id) {
      if (window.crypto && typeof window.crypto.randomUUID === "function") {
        id = "tv-" + window.crypto.randomUUID().slice(0, 12);
      } else {
        id = "tv-" + Math.random().toString(36).slice(2, 10);
      }
      localStorage.setItem("tvctrl_device_id", id);
    }
    return id;
  }

  let deviceId = getDeviceId();
  const displayType = qs.get("type") || (window.PalmSystem ? "consumer" : "browser");

  const videoEl = document.getElementById("videoA");
  const imgA = document.getElementById("imageA");
  const imgB = document.getElementById("imageB");
  const castImg = document.getElementById("castImg");
  const standbyEl = document.getElementById("standby");
  const standbyTitle = document.getElementById("standbyTitle");
  const standbySub = document.getElementById("standbySub");
  const standbyMeta = document.getElementById("standbyMeta");
  const statusBadge = document.getElementById("statusBadge");

  let socket = null;
  let heartbeatTimer = null;
  let reconnectDelay = 2000;
  let activeImgSlot = 0;
  let slideTimer = null;
  let retryTimer = null;
  let retryDelay = 3000;
  let currentSpec = null;
  let currentItems = [];
  let currentIndex = 0;
  let paused = false;
  let adminMuted = false;
  let playGeneration = 0;
  let castingActive = false;
  let prevCastUrl = null;

  standbyMeta.textContent = `Device ID: ${deviceId} · Server: ${serverHttp}`;

  function mediaUrl(filename) {
    const base = `${serverHttp}/media/${encodeURIComponent(filename)}`;
    return deviceToken ? `${base}?token=${encodeURIComponent(deviceToken)}` : base;
  }

  function reportStatus(state, item, extraErr) {
    const payload = {
      type: "status",
      deviceId,
      status: {
        state,
        currentTitle: item ? item.filename : "",
        currentId: item ? item.id : "",
        mode: currentSpec ? currentSpec.mode : "",
        muted: videoEl.muted,
        error: extraErr || "",
      },
    };
    if (socket && socket.readyState === WebSocket.OPEN) {
      socket.send(JSON.stringify(payload));
    }
  }

  function clearTimers() {
    if (slideTimer) {
      clearTimeout(slideTimer);
      slideTimer = null;
    }
    if (retryTimer) {
      clearTimeout(retryTimer);
      retryTimer = null;
    }
  }

  function updateAudioHint() {
    if (!statusBadge) return;
    const videoActive = !videoEl.classList.contains("hidden") && !castingActive;
    if (videoActive && !adminMuted && videoEl.muted) {
      statusBadge.textContent = "Tap anywhere on screen to enable sound";
      statusBadge.classList.remove("hidden");
    } else {
      statusBadge.classList.add("hidden");
    }
  }

  function hideAllMedia() {
    clearTimers();
    videoEl.onended = null;
    videoEl.onerror = null;
    videoEl.onplaying = null;
    videoEl.pause();
    videoEl.removeAttribute("src");
    videoEl.load();
    videoEl.classList.add("hidden");
    imgA.classList.add("hidden");
    imgB.classList.add("hidden");
    updateAudioHint();
  }

  function describeVideoError() {
    const err = videoEl.error;
    if (!err) return "video decode/network error";
    const names = { 1: "MEDIA_ERR_ABORTED", 2: "MEDIA_ERR_NETWORK", 3: "MEDIA_ERR_DECODE", 4: "MEDIA_ERR_SRC_NOT_SUPPORTED" };
    const codeName = names[err.code] || `CODE_${err.code}`;
    return err.message ? `${codeName}: ${err.message}` : codeName;
  }

  function showStandby(title, sub) {
    hideAllMedia();
    standbyTitle.textContent = title;
    standbySub.textContent = sub;
    standbyEl.classList.remove("hidden");
    reportStatus("idle", null);
  }

  function playCurrentItem() {
    clearTimers();
    const gen = ++playGeneration;
    if (!currentItems || currentItems.length === 0) {
      showStandby("Connected — Waiting for Media", "Upload videos or photos in the Control Centre to start playback.");
      return;
    }

    if (currentIndex >= currentItems.length) currentIndex = 0;
    if (currentIndex < 0) currentIndex = currentItems.length - 1;

    const item = currentItems[currentIndex];
    const singleVideoLoop = currentItems.length === 1 && item.type === "video" && currentSpec.loop !== false;
    standbyEl.classList.add("hidden");

    if (item.type === "video") {
      imgA.classList.add("hidden");
      imgB.classList.add("hidden");
      videoEl.onended = null;
      videoEl.onerror = null;
      videoEl.onplaying = null;
      videoEl.loop = singleVideoLoop;
      videoEl.muted = adminMuted;
      videoEl.src = mediaUrl(item.filename);
      videoEl.classList.remove("hidden");

      videoEl.onplaying = () => {
        if (gen !== playGeneration) return;
        retryDelay = 3000;
        updateAudioHint();
        reportStatus(paused ? "paused" : "playing", item);
      };

      const startPlay = () => {
        if (paused || gen !== playGeneration) return;
        const p = videoEl.play();
        if (p && typeof p.catch === "function") {
          p.catch((err) => {
            if (gen !== playGeneration || (err && err.name === "AbortError")) return;
            // Browser autoplay policy fallback: retry muted automatically so playback never stalls.
            if (!videoEl.muted) {
              videoEl.muted = true;
              updateAudioHint();
              const p2 = videoEl.play();
              if (p2 && typeof p2.catch === "function") {
                p2.catch((err2) => {
                  if (gen !== playGeneration || (err2 && err2.name === "AbortError")) return;
                  reportStatus("error", item, String(err2));
                });
              }
            } else {
              reportStatus("error", item, String(err));
            }
          });
        }
      };

      videoEl.onended = () => {
        if (gen !== playGeneration) return;
        if (!singleVideoLoop) advance(1);
      };
      videoEl.onerror = () => {
        if (gen !== playGeneration) return;
        const detail = describeVideoError();
        reportStatus("error", item, detail);
        retryTimer = setTimeout(() => {
          if (gen === playGeneration) advance(1);
        }, retryDelay);
        retryDelay = Math.min(30000, retryDelay * 2);
      };

      startPlay();
      reportStatus(paused ? "paused" : "playing", item);
      return;
    }

    // Image slide
    videoEl.onended = null;
    videoEl.onerror = null;
    videoEl.pause();
    videoEl.classList.add("hidden");

    const nextImg = activeImgSlot === 0 ? imgA : imgB;
    const prevImg = activeImgSlot === 0 ? imgB : imgA;
    activeImgSlot = 1 - activeImgSlot;

    nextImg.onload = () => {
      if (gen !== playGeneration) return;
      retryDelay = 3000;
      nextImg.classList.remove("hidden");
      prevImg.classList.add("hidden");
      reportStatus(paused ? "paused" : "playing", item);
      scheduleNextSlide();
    };
    nextImg.onerror = () => {
      if (gen !== playGeneration) return;
      reportStatus("error", item, "image load error");
      retryTimer = setTimeout(() => {
        if (gen === playGeneration) advance(1);
      }, retryDelay);
      retryDelay = Math.min(30000, retryDelay * 2);
    };
    nextImg.src = mediaUrl(item.filename);
  }

  function scheduleNextSlide() {
    clearTimers();
    if (paused || !currentItems || currentItems.length <= 1) {
      if (currentItems.length === 1 && currentSpec && currentSpec.loop === false) return;
      if (currentItems.length === 1) return; // Single image stays displayed cleanly.
    }
    const sec = Math.max(2, Number(currentSpec?.slideDurationSec) || 8);
    slideTimer = setTimeout(() => advance(1), sec * 1000);
  }

  function advance(delta) {
    if (!currentItems || currentItems.length === 0) return;
    const next = currentIndex + delta;
    if (next >= currentItems.length && currentSpec && currentSpec.loop === false) {
      showStandby("Playback Finished", "Waiting for next command from Control Centre.");
      return;
    }
    currentIndex = (next + currentItems.length) % currentItems.length;
    playCurrentItem();
  }

  function startCastMode() {
    castingActive = true;
    hideAllMedia();
    standbyEl.classList.add("hidden");
    castImg.classList.remove("hidden");
  }

  function stopCastMode(resumePlaylist) {
    castingActive = false;
    castImg.classList.add("hidden");
    castImg.onload = null;
    castImg.removeAttribute("src");
    if (prevCastUrl) {
      URL.revokeObjectURL(prevCastUrl);
      prevCastUrl = null;
    }
    if (resumePlaylist) {
      playCurrentItem();
    }
  }

  function renderCastFrame(data) {
    if (!castingActive) return;
    const blob = data instanceof Blob ? data : new Blob([data]);
    const nextUrl = URL.createObjectURL(blob);
    castImg.onload = () => {
      if (prevCastUrl && prevCastUrl !== nextUrl) {
        URL.revokeObjectURL(prevCastUrl);
      }
      prevCastUrl = nextUrl;
    };
    castImg.onerror = () => {
      URL.revokeObjectURL(nextUrl);
    };
    castImg.src = nextUrl;
  }

  function applySync(msg) {
    const nextSpec = msg.spec || { mode: "playlist", slideDurationSec: 8, loop: true };
    const nextItems = msg.items || [];
    const sameContent =
      currentSpec &&
      currentSpec.updatedAt === nextSpec.updatedAt &&
      JSON.stringify(currentItems.map((i) => i.id)) === JSON.stringify(nextItems.map((i) => i.id));

    if (msg.tvName) {
      standbyMeta.textContent = `${msg.tvName} (${deviceId}) · Server: ${serverHttp}`;
    }
    try {
      localStorage.setItem("tvctrl_last_sync", JSON.stringify(msg));
    } catch (_) {}

    if (sameContent && !videoEl.error && !castingActive) {
      return;
    }

    stopCastMode(false);
    currentSpec = nextSpec;
    currentItems = nextItems;
    currentIndex = 0;
    paused = false;
    adminMuted = !!nextSpec.muted;
    retryDelay = 3000;
    playCurrentItem();
  }

  function playWithAutoplayFallback(item) {
    const p = videoEl.play();
    if (p && typeof p.catch === "function") {
      p.catch((err) => {
        if (err && err.name === "AbortError") return;
        if (!videoEl.muted) {
          videoEl.muted = true;
          const p2 = videoEl.play();
          if (p2 && typeof p2.catch === "function") {
            p2.catch((err2) => {
              if (err2 && err2.name === "AbortError") return;
              reportStatus("error", item, String(err2));
            });
          } else {
            reportStatus("playing", item, "Browser blocked unmuted audio — tap display once to allow sound");
          }
        }
      });
    }
  }

  function handleCommand(msg) {
    const item = currentItems[currentIndex];
    switch (msg.action) {
      case "pause":
        paused = true;
        clearTimers();
        if (!videoEl.classList.contains("hidden")) videoEl.pause();
        reportStatus("paused", item);
        break;
      case "resume":
        paused = false;
        if (!videoEl.classList.contains("hidden")) {
          playWithAutoplayFallback(item);
        } else {
          scheduleNextSlide();
        }
        reportStatus("playing", item);
        break;
      case "next":
        paused = false;
        advance(1);
        break;
      case "prev":
        paused = false;
        advance(-1);
        break;
      case "mute":
        adminMuted = true;
        videoEl.muted = true;
        updateAudioHint();
        if (!paused && !videoEl.classList.contains("hidden") && videoEl.paused) {
          videoEl.play().catch(() => {});
        }
        reportStatus(paused ? "paused" : "playing", item);
        break;
      case "unmute": {
        adminMuted = false;
        videoEl.muted = false;
        if (!paused && !videoEl.classList.contains("hidden")) {
          let settled = false;
          const recoverIfPaused = () => {
            if (settled) return;
            settled = true;
            if (!paused && videoEl.paused) {
              // Browser autoplay policy paused the video when unmuting without a user gesture.
              videoEl.muted = true;
              updateAudioHint();
              videoEl.play().catch(() => {});
              reportStatus("playing", item, "Browser blocked unmuted audio — tap display once to allow sound");
            } else {
              updateAudioHint();
              reportStatus(paused ? "paused" : "playing", item);
            }
          };
          const p = videoEl.play();
          if (p && typeof p.then === "function") {
            p.then(() => setTimeout(recoverIfPaused, 120)).catch(recoverIfPaused);
          } else {
            setTimeout(recoverIfPaused, 120);
          }
        } else {
          updateAudioHint();
          reportStatus(paused ? "paused" : "playing", item);
        }
        break;
      }
      case "volume":
        if (typeof msg.value === "number") {
          videoEl.volume = Math.max(0, Math.min(1, msg.value / 100));
        }
        break;
      case "reload":
        location.reload();
        break;
      case "power_off":
      case "reboot":
        if (window.TVPlatform && typeof window.TVPlatform.handlePower === "function") {
          window.TVPlatform.handlePower(msg.action);
        }
        break;
    }
  }

  async function connectWS() {
    const info = window.TVPlatform && window.TVPlatform.getDeviceInfo
      ? await window.TVPlatform.getDeviceInfo().catch(() => ({}))
      : {};

    let wsUrl = `${serverWs}/ws/tv?id=${encodeURIComponent(deviceId)}&type=${encodeURIComponent(info.displayType || displayType)}`;
    if (deviceToken) {
      wsUrl += `&token=${encodeURIComponent(deviceToken)}`;
    }
    socket = new WebSocket(wsUrl);
    socket.binaryType = "blob";

    socket.onopen = () => {
      reconnectDelay = 2000;
      if (heartbeatTimer) clearInterval(heartbeatTimer);
      heartbeatTimer = setInterval(() => {
        if (socket && socket.readyState === WebSocket.OPEN) {
          socket.send(JSON.stringify({ type: "ping", deviceId }));
        }
      }, 25000);
      socket.send(JSON.stringify({
        type: "hello",
        deviceId,
        deviceToken,
        displayType: info.displayType || displayType,
        model: info.model || "",
        mac: info.mac || "",
      }));
    };

    socket.onmessage = (ev) => {
      if (typeof ev.data !== "string") {
        renderCastFrame(ev.data);
        return;
      }
      try {
        const msg = JSON.parse(ev.data);
        if (msg.type === "pending") {
          showStandby("Awaiting Admin Approval", `Pairing Code: ${msg.pairingCode || "—"} · Approve this display in Vexel Control Centre.`);
        } else if (msg.type === "admitted") {
          if (msg.deviceId) {
            deviceId = msg.deviceId;
            try { localStorage.setItem("tvctrl_device_id", deviceId); } catch (_) {}
          }
          if (msg.deviceToken) {
            deviceToken = msg.deviceToken;
            try { localStorage.setItem("tvctrl_device_token", deviceToken); } catch (_) {}
          }
          standbyMeta.textContent = `Device ID: ${deviceId} · Server: ${serverHttp}`;
        } else if (msg.type === "rejected") {
          deviceToken = "";
          try {
            localStorage.removeItem("tvctrl_device_token");
            localStorage.removeItem("tvctrl_last_sync");
          } catch (_) {}
          reconnectDelay = 30000;
          showStandby("Admission Rejected", msg.reason || "Contact an administrator to admit this display.");
        } else if (msg.type === "sync") applySync(msg);
        else if (msg.type === "command") handleCommand(msg);
        else if (msg.type === "cast_start") startCastMode();
        else if (msg.type === "cast_stop") stopCastMode(true);
      } catch (_) {}
    };

    socket.onclose = () => {
      if (heartbeatTimer) {
        clearInterval(heartbeatTimer);
        heartbeatTimer = null;
      }
      setTimeout(connectWS, reconnectDelay);
      reconnectDelay = Math.min(10000, reconnectDelay * 1.5);
    };

    socket.onerror = () => {
      try { socket.close(); } catch (_) {}
    };
  }

  function unlockAudioOnGesture() {
    if (!adminMuted && videoEl.muted && !paused && !videoEl.classList.contains("hidden")) {
      videoEl.muted = false;
      const p = videoEl.play();
      if (p && typeof p.then === "function") {
        p.then(() => {
          updateAudioHint();
          reportStatus("playing", currentItems[currentIndex]);
        }).catch(() => {
          videoEl.muted = true;
          updateAudioHint();
        });
      } else {
        updateAudioHint();
        reportStatus("playing", currentItems[currentIndex]);
      }
    }
  }
  document.addEventListener("click", unlockAudioOnGesture, { passive: true });
  document.addEventListener("touchend", unlockAudioOnGesture, { passive: true });
  document.addEventListener("keydown", unlockAudioOnGesture, { passive: true });

  // Load cached default/last sync immediately so TVs keep playing even if server is restarting.
  try {
    const cached = localStorage.getItem("tvctrl_last_sync");
    if (cached) {
      applySync(JSON.parse(cached));
    } else {
      standbySub.textContent = `Connecting to ${serverHttp}...`;
    }
  } catch (_) {}

  connectWS();
})();
