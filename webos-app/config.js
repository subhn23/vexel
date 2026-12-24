// Set serverUrl to your Go Control Centre server's DNS name (or IP) on your shared Wi-Fi DNS server.
// New displays connect to the Pending Approval queue until an Admin approves them.
window.TVCTRL_CONFIG = {
  serverUrl: "http://control.lan:8080"
};

// Allow override via webOS launchParams (e.g. when launched via SSAP with { serverUrl, playerToken }).
(function () {
  try {
    if (window.PalmSystem && window.PalmSystem.launchParams) {
      var lp = typeof window.PalmSystem.launchParams === "string"
        ? JSON.parse(window.PalmSystem.launchParams)
        : window.PalmSystem.launchParams;
      if (lp && lp.serverUrl) {
        window.TVCTRL_CONFIG.serverUrl = lp.serverUrl;
      }
      if (lp && lp.playerToken) {
        window.TVCTRL_CONFIG.playerToken = lp.playerToken;
      }
    }
  } catch (_) {}
})();
