// Shows the organisation's name on the player. ES5 only: see player.js.
(function () {
  var xhr = new XMLHttpRequest();
  xhr.open("GET", "/api/branding");
  xhr.onload = function () {
    try {
      var data = JSON.parse(xhr.responseText);
      if (!data.name) return;
      document.title = document.title + " · " + data.name;
      var nodes = document.querySelectorAll("[data-brand]");
      for (var i = 0; i < nodes.length; i++) {
        nodes[i].textContent = data.name;
        nodes[i].classList.remove("hidden");
      }
    } catch (_) {}
  };
  xhr.send();
})();
