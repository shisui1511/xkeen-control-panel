// Страж бейджей: в панели одна система — .badge (Badge.svelte, StatusBadge.svelte,
// src/styles/primitives.css). Объявления .badge* в src/styles/layout.css запрещены.
//  1) Убранные классы запрещены везде: .chip и .chip-*, .badge-error / -primary / -type /
//     -proxy / -direct / -tag / -secondary, .badge--dot, .badge--icon,
//     .status-badge, .status-pill. Замена: .badge (soft), .badge--tag, .badge--status,
//     тоны .badge-neutral / -emphasis / -info / -success / -warning / -danger.
//  2) Системный список SYSTEM считывается напрямую из src/styles/primitives.css.
//  3) Храповик своих бейджей: класс с badge / chip / pill в имени, объявленный в <style>
//     компонента, — это ещё одна система бейджей. Старые такие классы записаны по файлам в
//     scripts/badges-baseline.json; храповик строгий (stale > 0, <= 0 или отсутствие файла
//     без --update = exit 1). Переопределять системные классы под место — можно.
//     После чистки: node scripts/check-badges.cjs --update (снижает базу).
const fs = require('fs');
const path = require('path');

const SRC = path.join(__dirname, '../src');
const PRIMITIVES_CSS = path.join(SRC, 'styles/primitives.css');
const BASELINE = path.join(__dirname, 'badges-baseline.json');

const FORBIDDEN_SYSTEM = new Set(['badge--dot', 'badge--icon']);
const REMOVED =
  /^(chip|chip-(success|warning|danger|info|default)|chip--[a-z]+|badge-(error|primary|type|proxy|direct|tag|secondary)|badge--(dot|icon)|status-badge|status-badge-dot|status-pill(-[a-z-]+)?)$/;
const BADGE_LIKE = /(^|-)(badge|badges|chip|chips|pill|pills)(-|$)/;

function walk(dir, out = []) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    if (entry.isSymbolicLink()) continue;
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) walk(full, out);
    else if (entry.isFile() && /\.(svelte|css|ts)$/.test(entry.name)) out.push(full);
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
    const after = lower[open + 6];
    if (after && !/>|\s|\//.test(after)) {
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

function stripStyleBlocksPreserveLines(text) {
  const lower = text.toLowerCase();
  let out = '';
  let pos = 0;
  while (pos < text.length) {
    const open = lower.indexOf('<style', pos);
    if (open === -1) {
      out += text.slice(pos);
      break;
    }
    const after = lower[open + 6];
    if (after && !/>|\s|\//.test(after)) {
      out += text.slice(pos, open + 6);
      pos = open + 6;
      continue;
    }
    const gt = text.indexOf('>', open + 6);
    if (gt === -1) {
      out += text.slice(pos);
      break;
    }
    const close = lower.indexOf('</style>', gt + 1);
    if (close === -1) {
      out += text.slice(pos, open) + preserveNewlines(text, open, text.length);
      break;
    }
    out += text.slice(pos, open) + preserveNewlines(text, open, close + 8);
    pos = close + 8;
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

// Линейный сбор селекторов CSS (текст перед '{', пропуская @-правила)
function extractSelectors(css) {
  const selectors = [];
  let start = 0;
  let afterOpenBrace = false;
  for (let i = 0; i < css.length; i++) {
    const ch = css[i];
    if (ch === '{') {
      const sel = css.slice(start, i);
      if (!/^\s*@/.test(sel)) {
        selectors.push({ text: sel, offset: start, afterOpenBrace });
      }
      start = i + 1;
      afterOpenBrace = true;
    } else if (ch === '}' || ch === ';') {
      start = i + 1;
      afterOpenBrace = false;
    }
  }
  return selectors;
}

function isIdentChar(code) {
  return (
    (code >= 65 && code <= 90) ||
    (code >= 97 && code <= 122) ||
    (code >= 48 && code <= 57) ||
    code === 45 ||
    code === 95
  );
}

function isAsciiLetter(code) {
  return (code >= 65 && code <= 90) || (code >= 97 && code <= 122);
}

function extractClassNamesFromSelector(selText, baseOffset) {
  const out = [];
  for (let i = 0; i < selText.length; i++) {
    if (selText[i] !== '.') continue;
    if (i + 1 >= selText.length || !isAsciiLetter(selText.charCodeAt(i + 1))) continue;
    let end = i + 2;
    while (end < selText.length && isIdentChar(selText.charCodeAt(end))) end++;
    out.push({ name: selText.slice(i + 1, end), offset: baseOffset + i });
    i = end - 1;
  }
  return out;
}

function loadSystemBadges() {
  const css = stripCssCommentsPreserveLines(fs.readFileSync(PRIMITIVES_CSS, 'utf8'));
  const system = new Set();
  for (const sel of extractSelectors(css)) {
    for (const cls of extractClassNamesFromSelector(sel.text, sel.offset)) {
      if (cls.name === 'badge' || cls.name.startsWith('badge-')) {
        system.add(cls.name);
      }
    }
  }
  for (const forbidden of FORBIDDEN_SYSTEM) {
    system.delete(forbidden);
  }
  return system;
}

// Линейный сканер строковых литералов, class="…" и class:name без backtracking-регулярок
function scanMarkupAndStrings(text) {
  const tokens = [];
  let i = 0;
  const len = text.length;
  while (i < len) {
    // class="…"
    if (text.startsWith('class="', i) && (i === 0 || !isIdentChar(text.charCodeAt(i - 1)))) {
      const start = i + 7;
      let j = start;
      let depth = 0;
      while (j < len && (depth > 0 || text[j] !== '"')) {
        if (text[j] === '{') depth++;
        else if (text[j] === '}' && depth > 0) depth--;
        j++;
      }
      const raw = text.slice(start, j);
      let cleaned = '';
      let brace = 0;
      for (let k = 0; k < raw.length; k++) {
        if (raw[k] === '{') brace++;
        else if (raw[k] === '}' && brace > 0) brace--;
        else if (brace === 0) cleaned += raw[k];
        else cleaned += ' ';
      }
      for (const tok of cleaned.split(/\s+/)) {
        if (tok) tokens.push({ token: tok, offset: i, fromString: false });
      }
      i = j + 1;
      continue;
    }

    // class:name
    if (text.startsWith('class:', i) && (i === 0 || !isIdentChar(text.charCodeAt(i - 1)))) {
      let j = i + 6;
      while (j < len && isIdentChar(text.charCodeAt(j))) j++;
      if (j > i + 6) {
        tokens.push({ token: text.slice(i + 6, j), offset: i, fromString: false });
      }
      i = j;
      continue;
    }

    // Строковые литералы '…', "…", `…` (в пределах одной строки)
    const ch = text[i];
    if (ch === "'" || ch === '"' || ch === '`') {
      let j = i + 1;
      let value = '';
      while (j < len && text[j] !== ch && text[j] !== '\n') {
        if (text[j] === '\\' && j + 1 < len) {
          j += 2;
          continue;
        }
        value += text[j];
        j++;
      }
      if (j < len && text[j] === ch) {
        for (const tok of value.split(/\s+/)) {
          if (tok) tokens.push({ token: tok, offset: i, fromString: true });
        }
        i = j + 1;
        continue;
      }
    }
    i++;
  }
  return tokens;
}

const SYSTEM = loadSystemBadges();
const problems = [];
if (SYSTEM.size === 0) {
  problems.push('  src/styles/primitives.css: не найдены системные классы .badge*');
}

const counts = Object.create(null);
const where = Object.create(null);

for (const file of walk(SRC)) {
  const rel = path.relative(SRC, file).split(path.sep).join('/');
  const text = fs.readFileSync(file, 'utf8');
  const isPrimitives = rel === 'styles/primitives.css';
  const isLayout = rel === 'styles/layout.css';

  let css = '';
  if (file.endsWith('.svelte')) css = extractStyleCssPreserveLines(text);
  else if (file.endsWith('.css')) css = text;
  css = stripCssCommentsPreserveLines(css);

  for (const sel of extractSelectors(css)) {
    for (const cls of extractClassNamesFromSelector(sel.text, sel.offset)) {
      const name = cls.name;
      if (REMOVED.test(name)) {
        problems.push(
          `  src/${rel}:${lineAt(css, cls.offset)}: убранный класс .${name} → система .badge`
        );
      } else if (isLayout && (name === 'badge' || name.startsWith('badge-'))) {
        problems.push(
          `  src/${rel}:${lineAt(css, cls.offset)}: объявление .${name} запрещено в styles/layout.css (владелец — styles/primitives.css)`
        );
      } else if (
        !isPrimitives &&
        !sel.afterOpenBrace &&
        file.endsWith('.svelte') &&
        BADGE_LIKE.test(name) &&
        !SYSTEM.has(name)
      ) {
        counts[rel] = (Object.hasOwn(counts, rel) ? counts[rel] : 0) + 1;
        if (!Object.hasOwn(where, rel)) where[rel] = [];
        where[rel].push(`${lineAt(css, cls.offset)} .${name}`);
      }
    }
  }

  if (!file.endsWith('.css')) {
    const scan = file.endsWith('.svelte') ? stripStyleBlocksPreserveLines(text) : text;
    for (const item of scanMarkupAndStrings(scan)) {
      // голое «chip» в JS-строке — не обязательно класс; проверяем его только в class="…"
      if (item.token === 'chip' && item.fromString) continue;
      if (REMOVED.test(item.token)) {
        problems.push(
          `  src/${rel}:${lineAt(scan, item.offset)}: убранный класс ${item.token} → система .badge`
        );
      }
    }
  }
}

function readBaseline(allowMissing) {
  try {
    const raw = JSON.parse(fs.readFileSync(BASELINE, 'utf8'));
    const out = Object.create(null);
    if (raw && typeof raw === 'object') {
      for (const [f, n] of Object.entries(raw)) out[f] = n;
    }
    return out;
  } catch (e) {
    if (e && e.code === 'ENOENT') {
      if (allowMissing) return Object.create(null);
      console.error(
        `check-badges: отсутствует файл храповика ${path.relative(process.cwd(), BASELINE)}`
      );
      process.exit(1);
    }
    throw e;
  }
}

const isUpdate = process.argv.includes('--update');
const baseline = readBaseline(isUpdate);
const total = Object.values(counts).reduce((a, b) => a + b, 0);

if (isUpdate) {
  const next = Object.create(null);
  for (const f of Object.keys(counts).sort()) {
    const n = counts[f];
    const prev = Object.hasOwn(baseline, f) && baseline[f] > 0 ? baseline[f] : n;
    next[f] = Math.min(n, prev);
  }
  fs.writeFileSync(BASELINE, JSON.stringify(next, null, 2) + '\n');
  console.log(
    `check-badges: база обновлена, своих бейджей ${Object.values(next).reduce((a, b) => a + b, 0)}`
  );
  process.exit(problems.length ? 1 : 0);
}

let stale = 0;
for (const [f, n] of Object.entries(baseline)) {
  if (typeof n !== 'number' || !Number.isInteger(n) || n <= 0) {
    problems.push(`  badges-baseline.json содержит некорректное значение ${f}: ${n}`);
    continue;
  }
  const actual = Object.hasOwn(counts, f) ? counts[f] : 0;
  if (actual < n) stale++;
}

for (const [f, n] of Object.entries(counts)) {
  const allowed = Object.hasOwn(baseline, f) ? baseline[f] : 0;
  if (n > allowed) {
    problems.push(
      `  src/${f}: своих классов-бейджей ${n} (было ${allowed}) — используйте Badge / .badge; ${where[f].join(', ')}`
    );
  }
}

if (problems.length > 0) {
  console.error('check-badges: бейджи в обход системы .badge:');
  for (const p of problems) console.error(p);
  process.exit(1);
}
if (stale > 0) {
  console.error(
    `check-badges: храповик устарел — база выше факта в ${stale} файл(ах); выполните node scripts/check-badges.cjs --update`
  );
  process.exit(1);
}
console.log(`check-badges: OK (своих бейджей осталось ${total})`);
