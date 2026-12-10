// The cart of the new purchase page ([data-purchase-form]), of the new sale
// page ([data-sale-form]), of the new waste page ([data-waste-form]; its
// lines are an item and a quantity, with no price, cost or total) and of the
// new stocktake page ([data-stocktake-form]; its lines are an item, the stock
// it was expected to hold, a count, the change, and a cost box that shows only
// where units were found): search for
// items by SKU or name and add them as
// lines, or scan a code with the camera. A purchase line shows what it costs,
// and what the item's average cost is now and would be after the line (only
// now, on a purchase's edit form, [data-average-now]); a sale
// line shows what it sells for, and flags a quantity over the units on hand
// (over the most the line could take, on a sale's edit form, [data-up-to],
// whose rows hold that most in data-stock-quantity; a row of an archived item
// is not checked there).
// The cart shows the total. The form sends the lines as the three lists
// line_item[], line_quantity[] and line_cost[] (a purchase) or line_price[] (a
// sale) in the rows' own inputs, so nothing here is a second copy of what is
// sent.
//
// The figures are a guide: the server checks every value again and decides.
// They are worked out in minor units with BigInt, by the rules the server
// reads them with (the currency's price format, the costing limits), so what
// is shown is what the server would work out. Item text, SKUs included, comes
// from the database or from a scanned code and is never trusted as markup:
// it only goes into the page as text.
//
// Before the form is sent, every rule of the table (RULES) is run over it and
// a form that breaks one is not sent, with each line and field that breaks
// one marked with its reasons. The same table words the reasons shown beside a
// line as it is typed. The server keeps every check: a client that skips the
// page is checked there.
//
// Run by node it only exports the figures and the rules (see the end), so a
// test can check them against the server's.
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

  // What is said when an archived item is typed by its SKU, as a scanner does.
  var ARCHIVED_MESSAGE = "That item is archived and can't be added.";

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
  var COUNT_UNREAD = "A count is a whole number.";
  var COUNT_REQUIRED = "A count is required.";
  var EXPECTED_UNREAD = "This line's expected count could not be read.";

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

  // ---- The rules ---------------------------------------------------------

  // Every check a cart goes through is one entry of RULES, read both by the
  // reasons shown beside a line as it is typed and by the check made when the
  // form is sent, so a rule is written once. An entry has:
  //   name      what it is called
  //   scope     "cart" (the lines as a whole), "line" or "header" (a text field)
  //   modes     the forms it is for: "purchase" and "sale"
  //   field     a header rule's field
  //   marks     what it marks: "lines", "quantity", "money", or the header field
  //   isStock   set when it reads the stock the page was drawn with, which may
  //             have changed since
  //   fails(c)  says the rule is broken, given what its scope reads (c)
  //   reason(c) is the sentence, worded as the server words it
  // The entries are in the order their reasons are shown.
  var BOTH = ["purchase", "sale"];
  var WITH_WASTE = ["purchase", "sale", "waste"];
  var WITH_ALL = ["purchase", "sale", "waste", "stocktake"];
  var WITH_MONEY = ["purchase", "sale", "stocktake"];

  // What is said when a line was blocked by stock the page may have out of
  // date.
  var STOCK_MAY_BE_STALE = "Stock may have changed since this page was loaded, so reload it to check.";

  // isSpace is a Unicode space, as the server's trim counts one.
  function isSpace(code) {
    return (code >= 9 && code <= 13) || code === 32 || code === 0x85 || code === 0xa0 || code === 0x1680 ||
      (code >= 0x2000 && code <= 0x200a) || code === 0x2028 || code === 0x2029 || code === 0x202f || code === 0x205f || code === 0x3000;
  }

  // trimText trims as the server does: every Unicode space, no more.
  function trimText(text) {
    var chars = Array.from(text);
    var from = 0;
    var to = chars.length;
    while (from < to && isSpace(chars[from].codePointAt(0))) from++;
    while (to > from && isSpace(chars[to - 1].codePointAt(0))) to--;
    return chars.slice(from, to).join("");
  }

  function isTooLong(text, max) {
    return Array.from(trimText(text)).length > max;
  }

  // hasControl says the text holds a control character, a C0 or C1 one; where
  // lines are allowed, a line break and a tab are not counted.
  function hasControl(text, allowsLines) {
    return Array.from(trimText(text)).some(function (ch) {
      var code = ch.codePointAt(0);
      if (allowsLines && (code === 0x0a || code === 0x09)) return false;
      return code <= 0x1f || (code >= 0x7f && code <= 0x9f);
    });
  }

  // withLineBreaks is a text as the server reads one that allows lines: a CRLF
  // or a lone CR is a line break.
  function withLineBreaks(text) {
    return text.replace(/\r\n?/g, "\n");
  }

  // textRules are the two rules of a header text field: a most length, and no
  // control character (a field that allows lines also takes line breaks and
  // tabs). The server tells the first and stops there.
  function textRules(field, label, max, modes, allowsLines) {
    function read(text) {
      return allowsLines ? withLineBreaks(text) : text;
    }
    return [{
      name: field + "-length", scope: "header", modes: modes, field: field, marks: [field],
      fails: function (c) { return isTooLong(read(c.text), max); },
      reason: function () { return sentence(label + " is at most " + max + " characters"); },
    }, {
      name: field + "-control", scope: "header", modes: modes, field: field, marks: [field],
      fails: function (c) { return !isTooLong(read(c.text), max) && hasControl(read(c.text), allowsLines); },
      reason: function () {
        return sentence(label + " can't hold control characters" + (allowsLines ? " other than line breaks and tabs" : ""));
      },
    }];
  }

  var RULES = [
    {
      name: "lines-count", scope: "cart", modes: WITH_ALL, marks: ["lines"],
      fails: function (c) { return c.count < 1 || c.count > MAX_LINES; },
      reason: function (c) { return sentence("a " + c.mode + " has 1 to " + MAX_LINES + " lines"); },
    },
  ].concat(
    textRules("supplier", "a supplier", 200, ["purchase"]),
    textRules("client", "a client", 200, ["sale"]),
    textRules("reference", "a reference", 100, BOTH),
    textRules("note", "a note", 500, WITH_ALL, true),
    [
      {
        // A waste's or a stocktake's note is required: the server's wording, after the length
        // and control rules, which a blank note cannot break.
        name: "note-required", scope: "header", modes: ["waste", "stocktake"], field: "note", marks: ["note"],
        fails: function (c) { return trimText(c.text) === ""; },
        reason: function () { return sentence("a note is required"); },
      }, {
        name: "quantity-whole", scope: "line", modes: WITH_WASTE, marks: ["quantity"],
        fails: function (c) { return c.q.kind === "quantity-whole" || (c.q.state === "blank" && c.isQuantityTouched); },
        reason: function () { return QUANTITY_UNREAD; },
      }, {
        name: "quantity-range", scope: "line", modes: WITH_WASTE, marks: ["quantity"],
        fails: function (c) { return c.q.kind === "quantity-range"; },
        reason: function () { return sentence("a quantity is 1 to " + MAX_QUANTITY.toString()); },
      }, {
        name: "item-once", scope: "line", modes: WITH_ALL, marks: ["quantity"],
        fails: function (c) { return c.isRepeat; },
        reason: function (c) { return sentence("an item appears once in a " + c.mode); },
      }, {
        // A stocktake line's expected number is the stock it was added with,
        // sent as it was read; one that is not a whole number, or not what the
        // line holds, was changed on the way.
        name: "expected-read", scope: "line", modes: ["stocktake"], marks: ["quantity"],
        fails: function (c) { return c.e.state !== "ok" || c.e.value !== c.stockQuantity; },
        reason: function () { return EXPECTED_UNREAD; },
      }, {
        name: "count-whole", scope: "line", modes: ["stocktake"], marks: ["quantity"],
        fails: function (c) { return c.k.kind === "count-whole" || (c.k.state === "blank" && c.isQuantityTouched); },
        reason: function (c) { return c.k.state === "blank" ? COUNT_REQUIRED : COUNT_UNREAD; },
      }, {
        name: "count-range", scope: "line", modes: ["stocktake"], marks: ["quantity"],
        fails: function (c) { return c.k.kind === "count-range"; },
        reason: function () { return sentence("a counted number is 0 to " + MAX_QUANTITY.toString()); },
      }, {
        // A blank amount is said to be unreadable once its field was touched;
        // on a stocktake a blank cost is allowed, unless the item holds none.
        name: "money-shape", scope: "line", modes: WITH_MONEY, marks: ["money"],
        fails: function (c) {
          return c.m.kind === "money-shape" || (c.m.state === "blank" && c.isMoneyTouched && c.mode !== "stocktake");
        },
        reason: function (c) { return sentence(costShape(c.exponent)); },
      }, {
        name: "money-point", scope: "line", modes: WITH_MONEY, marks: ["money"],
        fails: function (c) { return c.m.kind === "money-point"; },
        reason: function (c) { return sentence("a price in " + (c.code || "this currency") + " takes no decimal point"); },
      }, {
        name: "money-decimals", scope: "line", modes: WITH_MONEY, marks: ["money"],
        fails: function (c) { return c.m.kind === "money-decimals"; },
        reason: function (c) { return sentence("a price in " + (c.code || "this currency") + " has at most " + c.exponent + " decimals"); },
      }, {
        name: "money-ceiling", scope: "line", modes: WITH_MONEY, marks: ["money"],
        fails: function (c) { return c.m.kind === "money-ceiling"; },
        reason: function (c) { return sentence("a price is at most " + format(MAX_PRICE, c.exponent, true)); },
      }, {
        name: "unit-limit", scope: "line", modes: WITH_MONEY, marks: ["money"],
        fails: function (c) { return c.m.kind === "unit-limit"; },
        reason: function (c) { return sentence("a unit " + (c.mode === "sale" ? "price" : "cost") + " is at most " + format(MAX_UNIT_COST, c.exponent, false)); },
      }, {
        name: "price-min", scope: "line", modes: ["sale"], marks: ["money"],
        fails: function (c) { return c.m.kind === "price-min"; },
        reason: function (c) { return sentence("a unit price is at least " + format(1n, c.exponent, false)); },
      }, {
        name: "line-limit", scope: "line", modes: WITH_MONEY, marks: ["quantity", "money"],
        fails: function (c) { return c.total !== null && c.total > MAX_LINE_VALUE; },
        reason: function (c) { return sentence("a line " + (c.mode === "sale" ? "totals" : "costs") + " at most " + format(MAX_LINE_VALUE, c.exponent, false)); },
      }, {
        // Units found of an item that holds none cannot be valued at its
        // average, so the cost is required. Where the change is zero or less
        // the cost box is hidden and nothing is sent.
        name: "cost-required", scope: "line", modes: ["stocktake"], marks: ["money"],
        fails: function (c) {
          return c.change !== null && c.change > 0n && c.e.value === 0n && c.m.state === "blank" && c.isMoneyTouched;
        },
        reason: function () { return sentence("a cost is required"); },
      }, {
        name: "stock-limit", scope: "line", modes: ["purchase"], marks: ["quantity", "money"], isStock: true,
        fails: function (c) {
          return c.total !== null && c.total <= MAX_LINE_VALUE &&
            (c.stockQuantity + c.q.value > MAX_QUANTITY || c.stockValue + c.total > MAX_VALUE);
        },
        reason: function () { return "This line takes the item's stock over its limit."; },
      }, {
        name: "stock-quantity", scope: "line", modes: ["sale", "waste"], marks: ["quantity"], isStock: true,
        fails: function (c) { return !c.isArchived && c.q.state === "ok" && c.q.value > c.stockQuantity; },
        reason: function (c) {
          var units = c.stockQuantity.toString() + (c.unit ? " " + c.unit : "");
          return sentence(c.isUpTo ? "up to " + units + ", and the stock may have changed" : "only " + units + " in stock");
        },
      },
    ]
  );

  // reasonOf is the sentence of the rule called name, worded from c alone: the
  // rule need not be broken.
  function reasonOf(name, c) {
    return RULES.filter(function (r) { return r.name === name; })[0].reason(c);
  }

  // failures lists the rules of a scope and form that c breaks, in order.
  function failures(scope, c) {
    var found = [];
    RULES.forEach(function (r) {
      var isFor = r.scope === scope && r.modes.indexOf(c.mode) >= 0 && (scope !== "header" || r.field === c.field);
      if (!isFor || !r.fails(c)) return;
      found.push({ rule: r.name, field: r.field, marks: r.marks, reason: r.reason(c), isStock: r.isStock === true });
    });
    return found;
  }

  // headerFields are the header text fields of a form, in order.
  function headerFields(mode) {
    var names = [];
    RULES.forEach(function (r) {
      if (r.scope === "header" && r.modes.indexOf(mode) >= 0 && names.indexOf(r.field) < 0) names.push(r.field);
    });
    return names;
  }

  // ---- Reading values ----------------------------------------------------

  // readQuantity reads a quantity as the server does: trimmed, a whole
  // number that fits 64 bits (a sign and leading zeros allowed), then 1 to
  // MAX_QUANTITY. state is "blank", "ok" or "invalid", which has the `kind`
  // of the rule it breaks.
  function readQuantity(text) {
    var trimmed = text.trim();
    if (trimmed === "") return { state: "blank" };
    var value = /^[+-]?[0-9]+$/.test(trimmed) ? BigInt(trimmed) : null;
    if (value === null || value > MAX_INT64 || value < -MAX_INT64 - 1n) {
      return { state: "invalid", kind: "quantity-whole" };
    }
    if (value < 1n || value > MAX_QUANTITY) return { state: "invalid", kind: "quantity-range" };
    return { state: "ok", value: value };
  }

  // readCount reads a stocktake's count as the server does: trimmed, a whole
  // number that fits 64 bits, then 0 to MAX_QUANTITY. state and kind are as
  // readQuantity's.
  function readCount(text) {
    var trimmed = text.trim();
    if (trimmed === "") return { state: "blank" };
    var value = /^[+-]?[0-9]+$/.test(trimmed) ? BigInt(trimmed) : null;
    if (value === null || value > MAX_INT64 || value < -MAX_INT64 - 1n) {
      return { state: "invalid", kind: "count-whole" };
    }
    if (value < 0n || value > MAX_QUANTITY) return { state: "invalid", kind: "count-range" };
    return { state: "ok", value: value };
  }

  // readAmount reads a unit amount as the server does: digits, and a point
  // with up to `exponent` decimals after it when the currency has any; nothing
  // is trimmed, so a space is refused. It never rounds. The result is minor
  // units, at most MAX_UNIT_COST, and for a sale at least one.
  function readAmount(text, exponent, mode) {
    if (text === "") return { state: "blank" };
    var point = text.indexOf(".");
    var hasPoint = point >= 0;
    var whole = hasPoint ? text.slice(0, point) : text;
    var frac = hasPoint ? text.slice(point + 1) : "";
    if (!isDigits(whole) || (hasPoint && !isDigits(frac))) return { state: "invalid", kind: "money-shape" };
    if (hasPoint && exponent === 0) return { state: "invalid", kind: "money-point" };
    if (frac.length > exponent) return { state: "invalid", kind: "money-decimals" };
    var digits = (whole + frac + "0".repeat(exponent - frac.length)).replace(/^0+/, "");
    var minor = 0n;
    if (digits.length <= MAX_PRICE.toString().length && digits !== "") minor = BigInt(digits);
    if (digits.length > MAX_PRICE.toString().length || minor > MAX_PRICE) return { state: "invalid", kind: "money-ceiling" };
    if (minor > MAX_UNIT_COST) return { state: "invalid", kind: "unit-limit" };
    if (mode === "sale" && minor < 1n) return { state: "invalid", kind: "price-min" };
    return { state: "ok", minor: minor };
  }

  // reading is a value read, with the reason of the rule it breaks, from the
  // table.
  function reading(read, c) {
    if (read.state === "invalid") return { state: "invalid", reason: reasonOf(read.kind, c) };
    if (read.state === "blank") return { state: "blank", reason: "" };
    var ok = { state: "ok", reason: "" };
    if (read.value !== undefined) ok.value = read.value;
    if (read.minor !== undefined) ok.minor = read.minor;
    return ok;
  }

  function parseQuantity(text) {
    return reading(readQuantity(text), {});
  }

  // parseCost reads a unit cost.
  function parseCost(text, exponent, code) {
    return reading(readAmount(text, exponent, "purchase"), { mode: "purchase", exponent: exponent, code: code });
  }

  // parsePrice reads a unit price: as a unit cost, and at least one minor unit.
  function parsePrice(text, exponent, code) {
    return reading(readAmount(text, exponent, "sale"), { mode: "sale", exponent: exponent, code: code });
  }

  // lineContext is what the line rules read about one line: what is typed in
  // it, and the item's stock and unit as the page was drawn. On a sale's edit
  // form (isUpTo) the stock is the most the line could take, and a line of an
  // archived item is left alone. total is the
  // line's amount in minor units, null unless both values are good.
  function lineContext(mode, line) {
    var c = {
      mode: mode, exponent: line.exponent, code: line.code || "", unit: line.unit || "",
      stockQuantity: line.stockQuantity, stockValue: line.stockValue,
      isUpTo: line.isUpTo === true, isArchived: line.isUpTo === true && line.isArchived === true,
      isQuantityTouched: line.isQuantityTouched === true, isMoneyTouched: line.isMoneyTouched === true,
      isRepeat: line.isRepeat === true, q: readQuantity(line.quantity), total: null, change: null,
    };
    if (mode === "stocktake") {
      // The count is the one number a line types. A cost counts only where
      // units were found, the change being the count less what was expected.
      c.k = readCount(line.quantity);
      c.e = readCount(line.expected || "");
      if (c.k.state === "ok" && c.e.state === "ok") c.change = c.k.value - c.e.value;
      c.m = readAmount(c.change !== null && c.change > 0n ? line.money : "", line.exponent, mode);
      if (c.change !== null && c.change > 0n && c.m.state === "ok") c.total = c.change * c.m.minor;
      return c;
    }
    c.m = readAmount(line.money, line.exponent, mode);
    if (c.q.state === "ok" && c.m.state === "ok") c.total = c.q.value * c.m.minor;
    return c;
  }

  // ---- Figures -----------------------------------------------------------

  // figures works out one line from what is typed in it and the stock the
  // item has now. lineCost is null unless both values are good and the line is
  // within its limit. before and after are the average cost on hand now and
  // after the line (null when there is none, or the line is not good);
  // stockReason says the line takes the item's stock over a limit.
  function figures(quantityText, costText, stockQuantity, stockValue, exponent, code) {
    var c = lineContext("purchase", {
      quantity: quantityText, money: costText, stockQuantity: stockQuantity, stockValue: stockValue, exponent: exponent, code: code,
    });
    var f = {
      quantity: reading(c.q, c), cost: reading(c.m, c), lineCost: null, lineReason: "", stockReason: "",
      before: average(stockQuantity, stockValue), after: null,
    };
    if (c.total === null) return f;
    var broken = failures("line", c).map(function (r) { return r.rule; });
    if (broken.indexOf("line-limit") >= 0) {
      f.lineReason = reasonOf("line-limit", c);
      return f;
    }
    f.lineCost = c.total;
    if (broken.indexOf("stock-limit") >= 0) f.stockReason = reasonOf("stock-limit", c);
    else f.after = average(stockQuantity + c.q.value, stockValue + c.total);
    return f;
  }

  // saleFigures works out one sale line from what is typed in it and the
  // units on hand. amount is null unless both values are good and the line is
  // within its limit; lineReason says it is not; stockReason says the quantity
  // is over the units on hand. edit, when given, is { isUpTo, isArchived } of
  // a sale's edit form and the line.
  function saleFigures(quantityText, priceText, stockQuantity, unit, exponent, code, edit) {
    var c = lineContext("sale", {
      quantity: quantityText, money: priceText, stockQuantity: stockQuantity, stockValue: 0n, unit: unit, exponent: exponent, code: code,
      isUpTo: edit ? edit.isUpTo : false, isArchived: edit ? edit.isArchived : false,
    });
    var f = { quantity: reading(c.q, c), price: reading(c.m, c), amount: null, lineReason: "", stockReason: "" };
    var broken = failures("line", c).map(function (r) { return r.rule; });
    if (broken.indexOf("stock-quantity") >= 0) f.stockReason = reasonOf("stock-quantity", c);
    if (c.total === null) return f;
    if (broken.indexOf("line-limit") >= 0) {
      f.lineReason = reasonOf("line-limit", c);
      return f;
    }
    f.amount = c.total;
    return f;
  }

  // ---- Checks ------------------------------------------------------------

  // checkCart says whether a form has a number of lines it can take.
  function checkCart(mode, count) {
    return failures("cart", { mode: mode, count: count });
  }

  // checkHeader says what is wrong with the text of a header field.
  function checkHeader(mode, field, text) {
    return failures("header", { mode: mode, field: field, text: text });
  }

  // checkLine says what is wrong with a line, as the reasons shown beside it
  // as it is typed: a blank value is only wrong once touched. line has
  // quantity and money (the typed text), stockQuantity and stockValue (BigInt,
  // as the page was drawn), unit, exponent, code, isQuantityTouched,
  // isMoneyTouched and isRepeat (the item is on an earlier line).
  function checkLine(mode, line) {
    return failures("line", lineContext(mode, line));
  }

  // saysLimit is whether a line's broken rules already say the most it could
  // take, on a sale's edit form, so the label that shows the same figure is
  // not shown beside it.
  function saysLimit(broken, isUpTo) {
    return isUpTo && broken.some(function (r) { return r.rule === "stock-quantity"; });
  }

  // checkForm runs every rule over a whole form, as when it is sent: every
  // value counts as touched. form has fields (the header's text by name),
  // lines (each as checkLine's, with its item as well), exponent and code.
  // isStale says a line was blocked by stock that may have changed since the
  // page was drawn.
  function checkForm(mode, form) {
    var seen = {};
    var verdict = { cart: checkCart(mode, form.lines.length), header: [], lines: [], isStale: false, isOk: true };
    headerFields(mode).forEach(function (field) {
      verdict.header = verdict.header.concat(checkHeader(mode, field, form.fields[field] || ""));
    });
    form.lines.forEach(function (line) {
      var item = String(line.item);
      var checked = Object.assign({}, line, {
        exponent: form.exponent, code: form.code, isQuantityTouched: true, isMoneyTouched: true, isRepeat: seen[item] === true,
      });
      seen[item] = true;
      verdict.lines.push(checkLine(mode, checked));
    });
    var all = verdict.cart.concat(verdict.header, verdict.lines.flat());
    verdict.isOk = all.length === 0;
    verdict.isStale = all.some(function (r) { return r.isStock; });
    return verdict;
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

  // nextSelectable is the index of the first item that can be chosen, going
  // from `from` (-1 for before the first, or past the last when stepping back)
  // by step (1 or -1) and wrapping round; -1 when none can be. An archived item
  // is shown but never chosen, so the arrow keys pass over it.
  function nextSelectable(items, from, step) {
    var count = items.length;
    var start = from < 0 && step < 0 ? count : from;
    for (var k = 1; k <= count; k++) {
      var i = (((start + k * step) % count) + count) % count;
      if (!items[i].isArchived) return i;
    }
    return -1;
  }

  // keepCost says what a stocktake line's cost box holds and what the line
  // remembers of it. Where units were found (isShown) the box holds what it
  // has, or else the text remembered while it was hidden; where none were, the
  // box is empty so that no cost is sent, and the text it held is remembered,
  // so a count passing through a change of zero or less while it is typed
  // loses no cost.
  function keepCost(isShown, current, kept) {
    if (!isShown) return { value: "", kept: current !== "" ? current : kept };
    return { value: current !== "" ? current : kept, kept: "" };
  }

  if (typeof module === "object" && module.exports) {
    module.exports = {
      keepCost: keepCost,
      format: format, average: average, parseQuantity: parseQuantity, parseCost: parseCost, figures: figures,
      parsePrice: parsePrice, saleFigures: saleFigures, money: money, reopened: reopened, firstActive: firstActive, nextSelectable: nextSelectable,
      checkCart: checkCart, checkHeader: checkHeader, checkLine: checkLine, checkForm: checkForm, saysLimit: saysLimit,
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

    // A form is a sale's or a purchase's, for good. The money a line takes is
    // a unit price or a unit cost, and the cell that shows the line's amount
    // is named for it.
    // A waste's lines take no money at all: it has no price or cost column, no
    // amount and no total.
    var isWaste = form.hasAttribute("data-waste-form");
    var isSale = form.hasAttribute("data-sale-form");
    // A stocktake's lines have a count, a change and a cost box, and no price,
    // amount or total.
    var isStocktake = form.hasAttribute("data-stocktake-form");
    var mode = isWaste ? "waste" : isStocktake ? "stocktake" : isSale ? "sale" : "purchase";
    // A purchase being edited shows each line's average cost on hand now
    // alone: that stock already holds the purchase, so an average after the
    // line would count it twice.
    var isNowOnly = form.hasAttribute("data-average-now");
    // A sale being edited holds the sale's own units already, so a line says
    // the most it could take rather than the stock.
    var isUpTo = form.hasAttribute("data-up-to");
    var moneyName = isWaste ? "" : isSale ? "line_price[]" : "line_cost[]";
    var amountSelector = isSale ? "[data-line-amount]" : "[data-line-cost]";
    var quantityName = isStocktake ? "line_counted[]" : "line_quantity[]";
    var editable = 'input[name="' + quantityName + '"]:not([readonly])' + (isWaste ? "" : ', input[name="' + moneyName + '"]:not([readonly])');
    var currencyCode = form.getAttribute("data-currency-code") || "";
    var currencySymbol = form.getAttribute("data-currency-symbol") || "";
    var exponent = Math.max(0, parseInt(form.getAttribute("data-currency-exponent"), 10) || 0);
    var lookupURL = form.getAttribute("data-lookup-url");
    var search = form.querySelector("#cart-search");
    var results = form.querySelector("#cart-results");
    var scanButton = form.querySelector("#cart-scan");
    var body = form.querySelector("#cart-lines");
    var emptyRow = form.querySelector("#cart-empty");
    var tableBox = form.querySelector("[data-cart-table]");
    var totalCell = form.querySelector("#cart-total");
    var countCell = form.querySelector("#cart-count");
    var template = form.querySelector("#cart-line-template");
    var dialog = document.getElementById("scan-dialog");
    var errorBox = form.querySelector("#cart-error");
    if (!lookupURL || !search || !results || !body || !emptyRow || (!totalCell && !isWaste && !isStocktake) || !countCell || !template || !template.content.firstElementChild) return;

    // Rows whose figures and marks the script owns. A row the server drew
    // refused is left as the server drew it until it is edited.
    var edited = new WeakSet();
    // The cost text a stocktake row holds back while its box is hidden, by row.
    var keptCosts = new WeakMap();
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
        if (response.status === 404 && key === "sku") throw fail("nosku", "No item has this SKU.");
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

    // cleanItem checks one item of an answer; null when it is not one. Its
    // price is minor units, or null when it has none; isArchived says the item
    // is archived, so it is shown but never added.
    function cleanItem(o) {
      var isCount = function (n) { return typeof n === "number" && Number.isSafeInteger(n) && n >= 0; };
      if (!o || !isCount(o.id) || o.id < 1 || typeof o.sku !== "string" || typeof o.name !== "string" ||
          (o.unit != null && typeof o.unit !== "string") || !isCount(o.quantity) || !isCount(o.value)) return null;
      return {
      id: o.id, sku: o.sku, name: o.name, unit: o.unit || "", quantity: o.quantity, value: o.value, price: isCount(o.price) ? o.price : null,
      isArchived: o.archived === true,
    };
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

    // boxOf is what draws an input's outline: the label round it when it sits
    // in one with a unit or a symbol (the boxes of a line), else the input.
    function boxOf(input) {
      return input.closest("label.input") || input;
    }

    // mark puts a refusal on an input, or takes off one this script put.
    // A refusal the server drew is only taken off when isForced.
    function mark(input, noteID, isBad, isForced) {
      if (isBad) {
        if (input.tagName === "TEXTAREA") input.classList.add("textarea-error");
        else boxOf(input).classList.add("input-error");
        input.setAttribute("data-cart-invalid", "");
        input.setAttribute("aria-invalid", "true");
        input.setAttribute("aria-describedby", noteID);
      } else if (isForced || input.hasAttribute("data-cart-invalid")) {
        boxOf(input).classList.remove("input-error", "textarea-error");
        input.removeAttribute("data-cart-invalid");
        input.removeAttribute("aria-invalid");
        input.removeAttribute("aria-describedby");
      }
    }

    function noteOf(row) {
      var note = row.querySelector("[data-line-note]");
      if (!note) {
        note = el("p", "mt-1 text-sm text-error");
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
      if (isNowOnly) return before;
      if (f.lineCost === null) return f.before === null ? "—" : before;
      return before + " → " + (f.after === null ? "—" : format(f.after, exponent, true));
    }

    function isMarked(broken, what) {
      return broken.some(function (r) { return r.marks.indexOf(what) >= 0; });
    }

    // isRepeat says an earlier row has the same item.
    function isRepeat(row) {
      var id = inputOf(row, "line_item[]");
      var isBefore = true;
      var found = false;
      lines().forEach(function (other) {
        var item = inputOf(other, "line_item[]");
        if (other === row) isBefore = false;
        else if (isBefore && id && item && item.value === id.value) found = true;
      });
      return found;
    }

    // expectedOf is the text of a stocktake row's expected number, as it will
    // be sent.
    function expectedOf(row) {
      var input = inputOf(row, "line_expected[]");
      return input ? input.value : "";
    }

    // renderCount works out a stocktake row's change from its count and what
    // it expected, and shows its cost box only where units were found: the
    // box is then hidden and emptied, so no cost is sent, and its text is kept
    // to put back when units are found again. A row the server
    // drew refused keeps its boxes as drawn until it is edited.
    function renderCount(row, counted, money) {
      var expected = readCount(expectedOf(row));
      var count = readCount(counted.value);
      var change = expected.state === "ok" && count.state === "ok" ? count.value - expected.value : null;
      var cell = row.querySelector("[data-line-change]");
      if (cell) cell.textContent = change === null ? "—" : change > 0n ? "+" + change.toString() : change.toString();
      var box = row.querySelector("[data-cost-box]");
      if (!box || (!edited.has(row) && row.querySelector("[data-line-reason]"))) return;
      var isShown = change !== null && change > 0n;
      box.hidden = !isShown;
      box.closest("td").classList.toggle("max-md:hidden", !isShown);
      if (money && !money.readOnly) {
        var costs = keepCost(isShown, money.value, keptCosts.get(row) || "");
        money.value = costs.value;
        keptCosts.set(row, costs.kept);
      }
      var hint = box.querySelector("[data-cost-hint]");
      if (hint) hint.hidden = expected.state !== "ok" || expected.value === 0n;
    }

    // lineOf reads a row into what the line rules check.
    function lineOf(row) {
      var item = inputOf(row, "line_item[]");
      var quantity = inputOf(row, quantityName);
      var money = inputOf(row, moneyName);
      return {
        item: item ? item.value : "", quantity: quantity ? quantity.value : "", money: money ? money.value : "",
        expected: expectedOf(row),
        stockQuantity: stockOf(row, "data-stock-quantity"), stockValue: stockOf(row, "data-stock-value"),
        unit: row.getAttribute("data-unit") || "", exponent: exponent, code: currencyCode,
        isUpTo: isUpTo, isArchived: row.hasAttribute("data-archived"),
        isQuantityTouched: touched.has(quantity), isMoneyTouched: touched.has(money), isRepeat: isRepeat(row),
      };
    }

    // renderRow works out a row's amount (and a purchase's average cost) from
    // its inputs. Once the row is edited it also marks the inputs that are
    // refused, with why.
    function renderRow(row) {
      var quantity = inputOf(row, quantityName);
      var money = inputOf(row, moneyName);
      if (!quantity || (!money && !isWaste)) return;
      var f = null;
      var amount = null;
      if (isWaste || isStocktake) {
        // No figures: the rules below are all a waste line has, and a stocktake
        // line has them and its change.
        if (isStocktake) renderCount(row, quantity, money);
      } else if (isSale) {
        f = saleFigures(quantity.value, money.value, stockOf(row, "data-stock-quantity"), row.getAttribute("data-unit") || "", exponent, currencyCode, {
          isUpTo: isUpTo, isArchived: row.hasAttribute("data-archived"),
        });
        amount = f.amount;
      } else {
        f = figures(quantity.value, money.value, stockOf(row, "data-stock-quantity"), stockOf(row, "data-stock-value"), exponent, currencyCode);
        amount = f.lineCost;
      }
      var lineCell = row.querySelector(amountSelector);
      var averageCell = row.querySelector("[data-line-average]");
      if (lineCell) {
        if (amount === null) lineCell.textContent = "—";
        else setMoney(lineCell, amount);
      }
      if (averageCell && f) {
        averageCell.textContent = averageText(f);
        if (amount === null) averageCell.removeAttribute("title");
        else averageCell.setAttribute("title", isNowOnly ? "Average cost on hand now" : "Average cost on hand now, then after this line");
      }
      if (!edited.has(row)) return;

      // Each broken rule says what it marks: a purchase's stock reason is
      // about the whole line, a sale's about the quantity alone.
      var broken = checkLine(mode, lineOf(row));
      var note = noteOf(row);
      note.textContent = broken.map(function (r) { return r.reason; }).join(" ");
      note.hidden = broken.length === 0;
      var stock = row.querySelector("[data-line-stock]");
      if (stock) stock.hidden = saysLimit(broken, isUpTo);
      mark(quantity, note.id, isMarked(broken, "quantity"));
      if (money) mark(money, note.id, isMarked(broken, "money"));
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
      row.querySelectorAll(".input-error").forEach(function (box) {
        box.classList.remove("input-error");
      });
      row.querySelectorAll("input[aria-invalid]").forEach(function (input) {
        input.removeAttribute("aria-invalid");
        input.removeAttribute("aria-describedby");
      });
    }

    function renderTotal() {
      var rows = lines();
      var total = 0n;
      var hasAny = false;
      rows.forEach(function (row) {
        var quantity = inputOf(row, quantityName);
        if (isWaste || isStocktake) return;
        var money = inputOf(row, moneyName);
        if (!quantity || !money) return;
        var amount = isSale
          ? saleFigures(quantity.value, money.value, 0n, "", exponent, currencyCode).amount
          : figures(quantity.value, money.value, 0n, 0n, exponent, currencyCode).lineCost;
        if (amount !== null) {
          total += amount;
          hasAny = true;
        }
      });
      if (totalCell && hasAny) setMoney(totalCell, total);
      else if (totalCell) totalCell.textContent = "—";
      countCell.textContent = rows.length === 1 ? "1 line" : rows.length + " lines";
      emptyRow.hidden = rows.length > 0;
      if (tableBox) tableBox.hidden = rows.length === 0;
    }

    // fillRow writes an item into a row cloned from the template, as the
    // server writes a known item into the rows it draws.
    function fillRow(row, item) {
      row.setAttribute("data-item-id", String(item.id));
      row.setAttribute("data-sku", item.sku);
      row.setAttribute("data-stock-quantity", String(item.quantity));
      if (!isStocktake) row.setAttribute("data-stock-value", String(item.value));
      if (isStocktake) {
        // What the books hold now is what the count is made against; it is
        // shown and sent, never typed.
        inputOf(row, "line_expected[]").value = String(item.quantity);
        var shownExpected = row.querySelector("[data-line-expected]");
        shownExpected.textContent = String(item.quantity);
        if (item.unit) {
          shownExpected.append(" ");
          shownExpected.appendChild(bdi(item.unit));
        }
      }
      if (isSale || isWaste || isStocktake) {
        row.setAttribute("data-unit", item.unit);
        var stock = row.querySelector("[data-line-stock]");
        if (stock) {
          stock.textContent = "Most you can " + (isWaste ? "waste" : "sell") + ": " + item.quantity;
          if (item.unit) {
            stock.append(" ");
            stock.appendChild(bdi(item.unit));
          }
        }
      }
      inputOf(row, "line_item[]").value = String(item.id);
      inputOf(row, quantityName).value = isStocktake ? "" : "1";
      if (!isWaste) inputOf(row, moneyName).value = isSale && item.price !== null ? format(BigInt(item.price), exponent, false) : "";
      var sku = row.querySelector("[data-line-sku]");
      var name = row.querySelector("[data-line-name]");
      sku.textContent = "";
      sku.appendChild(bdi(item.sku));
      name.textContent = "";
      name.appendChild(bdi(item.name));
      if (item.unit) {
        var slot = row.querySelector("[data-line-unit]");
        slot.textContent = "";
        slot.appendChild(bdi(item.unit));
      }
      // The boxes and the remove button name the item for a screen reader.
      var labelled = [[quantityName, isStocktake ? "Counted" : "Quantity"]];
      if (!isWaste) labelled.push([moneyName, isSale ? "Unit price" : "Unit cost"]);
      labelled.forEach(function (pair) {
        inputOf(row, pair[0]).setAttribute("aria-label", pair[1] + ": " + item.name);
      });
      row.querySelector("[data-remove-line]").setAttribute("aria-label", "Remove line: " + item.name);
    }

    // addItem puts one more of an item in the cart: a new line, or one more
    // on its line, since an item is on one line only. error says why not.
    function addItem(item) {
      clearError();
      var row = findRow(item.id);
      if (row && isStocktake) return { row: row, isNew: false }; // a count is not added to
      if (row) {
        var now = parseQuantity(inputOf(row, quantityName).value);
        var next = now.state === "ok" ? now.value + 1n : 1n;
        if (next > MAX_QUANTITY) return { error: "A line takes at most " + MAX_QUANTITY.toString() + " units." };
        inputOf(row, quantityName).value = next.toString();
        touch(row);
        renderRow(row);
        renderTotal();
        return { row: row, isNew: false };
      }
      if (lines().length >= MAX_LINES) return { error: "A " + mode + " has at most " + MAX_LINES + " lines." };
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
      if (!row || !e.target.matches(editable)) return;
      touched.add(e.target);
      if (e.target.getAttribute("name") === moneyName) keptCosts.delete(row); // what is typed in the box wins
      touch(row);
      renderRow(row);
      renderTotal();
    });

    // Leaving a field counts as touching it, but is no edit: a refused row
    // keeps the server's reason until it is edited.
    body.addEventListener("focusout", function (e) {
      var row = e.target.closest && e.target.closest("[data-cart-line]");
      if (!row || !e.target.matches(editable)) return;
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
      if (item.isArchived) return;
      closeResults();
      search.value = "";
      var added = addItem(item);
      if (added.error) {
        showError(added.error);
        search.focus();
      } else if (added.isNew) {
        var quantity = inputOf(added.row, quantityName);
        quantity.focus();
        quantity.select();
      } else if (isStocktake) {
        var counted = inputOf(added.row, quantityName);
        counted.focus();
        counted.select();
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
        if (item.isArchived) {
          a.setAttribute("aria-disabled", "true");
          a.setAttribute("data-archived", "");
        }
        var left = el("span", "min-w-0 whitespace-normal break-words wrap-anywhere");
        left.appendChild(el("span", "font-mono font-semibold mr-2 min-w-0 wrap-anywhere", item.sku));
        left.appendChild(bdi(item.name));
        a.appendChild(left);
        var stock = el("span", "badge badge-ghost badge-sm shrink-0", item.quantity + " ");
        if (item.unit) {
          stock.appendChild(bdi(item.unit));
          stock.append(" ");
        }
        stock.append("on hand" + (findRow(item.id) ? ", in cart" : ""));
        a.appendChild(stock);
        if (item.isArchived) a.appendChild(el("span", "badge badge-ghost badge-sm shrink-0", "Archived"));
        a.addEventListener("mousedown", function (e) {
          e.preventDefault(); // keep the focus in the search box
          choose(item); // an archived item is refused there
        });
        a.addEventListener("mousemove", function () {
          if (!item.isArchived) setActive(i);
        });
        li.appendChild(a);
        results.appendChild(li);
      });
      results.hidden = false;
      search.setAttribute("aria-expanded", "true");
      var first = firstActive(items.length, text, wantsFirst);
      if (first >= 0 && items[first].isArchived) first = nextSelectable(items, first - 1, 1);
      setActive(first);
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
          if (pick && pick.isArchived) showError(ARCHIVED_MESSAGE);
          else if (pick) choose(pick);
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
          if (pick && pick.isArchived) showError(ARCHIVED_MESSAGE);
          else if (pick) choose(pick);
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
          var next = nextSelectable(shown, active, step);
          if (next >= 0) setActive(next, true);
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
        if (item.isArchived) {
          say("“" + item.name + "” is archived and can't be added.", "error");
          return;
        }
        var added = addItem(item);
        if (added.error) say(added.error, "error");
        else say("Added " + item.name, "success");
      }).catch(function (err) {
        if (!isScanning(session)) return;
        if (err.kind === "nosku") {
          say("No item has SKU “" + shownCode + "”.", "error");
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

    // ---- Sending ----

    function headerInput(name) {
      return form.querySelector('[name="' + name + '"]');
    }

    // markHeader says why a header field is refused, or takes the refusal off,
    // also one the server drew.
    function markHeader(name, reasons) {
      var input = headerInput(name);
      if (!input) return;
      var id = name + "-error";
      var note = document.getElementById(id);
      if (!note && reasons.length > 0) {
        note = el("p", "mt-1 text-sm text-error");
        note.id = id;
        input.closest("fieldset").appendChild(note);
      }
      if (note) {
        note.textContent = reasons.join(" ");
        note.hidden = reasons.length === 0;
      }
      mark(input, id, reasons.length > 0, true);
    }

    function readForm() {
      var fields = {};
      headerFields(mode).forEach(function (name) {
        var input = headerInput(name);
        fields[name] = input ? input.value : "";
      });
      var rows = [];
      lines().forEach(function (row) {
        rows.push(lineOf(row));
      });
      return { fields: fields, lines: rows, exponent: exponent, code: currencyCode };
    }

    function sayOf(broken) {
      return broken.map(function (r) { return r.reason; });
    }

    // A field refused in the header is judged again as it is edited.
    form.addEventListener("input", function (e) {
      var input = e.target;
      var name = input.getAttribute && input.getAttribute("name");
      if (!name || !input.hasAttribute("data-cart-invalid") || headerFields(mode).indexOf(name) < 0) return;
      markHeader(name, sayOf(checkHeader(mode, name, input.value)));
    });

    // Every rule is run over the whole form when it is sent, by Enter or the
    // button alike. A form that breaks one is not sent: every line and field
    // that breaks one says why, and the first of them has the focus. The
    // server checks all of it again.
    var isSending = false;
    form.addEventListener("submit", function (e) {
      if (isSending) {
        e.preventDefault(); // a second click while the first is on its way
        return;
      }
      var verdict = checkForm(mode, readForm());
      lines().forEach(function (row) {
        [inputOf(row, quantityName), inputOf(row, moneyName)].forEach(function (input) {
          if (input) touched.add(input);
        });
        touch(row);
        renderRow(row);
      });
      headerFields(mode).forEach(function (name) {
        markHeader(name, sayOf(verdict.header.filter(function (r) { return r.field === name; })));
      });
      var said = sayOf(verdict.cart);
      if (verdict.isStale) said.push(STOCK_MAY_BE_STALE);
      if (said.length > 0) showError(said.join(" "));
      else clearError();
      if (verdict.isOk) {
        isSending = true;
        return;
      }
      e.preventDefault();
      var first = verdict.cart.length > 0 ? search : form.querySelector("[data-cart-invalid]");
      if (first) first.focus();
    });

    // Back and forward can bring the page back from the browser's cache after
    // a send; it can then be sent again.
    window.addEventListener("pageshow", function (e) {
      if (e.persisted) isSending = false;
    });

    // ---- Rows the server drew ----

    lines().forEach(renderRow);
    renderTotal();
  }

  function startAll() {
    document.querySelectorAll("form[data-purchase-form], form[data-sale-form], form[data-waste-form], form[data-stocktake-form]").forEach(start);
  }

  startAll();
  // htmx puts back a page from its history as markup, without its handlers.
  document.addEventListener("htmx:historyRestore", startAll);
})();
