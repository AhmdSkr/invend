// Conveniences for the item form ([data-item-form]), none needed for it to
// work: the chosen image shows in its box, and one can be dropped on the box
// or pasted anywhere on the page; Ctrl+Enter (Cmd+Enter on a Mac) saves from
// anywhere on the page; a refused form focuses its first refused field;
// and a second submit while the first is on its way is
// ignored, so a double click can't send the form twice.
(function () {
  "use strict";

  var form = document.querySelector("[data-item-form]");
  if (!form) return;

  enhanceImage(form.querySelector("[data-image-picker]"));
  enhanceSubmit(form);
  focusRefused(form);

  // A refused form focuses its first refused field. The server marks it
  // autofocus, but a picker or the tags may since have been replaced by a
  // box of their own, which carries the mark of refusal instead.
  function focusRefused(form) {
    var fields = form.querySelectorAll("[aria-invalid=true]");
    for (var i = 0; i < fields.length; i++) {
      var field = fields[i];
      if (field.type === "hidden" || field.closest("[hidden]")) continue;
      field.focus();
      return;
    }
  }

  // A dropped or pasted file is handed to the real input, so the form sends
  // it as if it had been chosen. The preview is read as a data: URL, which
  // the page's policy allows where blob: is not. file-limit.js shrinks or refuses a
  // file too large; the server checks the type and size again.
  function enhanceImage(root) {
    if (!root) return;
    var input = root.querySelector("input[type=file]");
    var drop = root.querySelector("[data-image-drop]");
    var preview = root.querySelector("[data-image-preview]");
    var empty = root.querySelector("[data-image-empty]");
    var remove = root.querySelector("[data-image-remove]");
    var error = root.querySelector("[data-file-error]");
    var dropped = root.querySelector("[data-image-dropped]");
    if (!input || !drop || !preview || !empty || !remove || !error) return;
    var types = input.accept.split(",");
    var maxBytes = parseInt(input.getAttribute("data-max-bytes"), 10);

    function clear() {
      preview.removeAttribute("src");
      preview.hidden = true;
      remove.hidden = true;
      empty.hidden = false;
    }

    function show() {
      var file = input.files && input.files[0];
      clear();
      // A refused form's note that its image was not kept is done with
      // once another is chosen.
      if (file && dropped) dropped.hidden = true;
      if (!file || file.size > maxBytes) return;
      var reader = new FileReader();
      reader.addEventListener("load", function () {
        if (input.files[0] !== file) return; // chosen again meanwhile
        preview.src = reader.result;
        preview.hidden = false;
        remove.hidden = false;
        empty.hidden = true;
      });
      reader.readAsDataURL(file);
    }

    function take(file) {
      if (types.indexOf(file.type) === -1) {
        error.textContent = "That file isn't a PNG, JPEG or WebP image.";
        error.hidden = false;
        return;
      }
      var chosen = new DataTransfer();
      chosen.items.add(file);
      input.files = chosen.files;
      input.dispatchEvent(new Event("change", { bubbles: true }));
    }

    input.addEventListener("change", show);

    remove.addEventListener("click", function () {
      input.value = "";
      clear();
      error.hidden = true;
      input.focus();
    });

    ["dragenter", "dragover"].forEach(function (type) {
      drop.addEventListener(type, function (e) {
        e.preventDefault();
        drop.setAttribute("data-dragging", "");
      });
    });
    ["dragleave", "drop"].forEach(function (type) {
      drop.addEventListener(type, function () { drop.removeAttribute("data-dragging"); });
    });
    drop.addEventListener("drop", function (e) {
      e.preventDefault();
      var files = e.dataTransfer && e.dataTransfer.files;
      if (files && files.length) take(files[0]);
    });

    // In a text field, a clipboard that also holds text pastes the text.
    document.addEventListener("paste", function (e) {
      var data = e.clipboardData;
      var file = data && data.files && data.files[0];
      if (!file || file.type.indexOf("image/") !== 0) return;
      var isInField = e.target.closest && e.target.closest("input, textarea");
      if (isInField && data.getData("text/plain")) return;
      e.preventDefault();
      take(file);
    });
  }

  function enhanceSubmit(form) {
    var button = form.querySelector("[data-submit]");
    var busy = button && button.querySelector("[data-submit-busy]");
    var keys = button && button.querySelector("[data-submit-keys]");
    if (keys) {
      if (/Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent)) {
        keys.querySelector("[data-ctrl-key]").textContent = "⌘";
      }
      keys.hidden = false;
    }

    var isBusy = false;
    form.addEventListener("submit", function (e) {
      if (isBusy) {
        e.preventDefault();
        return;
      }
      isBusy = true;
      if (busy) busy.hidden = false;
    });

    // Back and forward can bring the page back from the browser's cache
    // after a submit; it can then be sent again.
    window.addEventListener("pageshow", function (e) {
      if (!e.persisted) return;
      isBusy = false;
      if (busy) busy.hidden = true;
    });

    document.addEventListener("keydown", function (e) {
      if (e.key === "Enter" && (e.ctrlKey || e.metaKey) && !e.isComposing) {
        e.preventDefault();
        form.requestSubmit(button || undefined);
      }
    });
  }
})();
