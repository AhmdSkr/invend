// Draws the item page's charts ([data-charts]), with Chart.js, from the rows
// of the figure tables under them: stock quantity, stock value, and price and
// cost per unit. Each row carries its moment and its numbers in data-
// attributes, and the words shown for a point are the row's own cells, so a
// chart never says what the table doesn't. A point's money is formatted by the
// server alone; only the axis ticks are written here, the server's way. The
// page's frame for the charts is hidden, and the tables open, until the charts
// are drawn: then the tables are folded.
//
// Run by node it only exports the figures' arithmetic (see below), so a test
// can check it.
(function () {
  "use strict";

  // The round numbers around lo and hi, about count steps apart, none of the
  // steps finer than finest. The first is at or below lo and the last at or
  // above hi.
  function niceTicks(lo, hi, count, finest) {
    if (hi <= lo) hi = lo + (finest || 1);
    var raw = Math.max((hi - lo) / count, finest || 0);
    var power = Math.pow(10, Math.floor(Math.log10(raw)));
    var step = [1, 2, 2.5, 5, 10, 20].map(function (m) { return m * power; }).filter(function (s) {
      var units = finest ? s / finest : 1;
      return s >= raw * (1 - 1e-9) && Math.abs(units - Math.round(units)) < 1e-6;
    })[0];
    var ticks = [];
    var last = Math.ceil(hi / step - 1e-9);
    for (var i = Math.floor(lo / step + 1e-9); i <= last; i++) ticks.push(+(i * step).toFixed(10));
    return ticks;
  }

  // The values an axis spans, nulls left out. A chart of amounts holds zero.
  // One that needn't, and has a single level, is given room around it, without
  // going below zero for it.
  function extent(values, withZero) {
    var known = values.filter(function (v) { return v !== null; });
    if (withZero) known.push(0);
    var lo = Math.min.apply(null, known);
    var hi = Math.max.apply(null, known);
    if (lo === hi && !withZero) {
      var room = Math.abs(lo) * 0.1 || 1;
      lo = lo >= 0 ? Math.max(0, lo - room) : lo - room;
      hi += room;
    }
    return [lo, hi];
  }

  // The index of the time nearest t, or -1 when there is none. The times are
  // oldest first; of two as near, the earlier.
  function nearest(times, t) {
    var best = -1;
    for (var i = 0; i < times.length; i++) {
      if (best < 0 || Math.abs(times[i] - t) < Math.abs(times[best] - t)) best = i;
    }
    return best;
  }

  // The points of a level that holds from each change to the next, and from the
  // last to end. A change after the first gives two points at its moment, the
  // level held until then and its own, so that change i is point 2i. A null is
  // no level: the line holds up to its moment and stops there.
  function levelPoints(times, values, end) {
    var points = [];
    times.forEach(function (t, i) {
      if (i > 0) points.push({ x: t, y: values[i - 1] });
      points.push({ x: t, y: values[i] });
    });
    if (times.length) points.push({ x: end, y: values[values.length - 1] });
    return points;
  }

  // Whether count points across width pixels stand too close together for a
  // full mark each: under 10 pixels apart.
  function isCrowded(width, count) {
    return count > 1 && width / (count - 1) < 10;
  }

  // What an axis's date says, for dates span milliseconds apart in all: the
  // day and the time within two days, the day within 400, the month beyond.
  // Ends in different years always have their year, and no time.
  function dateParts(span, isOneYear) {
    var parts = span < 400 * 864e5 ? { day: "numeric", month: "short" } : { month: "short", year: "numeric" };
    if (!isOneYear) parts.year = "numeric";
    else if (span < 2 * 864e5) parts = { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit", hourCycle: "h23" };
    return parts;
  }

  // An axis's number as the server writes the figures, in any locale: a point
  // before the decimals, and money's whole part grouped in threes by commas. A
  // quantity is not grouped.
  function tickText(v, decimals, isGrouped) {
    var parts = v.toFixed(decimals).split(".");
    if (isGrouped) parts[0] = parts[0].replace(/\B(?=(\d{3})+$)/g, ",");
    return parts.join(".");
  }

  if (typeof module === "object" && module.exports) {
    module.exports = { niceTicks: niceTicks, extent: extent, nearest: nearest, levelPoints: levelPoints, isCrowded: isCrowded, dateParts: dateParts, tickText: tickText };
    return;
  }

  // The theme's colours, as CSS says them.
  var COLOURS = {
    quantity: "var(--color-primary)",
    value: "var(--color-primary)",
    sale: "var(--color-success)",
    purchase: "var(--color-info)",
    average: "var(--color-base-content)",
  };
  var TEXT = "var(--color-base-content)";
  var GRID = "var(--color-base-300)";
  var MUTED = "color-mix(in oklab, var(--color-base-content) 70%, transparent)";
  var SURFACE = "var(--color-base-100)";
  // How a series is drawn: a level as a line, the others as marks. The line is
  // in steps, each level holding until the next change; grouped by a period it
  // runs straight between a mark at each period's end.
  var SHAPES = { quantity: "step", value: "step", average: "step", sale: "circle", purchase: "square" };
  // The area under these lines is filled.
  var FILLED = { quantity: true, value: true };

  // A colour as the canvas takes it: CSS works out expression on el, as the
  // canvas knows no custom property.
  function colourOf(el, expression) {
    el.style.color = expression;
    var colour = getComputedStyle(el).color;
    el.style.color = "";
    return colour;
  }

  // The rows of the figure table name, oldest first: the tables are newest
  // first. A row's text is its cells', read when asked for, as local-time.js
  // rewrites the dates. A period's row is placed at its end, data-until.
  function rowsOf(section, name, keys) {
    var rows = [];
    section.querySelectorAll("table[data-figures=" + name + "] tr[data-at]").forEach(function (tr) {
      var start = Date.parse(tr.getAttribute("data-at"));
      var until = tr.getAttribute("data-until");
      var row = {
        start: start, t: until === null ? start : Date.parse(until), isPeriod: until !== null,
        isUnfinished: tr.hasAttribute("data-unfinished"), values: {}, cells: {}, date: tr.cells[0],
      };
      keys.forEach(function (key, i) {
        var v = tr.getAttribute("data-" + key);
        row.values[key] = v === null ? null : Number(v);
        row.cells[key] = tr.cells[i + 1];
      });
      rows.unshift(row);
    });
    return rows;
  }

  function textOf(el) { return el.textContent.replace(/\s+/g, " ").trim(); }

  // A format of the axis's dates in the zone the figures are dated in, or in
  // the browser's own when it doesn't know that zone.
  function dateFormat(zone, options) {
    try {
      return new Intl.DateTimeFormat(undefined, Object.assign({ timeZone: zone }, options));
    } catch (e) {
      return new Intl.DateTimeFormat(undefined, options);
    }
  }

  // The points of row in every series shown, as Chart.js names them.
  function pointsAt(chart, row) {
    var points = [];
    chart.data.datasets.forEach(function (dataset, i) {
      if (row < 0 || !chart.isDatasetVisible(i)) return;
      var index = dataset.pointOf(row);
      points.push({ element: chart.getDatasetMeta(i).data[index], datasetIndex: i, index: index });
    });
    return points;
  }

  // Chart.js is told that a pointer means the row nearest it in time, in every
  // series, and that the tooltip stands beside that row's moment.
  function extendChartJS() {
    Chart.Interaction.modes.rows = function (chart, e) {
      return pointsAt(chart, nearest(chart.data.times, chart.scales.x.getValueForPixel(e.x)));
    };
    Chart.Tooltip.positioners.row = function (items) {
      if (!items.length) return false;
      var area = this.chart.chartArea;
      return { x: items[0].element.x, y: (area.top + area.bottom) / 2 };
    };
  }

  // One chart in box: its series' keys, drawn over the rows from from to to.
  // finest is the smallest step of its axis, and decimals and isMoney say how
  // its ticks are written. It answers the Chart, or null when there is none.
  function drawChart(box, spec) {
    var rows = spec.rows;
    var keys = spec.keys.filter(function (key) {
      return rows.some(function (r) { return r.values[key] !== null; });
    });
    box.hidden = keys.length === 0;
    if (!keys.length) return null;

    var plot = box.querySelector("[data-plot]");
    var when = box.querySelector("[data-when]");
    var what = box.querySelector("[data-what]");
    var times = rows.map(function (r) { return r.t; });
    var newest = rows[rows.length - 1];
    var shown = -1;

    // A series' name, from its latest figure or, with one series, from the
    // chart.
    function nameOf(key) {
      var entry = box.querySelector("[data-series=" + key + "]") || box;
      return entry.getAttribute("data-name");
    }

    // The latest figure of each series: the newest row's, but for a price or a
    // cost paid, which is the newest row's that has one.
    var said = keys.map(function (key) {
      var row = newest;
      if (SHAPES[key] !== "step") {
        for (var i = rows.length - 1; i >= 0; i--) {
          if (rows[i].values[key] !== null) {
            row = rows[i];
            break;
          }
        }
      }
      var text = textOf(row.cells[key]);
      box.querySelector("[data-latest=" + key + "]").textContent = text;
      return keys.length > 1 ? nameOf(key) + " " + text : text;
    });
    box.querySelectorAll("[data-series]").forEach(function (entry) {
      entry.hidden = keys.indexOf(entry.getAttribute("data-series")) < 0;
    });
    plot.setAttribute("aria-label", textOf(box.querySelector("h4")) + ", latest " + said.join(", "));

    var colours = {};
    keys.forEach(function (key) { colours[key] = colourOf(plot, COLOURS[key]); });
    var text = colourOf(plot, TEXT);
    var grid = colourOf(plot, GRID);
    var muted = colourOf(plot, MUTED);
    var surface = colourOf(plot, SURFACE);

    // A series as Chart.js draws it. A point's mark is hollow while its period
    // is unfinished. Where the points crowd, a line drops the other marks, so
    // that it can be seen, and a price's or cost's become small and plain. A
    // level has no marks, only the one pointed at, and more points than rows:
    // pointOf and rowOf go between the two.
    function datasetOf(key) {
      var colour = colours[key];
      var isLine = SHAPES[key] === "step";
      var isLevel = isLine && !newest.isPeriod;
      var radius = isLine ? 3 : SHAPES[key] === "square" ? 5 : 4;
      var crowdedRadius = isLine ? 0 : SHAPES[key] === "square" ? 3 : 2.5;
      var values = rows.map(function (r) { return r.values[key]; });
      var rowOf = function (i) { return !isLevel ? i : i % 2 ? -1 : i / 2; };
      var isHollow = function (context) {
        var row = rows[rowOf(context.dataIndex)];
        return !!row && row.isUnfinished;
      };
      // Asked again whenever the chart is resized.
      var isTight = function (context) {
        var area = context.chart.chartArea;
        return !!area && !isHollow(context) && isCrowded(area.width, rows.length);
      };
      var inside = function (context) { return isHollow(context) || isLevel ? surface : colour; };
      return {
        key: key,
        label: nameOf(key),
        colour: colour,
        rowOf: rowOf,
        pointOf: function (row) { return isLevel ? 2 * row : row; },
        data: isLevel ? levelPoints(times, values, spec.to) : values.map(function (v, i) { return { x: times[i], y: v }; }),
        showLine: isLine,
        stepped: isLevel ? "before" : false,
        borderColor: colour,
        borderWidth: 2,
        borderJoinStyle: "round",
        fill: FILLED[key] ? "origin" : false,
        backgroundColor: colourOf(plot, "color-mix(in oklab, " + COLOURS[key] + " 15%, transparent)"),
        // Lines first, so that the marks lie over them.
        order: isLine ? 1 : 0,
        // A mark at either end of the plot is drawn whole.
        clip: 10,
        pointStyle: SHAPES[key] === "square" ? "rect" : "circle",
        pointRadius: isLevel ? 0 : function (context) { return isTight(context) ? crowdedRadius : radius; },
        pointBackgroundColor: inside,
        pointBorderColor: function (context) { return isHollow(context) || isLevel ? colour : surface; },
        pointBorderWidth: function (context) { return isHollow(context) ? 2 : !isLine && isTight(context) ? 0 : 1.5; },
        pointHoverRadius: function (context) { return rowOf(context.dataIndex) < 0 ? 0 : isLevel ? 4 : radius + 2; },
        pointHoverBackgroundColor: function (context) { return isLine || isHollow(context) ? surface : colour; },
        pointHoverBorderColor: function (context) { return isLine || isHollow(context) ? colour : text; },
        pointHoverBorderWidth: function (context) { return isHollow(context) ? 3.5 : isLine ? 2.5 : 1.5; },
      };
    }

    // The row that Chart.js's active points are of, or -1.
    function rowAt(chart, points) {
      return points.length ? chart.data.datasets[points[0].datasetIndex].rowOf(points[0].index) : -1;
    }

    // Puts in words, for a screen reader, what the tooltip says of row i.
    function announce(chart, i) {
      if (i === shown) return;
      shown = i;
      var row = rows[i];
      when.textContent = row ? textOf(row.date) : "";
      what.textContent = !row ? "" : keys.filter(function (key, k) { return chart.isDatasetVisible(k); })
        .map(function (key) { return nameOf(key) + " " + textOf(row.cells[key]); }).join(" · ");
    }

    // Reads out row i as a pointer on it would, or nothing when i is -1.
    function show(chart, i) {
      var points = pointsAt(chart, i);
      chart.setActiveElements(points);
      chart.tooltip.setActiveElements(points, { x: 0, y: 0 });
      chart.render();
      announce(chart, i);
    }

    var date = (function () {
      var year = dateFormat(spec.zone, { year: "numeric" });
      return dateFormat(spec.zone, dateParts(spec.to - spec.from, year.format(spec.from) === year.format(spec.to)));
    })();
    var yTicks = [];

    // A vertical line at the row pointed at, and its words kept in step.
    var guide = {
      id: "guide",
      beforeDatasetsDraw: function (chart) {
        var points = chart.tooltip.getActiveElements();
        if (!points.length) return;
        var x = points[0].element.x;
        var ctx = chart.ctx;
        ctx.save();
        ctx.strokeStyle = muted;
        ctx.lineWidth = 1;
        ctx.beginPath();
        ctx.moveTo(x, chart.chartArea.top);
        ctx.lineTo(x, chart.chartArea.bottom);
        ctx.stroke();
        ctx.restore();
      },
      afterEvent: function (chart) { announce(chart, rowAt(chart, chart.tooltip.getActiveElements())); },
    };

    var canvas = document.createElement("canvas");
    canvas.setAttribute("aria-hidden", "true");
    plot.appendChild(canvas);
    var chart = new Chart(canvas, {
      type: "line",
      data: { datasets: keys.map(datasetOf), times: times },
      plugins: [guide],
      options: {
        parsing: false,
        responsive: true,
        maintainAspectRatio: false,
        animation: spec.animation,
        color: text,
        layout: { padding: { right: 8 } },
        interaction: { mode: "rows", intersect: false },
        scales: {
          x: {
            type: "linear",
            min: spec.from,
            max: spec.to,
            border: { display: false },
            grid: { display: false },
            // The dates are evenly spaced from end to end, two or three.
            afterBuildTicks: function (scale) {
              var steps = scale.chart.width < 360 ? 1 : 2;
              scale.ticks = [];
              for (var i = 0; i <= steps; i++) scale.ticks.push({ value: spec.from + ((spec.to - spec.from) * i) / steps });
            },
            ticks: {
              color: muted, font: { size: 11 }, align: "inner", autoSkip: false, maxRotation: 0,
              callback: function (t) { return date.format(t); },
            },
          },
          y: {
            type: "linear",
            border: { display: false },
            // Zero stands out from the other grid lines.
            grid: { color: function (context) { return context.tick && context.tick.value === 0 ? muted : grid; } },
            // The axis spans the series shown, or all when none is.
            afterDataLimits: function (scale) {
              var values = [];
              var all = [];
              keys.forEach(function (key, i) {
                var own = rows.map(function (r) { return r.values[key]; });
                all = all.concat(own);
                if (scale.chart.isDatasetVisible(i)) values = values.concat(own);
              });
              var range = extent(values.length ? values : all, spec.withZero);
              yTicks = niceTicks(range[0], range[1], 4, spec.finest);
              scale.min = yTicks[0];
              scale.max = yTicks[yTicks.length - 1];
            },
            afterBuildTicks: function (scale) {
              scale.ticks = yTicks.map(function (v) { return { value: v }; });
            },
            ticks: {
              color: muted, font: { size: 11 },
              callback: function (v) { return tickText(v, spec.decimals, spec.isMoney); },
            },
          },
        },
        plugins: {
          legend: {
            display: !!spec.hasLegend,
            align: "start",
            labels: {
              usePointStyle: true,
              boxHeight: 8,
              // Each series' own shape, whatever its first point looks like.
              generateLabels: function (chart) {
                return Chart.defaults.plugins.legend.labels.generateLabels(chart).map(function (item) {
                  var dataset = chart.data.datasets[item.datasetIndex];
                  item.pointStyle = SHAPES[dataset.key] === "step" ? "line" : dataset.pointStyle;
                  item.fillStyle = item.strokeStyle = dataset.colour;
                  item.lineWidth = SHAPES[dataset.key] === "step" ? 2 : 0;
                  return item;
                });
              },
            },
            onHover: function (e) { e.native.target.style.cursor = "pointer"; },
            onLeave: function (e) { e.native.target.style.cursor = ""; },
            // A series shown or hidden leaves nothing pointed at.
            onClick: function (e, item, legend) {
              Chart.defaults.plugins.legend.onClick.call(this, e, item, legend);
              show(legend.chart, -1);
            },
          },
          tooltip: {
            position: "row",
            usePointStyle: true,
            boxWidth: 8,
            boxHeight: 8,
            boxPadding: 4,
            backgroundColor: surface,
            borderColor: grid,
            borderWidth: 1,
            titleColor: text,
            bodyColor: text,
            callbacks: {
              title: function (items) {
                return items.length ? textOf(rows[items[0].dataset.rowOf(items[0].dataIndex)].date) : "";
              },
              label: function (item) {
                var row = rows[item.dataset.rowOf(item.dataIndex)];
                return item.dataset.label + " " + textOf(row.cells[item.dataset.key]);
              },
              labelColor: function (item) {
                return { borderColor: item.dataset.colour, backgroundColor: item.dataset.colour };
              },
              labelPointStyle: function (item) {
                return { pointStyle: SHAPES[item.dataset.key] === "step" ? "line" : item.dataset.pointStyle, rotation: 0 };
              },
            },
          },
        },
      },
    });

    plot.addEventListener("focus", function () {
      if (shown < 0) show(chart, rows.length - 1);
    });
    plot.addEventListener("blur", function () { show(chart, -1); });
    plot.addEventListener("keydown", function (e) {
      var step = e.key === "ArrowLeft" ? -1 : e.key === "ArrowRight" ? 1 : 0;
      if (!step) return;
      e.preventDefault();
      show(chart, shown < 0 ? rows.length - 1 : Math.max(0, Math.min(rows.length - 1, shown + step)));
    });
    // Escape puts the tooltip away, as does Tab, which moves on: also from a
    // chart that a pointer read without its having focus.
    document.addEventListener("keydown", function (e) {
      if ((e.key === "Escape" || e.key === "Tab") && shown >= 0) show(chart, -1);
    });
    return chart;
  }

  document.addEventListener("DOMContentLoaded", function () {
    var frame = document.querySelector("[data-charts]");
    // Without Chart.js the tables stand, as without any script.
    if (!frame || !window.Chart) return;
    var section = frame.closest("[data-time-zone]");
    var stock = rowsOf(section, "stock", ["quantity", "value"]);
    var prices = rowsOf(section, "prices", ["sale", "purchase", "average"]);
    // The charts share one time axis, from the oldest figure to the range's end.
    var all = stock.concat(prices);
    if (!all.length) return;
    var from = Math.min.apply(null, all.map(function (r) { return r.start; }));
    var to = Math.max.apply(null, all.map(function (r) { return r.t; }).concat(Date.parse(frame.getAttribute("data-end"))));
    var decimals = Number(frame.getAttribute("data-decimals"));
    var money = Math.pow(10, -decimals);
    // A short movement, but none for a reader who asks for less.
    function animation() {
      return matchMedia("(prefers-reduced-motion: reduce)").matches ? false : { duration: 250 };
    }

    frame.hidden = false;
    Chart.defaults.font.family = getComputedStyle(frame).fontFamily;
    extendChartJS();
    var charts = [
      { name: "quantity", keys: ["quantity"], rows: stock, withZero: true, finest: 1, decimals: 0, isMoney: false },
      { name: "value", keys: ["value"], rows: stock, withZero: true, finest: money, decimals: decimals, isMoney: true },
      { name: "price", keys: ["sale", "purchase", "average"], rows: prices, withZero: false, finest: money, decimals: decimals, isMoney: true, hasLegend: true },
    ].map(function (spec) {
      spec.from = from;
      spec.to = to;
      spec.zone = section.getAttribute("data-time-zone");
      spec.animation = animation();
      return drawChart(frame.querySelector("[data-chart=" + spec.name + "]"), spec);
    }).filter(Boolean);

    var tables = section.querySelector("[data-figure-tables]");
    var summary = tables.querySelector("summary");
    summary.hidden = false;
    // A reader who opened the tables keeps them open for the tab, as choosing
    // a range, a grouping or a view loads the page again. Where the browser
    // refuses its storage, they fold each time.
    var OPEN = "figures-open";
    var isKept = false;
    try { isKept = sessionStorage.getItem(OPEN) === "yes"; } catch (e) {}
    tables.open = isKept;
    // The click comes before the tables open or close.
    summary.addEventListener("click", function () {
      try { sessionStorage.setItem(OPEN, tables.open ? "no" : "yes"); } catch (e) {}
    });
    // Folded tables would be left off paper, so they print open. A chart is
    // printed as it ends up, not part way through a movement.
    var wasOpen = false;
    addEventListener("beforeprint", function () {
      wasOpen = tables.open;
      tables.open = true;
      charts.forEach(function (chart) {
        chart.options.animation = false;
        chart.stop();
        chart.update("none");
      });
    });
    addEventListener("afterprint", function () {
      tables.open = wasOpen;
      charts.forEach(function (chart) { chart.options.animation = animation(); });
    });
  });
})();
