// Posts this page's navigation timing to the hub, once, after load.
addEventListener("load", function () {
  setTimeout(function () {
    var n = performance.getEntriesByType("navigation")[0];
    if (!n) return;
    navigator.sendBeacon("/ui/timing", JSON.stringify({
      path: location.pathname,
      responseStart: n.responseStart,
      domContentLoadedEventEnd: n.domContentLoadedEventEnd,
      loadEventEnd: n.loadEventEnd
    }));
  }, 0);
});
