// Minimal SVG chart kit for AssembléeWatch.
// Rules (dataviz method): thin marks (bars <= 24px, 4px rounded data-end,
// square at baseline), 2px surface gaps, 2px lines, recessive solid hairline
// grid, one y-axis, legend for >= 2 series, tooltip as enhancement only (every
// chart has a table view), all text inserted with textContent.
(function () {
  'use strict';
  const NS = 'http://www.w3.org/2000/svg';
  const nf = new Intl.NumberFormat('fr-FR');
  const nf1 = new Intl.NumberFormat('fr-FR', { maximumFractionDigits: 1 });
  const nfc = new Intl.NumberFormat('fr-FR', { notation: 'compact', maximumFractionDigits: 1 });

  const fmt = {
    int: v => nf.format(Math.round(v || 0)),
    dec: v => nf1.format(v || 0),
    pct: v => nf1.format(v || 0) + ' %',
    compact: v => Math.abs(v) >= 10000 ? nfc.format(v) : nf.format(Math.round(v)),
    eur: v => v >= 1e9 ? nf1.format(v / 1e9) + ' Md€' : v >= 1e6 ? nf1.format(v / 1e6) + ' M€' : nf.format(v) + ' €',
  };

  function css(name) {
    return getComputedStyle(document.documentElement).getPropertyValue(name).trim();
  }
  function svgEl(tag, attrs, parent) {
    const e = document.createElementNS(NS, tag);
    for (const k in attrs) e.setAttribute(k, attrs[k]);
    if (parent) parent.appendChild(e);
    return e;
  }
  function text(parent, x, y, str, attrs) {
    const t = svgEl('text', Object.assign({ x, y, fill: css('--viz-muted'), 'font-size': 11 }, attrs || {}), parent);
    t.textContent = str;
    return t;
  }
  function clear(el) { while (el.firstChild) el.removeChild(el.firstChild); }

  // Column path: 4px rounded data-end, square at baseline. Works for negative too.
  function colPath(x, y0, w, y1) {
    const h = Math.abs(y0 - y1);
    const r = Math.min(4, w / 2, h);
    if (h < 0.5) return '';
    if (y1 < y0) { // grows up
      return `M${x},${y0}V${y1 + r}Q${x},${y1} ${x + r},${y1}H${x + w - r}Q${x + w},${y1} ${x + w},${y1 + r}V${y0}Z`;
    }
    return `M${x},${y0}V${y1 - r}Q${x},${y1} ${x + r},${y1}H${x + w - r}Q${x + w},${y1} ${x + w},${y1 - r}V${y0}Z`;
  }
  function barPath(x0, y, x1, h) { // horizontal, rounded right end
    const w = x1 - x0;
    const r = Math.min(4, h / 2, w);
    if (w < 0.5) return '';
    return `M${x0},${y}H${x1 - r}Q${x1},${y} ${x1},${y + r}V${y + h - r}Q${x1},${y + h} ${x1 - r},${y + h}H${x0}Z`;
  }

  function niceMax(v) {
    if (v <= 0) return 1;
    const p = Math.pow(10, Math.floor(Math.log10(v)));
    const n = v / p;
    const m = n <= 1 ? 1 : n <= 2 ? 2 : n <= 2.5 ? 2.5 : n <= 5 ? 5 : 10;
    return m * p;
  }
  function ticks(max, count) {
    const step = niceMax(max / (count || 4));
    const out = [0];
    // Always extend to the first tick >= max so no mark exceeds the plot.
    while (out[out.length - 1] < max - 1e-9 && out.length < 50) out.push(out[out.length - 1] + step);
    return { ticks: out, max: out[out.length - 1] || 1 };
  }

  // ---------- Tooltip (single, shared) ----------
  let tip;
  function tooltip() {
    if (!tip) {
      tip = document.createElement('div');
      tip.className = 'viz-tip';
      tip.setAttribute('role', 'status');
      document.body.appendChild(tip);
    }
    return tip;
  }
  // rows: [{label, value, color, line:true}] ; title: string
  function showTip(ev, title, rows) {
    const t = tooltip();
    clear(t);
    if (title) {
      const h = document.createElement('div');
      h.className = 'viz-tip-title';
      h.textContent = title;
      t.appendChild(h);
    }
    for (const r of rows) {
      const row = document.createElement('div');
      row.className = 'viz-tip-row';
      if (r.color) {
        const k = document.createElement('span');
        k.className = 'viz-tip-key';
        k.style.background = r.color;
        row.appendChild(k);
      }
      const v = document.createElement('strong');
      v.textContent = r.value;
      row.appendChild(v);
      const l = document.createElement('span');
      l.textContent = r.label;
      row.appendChild(l);
      t.appendChild(row);
    }
    t.style.display = 'block';
    let x, y;
    if (ev.clientX !== undefined && ev.type !== 'focus') { x = ev.clientX; y = ev.clientY; }
    else { const b = ev.target.getBoundingClientRect(); x = b.left + b.width / 2; y = b.top; }
    const tw = t.offsetWidth, th = t.offsetHeight;
    let left = x + 14, top = y - th - 10;
    if (left + tw > window.innerWidth - 8) left = x - tw - 14;
    if (top < 8) top = y + 16;
    t.style.left = Math.max(8, left) + 'px';
    t.style.top = top + 'px';
  }
  function hideTip() { if (tip) tip.style.display = 'none'; }
  window.addEventListener('scroll', hideTip, { passive: true });

  function legend(el, series, kind) {
    const lg = document.createElement('div');
    lg.className = 'viz-legend';
    for (const s of series) {
      const it = document.createElement('span');
      const k = document.createElement('span');
      k.className = kind === 'line' ? 'viz-key-line' : 'viz-key';
      k.style.background = s.color;
      it.appendChild(k);
      it.appendChild(document.createTextNode(s.name));
      lg.appendChild(it);
    }
    el.appendChild(lg);
  }

  function width(el) { return Math.max(260, Math.floor(el.clientWidth || el.getBoundingClientRect().width || 600)); }

  // ---------- Columns (optionally stacked) ----------
  // opts: {categories, labels?, series:[{name,color,values}], stacked, height,
  //        yFormat, tipTitle(i), onClick(i), highlight: index}
  function columns(el, o) {
    clear(el);
    const W = width(el), H = o.height || 220, padL = 44, padR = 8, padT = 10, padB = 26;
    const n = o.categories.length;
    if (!n) return empty(el, o.emptyText);
    if (o.series.length > 1 && o.legend !== false) legend(el, o.series);
    const svg = svgEl('svg', { width: W, height: H, viewBox: `0 0 ${W} ${H}`, role: 'img', 'aria-label': o.ariaLabel || '' }, el);
    const totals = o.categories.map((_, i) => o.stacked ? o.series.reduce((s, se) => s + (se.values[i] || 0), 0) : Math.max(...o.series.map(se => se.values[i] || 0)));
    const { ticks: tk, max } = ticks(Math.max(...totals, 1), 4);
    const plotW = W - padL - padR, plotH = H - padT - padB;
    const y = v => padT + plotH - (v / max) * plotH;
    const yf = o.yFormat || fmt.compact;
    for (const t of tk) {
      svgEl('line', { x1: padL, x2: W - padR, y1: y(t), y2: y(t), stroke: t === 0 ? css('--viz-axis') : css('--viz-grid'), 'stroke-width': 1 }, svg);
      text(svg, padL - 6, y(t) + 4, yf(t), { 'text-anchor': 'end', class: 'tnum' });
    }
    const band = plotW / n;
    const groups = o.stacked ? 1 : o.series.length;
    const bw = Math.max(1, Math.min(24, (band - 2) / groups - (groups > 1 ? 2 : 0), band * 0.7 / groups));
    const every = o.xLabelEvery || Math.ceil(n / Math.max(1, Math.floor(plotW / 56)));
    const gHover = svgEl('g', {}, svg);
    for (let i = 0; i < n; i++) {
      const cx = padL + band * i + band / 2;
      if (i % every === 0) text(svg, cx, H - 8, (o.labels || o.categories)[i], { 'text-anchor': 'middle' });
      let acc = 0;
      const startX = cx - (bw * groups + 2 * (groups - 1)) / 2;
      o.series.forEach((se, si) => {
        const v = se.values[i] || 0;
        if (v <= 0) return;
        if (o.stacked) {
          const y0 = y(acc) - (acc > 0 ? 2 : 0), y1 = y(acc + v);
          const isTop = o.series.slice(si + 1).every(s2 => !(s2.values[i] > 0));
          const d = isTop ? colPath(cx - bw / 2, y0, bw, y1) : `M${cx - bw / 2},${y0}V${y1}H${cx + bw / 2}V${y0}Z`;
          if (y0 - y1 > 0.5) svgEl('path', { d, fill: se.color, opacity: o.highlight != null && o.highlight !== i ? 0.35 : 1 }, svg);
          acc += v;
        } else {
          svgEl('path', { d: colPath(startX + si * (bw + 2), y(0), bw, y(v)), fill: se.color, opacity: o.highlight != null && o.highlight !== i ? 0.35 : 1 }, svg);
        }
      });
      // Hit target: the whole band.
      const hit = svgEl('rect', { x: padL + band * i, y: padT, width: band, height: plotH, fill: 'transparent', tabindex: 0, class: 'viz-hit' + (o.onClick ? ' clickable' : '') }, gHover);
      const rows = o.series.map(se => ({ label: se.name, value: (o.tipFormat || fmt.int)(se.values[i] || 0), color: se.color }));
      if (o.stacked && o.series.length > 1) rows.push({ label: 'Total', value: (o.tipFormat || fmt.int)(totals[i]) });
      const title = o.tipTitle ? o.tipTitle(i) : (o.labels || o.categories)[i];
      const on = ev => { hit.setAttribute('fill', css('--viz-hover')); showTip(ev, title, rows); };
      const off = () => { hit.setAttribute('fill', 'transparent'); hideTip(); };
      hit.addEventListener('pointermove', on);
      hit.addEventListener('focus', on);
      hit.addEventListener('pointerleave', off);
      hit.addEventListener('blur', off);
      if (o.onClick) {
        hit.addEventListener('click', () => o.onClick(i));
        hit.addEventListener('keydown', e => { if (e.key === 'Enter') o.onClick(i); });
      }
    }
    svg.appendChild(gHover); // hit targets above the marks
  }

  // ---------- Horizontal ranked bars ----------
  // opts: {items:[{label, value, dot?, sub?, id?}], format, onClick(item), color, max?}
  function hbars(el, o) {
    clear(el);
    const items = o.items || [];
    if (!items.length) return empty(el, o.emptyText);
    const W = width(el);
    const rowH = o.rowHeight || 30, barH = Math.min(18, rowH - 10);
    const labelW = Math.min(o.labelWidth || 170, Math.floor(W * 0.42));
    const valW = o.valueWidth || 64;
    const H = items.length * rowH + 4;
    const svg = svgEl('svg', { width: W, height: H, viewBox: `0 0 ${W} ${H}`, role: 'img', 'aria-label': o.ariaLabel || '' }, el);
    const max = o.max || Math.max(...items.map(i => i.value), 1);
    const x0 = labelW + 8, x1 = W - valW;
    const color = o.color || css('--series-1');
    items.forEach((it, i) => {
      const yy = i * rowH + 2;
      const cy = yy + rowH / 2;
      let tx = 0;
      if (it.dot) {
        svgEl('circle', { cx: 6, cy, r: 5, fill: it.dot }, svg);
        tx = 16;
      }
      const lab = text(svg, tx, cy + 4, '', { fill: css('--viz-ink'), 'font-size': 12 });
      lab.textContent = truncate(it.label, Math.floor((labelW - tx) / 6.6));
      svgEl('line', { x1: x0, x2: x0, y1: yy + 3, y2: yy + rowH - 3, stroke: css('--viz-axis') }, svg);
      const xv = x0 + (Math.max(0, it.value) / max) * (x1 - x0 - 6);
      svgEl('path', { d: barPath(x0, cy - barH / 2, Math.max(x0 + 1, xv), barH), fill: it.color || color, opacity: o.dim && o.dim(it) ? 0.35 : 1 }, svg);
      text(svg, xv + 6, cy + 4, (o.format || fmt.int)(it.value), { fill: css('--viz-ink2'), 'font-size': 11, class: 'tnum' });
      const hit = svgEl('rect', { x: 0, y: yy, width: W, height: rowH, fill: 'transparent', tabindex: 0, class: 'viz-hit' + (o.onClick ? ' clickable' : '') }, svg);
      const rows = [{ label: o.valueLabel || '', value: (o.format || fmt.int)(it.value), color: it.color || color }];
      if (it.sub) rows.push({ label: it.sub, value: '' });
      const on = ev => { hit.setAttribute('fill', css('--viz-hover')); showTip(ev, it.label, rows); };
      const off = () => { hit.setAttribute('fill', 'transparent'); hideTip(); };
      hit.addEventListener('pointermove', on); hit.addEventListener('focus', on);
      hit.addEventListener('pointerleave', off); hit.addEventListener('blur', off);
      if (o.onClick) {
        hit.addEventListener('click', () => o.onClick(it));
        hit.addEventListener('keydown', e => { if (e.key === 'Enter') o.onClick(it); });
      }
    });
  }
  function truncate(s, n) { s = String(s || ''); return s.length > n ? s.slice(0, Math.max(1, n - 1)) + '…' : s; }

  // ---------- Tall segmented bar (one whole, <= 6 parts) ----------
  function segbar(el, o) {
    clear(el);
    const parts = (o.parts || []).filter(p => p.value > 0);
    const total = parts.reduce((s, p) => s + p.value, 0);
    if (!total) return empty(el, o.emptyText);
    const W = width(el), H = 28;
    const svg = svgEl('svg', { width: W, height: H, viewBox: `0 0 ${W} ${H}`, role: 'img',
      'aria-label': parts.map(p => `${p.name} ${fmt.int(p.value)} (${fmt.pct(p.value / total * 100)})`).join(', ') }, el);
    const gap = 2, usable = W - gap * (parts.length - 1);
    let x = 0;
    for (const p of parts) {
      const w = Math.max(1, p.value / total * usable);
      const r = svgEl('rect', { x, y: 0, width: w, height: H, rx: 4, fill: p.color, tabindex: 0, class: 'viz-hit' }, svg);
      const share = fmt.pct(p.value / total * 100);
      const label = (p.value / total * 100) >= 1 ? nf.format(Math.round(p.value / total * 100)) + ' %' : '';
      if (label && label.length * 7 + 12 < w) {
        text(svg, x + 8, 18, label, { fill: p.ink || '#ffffff', 'font-size': 12, 'font-weight': 600, 'pointer-events': 'none' });
      }
      const on = ev => showTip(ev, p.name, [{ label: share, value: fmt.int(p.value), color: p.color }]);
      r.addEventListener('pointermove', on); r.addEventListener('focus', on);
      r.addEventListener('pointerleave', hideTip); r.addEventListener('blur', hideTip);
      if (o.onClick) r.addEventListener('click', () => o.onClick(p));
      x += w + gap;
    }
    legend(el, parts);
  }

  // ---------- Line / area with crosshair ----------
  // opts: {categories, labels?, series:[{name,color,values}], height, yFormat, area}
  function line(el, o) {
    clear(el);
    const n = o.categories.length;
    if (!n) return empty(el, o.emptyText);
    const W = width(el), H = o.height || 120, padL = o.axis === false ? 4 : 40, padR = 8, padT = 8, padB = o.axis === false ? 6 : 22;
    if (o.series.length > 1) legend(el, o.series, 'line');
    const svg = svgEl('svg', { width: W, height: H, viewBox: `0 0 ${W} ${H}`, role: 'img', 'aria-label': o.ariaLabel || '' }, el);
    const all = o.series.flatMap(s => s.values);
    const { ticks: tk, max } = ticks(o.max || Math.max(...all, 1), o.axis === false ? 1 : 3);
    const plotW = W - padL - padR, plotH = H - padT - padB;
    const x = i => padL + (n === 1 ? plotW / 2 : (i / (n - 1)) * plotW);
    const y = v => padT + plotH - (v / max) * plotH;
    if (o.axis !== false) {
      for (const t of tk) {
        svgEl('line', { x1: padL, x2: W - padR, y1: y(t), y2: y(t), stroke: t === 0 ? css('--viz-axis') : css('--viz-grid') }, svg);
        text(svg, padL - 6, y(t) + 4, (o.yFormat || fmt.compact)(t), { 'text-anchor': 'end', class: 'tnum' });
      }
      const every = Math.ceil(n / Math.max(1, Math.floor(plotW / 60)));
      for (let i = 0; i < n; i += every) text(svg, x(i), H - 6, (o.labels || o.categories)[i], { 'text-anchor': 'middle' });
    } else {
      svgEl('line', { x1: padL, x2: W - padR, y1: y(0), y2: y(0), stroke: css('--viz-axis') }, svg);
    }
    for (const s of o.series) {
      const pts = s.values.map((v, i) => `${x(i)},${y(v || 0)}`);
      if (o.area) svgEl('path', { d: `M${x(0)},${y(0)}L${pts.join('L')}L${x(n - 1)},${y(0)}Z`, fill: s.color, opacity: 0.1 }, svg);
      svgEl('polyline', { points: pts.join(' '), fill: 'none', stroke: s.color, 'stroke-width': 2, 'stroke-linejoin': 'round', 'stroke-linecap': 'round' }, svg);
      if (o.endDot !== false) {
        const li = n - 1;
        svgEl('circle', { cx: x(li), cy: y(s.values[li] || 0), r: 4, fill: s.color, stroke: css('--viz-surface'), 'stroke-width': 2 }, svg);
      }
    }
    // Crosshair snaps to nearest X.
    const cross = svgEl('line', { x1: 0, x2: 0, y1: padT, y2: padT + plotH, stroke: css('--viz-axis'), 'stroke-width': 1, visibility: 'hidden' }, svg);
    const overlay = svgEl('rect', { x: padL, y: 0, width: plotW, height: H, fill: 'transparent', tabindex: 0 }, svg);
    let fi = n - 1;
    const at = (i, ev) => {
      fi = i;
      cross.setAttribute('x1', x(i)); cross.setAttribute('x2', x(i)); cross.setAttribute('visibility', 'visible');
      showTip(ev, (o.labels || o.categories)[i], o.series.map(s => ({ label: s.name, value: (o.tipFormat || fmt.int)(s.values[i] || 0), color: s.color })));
    };
    overlay.addEventListener('pointermove', ev => {
      const b = svg.getBoundingClientRect();
      const px = ev.clientX - b.left;
      at(Math.max(0, Math.min(n - 1, Math.round(((px - padL) / plotW) * (n - 1)))), ev);
    });
    overlay.addEventListener('focus', ev => at(fi, ev));
    overlay.addEventListener('keydown', ev => {
      if (ev.key === 'ArrowLeft') at(Math.max(0, fi - 1), ev);
      if (ev.key === 'ArrowRight') at(Math.min(n - 1, fi + 1), ev);
    });
    const off = () => { cross.setAttribute('visibility', 'hidden'); hideTip(); };
    overlay.addEventListener('pointerleave', off); overlay.addEventListener('blur', off);
    if (o.onClick) overlay.addEventListener('click', () => o.onClick(fi));
  }

  // ---------- Calendar heatmap (sequential, one hue) ----------
  // opts: {values: {YYYY-MM-DD: n}, from, to, onClick(date), label}
  function calendar(el, o) {
    clear(el);
    const vals = o.values || {};
    const keys = Object.keys(vals).sort();
    if (!keys.length) return empty(el, o.emptyText);
    const from = new Date((o.from || keys[0]) + 'T00:00:00Z');
    const to = new Date((o.to || keys[keys.length - 1]) + 'T00:00:00Z');
    // Weeks start on Monday.
    const start = new Date(from); start.setUTCDate(start.getUTCDate() - ((start.getUTCDay() + 6) % 7));
    const weeks = Math.ceil((to - start) / 864e5 / 7) + 1;
    const W = width(el);
    const padL = 28, padT = 30;
    const cell = Math.max(6, Math.min(14, Math.floor((W - padL - 4) / weeks) - 2));
    const step = cell + 2;
    const H = padT + 7 * step + 34;
    const svg = svgEl('svg', { width: Math.min(W, padL + weeks * step + 4), height: H, role: 'img', 'aria-label': o.ariaLabel || '' }, el);
    const max = Math.max(...Object.values(vals), 1);
    const ramp = ['--seq-100', '--seq-250', '--seq-400', '--seq-550', '--seq-700'].map(css);
    // Quantile-ish thresholds on a sqrt scale (deposits are very skewed).
    const level = v => v <= 0 ? -1 : Math.min(4, Math.floor(Math.sqrt(v / max) * 5));
    ['L', 'M', 'M', 'J', 'V', 'S', 'D'].forEach((d, i) => { if (i % 2 === 0) text(svg, 0, padT + i * step + cell - 1, d, { 'font-size': 9 }); });
    let lastMonth = -1;
    const months = ['janv.', 'févr.', 'mars', 'avr.', 'mai', 'juin', 'juil.', 'août', 'sept.', 'oct.', 'nov.', 'déc.'];
    for (let d = new Date(start); d <= to; d.setUTCDate(d.getUTCDate() + 1)) {
      const wi = Math.floor((d - start) / 864e5 / 7), di = (d.getUTCDay() + 6) % 7;
      const key = d.toISOString().slice(0, 10);
      const xx = padL + wi * step, yy = padT + di * step;
      if (d.getUTCDate() <= 7 && di === 0 && d.getUTCMonth() !== lastMonth) {
        lastMonth = d.getUTCMonth();
        // Years on their own row so they never collide with month names.
        if (lastMonth === 0 || wi === 0) text(svg, xx, 10, String(d.getUTCFullYear()), { 'font-size': 10, 'font-weight': 700, fill: css('--viz-ink2') });
        if (step * 4 >= 26 || lastMonth % 3 === 0) text(svg, xx, 24, months[lastMonth], { 'font-size': 9 });
      }
      if (d < from) continue;
      const v = vals[key] || 0, lv = level(v);
      const r = svgEl('rect', { x: xx, y: yy, width: cell, height: cell, rx: 2, fill: lv < 0 ? css('--viz-empty') : ramp[lv], tabindex: v ? 0 : -1, class: 'viz-hit' + (o.onClick && v ? ' clickable' : '') }, svg);
      const label = new Date(key + 'T12:00:00Z').toLocaleDateString('fr-FR', { weekday: 'long', day: 'numeric', month: 'long', year: 'numeric' });
      const on = ev => showTip(ev, label, [{ label: o.label || 'amendements', value: fmt.int(v) }]);
      r.addEventListener('pointermove', on); r.addEventListener('focus', on);
      r.addEventListener('pointerleave', hideTip); r.addEventListener('blur', hideTip);
      if (o.onClick && v) r.addEventListener('click', () => o.onClick(key));
    }
    // Scale legend.
    const ly = padT + 7 * step + 14;
    text(svg, padL, ly + 9, 'Moins', { 'font-size': 10 });
    ramp.forEach((c, i) => svgEl('rect', { x: padL + 36 + i * 14, y: ly, width: 11, height: 11, rx: 2, fill: c }, svg));
    text(svg, padL + 36 + 5 * 14 + 4, ly + 9, 'Plus (max ' + fmt.int(max) + '/jour)', { 'font-size': 10 });
  }

  // ---------- Scatter with nearest-point hover ----------
  // opts: {points:[{x,y,label,sub,highlight,id}], xLabel, yLabel, xLog, yFormat, xFormat, onClick}
  function scatter(el, o) {
    clear(el);
    const pts = (o.points || []).filter(p => p.x > 0 || !o.xLog);
    if (!pts.length) return empty(el, o.emptyText);
    const W = width(el), H = o.height || 300, padL = 44, padR = 12, padT = 10, padB = 36;
    const svg = svgEl('svg', { width: W, height: H, viewBox: `0 0 ${W} ${H}`, role: 'img', 'aria-label': o.ariaLabel || '' }, el);
    const plotW = W - padL - padR, plotH = H - padT - padB;
    const xmaxRaw = Math.max(...pts.map(p => p.x)), xmin = o.xLog ? 1 : 0;
    const xmax = o.xLog ? Math.pow(10, Math.ceil(Math.log10(xmaxRaw))) : niceMax(xmaxRaw);
    const ymax = o.yMax || ticks(Math.max(...pts.map(p => p.y), 1), 4).max;
    const x = v => padL + (o.xLog ? (Math.log10(Math.max(1, v)) / Math.log10(xmax)) : (v - xmin) / (xmax - xmin)) * plotW;
    const y = v => padT + plotH - (v / ymax) * plotH;
    for (const t of ticks(ymax, 4).ticks) {
      svgEl('line', { x1: padL, x2: W - padR, y1: y(t), y2: y(t), stroke: t === 0 ? css('--viz-axis') : css('--viz-grid') }, svg);
      text(svg, padL - 6, y(t) + 4, (o.yFormat || fmt.int)(t), { 'text-anchor': 'end', class: 'tnum' });
    }
    const xt = o.xLog ? [1, 10, 100, 1000, 10000].filter(v => v <= xmax) : ticks(xmax, 5).ticks;
    for (const t of xt) {
      svgEl('line', { x1: x(t), x2: x(t), y1: padT, y2: padT + plotH, stroke: css('--viz-grid') }, svg);
      text(svg, x(t), padT + plotH + 14, (o.xFormat || fmt.compact)(t), { 'text-anchor': 'middle', class: 'tnum' });
    }
    text(svg, padL + plotW / 2, H - 4, o.xLabel || '', { 'text-anchor': 'middle', fill: css('--viz-ink2') });
    const yl = text(svg, 12, padT + plotH / 2, o.yLabel || '', { 'text-anchor': 'middle', fill: css('--viz-ink2'), transform: `rotate(-90 12 ${padT + plotH / 2})` });
    const anyHi = pts.some(p => p.highlight);
    const base = css('--series-1'), dim = css('--viz-dim');
    const ordered = pts.slice().sort((a, b) => (a.highlight ? 1 : 0) - (b.highlight ? 1 : 0));
    const placed = ordered.map(p => {
      const cx = x(p.x), cy = y(p.y);
      svgEl('circle', { cx, cy, r: 4, fill: anyHi && !p.highlight ? dim : base, stroke: css('--viz-surface'), 'stroke-width': 2, opacity: anyHi && !p.highlight ? 0.7 : 0.9 }, svg);
      return { p, cx, cy };
    });
    // Direct labels for the few highlighted extremes (selective).
    (o.labelPoints || []).forEach(p => {
      const q = placed.find(z => z.p === p);
      if (q) text(svg, q.cx + 7, q.cy - 6, p.label, { fill: css('--viz-ink2'), 'font-size': 11 });
    });
    const ring = svgEl('circle', { r: 7, fill: 'none', stroke: css('--viz-ink'), 'stroke-width': 1.5, visibility: 'hidden' }, svg);
    const overlay = svgEl('rect', { x: padL, y: padT, width: plotW, height: plotH, fill: 'transparent' }, svg);
    let cur = null;
    overlay.addEventListener('pointermove', ev => {
      const b = svg.getBoundingClientRect();
      const mx = ev.clientX - b.left, my = ev.clientY - b.top;
      let best = null, bd = 24 * 24;
      for (const q of placed) {
        const d = (q.cx - mx) ** 2 + (q.cy - my) ** 2;
        if (d < bd) { bd = d; best = q; }
      }
      cur = best;
      if (!best) { ring.setAttribute('visibility', 'hidden'); overlay.style.cursor = 'default'; hideTip(); return; }
      ring.setAttribute('cx', best.cx); ring.setAttribute('cy', best.cy); ring.setAttribute('visibility', 'visible');
      overlay.style.cursor = o.onClick ? 'pointer' : 'default';
      showTip(ev, best.p.label, [
        { label: o.xLabel, value: (o.xFormat || fmt.int)(best.p.x) },
        { label: o.yLabel, value: (o.yFormat || fmt.int)(best.p.y) },
      ].concat(best.p.sub ? [{ label: best.p.sub, value: '' }] : []));
    });
    overlay.addEventListener('pointerleave', () => { ring.setAttribute('visibility', 'hidden'); hideTip(); });
    if (o.onClick) overlay.addEventListener('click', () => cur && o.onClick(cur.p));
    if (anyHi) legend(el, [{ name: o.highlightLabel || 'Sélection', color: base }, { name: 'Autres', color: dim }]);
  }

  // ---------- Dot comparison: one row per metric, 2-3 series on one scale per row ----------
  // opts: {rows:[{label, values:[...], format}], series:[{name,color}]}
  function dots(el, o) {
    clear(el);
    const W = width(el), rowH = 40, labelW = Math.min(190, Math.floor(W * 0.38));
    legend(el, o.series);
    const H = o.rows.length * rowH;
    const svg = svgEl('svg', { width: W, height: H, viewBox: `0 0 ${W} ${H}`, role: 'img', 'aria-label': o.ariaLabel || '' }, el);
    const x0 = labelW + 12, x1 = W - 16;
    o.rows.forEach((r, i) => {
      const cy = i * rowH + rowH / 2;
      text(svg, 0, cy + 4, r.label, { fill: css('--viz-ink'), 'font-size': 12 });
      const max = Math.max(...r.values, 0) * 1.1 || 1;
      svgEl('line', { x1: x0, x2: x1, y1: cy, y2: cy, stroke: css('--viz-grid'), 'stroke-width': 1 }, svg);
      const f = r.format || fmt.dec;
      r.values.forEach((v, si) => {
        const cx = x0 + (v / max) * (x1 - x0);
        const c = svgEl('circle', { cx, cy, r: si === 0 ? 6 : 5, fill: o.series[si].color, stroke: css('--viz-surface'), 'stroke-width': 2, tabindex: 0, class: 'viz-hit' }, svg);
        const on = ev => showTip(ev, r.label, o.series.map((s, k) => ({ label: s.name, value: f(r.values[k]), color: s.color })));
        c.addEventListener('pointermove', on); c.addEventListener('focus', on);
        c.addEventListener('pointerleave', hideTip); c.addEventListener('blur', hideTip);
      });
      // Selective direct label: the first series (the subject) only.
      const v0 = r.values[0];
      text(svg, Math.min(x1 - 30, x0 + (v0 / max) * (x1 - x0)), cy - 10, f(v0), { 'text-anchor': 'middle', fill: css('--viz-ink'), 'font-size': 11, 'font-weight': 600 });
    });
  }

  // ---------- Table view (the accessible twin of every chart) ----------
  // opts: {columns:[{key,label,format,align}], rows:[{...}]}
  function table(el, o) {
    clear(el);
    const wrap = document.createElement('div');
    wrap.className = 'viz-table-wrap';
    const t = document.createElement('table');
    t.className = 'viz-table';
    const thead = t.createTHead().insertRow();
    for (const c of o.columns) {
      const th = document.createElement('th');
      th.textContent = c.label;
      if (c.align === 'right') th.style.textAlign = 'right';
      thead.appendChild(th);
    }
    const tb = t.createTBody();
    for (const r of o.rows) {
      const tr = tb.insertRow();
      for (const c of o.columns) {
        const td = tr.insertCell();
        const v = r[c.key];
        td.textContent = c.format ? c.format(v, r) : (v ?? '');
        if (c.align === 'right') { td.style.textAlign = 'right'; td.className = 'tnum'; }
      }
    }
    wrap.appendChild(t);
    el.appendChild(wrap);
  }

  function empty(el, msg) {
    const d = document.createElement('div');
    d.className = 'viz-empty';
    d.textContent = msg || 'Aucune donnée pour ces filtres.';
    el.appendChild(d);
  }

  // ---------- Registry: re-render on resize / theme change ----------
  const registry = new Map();
  const ro = 'ResizeObserver' in window ? new ResizeObserver(entries => {
    for (const e of entries) {
      const r = registry.get(e.target);
      if (r && Math.abs(e.contentRect.width - r.w) > 4) { r.w = e.contentRect.width; r.fn(); }
    }
  }) : null;
  function render(el, fn) {
    if (!el) return;
    const prev = registry.get(el);
    registry.set(el, { fn, w: el.clientWidth });
    if (!prev && ro) ro.observe(el);
    try { fn(); } catch (e) { console.error(e); clear(el); empty(el, 'Graphique indisponible.'); }
  }
  function rerenderAll() { for (const [el, r] of registry) { if (el.isConnected) r.fn(); else { registry.delete(el); ro && ro.unobserve(el); } } }

  window.Charts = { columns, hbars, segbar, line, calendar, scatter, dots, table, render, rerenderAll, fmt, hideTip };
})();
