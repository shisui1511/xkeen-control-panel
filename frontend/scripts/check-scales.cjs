// Храповик шкал дизайн-системы: отступы, радиусы, слои z-index и тени берутся из токенов
// 4-слойного CSS (src/styles/tokens.css, themes.css, primitives.css, layout.css), а не
// задаются литералами в <style> компонентов и в *.css.
//   spacing — padding*, margin*, gap, row-gap, column-gap: длина в px/rem вместо
//             var(--spacing-…). Разрешены 0 и ±1px (оптическая подгонка), em и % —
//             они считают от родителя. В src/styles/*.css действует нулевой допуск.
//   radius  — border-radius и border-*-radius: длина в px/rem вместо var(--radius-…).
//             Круг — литерал 50%, проценты разрешены. Необратимый ZERO_TOLERANCE.
//   z-index — число вне -1…10 вместо var(--z-…), а также любой ненулевой z-index без
//             var(--z-*) в правилах с position: sticky|fixed. Необратимый ZERO_TOLERANCE.
//   shadow  — box-shadow с цветом-литералом (rgba(0,0,0,…), #hex, black/white) вместо
//             var(--shadow-…) или цвета из токена (rgba(var(--accent-rgb), …)), а в
//             styles/primitives.css и styles/layout.css — любой box-shadow вне none,
//             inherit, var(--shadow) и var(--shadow-*). Необратимый ZERO_TOLERANCE.
// Запасное значение внутри var(--x, …) не проверяется. Объявления самих токенов (--x: …)
// не проверяются. Оставшиеся литералы spacing записаны в scripts/scales-baseline.json.
// Храповик строгий: устаревшая база (stale > 0), невалидные записи (<= 0) или отсутствие
// baseline-файла без --update завершаются с exit 1.
// После чистки: node scripts/check-scales.cjs --update (снижает базу).
const fs = require('fs');
const path = require('path');

const SRC = path.join(__dirname, '../src');
const BASELINE = path.join(__dirname, 'scales-baseline.json');
const KINDS = ['spacing', 'radius', 'z-index', 'shadow'];
const ZERO_TOLERANCE = new Set(['z-index', 'shadow', 'radius']);

function walk(dir, out = []) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    if (entry.isSymbolicLink()) continue;
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) walk(full, out);
    else if (entry.isFile() && /\.(svelte|css)$/.test(entry.name)) out.push(full);
  }
  return out;
}

function preserveNewlines(text, start, end) {
  let out = '';
  for (let i = start; i < end; i++) {
    out += text[i] === '\n' ? '\n' : ' ';
  }
  return out;
}

function stripCssCommentsPreserveLines(css) {
  let out = '';
  let i = 0;
  const len = css.length;
  while (i < len) {
    if (css[i] === '/' && css[i + 1] === '*') {
      const end = css.indexOf('*/', i + 2);
      const stop = end === -1 ? len : end + 2;
      out += preserveNewlines(css, i, stop);
      i = stop;
    } else {
      out += css[i];
      i++;
    }
  }
  return out;
}

function extractStyleCssPreserveLines(text) {
  const lower = text.toLowerCase();
  let out = '';
  let pos = 0;
  while (pos < text.length) {
    const open = lower.indexOf('<style', pos);
    if (open === -1) {
      out += preserveNewlines(text, pos, text.length);
      break;
    }
    const afterName = lower[open + 6];
    if (
      afterName &&
      afterName !== '>' &&
      afterName !== ' ' &&
      afterName !== '\t' &&
      afterName !== '\n' &&
      afterName !== '\r' &&
      afterName !== '/'
    ) {
      out += preserveNewlines(text, pos, open + 6);
      pos = open + 6;
      continue;
    }
    const gt = text.indexOf('>', open + 6);
    if (gt === -1) {
      out += preserveNewlines(text, pos, text.length);
      break;
    }
    const close = lower.indexOf('</style>', gt + 1);
    if (close === -1) {
      out += preserveNewlines(text, pos, text.length);
      break;
    }
    out += preserveNewlines(text, pos, gt + 1);
    out += text.slice(gt + 1, close);
    out += preserveNewlines(text, close, close + 8);
    pos = close + 8;
  }
  return out;
}

function cssOf(file, text) {
  const css = file.endsWith('.svelte') ? extractStyleCssPreserveLines(text) : text;
  return stripCssCommentsPreserveLines(css);
}

// var(--x, запасное) → var(--x): запасное значение не проверяется (линейный обход)
function stripFallbacks(value) {
  let out = '';
  let i = 0;
  while (i < value.length) {
    if (value[i] === 'v' && value[i + 1] === 'a' && value[i + 2] === 'r' && value[i + 3] === '(') {
      let k = i + 4;
      while (k < value.length && /\s/.test(value[k])) k++;
      if (value[k] === '-' && value[k + 1] === '-') {
        const nameStart = k;
        while (k < value.length && /[a-zA-Z0-9_-]/.test(value[k])) k++;
        const varName = value.slice(nameStart, k);
        while (k < value.length && /\s/.test(value[k])) k++;
        if (value[k] === ',') {
          let depth = 1;
          let j = k + 1;
          for (; j < value.length && depth > 0; j++) {
            if (value[j] === '(') depth++;
            else if (value[j] === ')') depth--;
          }
          out += `var(${varName})`;
          i = j;
          continue;
        }
      }
    }
    out += value[i];
    i++;
  }
  return out;
}

function lineAt(text, idx) {
  let line = 1;
  for (let i = 0; i < idx && i < text.length; i++) {
    if (text.charCodeAt(i) === 10) line++;
  }
  return line;
}

// Линейный разбор плоских блоков объявлений CSS (внутри @media/@supports и верхнего уровня)
function collectLeafBlocks(css) {
  const blocks = [];
  const stack = [];
  let i = 0;
  while (i < css.length) {
    const ch = css[i];
    if (ch === '{') {
      if (stack.length > 0) stack[stack.length - 1].hasChild = true;
      stack.push({ start: i + 1, hasChild: false });
    } else if (ch === '}') {
      const top = stack.pop();
      if (top && !top.hasChild) {
        blocks.push({ start: top.start, end: i, text: css.slice(top.start, i) });
      }
    }
    i++;
  }
  return blocks;
}

function parseDeclarations(blockText, baseOffset) {
  const decls = [];
  let start = 0;
  let parenDepth = 0;
  function pushSegment(end) {
    const segment = blockText.slice(start, end);
    const colon = segment.indexOf(':');
    if (colon !== -1) {
      const rawProp = segment.slice(0, colon);
      const prop = rawProp.trim();
      if (prop && !prop.startsWith('--') && /^[a-z][a-z-]*$/.test(prop)) {
        const propOffset = baseOffset + start + rawProp.indexOf(prop);
        decls.push({
          prop,
          rawValue: segment.slice(colon + 1),
          offset: propOffset
        });
      }
    }
  }
  for (let i = 0; i < blockText.length; i++) {
    const ch = blockText[i];
    if (ch === '(') parenDepth++;
    else if (ch === ')' && parenDepth > 0) parenDepth--;
    else if (ch === ';' && parenDepth === 0) {
      pushSegment(i);
      start = i + 1;
    }
  }
  pushSegment(blockText.length);
  return decls;
}

const LENGTH = /(-?\d*\.?\d+)(px|rem)\b/g;
const SPACING_PROP =
  /^(padding|margin)(-(top|right|bottom|left|inline|block)(-(start|end))?)?$|^(row-|column-)?gap$/;
const RADIUS_PROP = /^border(-(top|bottom|start|end)-(left|right|start|end))?-radius$/;
const LITERAL_COLOR = /rgba?\(\s*[\d.]|hsla?\(\s*[\d.]|#[0-9a-f]{3,8}\b|\b(black|white)\b/i;
const SHADOW_TOKEN = /^var\(\s*--shadow(?:-[a-z0-9-]+)?\s*\)$/;
const STRICT_SHADOW_FILES = new Set(['styles/primitives.css', 'styles/layout.css']);

function violation(prop, raw, isStickyOrFixed, rel) {
  const value = stripFallbacks(raw.replace(/!important/i, '').trim());
  if (SPACING_PROP.test(prop)) {
    for (const [, n, unit] of value.matchAll(LENGTH)) {
      const v = Math.abs(parseFloat(n));
      if (v === 0 || (unit === 'px' && v === 1)) continue;
      return 'spacing';
    }
  } else if (RADIUS_PROP.test(prop)) {
    for (const [, n] of value.matchAll(LENGTH)) {
      if (parseFloat(n) !== 0) return 'radius';
    }
  } else if (prop === 'z-index') {
    if (isStickyOrFixed) {
      if (value !== '0' && value !== 'auto' && !/var\(\s*--z-[a-z0-9-]+\s*\)/.test(value)) {
        return 'z-index';
      }
    }
    if (/^-?\d+$/.test(value) && (+value < -1 || +value > 10)) return 'z-index';
  } else if (prop === 'box-shadow') {
    if (STRICT_SHADOW_FILES.has(rel)) {
      if (value !== 'none' && value !== 'inherit' && !SHADOW_TOKEN.test(value)) {
        return 'shadow';
      }
    } else if (LITERAL_COLOR.test(value)) {
      return 'shadow';
    }
  }
  return null;
}

function makeKindMap() {
  const obj = Object.create(null);
  for (const k of KINDS) obj[k] = Object.create(null);
  return obj;
}

const counts = makeKindMap();
const where = makeKindMap();

for (const file of walk(SRC)) {
  const rel = path.relative(SRC, file).split(path.sep).join('/');
  const css = cssOf(file, fs.readFileSync(file, 'utf8'));
  for (const block of collectLeafBlocks(css)) {
    const decls = parseDeclarations(block.text, block.start);
    const isStickyOrFixed = decls.some(
      (d) =>
        d.prop === 'position' &&
        /^(sticky|fixed)$/i.test(d.rawValue.replace(/!important/i, '').trim())
    );
    for (const d of decls) {
      const kind = violation(d.prop, d.rawValue, isStickyOrFixed, rel);
      if (!kind) continue;
      const bucket = counts[kind];
      bucket[rel] = (Object.hasOwn(bucket, rel) ? bucket[rel] : 0) + 1;
      const loc = where[kind];
      if (!Object.hasOwn(loc, rel)) loc[rel] = [];
      loc[rel].push(lineAt(css, d.offset));
    }
  }
}

function toNullProtoBaseline(raw) {
  const out = makeKindMap();
  if (!raw || typeof raw !== 'object') return out;
  for (const k of KINDS) {
    if (!Object.hasOwn(raw, k) || !raw[k] || typeof raw[k] !== 'object') continue;
    for (const [f, n] of Object.entries(raw[k])) {
      out[k][f] = n;
    }
  }
  return out;
}

function readBaseline(allowMissing) {
  try {
    const parsed = JSON.parse(fs.readFileSync(BASELINE, 'utf8'));
    return toNullProtoBaseline(parsed);
  } catch (e) {
    if (e && e.code === 'ENOENT') {
      if (allowMissing) return makeKindMap();
      console.error(
        `check-scales: отсутствует файл храповика ${path.relative(process.cwd(), BASELINE)}`
      );
      process.exit(1);
    }
    throw e;
  }
}

const isUpdate = process.argv.includes('--update');
const baseline = readBaseline(isUpdate);
const total = (k) => Object.values(counts[k]).reduce((a, b) => a + b, 0);

const HINT = Object.assign(Object.create(null), {
  spacing: 'var(--spacing-…)',
  radius: 'var(--radius-…) или 50% для круга',
  'z-index': 'var(--z-…) (обязательно для position: sticky|fixed и слоёв вне -1…10)',
  shadow:
    'var(--shadow) / var(--shadow-…) (в styles/primitives.css и styles/layout.css только токены)'
});

const hardProblems = [];
for (const k of ZERO_TOLERANCE) {
  for (const [f, n] of Object.entries(counts[k]).sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))) {
    hardProblems.push(
      `  [${k} ZERO_TOLERANCE] src/${f}: ${n} → ${HINT[k]}; строки ${where[k][f].join(', ')}`
    );
  }
}
for (const [f, n] of Object.entries(counts.spacing).sort(([a], [b]) =>
  a < b ? -1 : a > b ? 1 : 0
)) {
  if (f.startsWith('styles/')) {
    hardProblems.push(
      `  [spacing styles/*] src/${f}: ${n} → ${HINT.spacing}; строки ${where.spacing[f].join(', ')}`
    );
  }
}

if (isUpdate) {
  if (hardProblems.length > 0) {
    console.error('check-scales: необратимый ZERO_TOLERANCE нарушен — обновление базы отклонено:');
    for (const p of hardProblems) console.error(p);
    process.exit(1);
  }
  const next = Object.create(null);
  for (const k of KINDS) {
    next[k] = Object.create(null);
    if (ZERO_TOLERANCE.has(k)) continue;
    for (const f of Object.keys(counts[k]).sort()) {
      if (k === 'spacing' && f.startsWith('styles/')) continue;
      const n = counts[k][f];
      const prev = Object.hasOwn(baseline[k], f) && baseline[k][f] > 0 ? baseline[k][f] : n;
      // База только снижается: --update не узаконивает новые литералы
      next[k][f] = Math.min(n, prev);
    }
  }
  fs.writeFileSync(BASELINE, JSON.stringify(next, null, 2) + '\n');
  console.log(`check-scales: база обновлена — ${KINDS.map((k) => `${k} ${total(k)}`).join(', ')}`);
  process.exit(0);
}

const problems = [...hardProblems];
let stale = 0;

for (const k of KINDS) {
  for (const [f, n] of Object.entries(baseline[k])) {
    if (ZERO_TOLERANCE.has(k)) {
      problems.push(
        `  [${k} ZERO_TOLERANCE] scales-baseline.json содержит запрещённую запись: ${f}`
      );
      continue;
    }
    if (k === 'spacing' && f.startsWith('styles/')) {
      problems.push(`  [spacing styles/*] scales-baseline.json содержит запрещённую запись: ${f}`);
      continue;
    }
    if (typeof n !== 'number' || !Number.isInteger(n) || n <= 0) {
      problems.push(`  [${k}] scales-baseline.json содержит некорректное значение ${f}: ${n}`);
      continue;
    }
    const actual = Object.hasOwn(counts[k], f) ? counts[k][f] : 0;
    if (actual < n) stale++;
  }
  if (ZERO_TOLERANCE.has(k)) continue;
  for (const [f, n] of Object.entries(counts[k])) {
    if (k === 'spacing' && f.startsWith('styles/')) continue;
    const allowed = Object.hasOwn(baseline[k], f) ? baseline[k][f] : 0;
    if (n > allowed) {
      problems.push(
        `  [${k}] src/${f}: ${n} (было ${allowed}) → ${HINT[k]}; строки ${where[k][f].join(', ')}`
      );
    }
  }
}

if (problems.length > 0) {
  console.error('check-scales: нарушения шкал дизайн-системы:');
  for (const p of problems) console.error(p);
  process.exit(1);
}
if (stale > 0) {
  console.error(
    `check-scales: храповик устарел — база выше факта в ${stale} месте(ах); выполните node scripts/check-scales.cjs --update`
  );
  process.exit(1);
}
console.log(`check-scales: OK (осталось ${KINDS.map((k) => `${k} ${total(k)}`).join(', ')})`);
