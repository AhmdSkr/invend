// Page messages (shell/toasts.html). Without script each closes through a
// checkbox in its close label. This swaps that label for a real button, which
// Enter and Space both press and which reads as a button, and closes the
// message itself. Closing from the keyboard moves focus to the next message's
// close button, or to <main> once none is left, rather than losing it.
//
// Each message also closes about eight seconds after it shows. The time stops
// while the pointer is over the message or focus is inside it, and resumes
// with at least two seconds left. Without this script a message stays until
// it is closed.
(function () {
  var shown = 8000, least = 2000;
  var toasts = Array.prototype.slice.call(document.querySelectorAll(".page-toasts > .alert"));

  function focusAfter(toast) {
    var next = toasts.filter(function (t) { return t !== toast && !t.hidden; })[0];
    var target = next && next.querySelector("button.toast-close");
    if (!target) {
      target = document.querySelector("main");
      if (!target) return;
      if (!target.hasAttribute("tabindex")) target.setAttribute("tabindex", "-1");
    }
    target.focus({ preventScroll: true });
  }

  toasts.forEach(function (toast) {
    var label = toast.querySelector("label.toast-close");
    if (!label) return;
    var box = label.querySelector("input[type=checkbox]");
    var button = document.createElement("button");
    button.type = "button";
    button.className = label.className;
    button.setAttribute("aria-label", (box && box.getAttribute("aria-label")) || "Close message");
    Array.prototype.slice.call(label.childNodes).forEach(function (n) {
      if (n !== box) button.appendChild(n);
    });
    label.replaceWith(button);

    var left = shown, started = 0, timer = 0, hovered = false, focused = false;

    function close() {
      if (timer) clearTimeout(timer);
      timer = 0;
      var hadFocus = toast.contains(document.activeElement);
      toast.hidden = true;
      if (hadFocus) focusAfter(toast);
    }
    function run() {
      if (timer || hovered || focused || toast.hidden) return;
      started = Date.now();
      timer = setTimeout(close, left);
    }
    function pause() {
      if (!timer) return;
      clearTimeout(timer);
      timer = 0;
      left = Math.max(least, left - (Date.now() - started));
    }

    button.addEventListener("click", close);
    toast.addEventListener("mouseenter", function () { hovered = true; pause(); });
    toast.addEventListener("mouseleave", function () { hovered = false; run(); });
    toast.addEventListener("focusin", function () { focused = true; pause(); });
    toast.addEventListener("focusout", function (e) {
      if (toast.contains(e.relatedTarget)) return;
      focused = false;
      run();
    });
    run();
  });
})();
