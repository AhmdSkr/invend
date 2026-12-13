// Gives the server the browser's time zone in a cookie, so that figures can be
// grouped by its days. A page marked with another zone is loaded once more. It
// is not when the cookie was already there, as the server then refused the
// zone, nor when the cookie does not stick.
(function () {
  document.addEventListener("DOMContentLoaded", function () {
    var figures = document.querySelector("[data-time-zone]");
    var zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
    if (!figures || !zone) return;
    var cookie = "tz=" + zone;
    function isSet() { return document.cookie.split("; ").indexOf(cookie) >= 0; }
    var wasSet = isSet();
    document.cookie = cookie + "; Path=/; SameSite=Lax";
    if (!wasSet && isSet() && figures.getAttribute("data-time-zone") !== zone) location.reload();
  });
})();
