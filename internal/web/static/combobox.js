// Searchable pickers. Each [data-picker] holds, without script, a select in
// [data-picker-plain]; this hides it and shows the [data-combobox] box
// beside it, where typing filters the choices. A pick is written back into
// the select, which stays in the page, so it sends exactly what the plain
// select would, and a changed pick fires the select's change event.
//
// On the item form a picker also holds a box for a new value (named
// new_<field>), which wins when filled: a name that matches no choice is
// offered as new and written there. A filter picker, [data-picker=filter],
// offers only the choices; its select keeps its id, so whatever listens for
// its change, such as an htmx trigger, still hears it; its options may be
// replaced, and the box follows without a change being sent.
//
// A text picker, [data-picker=text], is one text input that keeps its own
// name and value: what is typed is what is sent. Its suggestions are the
// options of the datalist beside it, which the script removes (along with
// the input's list attribute) so the browser's own popup does not show next
// to the app's. Typing filters them, a pick is written into the input and
// announced as an input event, as a datalist pick is, and any other text is
// left as typed. Enter picks only a suggestion moved to with the arrow keys,
// so it otherwise submits the form as in a plain input.
//
// Options are cloned from the picker's <template data-option>; the script
// only sets attributes on them, so every class they use is in the template.
(function () {
  "use strict";

  function enhance(root) {
    var isText = root.getAttribute("data-picker") === "text";
    var isFilter = root.getAttribute("data-picker") === "filter";
    var plain = root.querySelector("[data-picker-plain]");
    var box = isText ? root : root.querySelector("[data-combobox]");
    var select = plain && plain.querySelector("select");
    var fresh = plain && plain.querySelector("input[name^=new_]");
    var suggestions = isText ? root.querySelector("datalist") : null;
    var optionTemplate = root.querySelector("template[data-option]");
    var noMatchTemplate = root.querySelector("template[data-no-match]");
    if (isText && !suggestions) return;
    if (!isText && (!select || (!fresh && !isFilter))) return;
    if (!box || !optionTemplate || !noMatchTemplate) return;
    if (isFilter) fresh = null;
    var input = isText ? box.querySelector("input[name]") : box.querySelector("input[role=combobox]");
    var list = box.querySelector("[role=listbox]");
    if (!input || !list) return;

    // What the list offers in a text picker: the datalist's values.
    var choices = [];
    if (isText) {
      // The input is the field itself, so it keeps what the page gave it
      // and only takes on the combobox's roles. The native popup is dropped.
      Array.prototype.forEach.call(suggestions.options, function (o) {
        if (o.value) choices.push({ value: o.value, text: o.value });
      });
      input.setAttribute("role", "combobox");
      input.setAttribute("aria-expanded", "false");
      input.setAttribute("aria-autocomplete", "list");
      input.setAttribute("aria-controls", list.id);
      input.removeAttribute("list");
      suggestions.remove();
      var arrow = box.querySelector("[data-combobox-arrow]");
      if (arrow) arrow.hidden = false;
    } else {
      // The label and any refusal now belong to the visible box.
      if (select.id && !isFilter) {
        input.id = select.id;
        select.removeAttribute("id");
      }
      ["aria-label", "aria-invalid", "aria-describedby"].forEach(function (name) {
        if (select.hasAttribute(name)) input.setAttribute(name, select.getAttribute(name));
      });
      plain.hidden = true;
      box.hidden = false;
    }

    var shown = [];
    var active = -1;
    // Whether text was typed since the box last showed the pick. Only typed
    // text is committed on leaving the box: committing what it merely shows
    // could send a change, and so a search, nobody asked for, as when the
    // pointer leaves the box for the "Include archived" toggle.
    var isTyped = false;
    // Whether the arrow keys moved to the suggestion highlighted, which is
    // what lets Enter pick it in a text picker.
    var isNavigated = false;
    // Whether a pick is being announced, which the box must not take for
    // typing.
    var isPicking = false;

    // The value the form sends: the input's own in a text picker, else the
    // new box when filled, else the select.
    function current() {
      if (isText) return input.value;
      return (fresh && fresh.value.trim()) || select.value;
    }

    function render(query) {
      var q = query.trim().toLowerCase();
      var isExact = false;
      shown = [];
      if (isText) {
        shown = choices.filter(function (o) {
          return !q || o.text.toLowerCase().indexOf(q) !== -1;
        });
      } else {
        Array.prototype.forEach.call(select.options, function (o) {
          var text = o.text.toLowerCase();
          if (o.value === "") {
            if (!q) shown.push({ value: "", text: o.text, isNone: true });
            return;
          }
          if (q && text.indexOf(q) === -1) return;
          if (text === q) isExact = true;
          shown.push({ value: o.value, text: o.text });
        });
      }
      if (fresh && q && !isExact) shown.push({ value: query.trim(), text: "+ Add “" + query.trim() + "” as new", isNew: true });

      list.textContent = "";
      if (!shown.length) list.appendChild(noMatchTemplate.content.firstElementChild.cloneNode(true));
      var now = current();
      var picked = -1;
      shown.forEach(function (o, i) {
        var li = optionTemplate.content.firstElementChild.cloneNode(true);
        li.id = list.id + "-" + i;
        li.textContent = o.text;
        if (o.isNone) li.setAttribute("data-none", "");
        if (o.isNew) li.setAttribute("data-create", "");
        if (!o.isNew && o.value === now) {
          li.setAttribute("data-picked", "");
          picked = i;
        }
        li.addEventListener("mousedown", function (e) {
          e.preventDefault(); // keep focus in the box
          pick(o);
        });
        li.addEventListener("mousemove", function () { setActive(i, false); });
        list.appendChild(li);
      });
      // A text picker highlights only what is already its value, so typed
      // text is never replaced by a suggestion unasked.
      setActive(isText ? picked : (q ? 0 : picked), true);
    }

    function setActive(i, scroll) {
      active = shown.length ? i : -1;
      Array.prototype.forEach.call(list.querySelectorAll("[role=option]"), function (li, n) {
        li.setAttribute("aria-selected", n === active ? "true" : "false");
        if (n === active && scroll) li.scrollIntoView({ block: "nearest" });
      });
      if (active >= 0) input.setAttribute("aria-activedescendant", list.id + "-" + active);
      else input.removeAttribute("aria-activedescendant");
    }

    function isOpen() {
      return !list.hidden;
    }

    function open(query) {
      list.hidden = false;
      input.setAttribute("aria-expanded", "true");
      isNavigated = false;
      render(query);
    }

    function close() {
      isTyped = false;
      list.hidden = true;
      input.setAttribute("aria-expanded", "false");
      input.removeAttribute("aria-activedescendant");
      if (!isText) input.value = current();
    }

    // A value in use is picked in the select; anything else goes in the new
    // box, which wins. Nothing at all clears both.
    function pick(o) {
      if (isText) {
        input.value = o.value;
        close();
        isPicking = true;
        input.dispatchEvent(new Event("input", { bubbles: true }));
        isPicking = false;
        return;
      }
      var before = select.value;
      if (o.isNew) {
        select.value = "";
        fresh.value = o.value;
      } else {
        select.value = o.value;
        if (fresh) fresh.value = "";
      }
      close();
      if (select.value !== before) select.dispatchEvent(new Event("change", { bubbles: true }));
    }

    // Leaving the box with text typed commits it (text it only shows is
    // left alone): a value in use, matched
    // ignoring case, is picked; an empty box is none. Any other text is new
    // on the item form, and a filter goes back to what it had.
    function commitTyped() {
      if (isText || !isTyped) return;
      var text = input.value.trim();
      if (text === current()) return;
      if (!text) return pick({ value: "" });
      var match = null;
      Array.prototype.forEach.call(select.options, function (o) {
        if (o.value !== "" && o.text.toLowerCase() === text.toLowerCase()) match = o;
      });
      if (match) pick({ value: match.value });
      else if (fresh) pick({ value: text, isNew: true });
    }

    // Focus that arrives with the page, at the fragment naming a filter's box
    // after its badge was removed, leaves the list shut.
    var isArriving = isFilter && location.hash === "#" + input.id;

    if (!isText) input.value = current();
    input.addEventListener("focus", function () {
      if (!isText) input.select();
      if (isArriving) {
        isArriving = false;
        return;
      }
      open("");
    });
    input.addEventListener("click", function () {
      if (!isOpen()) open("");
    });
    input.addEventListener("blur", function () {
      commitTyped();
      close();
    });
    input.addEventListener("input", function () {
      if (isPicking) return;
      isTyped = true;
      open(input.value);
    });
    input.addEventListener("keydown", function (e) {
      if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        e.preventDefault();
        if (!isOpen()) open("");
        if (!shown.length) return;
        var step = e.key === "ArrowDown" ? 1 : -1;
        var next = active < 0 ? (step > 0 ? 0 : shown.length - 1) : (active + step + shown.length) % shown.length;
        setActive(next, true);
        isNavigated = true;
      } else if (e.key === "Enter" && isOpen() && !(e.ctrlKey || e.metaKey)) {
        // In a text picker Enter submits, unless a suggestion was moved to.
        if (isText && !(isNavigated && shown[active])) return close();
        e.preventDefault(); // Enter picks; it never submits from here
        if (shown[active]) pick(shown[active]);
        else commitTyped();
      } else if (e.key === "Escape" && isOpen()) {
        e.stopPropagation();
        close();
      }
    });
    // Choices refilled from the server, as the items filter's are when
    // archived items are included or not, are moved in from a parsed
    // select, which can leave another option picked than the one marked
    // selected. The marked one is picked again and the box shows it. No
    // change is sent: nothing was chosen, and a change would search again.
    if (!isText) new MutationObserver(function () {
      var marked = null;
      Array.prototype.forEach.call(select.options, function (o) {
        if (o.defaultSelected) marked = o;
      });
      select.value = marked ? marked.value : "";
      if (isOpen()) render(input.value);
      else input.value = current();
    }).observe(select, { childList: true });

    // A submit that doesn't leave the box, such as Ctrl+Enter, still sends
    // what was typed: the form reads its fields after this runs.
    if (!isText && select.form) select.form.addEventListener("submit", commitTyped);
  }

  function enhanceAll() {
    document.querySelectorAll("[data-picker]").forEach(enhance);
  }

  enhanceAll();
  // htmx puts back a page from its history as markup, with the box shown
  // but none of its handlers.
  document.addEventListener("htmx:historyRestore", enhanceAll);
})();
