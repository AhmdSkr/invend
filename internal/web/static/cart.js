// The new purchase page's cart ([data-purchase-form]): search for items by
// SKU or name and add them as lines, or scan a code with the camera. Each
// line shows what it costs, and what the item's average cost is now and would
// be after the line; the cart shows the total. The form sends the lines as the
// three lists line_item[], line_quantity[] and line_cost[] in the rows' own
// inputs, so nothing here is a second copy of what is sent.
//
// The figures are a guide: the server checks every value again and decides.
// They are worked out in minor units with BigInt, by the rules the server
// reads them with (the currency's price format, the costing limits), so what
// is shown is what the server would work out. Item text, SKUs included, comes
// from the database or from a scanned code and is never trusted as markup:
// it only goes into the page as text.
//
// Run by node it only exports the figures (see the end), so a test can check
// them against the server's.
(function () {
  "use strict";

  // The limits of the costing rules and of a purchase, as the server has them.
  var MAX_QUANTITY = 1000000000n;
  var MAX_UNIT_COST = 1000000000000n;
  var MAX_LINE_VALUE = 1000000000000n;
  var MAX_VALUE = 9007199254740991n;
  var MAX_PRICE = 1000000000000000n;
  var MAX_INT64 = 9223372036854775807n;
  var MAX_LINES = 200;

  // ---- Figures (no page needed) ------------------------------------------

  function isDigits(text) {
    return /^[0-9]+$/.test(text);
  }

  function group(digits) {
    return digits.replace(/\B(?=(\d{3})+(?!\d))/g, ",");
  }

  // format writes minor units for a currency with `exponent` decimals: 1250 is
  // "12.50" with two. Grouped, the whole part gets commas, for reading.
  function format(minor, exponent, isGrouped) {
    var digits = minor.toString();
    if (digits.length <= exponent) digits = "0".repeat(exponent - digits.length + 1) + digits;
    var whole = digits.slice(0, digits.length - exponent);
    var frac = digits.slice(digits.length - exponent);
    if (isGrouped) whole = group(whole);
    return exponent > 0 ? whole + "." + frac : whole;
  }

  // money writes an amount as the receipt does: the currency's symbol, a
  // no-break space, then the grouped amount. With no symbol it is the amount.
  function money(minor, exponent, symbol) {
    var amount = format(minor, exponent, true);
    return symbol ? symbol + "\u00a0" + amount : amount;
  }

  // The reason for a quantity that is not a whole number; a blank one gets it
  // too, once the field has been touched.
  var QUANTITY_UNREAD = "A quantity is a whole number.";

  // costShape says what a price looks like, with an example.
  function costShape(exponent) {
    return exponent === 0
      ? "a price is whole digits, like 1250"
      : "a price is digits with up to " + exponent + " decimals after a point, like " + format(1250n, exponent, false);
  }

  function sentence(reason) {
    var text = reason.charAt(0).toUpperCase() + reason.slice(1);
    return text.slice(-1) === "." ? text : text + ".";
  }

  // average is the cost of one unit on hand, value over quantity in minor
  // units, rounded half up; null with no stock.
  function average(quantity, value) {
    if (quantity <= 0n) return null;
    var minor = value / quantity;
    var rest = value % quantity;
    if (rest >= quantity - rest) minor++;
    return minor;
  }

  // parseQuantity reads a quantity as the server does: trimmed, a whole
  // number that fits 64 bits (a sign and leading zeros allowed), then 1 to
  // MAX_QUANTITY. state is "blank", "ok" or "invalid", which has a reason.
  function parseQuantity(text) {
    var trimmed = text.trim();
    if (trimmed === "") return { state: "blank", reason: "" };
    var value = /^[+-]?[0-9]+$/.test(trimmed) ? BigInt(trimmed) : null;
    if (value === null || value > MAX_INT64 || value < -MAX_INT64 - 1n) {
      return { state: "invalid", reason: QUANTITY_UNREAD };
    }
    if (value < 1n || value > MAX_QUANTITY) {
      return { state: "invalid", reason: sentence("a quantity is 1 to " + MAX_QUANTITY.toString()) };
    }
    return { state: "ok", value: value, reason: "" };
  }

  // parseCost reads a unit cost as the server does: digits, and a point with
  // up to `exponent` decimals after it when the currency has any; nothing is
  // trimmed, so a space is refused. It never rounds. The result is minor
  // units, at most MAX_UNIT_COST.
  function parseCost(text, exponent, code) {
    if (text === "") return { state: "blank", reason: "" };
    var name = code || "this currency";
    var point = text.indexOf(".");
    var hasPoint = point >= 0;
    var whole = hasPoint ? text.slice(0, point) : text;
    var frac = hasPoint ? text.slice(point + 1) : "";
    var reason = "";
    if (!isDigits(whole) || (hasPoint && !isDigits(frac))) {
      reason = costShape(exponent);
    } else if (hasPoint && exponent === 0) {
      reason = "a price in " + name + " takes no decimal point";
    } else if (frac.length > exponent) {
      reason = "a price in " + name + " has at most " + exponent + " decimals";
    }
    if (reason === "") {
      var digits = (whole + frac + "0".repeat(exponent - frac.length)).replace(/^0+/, "");
      var minor = 0n;
      if (digits.length <= MAX_PRICE.toString().length && digits !== "") minor = BigInt(digits);
      if (digits.length > MAX_PRICE.toString().length || minor > MAX_PRICE) {
        reason = "a price is at most " + format(MAX_PRICE, exponent, true);
      } else if (minor > MAX_UNIT_COST) {
        reason = "a unit cost is at most " + format(MAX_UNIT_COST, exponent, false);
      } else {
        return { state: "ok", minor: minor, reason: "" };
      }
    }
    return { state: "invalid", reason: sentence(reason) };
  }

  // figures works out one line from what is typed in it and the stock the item
  // has now. lineCost is null unless both values are good and the line is
  // within its limit. before and after are the average cost on hand now and
  // after the line (null when there is none, or the line is not good);
  // stockReason says the line takes the item's stock over a limit.
  function figures(quantityText, costText, stockQuantity, stockValue, exponent, code) {
    var q = parseQuantity(quantityText);
    var c = parseCost(costText, exponent, code);
    var f = {
      quantity: q, cost: c, lineCost: null, lineReason: "", stockReason: "",
      before: average(stockQuantity, stockValue), after: null,
    };
    if (q.state !== "ok" || c.state !== "ok") return f;
    var line = q.value * c.minor;
    if (line > MAX_LINE_VALUE) {
      f.lineReason = sentence("a line costs at most " + format(MAX_LINE_VALUE, exponent, false));
      return f;
    }
    f.lineCost = line;
    var newQuantity = stockQuantity + q.value;
    var newValue = stockValue + line;
    if (newQuantity > MAX_QUANTITY || newValue > MAX_VALUE) {
      f.stockReason = "This line takes the item's stock over its limit.";
    } else {
      f.after = average(newQuantity, newValue);
    }
    return f;
  }

  // fieldReasons says what to show beside a line's quantity and unit cost. A
  // value that cannot be read always has its reason; a blank one only has it
  // once its field has been touched, as a new line starts with the cost blank
  // on purpose.
  function fieldReasons(quantityText, costText, exponent, code, isQuantityTouched, isCostTouched) {
    var q = parseQuantity(quantityText);
    var c = parseCost(costText, exponent, code);
    var quantity = q.reason;
    var cost = c.reason;
    if (q.state === "blank" && isQuantityTouched) quantity = QUANTITY_UNREAD;
    if (c.state === "blank" && isCostTouched) cost = sentence(costShape(exponent));
    return { quantity: quantity, cost: cost };
  }

  // reopened gives the items of a list Escape put away when they were
  // searched for `text`, the text now in the box; null when there are none to
  // show again, so the search is made anew.
  function reopened(parked, text) {
    return parked && parked.text === text && parked.items.length ? parked.items : null;
  }

  // firstActive is the option selected when a list is shown: the first one
  // when there is text or the user asked with ArrowDown, else none.
  function firstActive(count, text, wantsFirst) {
    return count > 0 && (text !== "" || wantsFirst) ? 0 : -1;
  }

  if (typeof module === "object" && module.exports) {
    module.exports = {
      format: format, average: average, parseQuantity: parseQuantity, parseCost: parseCost, figures: figures,
      money: money, fieldReasons: fieldReasons, reopened: reopened, firstActive: firstActive,
    };
    return;
  }

  // ---- The page ----------------------------------------------------------

  var started = new WeakSet();

  function el(tag, classes, text) {
    var e = document.createElement(tag);
    if (classes) e.setAttribute("class", classes);
    if (text != null) e.textContent = text;
    return e;
  }

  function bdi(text) {
    var b = el("bdi", "", text);
    b.setAttribute("dir", "auto");
    return b;
  }

  function start(form) {
    if (started.has(form)) return;
    started.add(form);

    var currencyCode = form.getAttribute("data-currency-code") || "";
    var currencySymbol = form.getAttribute("data-currency-symbol") || "";
    var exponent = Math.max(0, parseInt(form.getAttribute("data-currency-exponent"), 10) || 0);
    var lookupURL = form.getAttribute("data-lookup-url");
    var search = form.querySelector("#cart-search");
    var results = form.querySelector("#cart-results");
    var scanButton = form.querySelector("#cart-scan");
    var body = form.querySelector("#cart-lines");
    var emptyRow = form.querySelector("#cart-empty");
    var totalCell = form.querySelector("#cart-total");
    var template = form.querySelector("#cart-line-template");
    var dialog = document.getElementById("scan-dialog");
    var errorBox = form.querySelector("#cart-error");
    if (!lookupURL || !search || !results || !body || !emptyRow || !totalCell || !template || !template.content.firstElementChild) return;

    // Rows whose figures and marks the script owns. A row the server drew
    // refused is left as the server drew it until it is edited.
    var edited = new WeakSet();
    // Inputs the user has typed in or left; a blank one shows its reason only
    // then.
    var touched = new WeakSet();
    var noteCount = 0;

    // ---- Messages ----

    function showError(text) {
      if (!errorBox) {
        errorBox = el("p", "text-sm text-error");
        errorBox.id = "cart-error";
        errorBox.setAttribute("role", "alert");
        results.after(errorBox);
      }
      errorBox.textContent = text;
      errorBox.hidden = false;
    }

    function clearError() {
      if (!errorBox) return;
      errorBox.textContent = "";
      errorBox.hidden = true;
    }

    // ---- Looking items up ----

    // lookup asks the lookup endpoint for ?key=value and gives the parsed
    // JSON. Everything else is an error with `kind` and a `message` for the
    // user: a redirect (the session ended, and fetch followed it to the HTML
    // sign-in page) or an answer that is not JSON is never parsed.
    function lookup(key, value, signal) {
      function fail(kind, message) {
        var err = new Error(message);
        err.kind = kind;
        return err;
      }
      var url = lookupURL + "?" + key + "=" + encodeURIComponent(value);
      return fetch(url, { headers: { Accept: "application/json" }, credentials: "same-origin", signal: signal }).then(function (response) {
        var type = response.headers.get("Content-Type") || "";
        var isJSON = /^application\/(problem\+)?json/i.test(type);
        if (response.redirected || response.status === 401 || response.status === 403 || (!isJSON && response.ok)) {
          throw fail("session", "Your session has ended. Sign in again in another tab, then try again. This cart is kept.");
        }
        if (response.status >= 500 || !isJSON) {
          throw fail("server", "The server could not answer. Try again.");
        }
        if (response.status === 404 && key === "sku") throw fail("nosku", "No active item has this SKU.");
        return response.json().then(function (data) {
          if (response.status === 400) {
            var detail = data && typeof data.detail === "string" ? data.detail.slice(0, 200) : "";
            throw fail("bad", detail || "That search could not be made.");
          }
          if (!response.ok) throw fail("server", "The server could not answer. Try again.");
          return data;
        }, function () {
          throw fail("server", "The server sent an answer this page could not read.");
        });
      }, function (err) {
        if (err && err.name === "AbortError") throw err;
        throw fail("network", "The server could not be reached. Check your connection and try again.");
      });
    }

    // cleanItem checks one item of an answer; null when it is not one.
    function cleanItem(o) {
      var isCount = function (n) { return typeof n === "number" && Number.isSafeInteger(n) && n >= 0; };
      if (!o || !isCount(o.id) || o.id < 1 || typeof o.sku !== "string" || typeof o.name !== "string" ||
          (o.unit != null && typeof o.unit !== "string") || !isCount(o.quantity) || !isCount(o.value)) return null;
      return { id: o.id, sku: o.sku, name: o.name, unit: o.unit || "", quantity: o.quantity, value: o.value };
    }

    // ---- Lines ----

    function lines() {
      return body.querySelectorAll("[data-cart-line]");
    }

    function findRow(id) {
      var found = null;
      lines().forEach(function (row) {
        if (row.getAttribute("data-item-id") === String(id)) found = row;
      });
      return found;
    }

    function inputOf(row, name) {
      return row.querySelector('input[name="' + name + '"]');
    }

    function stockOf(row, attribute) {
      var text = row.getAttribute(attribute) || "";
      return isDigits(text) ? BigInt(text) : 0n;
    }

    // mark puts a refusal on an input, or takes off one this script put.
    function mark(input, noteID, isBad) {
      if (isBad) {
        input.classList.add("input-error");
        input.setAttribute("data-cart-invalid", "");
        input.setAttribute("aria-invalid", "true");
        input.setAttribute("aria-describedby", noteID);
      } else if (input.hasAttribute("data-cart-invalid")) {
        input.classList.remove("input-error");
        input.removeAttribute("data-cart-invalid");
        input.removeAttribute("aria-invalid");
        input.removeAttribute("aria-describedby");
      }
    }

    function noteOf(row) {
      var note = row.querySelector("[data-line-note]");
      if (!note) {
        note = el("p", "text-xs text-error");
        note.setAttribute("data-line-note", "");
        note.id = "cart-note-" + (++noteCount);
        note.hidden = true;
        row.querySelector("td").appendChild(note);
      }
      return note;
    }

    // setMoney writes an amount into a cell as the receipt draws it: the
    // symbol in its own <bdi>, so its direction cannot disturb the figure.
    function setMoney(cell, minor) {
      cell.textContent = "";
      if (currencySymbol) cell.appendChild(bdi(currencySymbol));
      // The rest of money(): the space and the amount.
      cell.appendChild(document.createTextNode(money(minor, exponent, currencySymbol).slice(currencySymbol.length)));
    }

    function averageText(f) {
      var before = f.before === null ? "none" : format(f.before, exponent, true);
      if (f.lineCost === null) return f.before === null ? "—" : before;
      return before + " → " + (f.after === null ? "—" : format(f.after, exponent, true));
    }

    // renderRow works out a row's cost and average from its inputs. Once the
    // row is edited it also marks the inputs that are refused, with why.
    function renderRow(row) {
      var quantity = inputOf(row, "line_quantity[]");
      var cost = inputOf(row, "line_cost[]");
      if (!quantity || !cost) return;
      var f = figures(quantity.value, cost.value, stockOf(row, "data-stock-quantity"), stockOf(row, "data-stock-value"), exponent, currencyCode);
      var lineCell = row.querySelector("[data-line-cost]");
      var averageCell = row.querySelector("[data-line-average]");
      if (lineCell) {
        if (f.lineCost === null) lineCell.textContent = "—";
        else setMoney(lineCell, f.lineCost);
      }
      if (averageCell) {
        averageCell.textContent = averageText(f);
        if (f.lineCost === null) averageCell.removeAttribute("title");
        else averageCell.setAttribute("title", "Average cost on hand now, then after this line");
      }
      if (!edited.has(row)) return;

      var why = fieldReasons(quantity.value, cost.value, exponent, currencyCode, touched.has(quantity), touched.has(cost));
      var reasons = [];
      if (why.quantity) reasons.push(why.quantity);
      if (why.cost) reasons.push(why.cost);
      if (f.lineReason) reasons.push(f.lineReason);
      if (f.stockReason) reasons.push(f.stockReason);
      var note = noteOf(row);
      note.textContent = reasons.join(" ");
      note.hidden = reasons.length === 0;
      var isLineBad = f.lineReason !== "" || f.stockReason !== "";
      mark(quantity, note.id, why.quantity !== "" || isLineBad);
      mark(cost, note.id, why.cost !== "" || isLineBad);
    }

    // touch is called when a row is first edited: what the server said was
    // wrong with it is then out of date, so it goes, unless it is the item
    // being archived, which editing cannot mend.
    function touch(row) {
      if (edited.has(row)) return;
      edited.add(row);
      if (row.hasAttribute("data-archived")) return;
      var reason = row.querySelector("[data-line-reason]");
      if (reason) reason.remove();
      row.querySelectorAll("input.input-error").forEach(function (input) {
        input.classList.remove("input-error");
        input.removeAttribute("aria-invalid");
        input.removeAttribute("aria-describedby");
      });
    }

    function renderTotal() {
      var rows = lines();
      var total = 0n;
      var hasAny = false;
      rows.forEach(function (row) {
        var quantity = inputOf(row, "line_quantity[]");
        var cost = inputOf(row, "line_cost[]");
        if (!quantity || !cost) return;
        var f = figures(quantity.value, cost.value, 0n, 0n, exponent, currencyCode);
        if (f.lineCost !== null) {
          total += f.lineCost;
          hasAny = true;
        }
      });
      if (hasAny) setMoney(totalCell, total);
      else totalCell.textContent = "—";
      emptyRow.hidden = rows.length > 0;
    }

    // fillRow writes an item into a row cloned from the template, as the
    // server writes a known item into the rows it draws.
    function fillRow(row, item) {
      row.setAttribute("data-item-id", String(item.id));
      row.setAttribute("data-sku", item.sku);
      row.setAttribute("data-stock-quantity", String(item.quantity));
      row.setAttribute("data-stock-value", String(item.value));
      inputOf(row, "line_item[]").value = String(item.id);
      inputOf(row, "line_quantity[]").value = "1";
      inputOf(row, "line_cost[]").value = "";
      var sku = row.querySelector("[data-line-sku]");
      var name = row.querySelector("[data-line-name]");
      sku.textContent = "";
      sku.appendChild(bdi(item.sku));
      name.textContent = "";
      name.appendChild(bdi(item.name));
      if (item.unit) {
        var unit = el("span", "text-base-content/60", "per ");
        unit.appendChild(bdi(item.unit));
        name.after(document.createTextNode(" "), unit);
      }
    }

    // addItem puts one more of an item in the cart: a new line, or one more
    // on its line, since an item is on one line only. error says why not.
    function addItem(item) {
      clearError();
      var row = findRow(item.id);
      if (row) {
        var now = parseQuantity(inputOf(row, "line_quantity[]").value);
        var next = now.state === "ok" ? now.value + 1n : 1n;
        if (next > MAX_QUANTITY) return { error: "A line takes at most " + MAX_QUANTITY.toString() + " units." };
        inputOf(row, "line_quantity[]").value = next.toString();
        touch(row);
        renderRow(row);
        renderTotal();
        return { row: row, isNew: false };
      }
      if (lines().length >= MAX_LINES) return { error: "A purchase has at most " + MAX_LINES + " lines." };
      row = template.content.firstElementChild.cloneNode(true);
      fillRow(row, item);
      body.appendChild(row);
      edited.add(row);
      renderRow(row);
      renderTotal();
      return { row: row, isNew: true };
    }

    body.addEventListener("input", function (e) {
      var row = e.target.closest && e.target.closest("[data-cart-line]");
      if (!row || !e.target.matches('input[name="line_quantity[]"], input[name="line_cost[]"]')) return;
      touched.add(e.target);
      touch(row);
      renderRow(row);
      renderTotal();
    });

    // Leaving a field counts as touching it, but is no edit: a refused row
    // keeps the server's reason until it is edited.
    body.addEventListener("focusout", function (e) {
      var row = e.target.closest && e.target.closest("[data-cart-line]");
      if (!row || !e.target.matches('input[name="line_quantity[]"], input[name="line_cost[]"]')) return;
      touched.add(e.target);
      renderRow(row);
    });

    body.addEventListener("click", function (e) {
      var button = e.target.closest && e.target.closest("[data-remove-line]");
      if (!button) return;
      var row = button.closest("[data-cart-line]");
      if (row) row.remove();
      clearError();
      renderTotal();
      search.focus();
    });

    // ---- Search ----

    var shown = [];
    var active = -1;
    var loadedFor = null; // the text the list on show was searched for
    var parked = null; // the list Escape put away, to show again on ArrowDown
    var isEnterPending = false; // Enter pressed before the answer came
    var timer = null;
    var controller = null;
    var sequence = 0;

    search.setAttribute("role", "combobox");
    search.setAttribute("aria-autocomplete", "list");
    search.setAttribute("aria-expanded", "false");
    results.setAttribute("role", "listbox");
    if (!results.id) results.id = "cart-results";

    function setActive(i, scroll) {
      active = shown.length ? i : -1;
      results.querySelectorAll("[role=option]").forEach(function (a, n) {
        a.setAttribute("aria-selected", n === active ? "true" : "false");
        a.classList.toggle("menu-active", n === active);
        if (n === active && scroll) a.scrollIntoView({ block: "nearest" });
      });
      if (active >= 0) search.setAttribute("aria-activedescendant", results.id + "-" + active);
      else search.removeAttribute("aria-activedescendant");
    }

    function closeResults() {
      results.hidden = true;
      results.textContent = "";
      shown = [];
      active = -1;
      loadedFor = null;
      parked = null;
      search.setAttribute("aria-expanded", "false");
      search.removeAttribute("aria-activedescendant");
    }

    function choose(item) {
      closeResults();
      search.value = "";
      var added = addItem(item);
      if (added.error) {
        showError(added.error);
        search.focus();
      } else if (added.isNew) {
        var quantity = inputOf(added.row, "line_quantity[]");
        quantity.focus();
        quantity.select();
      } else {
        search.focus();
      }
    }

    function showResults(items, text, wantsFirst) {
      shown = items;
      parked = null;
      loadedFor = text;
      results.textContent = "";
      if (!items.length) {
        var none = el("li", "disabled");
        none.appendChild(el("span", "text-base-content/60", "No items match."));
        results.appendChild(none);
      }
      items.forEach(function (item, i) {
        var li = el("li", "min-w-0 flex-nowrap");
        li.setAttribute("role", "presentation");
        var a = el("a", "flex w-full min-w-0 items-start justify-between gap-3");
        a.id = results.id + "-" + i;
        a.setAttribute("role", "option");
        a.setAttribute("aria-selected", "false");
        var left = el("span", "min-w-0 whitespace-normal break-words wrap-anywhere");
        left.appendChild(el("span", "font-mono font-semibold mr-2 min-w-0 wrap-anywhere", item.sku));
        left.appendChild(bdi(item.name));
        a.appendChild(left);
        a.appendChild(el("span", "badge badge-ghost badge-sm shrink-0", item.quantity + " on hand" + (findRow(item.id) ? ", in cart" : "")));
        a.addEventListener("mousedown", function (e) {
          e.preventDefault(); // keep the focus in the search box
          choose(item);
        });
        a.addEventListener("mousemove", function () { setActive(i); });
        li.appendChild(a);
        results.appendChild(li);
      });
      results.hidden = false;
      search.setAttribute("aria-expanded", "true");
      setActive(firstActive(items.length, text, wantsFirst));
    }

    function runSearch(text, wantsFirst) {
      clearTimeout(timer);
      if (controller) controller.abort();
      controller = new AbortController();
      var mine = ++sequence;
      lookup("q", text, controller.signal).then(function (data) {
        if (mine !== sequence) return;
        var items = data && Array.isArray(data.items) ? data.items.map(cleanItem).filter(Boolean) : null;
        if (!items) throw Object.assign(new Error("The server sent an answer this page could not read."), { kind: "server" });
        showResults(items, text, wantsFirst);
        if (isEnterPending && search.value.trim() === text) {
          isEnterPending = false;
          var lower = text.toLowerCase();
          var exact = items.filter(function (it) { return it.sku.toLowerCase() === lower; })[0];
          var pick = exact || items[0];
          if (pick) choose(pick);
        }
      }).catch(function (err) {
        if ((err && err.name === "AbortError") || mine !== sequence) return;
        isEnterPending = false;
        closeResults();
        showError(err.message);
      });
    }

    search.addEventListener("input", function () {
      isEnterPending = false;
      parked = null;
      clearError();
      clearTimeout(timer);
      timer = setTimeout(function () { runSearch(search.value.trim()); }, 200);
    });
    search.addEventListener("focus", function () {
      if (search.value.trim() === "" && results.hidden) runSearch("");
    });
    search.addEventListener("blur", function () {
      clearTimeout(timer);
      isEnterPending = false;
      sequence++; // an answer on its way is no longer wanted
      if (controller) controller.abort();
      closeResults();
    });
    search.addEventListener("keydown", function (e) {
      if (e.key === "Enter") {
        e.preventDefault(); // Enter adds the item; it never sends the form from here
        var text = search.value.trim();
        if (loadedFor === text && shown.length) {
          var lower = text.toLowerCase();
          var exact = shown.filter(function (it) { return it.sku.toLowerCase() === lower; })[0];
          var pick = exact || shown[active];
          if (pick) choose(pick);
        } else if (text !== "") {
          isEnterPending = true; // a scanner types the SKU and Enter at once
          runSearch(text);
        }
      } else if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        e.preventDefault();
        if (results.hidden) {
          var again = e.key === "ArrowDown" ? reopened(parked, search.value.trim()) : null;
          if (again) showResults(again, search.value.trim(), true);
          else runSearch(search.value.trim(), e.key === "ArrowDown");
        } else if (shown.length) {
          var step = e.key === "ArrowDown" ? 1 : -1;
          if (active < 0) setActive(step > 0 ? 0 : shown.length - 1, true);
          else setActive((active + step + shown.length) % shown.length, true);
        }
      } else if (e.key === "Escape" && !results.hidden) {
        e.stopPropagation();
        // A search box clears itself on Escape, and the clearing is an input
        // event that would search again; keep the text and stop any search
        // already on its way, so the list stays shut until ArrowDown.
        e.preventDefault();
        clearTimeout(timer);
        isEnterPending = false;
        sequence++;
        if (controller) controller.abort();
        var away = loadedFor === null ? null : { items: shown, text: loadedFor };
        closeResults();
        parked = away;
      }
    });

    // ---- Scanning ----

    var scanFormats = ["qr_code", "code_128", "code_39", "ean_13", "ean_8", "upc_a", "upc_e"];
    var view = document.getElementById("scan-view");
    var video = null;
    var status = null;
    var stream = null;
    var scanTimer = null;
    var hintTimer = null;
    var scanSession = 0; // changes whenever the scan ends, so late answers are ignored
    var isLookingUp = false;
    var last = { code: "", at: 0 };
    var zxingLoading = null;

    function say(text, kind) {
      if (!status) return;
      status.textContent = text;
      var cls = "text-sm mt-2 min-h-5";
      if (kind === "error") cls += " text-error";
      if (kind === "success") cls += " text-success";
      status.setAttribute("class", cls);
    }

    function stopScan() {
      scanSession++;
      clearTimeout(scanTimer);
      clearTimeout(hintTimer);
      if (stream) stream.getTracks().forEach(function (t) { t.stop(); });
      stream = null;
      isLookingUp = false;
      if (video) video.srcObject = null;
    }

    function isScanning(session) {
      return session === scanSession && dialog.isConnected && dialog.open;
    }

    function loadZXing() {
      if (window.ZXing) return Promise.resolve();
      if (!zxingLoading) {
        zxingLoading = new Promise(function (resolve, reject) {
          var src = dialog.getAttribute("data-zxing-src");
          if (!src) {
            reject(new Error("no scanner"));
            return;
          }
          var s = document.createElement("script");
          s.src = src;
          s.onload = resolve;
          s.onerror = function () {
            zxingLoading = null;
            reject(new Error("could not load the scanner"));
          };
          document.head.appendChild(s);
        });
      }
      return zxingLoading;
    }

    // zxingDetector gives ZXing the shape of BarcodeDetector's detect(video).
    function zxingDetector() {
      var Z = window.ZXing;
      var names = {
        qr_code: Z.BarcodeFormat.QR_CODE, code_128: Z.BarcodeFormat.CODE_128, code_39: Z.BarcodeFormat.CODE_39,
        ean_13: Z.BarcodeFormat.EAN_13, ean_8: Z.BarcodeFormat.EAN_8, upc_a: Z.BarcodeFormat.UPC_A, upc_e: Z.BarcodeFormat.UPC_E,
      };
      var hints = new Map();
      hints.set(Z.DecodeHintType.POSSIBLE_FORMATS, scanFormats.map(function (f) { return names[f]; }));
      hints.set(Z.DecodeHintType.TRY_HARDER, true);
      var reader = new Z.MultiFormatReader();
      reader.setHints(hints);
      var canvas = document.createElement("canvas");
      var ctx = canvas.getContext("2d", { willReadFrequently: true });
      return {
        detect: function (v) {
          if (!v.videoWidth) return Promise.resolve([]);
          canvas.width = v.videoWidth;
          canvas.height = v.videoHeight;
          ctx.drawImage(v, 0, 0);
          try {
            var bitmap = new Z.BinaryBitmap(new Z.HybridBinarizer(new Z.HTMLCanvasElementLuminanceSource(canvas)));
            // decodeWithState keeps the hints set above; decode() drops them.
            return Promise.resolve([{ rawValue: reader.decodeWithState(bitmap).getText() }]);
          } catch (e) {
            return Promise.resolve([]); // nothing readable in this frame
          }
        },
      };
    }

    // makeDetector is the browser's own where it reads QR codes, else ZXing,
    // loaded now and not before.
    function makeDetector() {
      if (window.BarcodeDetector) {
        return BarcodeDetector.getSupportedFormats().then(function (have) {
          var usable = scanFormats.filter(function (f) { return have.indexOf(f) !== -1; });
          if (usable.indexOf("qr_code") === -1) throw new Error("the browser's detector lacks QR codes");
          return new BarcodeDetector({ formats: usable });
        }).catch(function () {
          return loadZXing().then(zxingDetector);
        });
      }
      return loadZXing().then(zxingDetector);
    }

    function cameraMessage(err) {
      switch (err && err.name) {
        case "NotAllowedError":
        case "SecurityError":
          return "Camera access was denied. Allow the camera for this site in your browser settings, then press Scan again.";
        case "NotFoundError":
        case "OverconstrainedError":
          return "No camera was found on this device.";
        case "NotReadableError":
        case "AbortError":
          return "The camera is in use by another app.";
        default:
          return "The camera could not be started.";
      }
    }

    function onCode(raw, session) {
      var code = raw.trim();
      var now = Date.now();
      if (!code || isLookingUp || (code === last.code && now - last.at < 2000)) return;
      last = { code: code, at: now };
      clearTimeout(hintTimer);
      var shownCode = code.length > 40 ? code.slice(0, 40) + "…" : code;
      if (code.length > 200) {
        say("That code is too long to be a SKU.", "error");
        return;
      }
      isLookingUp = true;
      say("Looking up “" + shownCode + "”…");
      lookup("sku", code).then(function (data) {
        var item = cleanItem(data);
        if (!item) throw Object.assign(new Error("The server sent an answer this page could not read."), { kind: "server" });
        if (!isScanning(session)) return;
        var added = addItem(item);
        if (added.error) say(added.error, "error");
        else say("Added " + item.name, "success");
      }).catch(function (err) {
        if (!isScanning(session)) return;
        if (err.kind === "nosku") {
          say("No active item has SKU “" + shownCode + "”.", "error");
        } else {
          say(err.message, "error");
          showError(err.message);
        }
      }).then(function () {
        if (session === scanSession) isLookingUp = false;
      });
    }

    function scanLoop(detector, session) {
      scanTimer = setTimeout(function () {
        if (!isScanning(session)) {
          stopScan();
          return;
        }
        detector.detect(video).then(function (codes) {
          if (codes.length && isScanning(session)) onCode(codes[0].rawValue || "", session);
        }).catch(function () {}).then(function () {
          if (isScanning(session)) scanLoop(detector, session);
          else stopScan();
        });
      }, 250);
    }

    function openScan() {
      view.textContent = "";
      video = el("video", "w-full rounded-box");
      video.setAttribute("playsinline", "");
      video.muted = true;
      status = el("p", "text-sm mt-2 min-h-5");
      status.setAttribute("role", "status");
      view.append(video, status);
      last = { code: "", at: 0 };
      isLookingUp = false;
      stopScan();
      var session = scanSession;
      dialog.showModal();
      say("Starting the camera…");

      navigator.mediaDevices.getUserMedia({
        video: {
          facingMode: { ideal: "environment" },
          // The default is often 640x480, too coarse for a barcode's thin bars.
          width: { ideal: 1920 },
          height: { ideal: 1080 },
        },
      }).then(function (s) {
        if (!isScanning(session)) {
          s.getTracks().forEach(function (t) { t.stop(); });
          return null;
        }
        stream = s;
        var track = s.getVideoTracks()[0];
        if (track && track.applyConstraints) {
          track.applyConstraints({ advanced: [{ focusMode: "continuous" }] }).catch(function () {});
        }
        say("Starting the scanner…");
        return makeDetector().then(function (detector) {
          if (!isScanning(session)) return null;
          video.srcObject = s;
          return video.play().then(function () {
            if (!isScanning(session)) return;
            say("Point the camera at an item's code.");
            hintTimer = setTimeout(function () {
              say("Nothing read yet. Hold the code flat and steady, fill about half of the view, and light it evenly without glare.");
            }, 8000);
            scanLoop(detector, session);
          });
        }, function () {
          if (isScanning(session)) say("The scanner could not be loaded. Check your connection and try again.", "error");
          stopScan();
          return null;
        });
      }, function (err) {
        if (isScanning(session)) say(cameraMessage(err), "error");
      }).catch(function () {
        if (isScanning(session)) say("The camera could not be started.", "error");
        stopScan();
      });
    }

    // The Scan button shows only where a camera can be asked for: a secure
    // page, in a browser with the camera API and modal dialogs.
    var canScan = scanButton && view && dialog && typeof dialog.showModal === "function" && window.isSecureContext &&
      navigator.mediaDevices && typeof navigator.mediaDevices.getUserMedia === "function";
    if (canScan) {
      scanButton.hidden = false;
      scanButton.addEventListener("click", openScan);
      dialog.addEventListener("close", stopScan); // focus goes back to the Scan button
      window.addEventListener("pagehide", stopScan);
    }

    // ---- Rows the server drew ----

    lines().forEach(renderRow);
    renderTotal();
  }

  function startAll() {
    document.querySelectorAll("form[data-purchase-form]").forEach(start);
  }

  startAll();
  // htmx puts back a page from its history as markup, without its handlers.
  document.addEventListener("htmx:historyRestore", startAll);
})();
