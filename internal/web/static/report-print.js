// Shows the Print button, which is hidden until now: without this script the
// browser's own print command prints the page all the same.
(function () {
  var button = document.getElementById("report-print");
  if (button) {
    button.hidden = false;
    button.addEventListener("click", function () {
      window.print();
    });
  }
})();
