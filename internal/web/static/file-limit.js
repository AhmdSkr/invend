// Warns the moment a file is chosen that it is larger than the server takes,
// for any <input type="file" data-max-bytes="N">, rather than after the whole
// file is uploaded. The choice is cleared, so the form can't send it, and the
// warning goes in the form's [data-file-error] element. The server checks
// again; without this script it is the only check.
(function () {
  document.addEventListener("change", function (e) {
    var input = e.target;
    if (!input.matches || !input.matches("input[type=file][data-max-bytes]")) return;
    var out = input.form && input.form.querySelector("[data-file-error]");
    var file = input.files && input.files[0];
    var max = parseInt(input.getAttribute("data-max-bytes"), 10);
    var problem = "";
    if (file && file.size > max) {
      problem = "That file is over " + Math.floor(max / 1024) + " KiB. Choose a smaller image.";
      input.value = "";
    }
    if (out) {
      out.textContent = problem;
      out.hidden = !problem;
    }
  });
})();
