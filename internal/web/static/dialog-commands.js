// Stands in for invoker commands where the browser lacks them: a button with
// command="show-modal" or command="close" opens or closes the <dialog> its
// commandfor names. The click is caught on the document, so buttons in a
// table htmx swaps in work too. Browsers with invoker commands skip it all.
(function () {
  if ("command" in HTMLButtonElement.prototype) return;
  document.addEventListener("click", function (e) {
    var button = e.target.closest && e.target.closest("button[command][commandfor]");
    if (!button) return;
    var dialog = document.getElementById(button.getAttribute("commandfor"));
    if (!dialog || typeof dialog.showModal !== "function") return;
    var command = button.getAttribute("command");
    if (command === "show-modal" && !dialog.open) dialog.showModal();
    else if (command === "close" && dialog.open) dialog.close();
  });
})();

// Closes a details.dropdown menu once one of its buttons is pressed, after the
// button's own command has run, and when the page is clicked outside it.
(function () {
  document.addEventListener("click", function (e) {
    var inside = e.target.closest && e.target.closest("details.dropdown");
    var pressed = inside && e.target.closest("button");
    document.querySelectorAll("details.dropdown[open]").forEach(function (menu) {
      if (menu === inside && !pressed) return;
      setTimeout(function () { menu.removeAttribute("open"); }, 0);
    });
  });
})();
