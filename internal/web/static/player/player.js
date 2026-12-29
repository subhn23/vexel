// Runs in the browsers built into LG TVs, some more than ten years old, so this
// folder is written in ES5 by hand: no const/let, arrow functions, template
// strings, Promises, URL or URLSearchParams. TestPlayerRunsOnOldTVs checks it.
(function () {
  var config = window.TVCTRL_CONFIG || {};

  function parseQuery(search) {
    var out = {};
    var parts = search.replace(/^\?/, "").split("&");
    for (var i = 0; i < parts.length; i++) {
      if (!parts[i]) continue;
      var eq = parts[i].indexOf("=");
      var name = eq < 0 ? parts[i] : parts[i].slice(0, eq);
      var value = eq < 0 ? "" : parts[i].slice(eq + 1).replace(/\+/g, " ");
      try { out[decodeURIComponent(name)] = decodeURIComponent(value); } catch (_) {}
    }
    return out;
  }

  var qs = parseQuery(location.search);
  var pageOrigin = location.protocol + "//" + location.host;

  // Rewrites the page's own address, so a reload uses the changed values.
  function updateQuery(changes) {
    if (!/^https?:$/.test(location.protocol) || !window.history || !window.history.replaceState) return;
    var parts = [], key;
    for (key in changes) {
      if (changes[key] === null) delete qs[key];
      else qs[key] = changes[key];
    }
    for (key in qs) parts.push(encodeURIComponent(key) + "=" + encodeURIComponent(qs[key]));
    try {
      window.history.replaceState({}, "", location.pathname + (parts.length ? "?" + parts.join("&") : ""));
    } catch (_) {}
  }

  function readStore(key) {
    try { return localStorage.getItem(key) || ""; } catch (_) { return ""; }
  }
  function writeStore(key, value) {
    try {
      if (value) localStorage.setItem(key, value);
      else localStorage.removeItem(key);
    } catch (_) {}
  }

  function resolveServerHttp() {
    if (qs.server) {
      var a = document.createElement("a");
      a.href = qs.server;
      var origin = a.protocol + "//" + a.host;
      if (/^https?:$/.test(a.protocol) && a.host && (config.allowServerOverride === true || origin === pageOrigin)) {
        return origin;
      }
    }
    return (config.serverUrl || pageOrigin).replace(/\/$/, "");
  }

  function resolveInitialToken() {
    var fromQuery = qs.token;
    if (fromQuery) {
      updateQuery({ token: null });
      return fromQuery;
    }
    // This display's own credential comes before the shared enrolment token.
    return readStore("tvctrl_device_token") || config.playerToken || "";
  }

  var serverHttp = resolveServerHttp();
  var serverWs = serverHttp.replace(/^http/, "ws");
  var deviceToken = resolveInitialToken();

  function getDeviceId() {
    if (qs.id) return qs.id;
    var id = readStore("tvctrl_device_id");
    if (!id) {
      id = "tv-" + (Math.random().toString(36) + Math.random().toString(36)).replace(/0\./g, "").slice(0, 12);
      writeStore("tvctrl_device_id", id);
    }
    return id;
  }

  var deviceId = getDeviceId();
  var displayType = qs.type || (window.PalmSystem ? "consumer" : "browser");

  var videoEl = document.getElementById("videoA");
  var imgA = document.getElementById("imageA");
  var imgB = document.getElementById("imageB");
  var castImg = document.getElementById("castImg");
  var standbyEl = document.getElementById("standby");
  var standbyTitle = document.getElementById("standbyTitle");
  var standbySub = document.getElementById("standbySub");
  var standbyMeta = document.getElementById("standbyMeta");
  var statusBadge = document.getElementById("statusBadge");

  var socket = null;
  var heartbeatTimer = null;
  var reconnectDelay = 2000;
  var activeImgSlot = 0;
  var slideTimer = null;
  var retryTimer = null;
  var retryDelay = 3000;
  var currentSpec = null;
  var currentItems = [];
  var currentIndex = 0;
  var paused = false;
  var adminMuted = false;
  var playGeneration = 0;
  var castingActive = false;
  var prevCastUrl = null;
  var videoBlobUrl = null;
  var imageBlobUrls = [null, null];

  standbyMeta.textContent = "Device ID: " + deviceId + " · Server: " + serverHttp;

  function mediaUrl(filename) {
    var base = serverHttp + "/media/" + encodeURIComponent(filename);
    return deviceToken ? base + "?token=" + encodeURIComponent(deviceToken) : base;
  }

  function connected() {
    return !!socket && socket.readyState === WebSocket.OPEN;
  }

  // Finds where to play an item from. The server is preferred, because some TVs
  // cannot play stored video; the stored copy covers an outage. Calls
  // done(url, blobUrl): blobUrl is set when the copy is used.
  function sourceFor(item, preferStored, done) {
    if (connected() && !preferStored) return done(mediaUrl(item.filename), null);
    window.MediaCache.get(item, function (blob) {
      if (!blob) return done(mediaUrl(item.filename), null);
      var url = URL.createObjectURL(blob);
      done(url, url);
    });
  }

  function releaseVideoBlob() {
    if (videoBlobUrl) URL.revokeObjectURL(videoBlobUrl);
    videoBlobUrl = null;
  }

  function reportStatus(state, item, extraErr) {
    var payload = {
      type: "status",
      deviceId: deviceId,
      status: {
        state: state,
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
    var videoActive = !videoEl.classList.contains("hidden") && !castingActive;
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
    releaseVideoBlob();
    videoEl.classList.add("hidden");
    imgA.classList.add("hidden");
    imgB.classList.add("hidden");
    updateAudioHint();
  }

  function describeVideoError() {
    var err = videoEl.error;
    if (!err) return "video decode/network error";
    var names = { 1: "MEDIA_ERR_ABORTED", 2: "MEDIA_ERR_NETWORK", 3: "MEDIA_ERR_DECODE", 4: "MEDIA_ERR_SRC_NOT_SUPPORTED" };
    var codeName = names[err.code] || "CODE_" + err.code;
    return err.message ? codeName + ": " + err.message : codeName;
  }

  function showStandby(title, sub) {
    hideAllMedia();
    standbyTitle.textContent = title;
    standbySub.textContent = sub;
    standbyEl.classList.remove("hidden");
    reportStatus("idle", null);
  }

  // preferStored retries an item from the display's own copy after the server failed.
  function playCurrentItem(preferStored) {
    clearTimers();
    var gen = ++playGeneration;
    if (!currentItems || currentItems.length === 0) {
      showStandby("Connected — Waiting for Media", "Upload videos or photos in the Control Centre to start playback.");
      return;
    }

    if (currentIndex >= currentItems.length) currentIndex = 0;
    if (currentIndex < 0) currentIndex = currentItems.length - 1;

    var item = currentItems[currentIndex];
    var singleVideoLoop = currentItems.length === 1 && item.type === "video" && currentSpec.loop !== false;
    standbyEl.classList.add("hidden");

    if (item.type === "video") {
      imgA.classList.add("hidden");
      imgB.classList.add("hidden");
      videoEl.onended = null;
      videoEl.onerror = null;
      videoEl.onplaying = null;
      videoEl.loop = singleVideoLoop;
      videoEl.muted = adminMuted;
      videoEl.classList.remove("hidden");

      videoEl.onplaying = function () {
        if (gen !== playGeneration) return;
        retryDelay = 3000;
        updateAudioHint();
        reportStatus(paused ? "paused" : "playing", item);
      };

      var startPlay = function () {
        if (paused || gen !== playGeneration) return;
        var p = videoEl.play();
        if (p && typeof p["catch"] === "function") {
          p["catch"](function (err) {
            if (gen !== playGeneration || (err && err.name === "AbortError")) return;
            // Browser autoplay policy fallback: retry muted automatically so playback never stalls.
            if (!videoEl.muted) {
              videoEl.muted = true;
              updateAudioHint();
              var p2 = videoEl.play();
              if (p2 && typeof p2["catch"] === "function") {
                p2["catch"](function (err2) {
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

      videoEl.onended = function () {
        if (gen !== playGeneration) return;
        if (!singleVideoLoop) advance(1);
      };
      videoEl.onerror = function () {
        if (gen !== playGeneration) return;
        var detail = describeVideoError();
        if (videoBlobUrl && !preferStored && connected()) {
          playCurrentItem(); // this TV cannot play the stored copy, but the server is back
          return;
        }
        if (!preferStored && !videoBlobUrl) {
          window.MediaCache.get(item, function (blob) {
            if (gen !== playGeneration) return;
            if (blob) playCurrentItem(true);
            else skipAfterError(gen, item, detail);
          });
          return;
        }
        skipAfterError(gen, item, detail);
      };

      sourceFor(item, preferStored, function (url, blobUrl) {
        if (gen !== playGeneration) {
          if (blobUrl) URL.revokeObjectURL(blobUrl);
          return;
        }
        var old = videoBlobUrl;
        videoBlobUrl = blobUrl;
        videoEl.src = url;
        if (old) URL.revokeObjectURL(old);
        startPlay();
        reportStatus(paused ? "paused" : "playing", item);
      });
      return;
    }

    // Image slide
    videoEl.onended = null;
    videoEl.onerror = null;
    videoEl.pause();
    videoEl.classList.add("hidden");

    var nextImg = activeImgSlot === 0 ? imgA : imgB;
    var prevImg = activeImgSlot === 0 ? imgB : imgA;
    var slot = activeImgSlot;
    activeImgSlot = 1 - activeImgSlot;

    nextImg.onload = function () {
      if (gen !== playGeneration) return;
      retryDelay = 3000;
      nextImg.classList.remove("hidden");
      prevImg.classList.add("hidden");
      reportStatus(paused ? "paused" : "playing", item);
      scheduleNextSlide();
    };
    nextImg.onerror = function () {
      if (gen !== playGeneration) return;
      if (!preferStored && !imageBlobUrls[slot]) {
        window.MediaCache.get(item, function (blob) {
          if (gen !== playGeneration) return;
          if (blob) playCurrentItem(true);
          else skipAfterError(gen, item, "image load error");
        });
        return;
      }
      skipAfterError(gen, item, "image load error");
    };
    sourceFor(item, preferStored, function (url, blobUrl) {
      if (gen !== playGeneration) {
        if (blobUrl) URL.revokeObjectURL(blobUrl);
        return;
      }
      var old = imageBlobUrls[slot];
      imageBlobUrls[slot] = blobUrl;
      nextImg.src = url;
      if (old) URL.revokeObjectURL(old);
    });
  }

  function skipAfterError(gen, item, detail) {
    reportStatus("error", item, detail);
    retryTimer = setTimeout(function () {
      if (gen === playGeneration) advance(1);
    }, retryDelay);
    retryDelay = Math.min(30000, retryDelay * 2);
  }

  function scheduleNextSlide() {
    clearTimers();
    if (paused || !currentItems || currentItems.length <= 1) {
      if (currentItems.length === 1 && currentSpec && currentSpec.loop === false) return;
      if (currentItems.length === 1) return; // Single image stays displayed cleanly.
    }
    var sec = Math.max(2, Number(currentSpec && currentSpec.slideDurationSec) || 8);
    slideTimer = setTimeout(function () { advance(1); }, sec * 1000);
  }

  function advance(delta) {
    if (!currentItems || currentItems.length === 0) return;
    var next = currentIndex + delta;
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
    var blob = data instanceof window.Blob ? data : new window.Blob([data]);
    var nextUrl = URL.createObjectURL(blob);
    castImg.onload = function () {
      if (prevCastUrl && prevCastUrl !== nextUrl) {
        URL.revokeObjectURL(prevCastUrl);
      }
      prevCastUrl = nextUrl;
    };
    castImg.onerror = function () {
      URL.revokeObjectURL(nextUrl);
    };
    castImg.src = nextUrl;
  }

  function applySync(msg) {
    var nextSpec = msg.spec || { mode: "playlist", slideDurationSec: 8, loop: true };
    var nextItems = msg.items || [];
    window.MediaCache.sync(nextItems, mediaUrl);
    var sameContent =
      currentSpec &&
      currentSpec.updatedAt === nextSpec.updatedAt &&
      JSON.stringify(currentItems.map(function (i) { return i.id; })) === JSON.stringify(nextItems.map(function (i) { return i.id; }));

    if (msg.tvName) {
      standbyMeta.textContent = msg.tvName + " (" + deviceId + ") · Server: " + serverHttp;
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

  // play() returns nothing on Chromium before 50.
  function playQuietly() {
    var p = videoEl.play();
    if (p && typeof p["catch"] === "function") p["catch"](function () {});
  }

  function playWithAutoplayFallback(item) {
    var p = videoEl.play();
    if (p && typeof p["catch"] === "function") {
      p["catch"](function (err) {
        if (err && err.name === "AbortError") return;
        if (!videoEl.muted) {
          videoEl.muted = true;
          var p2 = videoEl.play();
          if (p2 && typeof p2["catch"] === "function") {
            p2["catch"](function (err2) {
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
    var item = currentItems[currentIndex];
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
          playQuietly();
        }
        reportStatus(paused ? "paused" : "playing", item);
        break;
      case "unmute": {
        adminMuted = false;
        videoEl.muted = false;
        if (!paused && !videoEl.classList.contains("hidden")) {
          var settled = false;
          var recoverIfPaused = function () {
            if (settled) return;
            settled = true;
            if (!paused && videoEl.paused) {
              // Browser autoplay policy paused the video when unmuting without a user gesture.
              videoEl.muted = true;
              updateAudioHint();
              playQuietly();
              reportStatus("playing", item, "Browser blocked unmuted audio — tap display once to allow sound");
            } else {
              updateAudioHint();
              reportStatus(paused ? "paused" : "playing", item);
            }
          };
          var p = videoEl.play();
          if (p && typeof p.then === "function") {
            p.then(function () { setTimeout(recoverIfPaused, 120); }).catch(recoverIfPaused);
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

  function connectWS() {
    var platform = window.TVPlatform;
    if (platform && platform.getDeviceInfo) platform.getDeviceInfo(openSocket);
    else openSocket({});
  }

  function openSocket(info) {
    var wsUrl = serverWs + "/ws/tv?id=" + encodeURIComponent(deviceId) + "&type=" + (encodeURIComponent(info.displayType || displayType));
    if (deviceToken) {
      wsUrl += "&token=" + encodeURIComponent(deviceToken);
    }
    socket = new WebSocket(wsUrl);
    socket.binaryType = "blob";

    socket.onopen = function () {
      reconnectDelay = 2000;
      if (heartbeatTimer) clearInterval(heartbeatTimer);
      heartbeatTimer = setInterval(function () {
        if (socket && socket.readyState === WebSocket.OPEN) {
          socket.send(JSON.stringify({ type: "ping", deviceId: deviceId }));
        }
      }, 25000);
      socket.send(JSON.stringify({
        type: "hello",
        deviceId: deviceId,
        deviceToken: deviceToken,
        displayType: info.displayType || displayType,
        model: info.model || "",
        mac: info.mac || "",
      }));
    };

    socket.onmessage = function (ev) {
      if (typeof ev.data !== "string") {
        renderCastFrame(ev.data);
        return;
      }
      try {
        var msg = JSON.parse(ev.data);
        if (msg.type === "pending") {
          showStandby("Awaiting Admin Approval", "Pairing Code: " + (msg.pairingCode || "—") + " · Approve this display in Vexel Control Centre.");
        } else if (msg.type === "admitted") {
          if (msg.deviceId) {
            deviceId = msg.deviceId;
            writeStore("tvctrl_device_id", deviceId);
            // The address wins over storage on a reload, so it must carry the ID we were given.
            if (qs.id && qs.id !== deviceId) updateQuery({ id: deviceId });
          }
          if (msg.deviceToken) {
            deviceToken = msg.deviceToken;
            writeStore("tvctrl_device_token", deviceToken);
          }
          standbyMeta.textContent = "Device ID: " + deviceId + " · Server: " + serverHttp;
        } else if (msg.type === "rejected") {
          deviceToken = "";
          writeStore("tvctrl_device_token", "");
          writeStore("tvctrl_last_sync", "");
          reconnectDelay = 30000;
          showStandby("Admission Rejected", msg.reason || "Contact an administrator to admit this display.");
        } else if (msg.type === "sync") applySync(msg);
        else if (msg.type === "command") handleCommand(msg);
        else if (msg.type === "cast_start") startCastMode();
        else if (msg.type === "cast_stop") stopCastMode(true);
      } catch (_) {}
    };

    socket.onclose = function () {
      if (heartbeatTimer) {
        clearInterval(heartbeatTimer);
        heartbeatTimer = null;
      }
      setTimeout(connectWS, reconnectDelay);
      reconnectDelay = Math.min(10000, reconnectDelay * 1.5);
    };

    socket.onerror = function () {
      try { socket.close(); } catch (_) {}
    };
  }

  function unlockAudioOnGesture() {
    if (!adminMuted && videoEl.muted && !paused && !videoEl.classList.contains("hidden")) {
      videoEl.muted = false;
      var p = videoEl.play();
      if (p && typeof p.then === "function") {
        p.then(function () {
          updateAudioHint();
          reportStatus("playing", currentItems[currentIndex]);
        })["catch"](function () {
          videoEl.muted = true;
          updateAudioHint();
        });
      } else {
        updateAudioHint();
        reportStatus("playing", currentItems[currentIndex]);
      }
    }
  }
  document.addEventListener("click", unlockAudioOnGesture, false);
  document.addEventListener("touchend", unlockAudioOnGesture, false);
  document.addEventListener("keydown", unlockAudioOnGesture, false);

  // Load cached default/last sync immediately so TVs keep playing even if server is restarting.
  try {
    var cached = localStorage.getItem("tvctrl_last_sync");
    if (cached) {
      applySync(JSON.parse(cached));
    } else {
      standbySub.textContent = "Connecting to " + serverHttp + "...";
    }
  } catch (_) {}

  connectWS();
})();
