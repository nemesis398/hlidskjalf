// Swaps in the bar, main and footer of a newer snapshot.
(function () {
  var busy = false, want, asked, opt = {credentials: "same-origin", redirect: "manual"};
  // An ended login answers with a redirect to Authelia, which "manual" turns
  // into an opaque answer: reload, and the browser follows it to the login.
  function ended(r) { return r.type === "opaqueredirect"; }
  function check() {
    var b = document.body.dataset;
    if (busy || want === undefined || want === b.seq || want === asked) return;
    busy = true; asked = want;
    var y = scrollY;
    fetch(location.href, opt).then(function (r) {
      if (ended(r)) location.reload();
      if (!r.ok) throw r;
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
    }).catch(function () { busy = false; asked = undefined; }); // the next event retries
  }
  // A stream closed by a non-200 answer (the hub restarting behind Caddy, an
  // ended login) never reopens by itself: ask every 5 s, reload once it answers.
  function wait() {
    fetch(location.href, opt).then(function (r) {
      if (r.ok || ended(r)) location.reload(); else throw r;
    }).catch(function () { setTimeout(wait, 5000); });
  }
  var es = new EventSource("/events");
  es.onmessage = function (e) { want = e.data; check(); };
  es.onerror = function () { if (es.readyState === 2) setTimeout(wait, 5000); };
})();
