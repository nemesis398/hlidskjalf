// Swaps in the bar, main and footer of a newer snapshot.
(function () {
  var busy = false, want, asked;
  function check() {
    var b = document.body.dataset;
    if (busy || want === undefined || want === b.seq || want === asked) return;
    busy = true; asked = want;
    var y = scrollY;
    fetch(location.href, {credentials: "same-origin"}).then(function (r) {
      if (!r.ok || r.redirected) throw r;
      return r.text();
    }).then(function (t) {
      var d = new DOMParser().parseFromString(t, "text/html");
      ["nav.bar", "main", "footer.foot"].forEach(function (s) {
        var o = document.querySelector(s), n = d.querySelector(s);
        if (o && n) o.replaceWith(n);
        else if (o) o.remove();
        else if (n) document.body.append(n);
      });
      b.seq = d.body.dataset.seq;
      scrollTo(0, y);
      busy = false;
      check();
    }).catch(function () { location.reload(); });
  }
  new EventSource("/events").onmessage = function (e) { want = e.data; check(); };
})();
