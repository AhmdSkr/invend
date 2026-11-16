// Keeps an image under the size the server takes, for any
// <input type="file" data-max-bytes="N">, the moment it is chosen rather than
// after the whole file is uploaded. A phone photo is several MB, so one over the
// limit is redrawn at most MAX_EDGE px on its long edge and re-encoded as JPEG,
// and the input is given that instead. If it is still too large, or the browser
// cannot read it, the choice is cleared, so the form can't send it, and the
// warning goes in the form's [data-file-error] element. The server checks
// again; without this script it is the only check.
(function () {
  "use strict";

  var MAX_EDGE = 1200;
  var QUALITY = 0.8;

  document.addEventListener("change", function (e) {
    var input = e.target;
    if (!input.matches || !input.matches("input[type=file][data-max-bytes]")) return;
    var out = input.form && input.form.querySelector("[data-file-error]");
    var file = input.files && input.files[0];
    var max = parseInt(input.getAttribute("data-max-bytes"), 10);

    function warn(problem) {
      if (problem) input.value = "";
      if (!out) return;
      out.textContent = problem;
      out.hidden = !problem;
    }

    if (!file || file.size <= max) return warn("");

    shrink(file).then(function (small) {
      if (input.files[0] !== file) return; // chosen again meanwhile
      if (!small || small.size > max) {
        return warn("That file is over " + Math.floor(max / 1024) + " KiB. Choose a smaller image.");
      }
      warn("");
      var chosen = new DataTransfer();
      chosen.items.add(small);
      input.files = chosen.files;
      // Assigning files fires nothing, and a preview was refused the larger
      // file, so tell the page the choice has changed. The smaller file is
      // within the limit, so this handler lets it through.
      input.dispatchEvent(new Event("change", { bubbles: true }));
    });
  });

  // Resolves to the file as a smaller JPEG, or to null if the browser can't
  // read it or the result isn't smaller.
  function shrink(file) {
    if (!window.createImageBitmap) return Promise.resolve(null);
    return createImageBitmap(file, { imageOrientation: "from-image" })
      .then(function (bitmap) {
        var scale = Math.min(1, MAX_EDGE / Math.max(bitmap.width, bitmap.height));
        var canvas = document.createElement("canvas");
        canvas.width = Math.round(bitmap.width * scale);
        canvas.height = Math.round(bitmap.height * scale);
        var ctx = canvas.getContext("2d");
        ctx.fillStyle = "#fff"; // JPEG has no transparency
        ctx.fillRect(0, 0, canvas.width, canvas.height);
        ctx.drawImage(bitmap, 0, 0, canvas.width, canvas.height);
        bitmap.close();
        return new Promise(function (resolve) {
          canvas.toBlob(resolve, "image/jpeg", QUALITY);
        });
      })
      .then(function (blob) {
        if (!blob || blob.size >= file.size) return null;
        var name = file.name.replace(/\.[^.]+$/, "") + ".jpg";
        return new File([blob], name, { type: "image/jpeg" });
      })
      .catch(function () {
        return null;
      });
  }
})();
