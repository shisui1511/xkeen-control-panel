// Храповик встроенных стилей: оформление живёт в классах (<style> компонента или
// src/styles/primitives.css и src/styles/layout.css), а не в атрибуте style="…" разметки.
// Статичный style="…" (без {выражений}) прячет значения от токенов и стражей дизайн-системы
// и не переопределяется темой.
// Разрешены: style с выражением ({…}) и директивы style:prop — это данные (ширина полосы,
// позиция), а не оформление.
// Оставшиеся статичные атрибуты записаны по файлам в scripts/inline-styles-baseline.json.
// Храповик строгий: устаревшая база (stale > 0), невалидные записи (<= 0) или отсутствие
// файла без --update завершаются с exit 1.
// После чистки: node scripts/check-inline-styles.cjs --update (снижает базу).
const fs = require('fs');
const path = require('path');

const SRC = path.join(__dirname, '../src');
const BASELINE = path.join(__dirname, 'inline-styles-baseline.json');
const STATIC_STYLE = /\sstyle=(["'])([\s\S]*?)\1/g;

function walk(dir, out = []) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    if (entry.isSymbolicLink()) continue;
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) walk(full, out);
    else if (entry.isFile() && entry.name.endsWith('.svelte')) out.push(full);
  }
  return out;
}

function toAsciiLower(text) {
  return text.replace(/[A-Z]/g, (ch) => ch.toLowerCase());
}

function isAsciiLetter(code) {
  return (code >= 65 && code <= 90) || (code >= 97 && code <= 122);
}

function isTagNameChar(code) {
  return (
    isAsciiLetter(code) ||
    (code >= 48 && code <= 57) ||
    code === 45 || // -
    code === 46 || // .
    code === 58 || // :
    code === 95 // _
  );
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

function findHtmlTagEnd(text, from) {
  let quote = '';
  let braceDepth = 0;
  for (let i = from; i < text.length; i++) {
    const ch = text[i];
    if (braceDepth > 0) {
      if (quote) {
        if (ch === '\\') {
          i++;
        } else if (ch === quote) {
          quote = '';
        }
      } else if (ch === '"' || ch === "'" || ch === '`') {
        quote = ch;
      } else if (ch === '{') {
        braceDepth++;
      } else if (ch === '}') {
        braceDepth--;
      }
      continue;
    }

    if (quote) {
      if (ch === quote) quote = '';
    } else if (ch === '"' || ch === "'") {
      quote = ch;
    } else if (ch === '{') {
      braceDepth = 1;
    } else if (ch === '>') {
      return i;
    } else if (ch === '<' || ch === '}') {
      return -1;
    }
  }
  return -1;
}

function matchTargetTag(lower, lt, tags) {
  for (const tag of tags) {
    if (!lower.startsWith(tag, lt + 1)) continue;
    const afterOpen = lower[lt + 1 + tag.length];
    if (afterOpen && isTagBoundary(afterOpen)) return tag;
  }
  return null;
}

function stripTagBlocks(text, tagNames) {
  const tags = (Array.isArray(tagNames) ? tagNames : [tagNames]).map((t) => toAsciiLower(t));
  if (tags.length === 0) return text;

  const lower = toAsciiLower(text);
  const out = [];
  let copyFrom = 0;
  let pos = 0;

  while (pos < text.length) {
    const lt = text.indexOf('<', pos);
    if (lt === -1) break;

    // Не воспринимаем <script>/<style> внутри HTML-комментария <!-- ... -->
    if (text.startsWith('<!--', lt)) {
      const commentEnd = text.indexOf('-->', lt + 4);
      if (commentEnd === -1) break;
      pos = commentEnd + 3;
      continue;
    }

    const tag = matchTargetTag(lower, lt, tags);
    if (tag) {
      const openEnd = findTagEnd(text, lt + 1 + tag.length);
      if (openEnd === -1) {
        out.push(text.slice(copyFrom, lt), '\n'.repeat(countNewlines(text.slice(lt))));
        copyFrom = text.length;
        break;
      }

      if (text[openEnd - 1] === '/') {
        out.push(text.slice(copyFrom, lt), '\n'.repeat(countNewlines(text.slice(lt, openEnd + 1))));
        pos = openEnd + 1;
        copyFrom = pos;
        continue;
      }

      const closePrefix = '</' + tag;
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
        const closeEnd = findTagEnd(text, closeIdx + closePrefix.length);
        if (closeEnd === -1) break;
        blockEnd = closeEnd + 1;
        break;
      }

      if (blockEnd === -1) {
        out.push(text.slice(copyFrom, lt), '\n'.repeat(countNewlines(text.slice(lt))));
        copyFrom = text.length;
        break;
      }

      out.push(text.slice(copyFrom, lt), '\n'.repeat(countNewlines(text.slice(lt, blockEnd))));
      pos = blockEnd;
      copyFrom = pos;
      continue;
    }

    if (lt + 1 < text.length && isAsciiLetter(text.charCodeAt(lt + 1))) {
      let nameEnd = lt + 2;
      while (nameEnd < text.length && isTagNameChar(text.charCodeAt(nameEnd))) {
        nameEnd++;
      }
      if (nameEnd < text.length && isTagBoundary(text[nameEnd])) {
        const tagEnd = findHtmlTagEnd(text, nameEnd);
        if (tagEnd !== -1) {
          pos = tagEnd + 1;
          continue;
        }
      }
    }

    pos = lt + 1;
  }

  if (copyFrom < text.length) {
    out.push(text.slice(copyFrom));
  }
  return out.join('');
}

function markup(text) {
  // Скрипт и стиль компонента не проверяются: style="…" в строках шаблонов JS — не атрибут
  return stripTagBlocks(text, ['script', 'style']);
}

function toNullProtoBaseline(raw) {
  const out = Object.create(null);
  if (raw && typeof raw === 'object') {
    for (const [f, n] of Object.entries(raw)) out[f] = n;
  }
  return out;
}

// База читается напрямую без предварительной проверки существования (без TOCTOU):
// при allowMissing=true отсутствие файла (ENOENT) даёт пустую базу, иначе ошибка пробрасывается.
function readBaseline(filePath = BASELINE, allowMissing = true) {
  try {
    return toNullProtoBaseline(JSON.parse(fs.readFileSync(filePath, 'utf8')));
  } catch (err) {
    if (err?.code === 'ENOENT' && allowMissing) return Object.create(null);
    throw err;
  }
}

function main() {
  const counts = Object.create(null);
  const where = Object.create(null);
  for (const file of walk(SRC)) {
    const rel = path.relative(SRC, file).split(path.sep).join('/');
    const text = markup(fs.readFileSync(file, 'utf8'));
    let m;
    STATIC_STYLE.lastIndex = 0;
    while ((m = STATIC_STYLE.exec(text)) !== null) {
      if (m[2].includes('{')) continue;
      counts[rel] = (Object.hasOwn(counts, rel) ? counts[rel] : 0) + 1;
      if (!Object.hasOwn(where, rel)) where[rel] = [];
      where[rel].push(text.slice(0, m.index).split('\n').length);
    }
  }

  const isUpdate = process.argv.includes('--update');
  let baseline;
  try {
    baseline = readBaseline(BASELINE, isUpdate);
  } catch (err) {
    if (err?.code === 'ENOENT') {
      console.error(
        `check-inline-styles: отсутствует файл храповика ${path.relative(process.cwd(), BASELINE)}`
      );
      process.exit(1);
    }
    throw err;
  }

  if (isUpdate) {
    const next = Object.create(null);
    for (const f of Object.keys(counts).sort()) {
      const n = counts[f];
      const prev = Object.hasOwn(baseline, f) && baseline[f] > 0 ? baseline[f] : n;
      // База только снижается: --update не узаконивает новые атрибуты
      next[f] = Math.min(n, prev);
    }
    fs.writeFileSync(BASELINE, JSON.stringify(next, null, 2) + '\n');
    const total = Object.values(next).reduce((a, b) => a + b, 0);
    console.log(`check-inline-styles: база обновлена, всего ${total}`);
    process.exit(0);
  }

  const problems = [];
  let stale = 0;
  for (const [f, n] of Object.entries(baseline)) {
    if (typeof n !== 'number' || !Number.isInteger(n) || n <= 0) {
      problems.push(`  inline-styles-baseline.json содержит некорректное значение ${f}: ${n}`);
      continue;
    }
    const actual = Object.hasOwn(counts, f) ? counts[f] : 0;
    if (actual < n) stale++;
  }
  for (const [f, n] of Object.entries(counts)) {
    const allowed = Object.hasOwn(baseline, f) ? baseline[f] : 0;
    if (n > allowed) {
      problems.push(`  src/${f}: ${n} (было ${allowed}), строки ${where[f].join(', ')}`);
    }
  }
  if (problems.length > 0) {
    console.error('check-inline-styles: новый статичный style="…" в разметке — вынесите в класс:');
    for (const p of problems) console.error(p);
    process.exit(1);
  }
  if (stale > 0) {
    console.error(
      `check-inline-styles: храповик устарел — база выше факта в ${stale} файл(ах); выполните node scripts/check-inline-styles.cjs --update`
    );
    process.exit(1);
  }
  const total = Object.values(counts).reduce((a, b) => a + b, 0);
  console.log(`check-inline-styles: OK (осталось ${total})`);
}

if (require.main === module) main();

module.exports = { stripTagBlocks, markup, readBaseline };
