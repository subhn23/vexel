// Unified platform adapter for LG Consumer webOS TVs and LG webOS Signage displays.
window.TVPlatform = (function () {
  function isSignageEnv() {
    return !!(window.idcap || window.SCAP || window.Configuration || window.Signage);
  }

  function lunaRequest(uri, params) {
    return new Promise(function (resolve) {
      try {
        if (window.webOS && window.webOS.service && typeof window.webOS.service.request === "function") {
          window.webOS.service.request(uri, {
            method: params.method || "",
            parameters: params.parameters || {},
            onSuccess: function (res) { resolve(res || {}); },
            onFailure: function () { resolve({}); }
          });
          return;
        }
        if (window.PalmServiceBridge) {
          var bridge = new window.PalmServiceBridge();
          bridge.onservicecallback = function (msg) {
            try { resolve(JSON.parse(msg)); } catch (_) { resolve({}); }
          };
          bridge.call(uri + (params.method ? "/" + params.method : ""), JSON.stringify(params.parameters || {}));
          return;
        }
      } catch (_) {}
      resolve({});
    });
  }

  async function getDeviceInfo() {
    var displayType = isSignageEnv() ? "signage" : (window.PalmSystem ? "consumer" : "browser");
    var model = "";
    var mac = "";

    if (window.PalmSystem) {
      try {
        var devInfo = window.PalmSystem.deviceInfo ? JSON.parse(window.PalmSystem.deviceInfo) : {};
        model = devInfo.modelName || "";
      } catch (_) {}

      // Attempt to read Signage / TV system info & Wi-Fi MAC if permitted.
      var sys = await lunaRequest("luna://com.webos.service.tv.systemproperty", {
        method: "getSystemInfo",
        parameters: { keys: ["modelName", "firmwareVersion"] }
      });
      if (sys && sys.modelName) model = sys.modelName;

      var net = await lunaRequest("luna://com.webos.service.connectionmanager", {
        method: "getInfo",
        parameters: {}
      });
      if (net && net.wifiInfo && net.wifiInfo.macAddress) {
        mac = net.wifiInfo.macAddress;
      } else if (net && net.wiredInfo && net.wiredInfo.macAddress) {
        mac = net.wiredInfo.macAddress;
      }

      // Signage-specific API probe (IDCAP / SCAP).
      if (window.idcap && typeof window.idcap.request === "function") {
        displayType = "signage";
      }
    }

    return { displayType: displayType, model: model, mac: mac };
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
