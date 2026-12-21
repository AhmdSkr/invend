// The SKU box of the item form ([data-item-form]) gets two helpers, neither
// needed for the form to work: a button that fills in a random SKU, and a
// camera scanner that takes a barcode or QR code as the SKU. Both buttons
// start hidden and show only when this script runs, the scan button only
// where a camera can be asked for. The scanner is the one cart.js uses, with
// the same dialog (the "cart-scan" template).
(function () {
  "use strict";

  var form = document.querySelector("[data-item-form]");
  var sku = form && form.querySelector("#sku");
  if (!sku) return;

  function setSKU(value) {
    sku.value = value;
    sku.dispatchEvent(new Event("input", { bubbles: true }));
    sku.focus();
  }

  // ---- Random SKU ----

  // No 0, O, 1, I or L: a SKU is read aloud and typed as often as scanned.
  var alphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789";
  var generate = form.querySelector("[data-sku-generate]");
  if (generate && window.crypto && typeof crypto.getRandomValues === "function") {
    generate.hidden = false;
    generate.addEventListener("click", function () {
      var bytes = crypto.getRandomValues(new Uint8Array(8));
      var chars = Array.prototype.map.call(bytes, function (b) { return alphabet[b % alphabet.length]; });
      setSKU("SKU-" + chars.slice(0, 4).join("") + "-" + chars.slice(4).join(""));
    });
  }

  // ---- Scanning ----

  var scanFormats = ["qr_code", "code_128", "code_39", "ean_13", "ean_8", "upc_a", "upc_e"];
  var scanButton = form.querySelector("[data-sku-scan]");
  var dialog = document.getElementById("scan-dialog");
  var view = document.getElementById("scan-view");
  var video = null;
  var status = null;
  var stream = null;
  var scanTimer = null;
  var hintTimer = null;
  var scanSession = 0; // changes whenever the scan ends, so late answers are ignored
  var zxingLoading = null;

  // The button shows only where a camera can be asked for: a secure page, in
  // a browser with the camera API and modal dialogs.
  if (!scanButton || !view || !dialog || typeof dialog.showModal !== "function" || !window.isSecureContext ||
      !navigator.mediaDevices || typeof navigator.mediaDevices.getUserMedia !== "function") return;

  function say(text, kind) {
    if (!status) return;
    status.textContent = text;
    var cls = "text-sm mt-2 min-h-5";
    if (kind === "error") cls += " text-error";
    status.setAttribute("class", cls);
  }

  function stopScan() {
    scanSession++;
    clearTimeout(scanTimer);
    clearTimeout(hintTimer);
    if (stream) stream.getTracks().forEach(function (t) { t.stop(); });
    stream = null;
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

  // A code becomes the SKU and the dialog closes; one longer than a SKU may
  // be is refused here, where the scan can be tried again.
  function onCode(raw) {
    var code = raw.trim();
    if (!code) return;
    if (code.length > sku.maxLength) {
      say("That code is too long to be a SKU.", "error");
      return;
    }
    clearTimeout(hintTimer);
    dialog.close();
    setSKU(code);
  }

  function scanLoop(detector, session) {
    scanTimer = setTimeout(function () {
      if (!isScanning(session)) {
        stopScan();
        return;
      }
      detector.detect(video).then(function (codes) {
        if (codes.length && isScanning(session)) onCode(codes[0].rawValue || "");
      }).catch(function () {}).then(function () {
        if (isScanning(session)) scanLoop(detector, session);
        else stopScan();
      });
    }, 250);
  }

  function openScan() {
    view.textContent = "";
    video = document.createElement("video");
    video.className = "w-full rounded-box";
    video.setAttribute("playsinline", "");
    video.muted = true;
    status = document.createElement("p");
    status.className = "text-sm mt-2 min-h-5";
    status.setAttribute("role", "status");
    view.append(video, status);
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
          say("Point the camera at the product's barcode or QR code.");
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

  scanButton.hidden = false;
  scanButton.addEventListener("click", openScan);
  dialog.addEventListener("close", stopScan); // focus goes back to the Scan button
  window.addEventListener("pagehide", stopScan);
})();
