// Wires up the Copy button beside a new access key: it copies the key from
// its read-only field and says so for two seconds. Without this script the
// button does nothing and the key can still be selected by hand.
(function () {
  var input = document.getElementById("new-key");
  var button = document.querySelector("[data-copy]");
  if (!input || !button) return;
  input.addEventListener("focus", function () { input.select(); });
  button.addEventListener("click", function () {
    input.select();
    var done = function () {
      button.textContent = "Copied";
      setTimeout(function () { button.textContent = "Copy"; }, 2000);
    };
    if (navigator.clipboard && window.isSecureContext) {
      navigator.clipboard.writeText(input.value).then(done, function () {});
    } else if (document.execCommand("copy")) { // plain-HTTP fallback
      done();
    }
  });
})();
