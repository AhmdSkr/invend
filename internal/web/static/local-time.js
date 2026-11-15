// Rewrites every <time datetime="..."> into the browser's own time zone, with
// the full local date and zone as its tooltip. The server writes UTC, saying
// so, as the text to show without script; this replaces it once the page, or
// a table htmx swaps in, is there.
(function () {
  var fmt = new Intl.DateTimeFormat(undefined, {
    day: "numeric", month: "short", year: "numeric",
    hour: "2-digit", minute: "2-digit", hourCycle: "h23",
  });

  function localize(root) {
    (root || document).querySelectorAll("time[datetime]").forEach(function (el) {
      var d = new Date(el.getAttribute("datetime"));
      if (isNaN(d.getTime())) return;
      el.textContent = fmt.format(d);
      el.title = d.toString();
    });
  }

  document.addEventListener("DOMContentLoaded", function () { localize(); });
  document.addEventListener("htmx:afterSwap", function (e) { localize(e.detail.target); });
})();
