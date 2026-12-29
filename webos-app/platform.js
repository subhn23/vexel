// Unified platform adapter for LG Consumer webOS TVs and LG webOS Signage displays.
window.TVPlatform = (function () {
  function isSignageEnv() {
    return !!(window.idcap || window.SCAP || window.Configuration || window.Signage);
  }

  // Calls done exactly once with the reply, or {} if there is none in time.
  function lunaRequest(uri, params, done) {
    var finished = false;
    function finish(res) {
      if (finished) return;
      finished = true;
      if (done) done(res || {});
    }
    setTimeout(finish, 3000);
    try {
      if (window.webOS && window.webOS.service && typeof window.webOS.service.request === "function") {
        window.webOS.service.request(uri, {
          method: params.method || "",
          parameters: params.parameters || {},
          onSuccess: finish,
          onFailure: function () { finish({}); }
        });
        return;
      }
      if (window.PalmServiceBridge) {
        var bridge = new window.PalmServiceBridge();
        bridge.onservicecallback = function (msg) {
          try { finish(JSON.parse(msg)); } catch (_) { finish({}); }
        };
        bridge.call(uri + (params.method ? "/" + params.method : ""), JSON.stringify(params.parameters || {}));
        return;
      }
    } catch (_) {}
    finish({});
  }

  // Callback style rather than Promises, which the oldest TVs lack.
  function getDeviceInfo(done) {
    var info = { displayType: isSignageEnv() ? "signage" : (window.PalmSystem ? "consumer" : "browser"), model: "", mac: "" };
    if (!window.PalmSystem) return done(info);
    try {
      info.model = JSON.parse(window.PalmSystem.deviceInfo || "{}").modelName || "";
    } catch (_) {}

    // Read system info and the MAC address where the TV permits it.
    lunaRequest("luna://com.webos.service.tv.systemproperty", {
      method: "getSystemInfo",
      parameters: { keys: ["modelName", "firmwareVersion"] }
    }, function (sys) {
      if (sys.modelName) info.model = sys.modelName;
      lunaRequest("luna://com.webos.service.connectionmanager", { method: "getInfo", parameters: {} }, function (net) {
        if (net.wifiInfo && net.wifiInfo.macAddress) info.mac = net.wifiInfo.macAddress;
        else if (net.wiredInfo && net.wiredInfo.macAddress) info.mac = net.wiredInfo.macAddress;
        done(info);
      });
    });
  }

  function handlePower(action) {
    if (action === "reboot") {
      if (window.idcap && typeof window.idcap.request === "function") {
        window.idcap.request("idcap://system/reboot", {});
        return;
      }
      lunaRequest("luna://com.webos.service.tv.signage", {
        method: "reboot",
        parameters: {}
      });
    } else if (action === "power_off") {
      if (window.idcap && typeof window.idcap.request === "function") {
        window.idcap.request("idcap://power/off", {});
        return;
      }
      lunaRequest("luna://com.webos.service.tv.power", {
        method: "turnOff",
        parameters: {}
      });
    }
  }

  document.addEventListener("webOSRelaunch", function () {
    if (window.PalmSystem && window.PalmSystem.activate) {
      window.PalmSystem.activate();
    }
    location.reload();
  });

  if (window.PalmSystem && window.PalmSystem.stageReady) {
    window.PalmSystem.stageReady();
  }

  return {
    getDeviceInfo: getDeviceInfo,
    handlePower: handlePower
  };
})();
