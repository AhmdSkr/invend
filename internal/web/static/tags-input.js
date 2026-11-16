// Tags as badges on the item form. Without script, tags are one
// comma-separated line, input[name=tags], which the server splits. This
// hides the line and shows the [data-tags-box] beside it: each tag a badge
// with a remove button, and a box that adds one on Enter, a comma or
// leaving it, suggesting the tags in use from the page's <datalist>. Every
// change is written back into the line, which is still what the form sends,
// so the server needs no change.
//
// Badges are cloned from <template data-tag-chip>, so every class they use
// is in the template. Only a tag typed exactly the same twice is dropped;
// tags that differ in case are left for the server to refuse.
(function () {
  "use strict";

  function enhance(root) {
    var line = root.querySelector("input[name=tags]");
    var box = root.querySelector("[data-tags-box]");
    var entry = box && box.querySelector("[data-tags-entry]");
    var chipTemplate = root.querySelector("template[data-tag-chip]");
    if (!line || !entry || !chipTemplate) return;

    var tags = [];

    function add(raw) {
      var tag = raw.trim();
      if (tag && tags.indexOf(tag) === -1) tags.push(tag);
    }

    line.value.split(",").forEach(add);

    function sync() {
      line.value = tags.join(", ");
    }

    function render() {
      Array.prototype.forEach.call(box.querySelectorAll("[data-tag-chip-shown]"), function (chip) {
        chip.remove();
      });
      tags.forEach(function (tag, i) {
        var chip = chipTemplate.content.firstElementChild.cloneNode(true);
        chip.setAttribute("data-tag-chip-shown", "");
        chip.querySelector("[data-tag-text]").textContent = tag;
        var remove = chip.querySelector("[data-tag-remove]");
        remove.setAttribute("aria-label", "Remove tag " + tag);
        remove.addEventListener("click", function (e) {
          e.stopPropagation();
          tags.splice(i, 1);
          sync();
          render();
          entry.focus();
        });
        box.insertBefore(chip, entry);
      });
    }

    function commit() {
      if (!entry.value.trim()) {
        entry.value = "";
        return;
      }
      entry.value.split(",").forEach(add);
      entry.value = "";
      sync();
      render();
    }

    // The label, hint and any refusal now belong to the visible box.
    if (line.id) {
      entry.id = line.id;
      line.removeAttribute("id");
    }
    ["aria-invalid", "aria-describedby"].forEach(function (name) {
      if (line.hasAttribute(name)) entry.setAttribute(name, line.getAttribute(name));
    });
    line.type = "hidden";
    box.hidden = false;

    entry.addEventListener("keydown", function (e) {
      if ((e.key === "Enter" && !(e.ctrlKey || e.metaKey)) || e.key === ",") {
        e.preventDefault(); // Enter adds a tag; it never submits from here
        commit();
      } else if (e.key === "Backspace" && entry.value === "" && tags.length) {
        tags.pop();
        sync();
        render();
      }
    });
    entry.addEventListener("input", function (e) {
      // A pasted "a, b, c", or a suggestion picked from the list.
      if (entry.value.indexOf(",") !== -1 || e.inputType === "insertReplacementText") commit();
    });
    entry.addEventListener("blur", commit);
    box.addEventListener("click", function () { entry.focus(); });
    // A submit that doesn't leave the box, such as Ctrl+Enter, still sends
    // what was typed: the form reads its fields after this runs.
    if (line.form) line.form.addEventListener("submit", commit);

    render();
  }

  document.querySelectorAll("[data-tags-input]").forEach(enhance);
})();
