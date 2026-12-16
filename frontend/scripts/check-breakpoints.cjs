/* eslint-disable */
// Детектор брейкпоинтов вне общей шкалы в @media frontend/src/**/*.{svelte,css}.
// Шкала ширины: max 480 (телефон), 768 (планшет и мобильная навигация), 1024 (узкий десктоп);
// min 769 (десктопный сайдбар), 1024 (десктоп), 1440 (2-колоночная сетка), 2401 (широкие экраны).
// Шкала высоты: max-height 480 (landscape телефона).
// @container-запросы не проверяются: они считают ширину компонента.
const fs = require('fs');
const path = require('path');

const SRC_ROOT = path.join(__dirname, '../src');
const ALLOWED_WIDTH = Object.create(null);
ALLOWED_WIDTH.max = new Set([480, 768, 1024]);
ALLOWED_WIDTH.min = new Set([769, 1024, 1440, 2401]);

const ALLOWED_HEIGHT = Object.create(null);
ALLOWED_HEIGHT.max = new Set([480]);
ALLOWED_HEIGHT.min = new Set();

function walk(dir, out) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    if (entry.isSymbolicLink()) continue;
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) walk(full, out);
    else if (/\.(svelte|css)$/.test(entry.name)) out.push(full);
  }
  return out;
}

const findings = [];
for (const file of walk(SRC_ROOT, [])) {
  const text = fs.readFileSync(file, 'utf8');
  for (const media of text.matchAll(/@media[^{]*/g)) {
    for (const m of media[0].matchAll(/\((max|min)-(width|height):\s*([0-9.]+)(px|rem|em)\)/g)) {
      const bound = m[1];
      const axis = m[2];
      const num = Number(m[3]);
      const unit = m[4];
      const table = axis === 'width' ? ALLOWED_WIDTH : ALLOWED_HEIGHT;
      if (unit === 'px' && Object.hasOwn(table, bound) && table[bound].has(num)) continue;
      const line = text.slice(0, media.index).split('\n').length;
      findings.push(`${path.relative(SRC_ROOT, file)}:${line}  ${m[0]}`);
    }
  }
}

if (findings.length) {
  console.error(
    'Брейкпоинт вне шкалы (width max 480/768/1024, min 769/1024/1440/2401; height max 480):'
  );
  for (const f of findings) console.error('  ' + f);
  process.exit(1);
}
console.log('check-breakpoints: OK');
