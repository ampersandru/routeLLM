// Lightweight inline SVG sparklines with hover timepoint tooltips & Basalt-inspired hex utilization grid.

export interface SparkPoint {
  label: string;
  value: number;
}

export function sparklineSVG(values: number[], color = 'var(--accent)', height = 56, labels?: string[]): string {
  if (!values.length) {
    return `<svg viewBox="0 0 240 ${height}" width="100%" height="${height}"><line x1="0" y1="${height - 4}" x2="240" y2="${height - 4}" stroke="var(--border)" stroke-width="1"/></svg>`;
  }
  const max = Math.max(...values, 1);
  const w = 240;
  const pad = 6;
  const step = values.length > 1 ? w / (values.length - 1) : w;
  const coords = values.map((v, i) => ({
    x: values.length > 1 ? i * step : w / 2,
    y: height - pad - ((v / max) * (height - pad * 2)),
    v,
    lbl: labels && labels[i] ? labels[i] : `#${i + 1}`,
  }));
  const pts = coords.map((c) => `${c.x.toFixed(1)},${c.y.toFixed(1)}`).join(' ');
  const fillPts = `0,${height} ${pts} ${w},${height}`;
  const dots = coords.map((c) =>
    `<circle cx="${c.x.toFixed(1)}" cy="${c.y.toFixed(1)}" r="2" fill="${color}" fill-opacity="0.75"/>`
  ).join('');
  const dataAttr = escapeXML(JSON.stringify(coords.map((c) => ({ l: c.lbl, v: c.v }))));
  return `<div class="spark-wrap" data-spark-pts="${dataAttr}">
    <svg viewBox="0 0 ${w} ${height}" width="100%" height="${height}" preserveAspectRatio="none" style="display:block;overflow:visible;">
      <polygon points="${fillPts}" fill="${color}" fill-opacity="0.12"/>
      <polyline points="${pts}" fill="none" stroke="${color}" stroke-width="1.6" stroke-linejoin="round"/>
      ${dots}
    </svg>
    <div class="spark-cursor"></div>
    <div class="spark-tip"></div>
  </div>`;
}

function escapeXML(s: string): string {
  return s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
}

export function slotHexGridSVG(activeRatio: number, cols = 16, rows = 4): string {
  const cells: string[] = [];
  const total = cols * rows;
  const lit = Math.round(total * Math.max(0, Math.min(1, activeRatio)));
  const r = 6;
  const dx = r * 1.9;
  const dy = r * 1.65;
  let idx = 0;
  for (let row = 0; row < rows; row++) {
    for (let col = 0; col < cols; col++) {
      const cx = 8 + col * dx + (row % 2 === 1 ? dx / 2 : 0);
      const cy = 8 + row * dy;
      const fill = idx < lit ? 'var(--accent)' : 'var(--surface-2)';
      const op = idx < lit ? (0.45 + ((idx * 19) % 55) / 100).toFixed(2) : '0.9';
      cells.push(`<circle cx="${cx.toFixed(1)}" cy="${cy.toFixed(1)}" r="${(r * 0.65).toFixed(1)}" fill="${fill}" fill-opacity="${op}" stroke="var(--border)" stroke-width="0.6"/>`);
      idx++;
    }
  }
  const w = Math.ceil(cols * dx + dx);
  const h = Math.ceil(rows * dy + 8);
  return `<svg viewBox="0 0 ${w} ${h}" width="100%" height="58">${cells.join('')}</svg>`;
}
