// A filter badge removed by keyboard puts the focus back on its filter's
// control: the badge's link is followed with a fragment naming the control,
// which the browser focuses once the list is shown again. A pointer's click
// counts its clicks in detail, a key's counts none; a click that asks for
// another tab or window is left to the browser. Without this script every
// badge is the plain link.
(function () {
  "use strict";

  document.addEventListener("click", function (e) {
    if (e.detail !== 0 || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
    var badge = e.target.closest("a[data-filter-control]");
    if (!badge) return;
    e.preventDefault();
    location.assign(badge.getAttribute("href") + "#" + badge.getAttribute("data-filter-control"));
  });
})();
