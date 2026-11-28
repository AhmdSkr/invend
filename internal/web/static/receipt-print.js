// Shows the receipt's Print button, which is hidden until now: without this
// script there is nothing for it to do, and the browser's own menu prints
// the page all the same.
(function () {
  var button = document.getElementById("receipt-print");
  if (!button) return;
  button.hidden = false;
  button.addEventListener("click", function () {
    window.print();
  });
})();
