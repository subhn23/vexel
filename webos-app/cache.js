// Keeps a copy of the current playlist on the display, so playback survives a
// server outage. IndexedDB is used because it works over plain http, where
// service workers do not. ES5 only: see the note at the top of player.js.
window.MediaCache = (function () {
  var MAX_TOTAL = 512 * 1024 * 1024;
  var MAX_FILE = 256 * 1024 * 1024;

  var db = null;
  var disabled = false;
  var queue = [];
  var active = null; // the XMLHttpRequest in progress
  var urlFor = null;
  var wanted = ""; // the playlist being stored
  var startTimer = null;

  function keyOf(item) {
    // A file replaced under the same name has another size or upload time.
    return item.filename + "|" + item.size + "|" + item.uploadedAt;
  }

  function open(done) {
    if (db || disabled) return done(db);
    try {
      var req = window.indexedDB.open("vexel-media", 1);
      req.onupgradeneeded = function () {
        req.result.createObjectStore("files");
        req.result.createObjectStore("meta", { keyPath: "key" });
      };
      req.onsuccess = function () { db = req.result; done(db); };
      req.onerror = req.onblocked = function () { disabled = true; done(null); };
    } catch (_) {
      disabled = true;
      done(null);
    }
  }

  function listMeta(done) {
    open(function (d) {
      if (!d) return done([]);
      var out = [];
      var req = d.transaction("meta").objectStore("meta").openCursor();
      req.onsuccess = function () {
        var cursor = req.result;
        if (!cursor) return done(out);
        out.push(cursor.value);
        cursor["continue"]();
      };
      req.onerror = function () { done([]); };
    });
  }

  function remove(keys, done) {
    open(function (d) {
      if (!d || !keys.length) return done();
      var tx = d.transaction(["files", "meta"], "readwrite");
      for (var i = 0; i < keys.length; i++) {
        tx.objectStore("files")["delete"](keys[i]);
        tx.objectStore("meta")["delete"](keys[i]);
      }
      tx.oncomplete = tx.onerror = tx.onabort = function () { done(); };
    });
  }

  // Stores a file; done(false) means the display has no room or cannot keep it.
  function put(item, blob, done) {
    open(function (d) {
      if (!d) return done(false);
      var finished = false;
      function finish(ok) { if (!finished) { finished = true; done(ok); } }
      try {
        var tx = d.transaction(["files", "meta"], "readwrite");
        tx.objectStore("files").put(blob, keyOf(item));
        tx.objectStore("meta").put({ key: keyOf(item), size: blob.size, used: Date.now() });
        tx.oncomplete = function () { finish(true); };
        tx.onerror = tx.onabort = function () { finish(false); };
      } catch (_) {
        finish(false);
      }
    });
  }

  function download(item, done) {
    var xhr = new XMLHttpRequest();
    active = xhr;
    xhr.open("GET", urlFor(item.filename));
    xhr.responseType = "blob";
    xhr.onload = function () {
      active = null;
      if (xhr.status !== 200 || !xhr.response || xhr.response.size !== item.size) return done(true);
      put(item, xhr.response, done);
    };
    xhr.onerror = xhr.onabort = function () { active = null; done(true); };
    xhr.send();
  }

  function next() {
    if (active || !queue.length) return;
    var item = queue.shift();
    download(item, function (keepGoing) {
      if (!keepGoing) { queue = []; return; } // full: what is stored stays usable
      next();
    });
  }

  // Makes the stored files match the playlist, oldest-used files going first
  // when room is needed.
  function sync(items, makeUrl) {
    urlFor = makeUrl;
    var list = items.map(keyOf).join("\n");
    if (list === wanted && (active || queue.length)) return; // already on it
    wanted = list;
    queue = [];
    clearTimeout(startTimer);
    if (active) active.abort();
    listMeta(function (meta) {
      var have = {}, want = {}, missing = [], total = 0, needed = 0, i;
      for (i = 0; i < meta.length; i++) { have[meta[i].key] = true; total += meta[i].size; }
      for (i = 0; i < items.length; i++) {
        var key = keyOf(items[i]);
        if (want[key] || !items[i].size || items[i].size > MAX_FILE || needed + items[i].size > MAX_TOTAL) continue;
        want[key] = true;
        needed += items[i].size;
        if (!have[key]) { missing.push(items[i]); total += items[i].size; }
      }
      var spare = [], drop = [];
      for (i = 0; i < meta.length; i++) if (!want[meta[i].key]) spare.push(meta[i]);
      spare.sort(function (a, b) { return a.used - b.used; });
      for (i = 0; i < spare.length && total > MAX_TOTAL; i++) {
        drop.push(spare[i].key);
        total -= spare[i].size;
      }
      remove(drop, function () {
        if (list !== wanted) return; // a newer playlist took over
        queue = missing;
        startTimer = setTimeout(next, 5000); // let playback get going first
      });
    });
  }

  // Calls done with a blob, or null when the file is not stored.
  function get(item, done) {
    open(function (d) {
      if (!d) return done(null);
      try {
        var req = d.transaction("files").objectStore("files").get(keyOf(item));
        req.onsuccess = function () { done(req.result || null); };
        req.onerror = function () { done(null); };
      } catch (_) {
        done(null);
      }
    });
  }

  return { sync: sync, get: get };
})();
