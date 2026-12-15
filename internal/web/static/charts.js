// Draws a page's charts ([data-charts]), with Chart.js, from the rows of the
// figure tables under them: on an item's page stock quantity, stock value, and
// price and cost per unit, and on the home page each day's net sales and gross
// profit as bars of net sales with gross profit as a dashed line over them, and
// a dotted level for the days' average net sales. Each row carries its moment and its numbers in data-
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

  var hintCount = 0;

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

  // The ticks of an axis over lo to hi, and where the axis itself runs. Below
  // zero the axis goes down only as far as the values do, a little beyond them,
  // not to the next round step: a day a few cents under zero does not give the
  // axis a whole step of empty room. The ticks left out are those below it.
  function limits(lo, hi, count, finest) {
    var ticks = niceTicks(lo, hi, count, finest);
    var min = ticks[0];
    var max = ticks[ticks.length - 1];
    if (ticks.length > 1 && lo < 0) {
      var step = ticks[1] - ticks[0];
      min = Math.max(min, lo - step * 0.15);
      ticks = ticks.filter(function (v) { return v >= min - 1e-9; });
    }
    return { ticks: ticks, min: min, max: max };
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

  // An axis's number with only the decimals its step needs, in whole numbers
  // when the step is, and for a narrow axis with thousands and more as 12K.
  function axisText(v, step, decimals, isGrouped, isCompact) {
    var places = 0;
    while (places < decimals && Math.abs(step * Math.pow(10, places) - Math.round(step * Math.pow(10, places))) > 1e-6) places++;
    if (isCompact && Math.abs(v) >= 1000) {
      return new Intl.NumberFormat("en", { notation: "compact", maximumFractionDigits: 1 }).format(v);
    }
    return tickText(v, places, isGrouped);
  }

  if (typeof module === "object" && module.exports) {
    module.exports = { niceTicks: niceTicks, limits: limits, axisText: axisText, extent: extent, nearest: nearest, levelPoints: levelPoints, isCrowded: isCrowded, dateParts: dateParts, tickText: tickText };
    return;
  }

  // The theme's colours, as CSS says them.
  var COLOURS = {
    quantity: "var(--color-primary)",
    value: "var(--color-primary)",
    sale: "var(--color-success)",
    purchase: "var(--color-info)",
    average: "var(--color-base-content)",
    net: "var(--color-info)",
    gross: "var(--color-success)",
  };
  var TEXT = "var(--color-base-content)";
  var GRID = "var(--color-base-300)";
  var MUTED = "color-mix(in oklab, var(--color-base-content) 70%, transparent)";
  // Words on the axes: darker than the guides, to read on a phone.
  var TICKS = "color-mix(in oklab, var(--color-base-content) 85%, transparent)";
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
      if (row < 0 || dataset.isReference || !chart.isDatasetVisible(i)) return;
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
      return { x: items[0].element.x, y: area.top };
    };
  }

  // One chart in box: its series' keys, drawn over the rows from from to to,
  // as lines and marks, or with isBars as bars side by side. finest is the
  // smallest step of its axis, and decimals and isMoney say how its ticks are
  // written. names, when given, names the series. It answers the Chart, or null
  // when there is none.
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
    // The plot is described by its hint, which says how the keys move about it.
    var hint = box.querySelector("[data-hint]");
    hint.id = "chart-hint-" + (hintCount += 1);
    plot.setAttribute("aria-describedby", hint.id);

    // A series' name, from the spec or, with one series, from the chart.
    function nameOf(key) {
      if (spec.names) return spec.names[key];
      return box.getAttribute("data-name");
    }

    // Writes the latest figure of each series above the chart, and names the
    // plot with them: the newest row's, but for a price or a cost paid, which is
    // the newest row's that has one.
    function sayLatest() {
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
        latest[key] = text;
        var shownAt = box.querySelector("[data-latest=" + key + "]");
        if (shownAt) shownAt.textContent = text;
        return keys.length > 1 ? nameOf(key) + " " + text : text;
      });
      plot.setAttribute("aria-label", textOf(box.querySelector("h4")) + ", latest " + said.join(", "));
    }

    // A chart with no heading is named by its box.
    var latest = {};
    if (box.querySelector("h4")) sayLatest();
    else plot.setAttribute("aria-label", box.getAttribute("data-name"));

    var colours = {};
    keys.forEach(function (key) { colours[key] = colourOf(plot, COLOURS[key]); });
    var text = colourOf(plot, TEXT);
    var grid = colourOf(plot, GRID);
    var muted = colourOf(plot, MUTED);
    var tickColour = colourOf(plot, TICKS);
    var surface = colourOf(plot, SURFACE);
    var faded = colourOf(plot, "color-mix(in oklab, " + TEXT + " 45%, transparent)");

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

    // A series as bars, one a row, its colour unchanged while pointed at. A
    // series of spec.lines is a dashed line with a triangle at each row
    // instead, over the bars, so that the two can be told apart without colour.
    function barsOf(key) {
      var colour = colours[key];
      var dataset = {
        key: key,
        label: nameOf(key),
        colour: colour,
        rowOf: function (i) { return i; },
        pointOf: function (row) { return row; },
        data: rows.map(function (r) { return { x: r.t, y: r.values[key] }; }),
        backgroundColor: colour,
        pointStyle: "rect",
      };
      if ((spec.lines || []).indexOf(key) >= 0) {
        return Object.assign(dataset, {
          type: "line",
          legendStyle: "line",
          borderColor: colour,
          borderWidth: 2,
          borderDash: [5, 3],
          pointStyle: "triangle",
          pointRadius: 3,
          pointHoverRadius: 5,
          pointBackgroundColor: colour,
          pointBorderColor: surface,
          pointBorderWidth: 1,
          pointHoverBackgroundColor: colour,
          pointHoverBorderColor: text,
          tension: 0,
          spanGaps: false,
          fill: false,
          order: 0,
        });
      }
      return Object.assign(dataset, {
        hoverBackgroundColor: colour,
        borderWidth: 0,
        borderSkipped: "bottom",
        categoryPercentage: 0.8,
        barPercentage: 0.9,
        maxBarThickness: 24,
        borderRadius: 2,
        order: 1,
      });
    }

    // The dashed level of spec.average across the whole plot, which is no
    // series: it has no row, is left out of the legend and the tooltip, and
    // goes when the series it averages does.
    function referenceOf(average) {
      return {
        type: "line",
        isReference: true,
        label: "",
        data: [{ x: spec.from, y: average }, { x: spec.to, y: average }],
        borderColor: text,
        borderWidth: 1.5,
        borderDash: [2, 4],
        pointRadius: 0,
        pointHoverRadius: 0,
        fill: false,
        order: 0,
      };
    }

    // The row that Chart.js's active points are of, or -1.
    function rowAt(chart, points) {
      return points.length ? chart.data.datasets[points[0].datasetIndex].rowOf(points[0].index) : -1;
    }

    // Puts in words, for a screen reader, what the tooltip says of row i, but
    // only while the plot has focus: a pointer passing over it is not read out.
    function announce(chart, i) {
      if (i === shown) return;
      shown = i;
      if (document.activeElement !== plot) return;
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

    // Where the axis's first and last dates stand: the ends of the plot, or
    // under the first and last bars.
    var first = spec.isBars ? times[0] : spec.from;
    var last = spec.isBars ? times[times.length - 1] : spec.to;
    var date = (function () {
      var year = dateFormat(spec.zone, { year: "numeric" });
      return dateFormat(spec.zone, dateParts(last - first, year.format(first) === year.format(last)));
    })();
    // A single point is not left on the plot's edge: the axis runs a little
    // beyond the dates it names.
    var xRoom = !spec.isBars && rows.length === 1 ? Math.max((spec.to - spec.from) * 0.04, 864e5 / 2) : 0;
    var yTicks = [];
    // Keeps the buttons that show and hide the series true to the chart.
    var syncToggles = function () {};
    var yStep = 1;

    // A vertical line at the row pointed at, and its words kept in step.
    var guide = {
      id: "guide",
      beforeDatasetsDraw: function (chart) {
        var points = chart.tooltip.getActiveElements();
        if (!points.length) return;
        // Between a row's bars, or through its points.
        var x = spec.isBars ? chart.scales.x.getPixelForValue(times[rowAt(chart, points)]) : points[0].element.x;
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

    var datasets = keys.map(spec.isBars ? barsOf : datasetOf);
    var reference = spec.average && keys.indexOf(spec.average.key) >= 0 ? datasets.length : -1;
    if (reference >= 0) {
      box.querySelector("[data-average]").textContent = textOf(spec.average.cell);
      box.querySelector("[data-average-note]").hidden = false;
    }
    if (reference >= 0) datasets.push(referenceOf(spec.average.value));

    var canvas = document.createElement("canvas");
    canvas.setAttribute("aria-hidden", "true");
    plot.appendChild(canvas);
    var chart = new Chart(canvas, {
      type: spec.isBars ? "bar" : "line",
      data: { datasets: datasets, times: times },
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
            min: spec.from - xRoom,
            max: spec.to + xRoom,
            // A bar chart would leave room outside min and max.
            offset: false,
            border: { display: false },
            grid: { display: false },
            // The dates are evenly spaced from end to end, two or three, each
            // under a bar in a bar chart.
            afterBuildTicks: function (scale) {
              var steps = scale.chart.width < 360 ? 1 : 2;
              scale.ticks = [];
              for (var i = 0; i <= steps; i++) {
                var t = first + ((last - first) * i) / steps;
                scale.ticks.push({ value: spec.isBars ? times[nearest(times, t)] : t });
              }
            },
            ticks: {
              color: tickColour, font: { size: 12 }, align: "inner", autoSkip: false, maxRotation: 0,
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
              var axis = limits(range[0], range[1], 4, spec.finest);
              yTicks = axis.ticks;
              yStep = yTicks.length > 1 ? yTicks[1] - yTicks[0] : spec.finest;
              scale.min = axis.min;
              scale.max = axis.max;
            },
            afterBuildTicks: function (scale) {
              scale.ticks = yTicks.map(function (v) { return { value: v }; });
            },
            ticks: {
              color: tickColour, font: { size: 12 },
              callback: function (v) {
                return axisText(v, yStep, spec.decimals, spec.isMoney, plot.clientWidth < 400);
              },
            },
          },
        },
        plugins: {
          legend: {
            display: !!spec.hasLegend,
            align: "start",
            labels: {
              filter: function (item, data) { return !data.datasets[item.datasetIndex].isReference; },
              usePointStyle: true,
              boxHeight: 8,
              // Each series' own shape, whatever its first point looks like.
              generateLabels: function (chart) {
                return Chart.defaults.plugins.legend.labels.generateLabels(chart).map(function (item) {
                  var dataset = chart.data.datasets[item.datasetIndex];
                  var isLine = SHAPES[dataset.key] === "step" || dataset.legendStyle === "line";
                  item.pointStyle = isLine ? "line" : dataset.pointStyle;
                  item.fillStyle = item.strokeStyle = dataset.colour;
                  item.lineWidth = isLine ? 2 : 0;
                  item.lineDash = dataset.borderDash || [];
                  // A series put away is drawn faint and hollow, its name struck out.
                  if (item.hidden) {
                    item.fillStyle = "transparent";
                    item.strokeStyle = colourOf(plot, "color-mix(in oklab, " + COLOURS[dataset.key] + " 35%, transparent)");
                    item.lineWidth = isLine ? 2 : 1;
                    item.fontColor = faded;
                  }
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
              syncToggles();
            },
          },
          tooltip: {
            position: "row",
            // Below the top of the plot, not over its middle where the lines run.
            yAlign: "top",
            caretPadding: 6,
            usePointStyle: true,
            boxWidth: 8,
            boxHeight: 8,
            boxPadding: 4,
            backgroundColor: surface,
            borderColor: grid,
            borderWidth: 1,
            titleColor: text,
            bodyColor: text,
            filter: function (item) { return !item.dataset.isReference; },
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

    // The same keys as the legend's, as buttons, for a reader without a pointer.
    if (spec.hasLegend) {
      var toggles = box.querySelector("[data-toggles]");
      var model = box.querySelector("template[data-toggle]");
      var buttons = [];
      // In the legend's order: the canvas draws a lower order first, and so lists it first.
      keys.map(function (key, i) { return i; }).sort(function (a, b) {
        return (datasets[a].order - datasets[b].order) || (a - b);
      }).forEach(function (i) {
        var key = keys[i];
        var button = model.content.firstElementChild.cloneNode(true);
        button.querySelector("[data-label]").textContent = nameOf(key);
        if (latest[key]) button.querySelector("[data-value]").textContent = latest[key];
        button.querySelector("[data-swatch]").style.backgroundColor = colours[key];
        button.addEventListener("click", function () {
          chart.setDatasetVisibility(i, !chart.isDatasetVisible(i));
          show(chart, -1);
          chart.update();
          syncToggles();
        });
        toggles.appendChild(button);
        buttons[i] = button;
      });
      syncToggles = function () {
        if (reference >= 0) {
          var isShown = chart.isDatasetVisible(keys.indexOf(spec.average.key));
          if (chart.isDatasetVisible(reference) !== isShown) {
            chart.setDatasetVisibility(reference, isShown);
            chart.update();
          }
          // The note about the dotted line goes with the line.
          box.querySelector("[data-average-note]").hidden = !isShown;
        }
        buttons.forEach(function (button, i) {
          button.setAttribute("aria-pressed", chart.isDatasetVisible(i) ? "true" : "false");
        });
      };
      toggles.hidden = false;
    }

    plot.addEventListener("focus", function () {
      // What a pointer had on it is read out now, as a key would.
      var i = shown < 0 ? rows.length - 1 : shown;
      shown = -2;
      show(chart, i);
    });
    plot.addEventListener("blur", function () { show(chart, -1); });
    plot.addEventListener("keydown", function (e) {
      var step = e.key === "ArrowLeft" ? -1 : e.key === "ArrowRight" ? 1 : 0;
      if (!step && e.key !== "Home" && e.key !== "End") return;
      e.preventDefault();
      if (e.key === "Home") show(chart, 0);
      else if (e.key === "End") show(chart, rows.length - 1);
      else show(chart, shown < 0 ? rows.length - 1 : Math.max(0, Math.min(rows.length - 1, shown + step)));
    });
    // Escape puts the tooltip away, as does Tab, which moves on: also from a
    // chart that a pointer read without its having focus.
    document.addEventListener("keydown", function (e) {
      if ((e.key === "Escape" || e.key === "Tab") && shown >= 0) show(chart, -1);
    });
    return chart;
  }

  // The item page's charts, which share one time axis, from the oldest figure
  // to the range's end.
  function itemSpecs(section, decimals, money, end) {
    var stock = rowsOf(section, "stock", ["quantity", "value"]);
    var prices = rowsOf(section, "prices", ["sale", "purchase", "average"]);
    var all = stock.concat(prices);
    if (!all.length) return [];
    var from = Math.min.apply(null, all.map(function (r) { return r.start; }));
    var to = Math.max.apply(null, all.map(function (r) { return r.t; }).concat(end));
    return [
      { name: "quantity", keys: ["quantity"], rows: stock, withZero: true, finest: 1, decimals: 0, isMoney: false },
      { name: "value", keys: ["value"], rows: stock, withZero: true, finest: money, decimals: decimals, isMoney: true },
      { name: "price", keys: ["sale", "purchase", "average"], names: { sale: "Sale price", purchase: "Purchase cost", average: "Average cost" }, rows: prices, withZero: false, finest: money, decimals: decimals, isMoney: true, hasLegend: true },
    ].map(function (spec) {
      spec.from = from;
      spec.to = to;
      return spec;
    });
  }

  // The home page's chart of days, its axis from the first day's start to the
  // last one's end and each day's bars at its middle. The series are named by
  // their columns.
  function daySpecs(section, decimals, money) {
    var keys = ["net", "gross"];
    var rows = rowsOf(section, "days", keys);
    if (!rows.length) return [];
    var from = rows[0].start;
    var to = rows[rows.length - 1].t;
    rows.forEach(function (r) { r.t = (r.start + r.t) / 2; });
    var headings = section.querySelector("table[data-figures=days] thead tr").cells;
    var names = {};
    keys.forEach(function (key, i) { names[key] = textOf(headings[i + 1]); });
    // The days' average net sales, as the table's last row says it.
    var foot = section.querySelector("table[data-figures=days] tfoot tr[data-average]");
    var average = foot && foot.getAttribute("data-net") !== null
      ? { key: "net", value: Number(foot.getAttribute("data-net")), cell: foot.cells[1] } : null;
    return [{
      average: average,
      name: "days", keys: keys, names: names, rows: rows, from: from, to: to, isBars: true, lines: ["gross"],
      withZero: true, finest: money, decimals: decimals, isMoney: true, hasLegend: true,
    }];
  }

  document.addEventListener("DOMContentLoaded", function () {
    var frame = document.querySelector("[data-charts]");
    // Without Chart.js the tables stand, as without any script.
    if (!frame || !window.Chart) return;
    var section = frame.closest("[data-time-zone]");
    var decimals = Number(frame.getAttribute("data-decimals"));
    var money = Math.pow(10, -decimals);
    var specs = frame.querySelector("[data-chart=days]")
      ? daySpecs(section, decimals, money)
      : itemSpecs(section, decimals, money, Date.parse(frame.getAttribute("data-end")));
    if (!specs.length) return;
    // A short movement, but none for a reader who asks for less.
    function animation() {
      return matchMedia("(prefers-reduced-motion: reduce)").matches ? false : { duration: 250 };
    }

    frame.hidden = false;
    Chart.defaults.font.family = getComputedStyle(frame).fontFamily;
    extendChartJS();
    var charts = specs.map(function (spec) {
      spec.zone = section.getAttribute("data-time-zone");
      spec.animation = animation();
      return drawChart(frame.querySelector("[data-chart=" + spec.name + "]"), spec);
    }).filter(Boolean);

    var tables = section.querySelector("[data-figure-tables]");
    var summary = tables.querySelector("summary");
    summary.hidden = false;
    // A reader who opened the tables keeps them open for the tab, as choosing
    // a range, a grouping or a view loads the page again. Where the browser
    // refuses its storage, they fold each time. Each section is kept apart.
    var OPEN = section.id + "-open";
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
