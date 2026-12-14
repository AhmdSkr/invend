// Shows the receipt's Print button, which is hidden until now, and makes the
// paper as tall as the receipt. Without this script the browser's own menu
// prints the page all the same, on the print files' fixed height.
(function () {
  var button = document.getElementById("receipt-print");
  if (button) {
    button.hidden = false;
    button.addEventListener("click", function () {
      window.print();
    });
  }

  // CSS can't say "as tall as the content", so the height is measured: just
  // before printing, the print rules are applied to the screen for a moment.
  window.addEventListener("beforeprint", function () {
    var receipt = document.querySelector("article.receipt");
    if (!receipt) return;
    var undo = [];
    var page = null;

    function swap(media) {
      var was = media.mediaText;
      if (!/\b(print|screen)\b/.test(was)) return;
      media.mediaText = /\bprint\b/.test(was) ? "all" : "not all";
      undo.push(function () {
        media.mediaText = was;
      });
    }
    function walk(sheet, rules) {
      Array.prototype.forEach.call(rules, function (rule) {
        if (rule.media) swap(rule.media);
        // The last @page rule is the one in force: its width is the paper's.
        if (rule instanceof CSSPageRule) {
          var size = /size:\s*(\d+mm)/.exec(rule.cssText);
          if (size) page = { sheet: sheet, width: size[1] };
        }
        if (rule.cssRules) walk(sheet, rule.cssRules);
      });
    }
    Array.prototype.forEach.call(document.styleSheets, function (sheet) {
      swap(sheet.media);
      walk(sheet, sheet.cssRules);
    });

    var bottom = receipt.getBoundingClientRect().bottom + window.scrollY;
    undo.reverse().forEach(function (restore) {
      restore();
    });
    if (!page) return;

    // A millimetre to spare, so rounding never starts a second page, and
    // never shorter than wide, which would turn the page to landscape.
    var height = Math.max(Math.ceil((bottom * 25.4) / 96) + 1, parseInt(page.width, 10) + 1);
    page.sheet.insertRule(
      "@page { size: " + page.width + " " + height + "mm; margin: 0; }",
      page.sheet.cssRules.length
    );
  });
})();
