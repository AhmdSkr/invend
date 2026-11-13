// Closes each page message (shell/toasts.html) about eight seconds after it
// shows, by checking its close box, so the stylesheet hides it just as a
// click on its close button does. The time stops while the pointer is over
// the message or focus is inside it, and resumes with at least two seconds
// left. Without this script a message stays until it is closed.
(function () {
  var shown = 8000, least = 2000;
  document.querySelectorAll(".page-toasts > .alert").forEach(function (toast) {
    var box = toast.querySelector(".toast-close input[type=checkbox]");
    if (!box) return;
    var left = shown, started = 0, timer = 0, hovered = false, focused = false;

    function run() {
      if (timer || hovered || focused || box.checked) return;
      started = Date.now();
      timer = setTimeout(function () { timer = 0; box.checked = true; }, left);
    }
    function pause() {
      if (!timer) return;
      clearTimeout(timer);
      timer = 0;
      left = Math.max(least, left - (Date.now() - started));
    }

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
