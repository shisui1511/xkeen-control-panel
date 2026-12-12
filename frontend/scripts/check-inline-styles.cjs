/* eslint-disable */
// Храповик встроенных стилей: оформление живёт в классах (стиль компонента или global.css),
// а не в атрибуте style="…" разметки. Статичный style="…" (без {выражений}) прячет значения
// от токенов и стражей дизайн-системы и не переопределяется темой.
// Разрешены: style с выражением ({…}) и директивы style:prop — это данные (ширина полосы,
// позиция), а не оформление.
// Старый код ещё содержит такие атрибуты: их число по файлам записано в
// scripts/inline-styles-baseline.json. Число в файле может только уменьшаться; новый файл —
// ноль. После чистки: node scripts/check-inline-styles.cjs --update (снижает базу).
const fs = require('fs');
const path = require('path');

const SRC = path.join(__dirname, '../src');
const BASELINE = path.join(__dirname, 'inline-styles-baseline.json');
const STATIC_STYLE = /\sstyle="([^"]*)"/g;

function walk(dir, out = []) {
  for (const e of fs.readdirSync(dir, { withFileTypes: true })) {
    const f = path.join(dir, e.name);
    if (e.isDirectory()) walk(f, out);
    else if (e.name.endsWith('.svelte')) out.push(f);
  }
  return out;
}

function isTagBoundary(ch) {
  return (
    ch === '>' ||
    ch === '/' ||
    ch === ' ' ||
    ch === '\t' ||
    ch === '\n' ||
    ch === '\r' ||
    ch === '\f'
  );
}

function countNewlines(str) {
  let n = 0;
  for (let i = 0; i < str.length; i++) {
    if (str.charCodeAt(i) === 10) n++;
  }
  return n;
}

function findTagEnd(text, from) {
  let quote = '';
  for (let i = from; i < text.length; i++) {
    const ch = text[i];
    if (quote) {
      if (ch === quote) quote = '';
    } else if (ch === '"' || ch === "'") {
      quote = ch;
    } else if (ch === '>') {
      return i;
    }
  }
  return -1;
}

function stripTagBlocks(text, tagName) {
  const lower = text.toLowerCase();
  const openPrefix = '<' + tagName.toLowerCase();
  const closePrefix = '</' + tagName.toLowerCase();
  const out = [];
  let pos = 0;

  while (pos < text.length) {
    const start = lower.indexOf(openPrefix, pos);
    if (start === -1) {
      out.push(text.slice(pos));
      break;
    }

    // Не воспринимаем <script>/<style> внутри HTML-комментария <!-- ... -->
    const commentStart = lower.indexOf('<!--', pos);
    if (commentStart !== -1 && commentStart < start) {
      const commentEnd = lower.indexOf('-->', commentStart + 4);
      if (commentEnd === -1) {
        out.push(text.slice(pos));
        break;
      }
      out.push(text.slice(pos, commentEnd + 3));
      pos = commentEnd + 3;
      continue;
    }

    const afterOpen = lower[start + openPrefix.length];
    if (!afterOpen || !isTagBoundary(afterOpen)) {
      out.push(text.slice(pos, start + openPrefix.length));
      pos = start + openPrefix.length;
      continue;
    }

    const openEnd = findTagEnd(text, start + openPrefix.length);
    if (openEnd === -1) {
      // Незакрытый открывающий тег до конца файла — вырезаем хвост с сохранением \n
      out.push(text.slice(pos, start), '\n'.repeat(countNewlines(text.slice(start))));
      break;
    }

    // Самозакрывающийся тег вида <script ... />
    if (text[openEnd - 1] === '/') {
      out.push(text.slice(pos, start), '\n'.repeat(countNewlines(text.slice(start, openEnd + 1))));
      pos = openEnd + 1;
      continue;
    }

    // Закрывающий тег </tagName ...> в любом регистре, с пробелами/атрибутами перед '>'
    let searchFrom = openEnd + 1;
    let blockEnd = -1;
    while (searchFrom < text.length) {
      const closeIdx = lower.indexOf(closePrefix, searchFrom);
      if (closeIdx === -1) break;
      const afterClose = lower[closeIdx + closePrefix.length];
      if (!afterClose || !isTagBoundary(afterClose)) {
        searchFrom = closeIdx + closePrefix.length;
        continue;
      }
      const closeEnd = lower.indexOf('>', closeIdx + closePrefix.length);
      if (closeEnd === -1) break;
      blockEnd = closeEnd + 1;
      break;
    }

    if (blockEnd === -1) {
      // Незакрытый блок <script>/<style> до конца файла — вырезаем с сохранением \n
      out.push(text.slice(pos, start), '\n'.repeat(countNewlines(text.slice(start))));
      break;
    }

    out.push(text.slice(pos, start), '\n'.repeat(countNewlines(text.slice(start, blockEnd))));
    pos = blockEnd;
  }

  return out.join('');
}

function markup(text) {
  // Скрипт и стиль компонента не проверяются: style="…" в строках шаблонов JS — не атрибут
  return stripTagBlocks(stripTagBlocks(text, 'script'), 'style');
}

// База читается напрямую без предварительной проверки существования (без TOCTOU):
// отсутствие файла (ENOENT) даёт пустую базу, прочие ошибки пробрасываются.
function readBaseline(filePath = BASELINE) {
  try {
    return JSON.parse(fs.readFileSync(filePath, 'utf8'));
  } catch (err) {
    if (err?.code === 'ENOENT') return {};
    throw err;
  }
}

function main() {
  const counts = {};
  const where = {};
  for (const file of walk(SRC)) {
    const rel = path.relative(SRC, file).split(path.sep).join('/');
    const text = markup(fs.readFileSync(file, 'utf8'));
    let m;
    STATIC_STYLE.lastIndex = 0;
    while ((m = STATIC_STYLE.exec(text))) {
      if (m[1].includes('{')) continue;
      counts[rel] = (counts[rel] || 0) + 1;
      (where[rel] ||= []).push(text.slice(0, m.index).split('\n').length);
    }
  }

  const baseline = readBaseline();

  if (process.argv.includes('--update')) {
    const next = {};
    for (const [f, n] of Object.entries(counts).sort()) {
      // База только снижается: --update не узаконивает новые атрибуты
      next[f] = Math.min(n, baseline[f] ?? n);
    }
    fs.writeFileSync(BASELINE, JSON.stringify(next, null, 2) + '\n');
    const total = Object.values(next).reduce((a, b) => a + b, 0);
    console.log(`check-inline-styles: база обновлена, всего ${total}`);
    process.exit(0);
  }

  const problems = [];
  for (const [f, n] of Object.entries(counts)) {
    const allowed = baseline[f] ?? 0;
    if (n > allowed)
      problems.push(`  src/${f}: ${n} (было ${allowed}), строки ${where[f].join(', ')}`);
  }
  if (problems.length > 0) {
    console.error('check-inline-styles: новый статичный style="…" в разметке — вынесите в класс:');
    for (const p of problems) console.error(p);
    process.exit(1);
  }
  const total = Object.values(counts).reduce((a, b) => a + b, 0);
  const stale = Object.entries(baseline).filter(([f, n]) => (counts[f] ?? 0) < n);
  console.log(
    `check-inline-styles: OK (осталось ${total})` +
      (stale.length ? `; база выше факта в ${stale.length} файл(ах) — обновите --update` : '')
  );
}

if (require.main === module) main();

module.exports = { stripTagBlocks, markup, readBaseline };
