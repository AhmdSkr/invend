// Makes a feed (shell/feed.html) compact. The server sends every row's
// details open, their Details buttons hidden, and no day headings, so the
// page is whole without script. This closes each row's details behind its
// button, adds Show more to text taller than three lines, and puts a
// heading over each day in the viewer's own zone. It works by delegation and
// runs again on what htmx swaps in, so a page turned in place gets the same.
// Its markup comes from the page's <template>s, never from HTML strings.
(function () {
  var dayFormat = new Intl.DateTimeFormat(undefined, { weekday: "short", day: "numeric", month: "short" });
  var dayFormatWithYear = new Intl.DateTimeFormat(undefined, { weekday: "short", day: "numeric", month: "short", year: "numeric" });
  var clampCount = 0;

  function fromTemplate(name) {
    var template = document.querySelector("template[" + name + "]");
    return template ? template.content.firstElementChild.cloneNode(true) : null;
  }

  // dayLabel names the local day of d: Today, Yesterday, or its date.
  function dayLabel(d, now) {
    var day = new Date(d.getFullYear(), d.getMonth(), d.getDate());
    var today = new Date(now.getFullYear(), now.getMonth(), now.getDate());
    var days = Math.round((today - day) / 86400000);
    if (days === 0) return "Today";
    if (days === 1) return "Yesterday";
    return (d.getFullYear() === now.getFullYear() ? dayFormat : dayFormatWithYear).format(d);
  }

  // headDays puts a heading before each row whose local day differs from
  // the row's above, removing the ones put there before.
  function headDays(list) {
    list.querySelectorAll(":scope > [data-feed-day]").forEach(function (head) { head.remove(); });
    var now = new Date();
    var last = "";
    list.querySelectorAll(":scope > [data-feed-row]").forEach(function (row) {
      var time = row.querySelector('time[data-time="clock"]');
      if (!time) return;
      var d = new Date(time.getAttribute("datetime"));
      if (isNaN(d.getTime())) return;
      var key = d.getFullYear() + "-" + d.getMonth() + "-" + d.getDate();
      if (key === last) return;
      last = key;
      var head = fromTemplate("data-feed-day-template");
      if (!head) return;
      head.querySelector("[data-feed-day-label]").textContent = dayLabel(d, now);
      row.before(head);
    });
  }

  // clamp cuts text to three lines and adds Show more, but only when it is
  // taller than that. Hidden text measures nothing, so it waits until its
  // panel opens.
  function clamp(text) {
    if (text.hasAttribute("data-clamp-measured") || text.closest("[hidden]")) return;
    text.setAttribute("data-clamp-measured", "");
    text.setAttribute("data-clamped", "");
    if (text.scrollHeight <= text.clientHeight + 1) {
      text.removeAttribute("data-clamped");
      return;
    }
    var more = fromTemplate("data-feed-more-template");
    if (!more) {
      text.removeAttribute("data-clamped");
      return;
    }
    if (!text.id) text.id = "feed-text-" + (++clampCount);
    more.setAttribute("aria-controls", text.id);
    text.after(more);
  }

  function setUp(root) {
    root.querySelectorAll("[data-feed-toggle]").forEach(function (button) {
      var panel = document.getElementById(button.getAttribute("aria-controls"));
      if (!panel) return;
      panel.hidden = true;
      button.setAttribute("aria-expanded", "false");
      button.hidden = false;
    });
    root.querySelectorAll("[data-clamp]").forEach(clamp);
    if (root.matches && root.matches("[data-feed-list]")) headDays(root);
    root.querySelectorAll("[data-feed-list]").forEach(headDays);
  }

  document.addEventListener("click", function (e) {
    var toggle = e.target.closest("[data-feed-toggle]");
    if (toggle) {
      var panel = document.getElementById(toggle.getAttribute("aria-controls"));
      if (!panel) return;
      var open = toggle.getAttribute("aria-expanded") !== "true";
      toggle.setAttribute("aria-expanded", open ? "true" : "false");
      panel.hidden = !open;
      if (open) panel.querySelectorAll("[data-clamp]").forEach(clamp);
      return;
    }
    var more = e.target.closest("[data-feed-more]");
    if (more) {
      var text = document.getElementById(more.getAttribute("aria-controls"));
      if (!text) return;
      var expanded = more.getAttribute("aria-expanded") !== "true";
      more.setAttribute("aria-expanded", expanded ? "true" : "false");
      more.textContent = expanded ? "Show less" : "Show more";
      if (expanded) text.removeAttribute("data-clamped");
      else text.setAttribute("data-clamped", "");
    }
  });

  document.addEventListener("DOMContentLoaded", function () { setUp(document); });
  document.addEventListener("htmx:afterSwap", function (e) { setUp(e.detail.target); });
})();
