/* eslint-disable */
// Страж токенов дизайн-системы: ловит var(--x) на несуществующие
// (молча ломают стили) и устаревшие имена-алиасы в frontend/src.
//  1) var(--x) без запасного значения, где --x нигде не объявлен — ошибка;
//  2) устаревшие алиасы (--primary, --fg-muted, ...) запрещены везде —
//     используйте канонические имена токенов;
//  2а) var(--x, запасное) для токена из :root запрещено — запасное не срабатывает.
// Токены :root собираются из всех буквальных блоков :root { в styles/tokens.css и styles/themes.css.
const fs = require('fs');
const path = require('path');

const SRC = path.join(__dirname, '../src');
const TOKEN_FILES = [path.join(SRC, 'styles/tokens.css'), path.join(SRC, 'styles/themes.css')];
const TOKEN_FILES_SET = new Set(TOKEN_FILES);

const DEPRECATED = {
  '--font-mono': '--font-family-mono',
  '--primary': '--accent',
  '--color-primary': '--accent',
  '--fg-muted': '--fg-dim',
  '--text-muted': '--fg-dim',
  '--text': '--fg-primary',
  '--text-secondary': '--fg-secondary',
  '--bg-surface': '--bg-card',
  '--card-bg': '--bg-card',
  '--bg-secondary': '--bg-elevated',
  '--border-color': '--border',
  '--error': '--danger',
  '--spacing-sm': '--spacing-2',
  '--spacing-xs': '--spacing-1',
  '--space-lg': '--spacing-6'
};

function walk(dir, out = []) {
  for (const e of fs.readdirSync(dir, { withFileTypes: true })) {
    const f = path.join(dir, e.name);
    if (e.isDirectory()) walk(f, out);
    else if (/\.(svelte|css|ts)$/.test(e.name)) out.push(f);
  }
  return out;
}

const files = walk(SRC);
const defined = new Set();
const sources = new Map();
for (const f of files) {
  const s = fs.readFileSync(f, 'utf8');
  sources.set(f, s);
  for (const m of s.matchAll(/(?:^|[\s;{"'`])(--[a-zA-Z0-9-]+)\s*:/g)) defined.add(m[1]);
  for (const m of s.matchAll(/setProperty\(\s*['"](--[a-zA-Z0-9-]+)/g)) defined.add(m[1]);
  for (const m of s.matchAll(/['"`](--[a-zA-Z0-9-]+)['"`]\s*[:,\]]/g)) defined.add(m[1]);
}

// Токены из всех буквальных верхнеуровневых блоков :root { в styles/tokens.css
// и styles/themes.css объявлены всегда — запасное значение у них никогда не
// срабатывает и только вводит в заблуждение (было: var(--radius-sm, 6px) при 4px).
function collectRootTokens(cssFiles) {
  const tokens = new Set();
  const rootRe = /^:root\s*\{/gm;
  for (const file of cssFiles) {
    const css = fs.readFileSync(file, 'utf8');
    rootRe.lastIndex = 0;
    let match;
    while ((match = rootRe.exec(css)) !== null) {
      let depth = 1;
      let idx = match.index + match[0].length;
      const start = idx;
      while (depth > 0 && idx < css.length) {
        if (css[idx] === '{') depth++;
        else if (css[idx] === '}') depth--;
        idx++;
      }
      if (depth === 0) {
        const block = css.slice(start, idx - 1);
        for (const decl of block.matchAll(/(--[a-zA-Z0-9-]+)\s*:/g)) {
          tokens.add(decl[1]);
        }
      }
    }
  }
  return tokens;
}

const ROOT_TOKENS = collectRootTokens(TOKEN_FILES);

const problems = [];
for (const [f, s] of sources) {
  const rel = path.relative(path.join(__dirname, '..'), f);
  const lines = s.split('\n');
  lines.forEach((line, i) => {
    if (TOKEN_FILES_SET.has(f)) {
      for (const d of line.matchAll(/(?:^|[\s;{])(--[a-zA-Z0-9-]+)\s*:/g)) {
        if (DEPRECATED[d[1]]) {
          problems.push(
            `${rel}:${i + 1}: возврат удалённого устаревшего токена ${d[1]} → используйте ${DEPRECATED[d[1]]}`
          );
        }
      }
    }
    for (const m of line.matchAll(/var\(\s*(--[a-zA-Z0-9-]+)\s*([,)])/g)) {
      const name = m[1];
      const hasFallback = m[2] === ',';
      if (hasFallback && ROOT_TOKENS.has(name)) {
        problems.push(
          `${rel}:${i + 1}: у ${name} запасное значение не нужно — токен объявлен в :root`
        );
      } else if (DEPRECATED[name]) {
        problems.push(`${rel}:${i + 1}: устаревший токен ${name} → ${DEPRECATED[name]}`);
      } else if (!defined.has(name) && !hasFallback) {
        problems.push(
          `${rel}:${i + 1}: токен ${name} нигде не объявлен (добавьте в styles/tokens.css или styles/themes.css, либо задайте запасное значение)`
        );
      }
    }
  });
}

// 3) rgba(...) с цветами, у которых есть токены дизайн-системы: акцент,
//    статусы (success/warning/danger/idle/purple) и белые наложения.
//    Вместо них — rgba(var(--accent-rgb), a), color-mix(... var(--success) ...)
//    или --surface-tint*/--border-light. Нейтральный чёрный (тени, подложки
//    модалок) разрешён. Исключения: строки с inset/gradient (блики на
//    тёмных поверхностях), файлы с заведомо тёмным фоном и marker
//    ds-allow-rgba в той же строке.
const RGBA_ALLOW_FILES = new Set([
  'src/components/status/SystemStatusCapsule.svelte',
  'src/components/Skeleton.svelte',
  'src/components/Terminal.svelte'
]);
const TOKEN_RGB = new Set([
  '255,255,255',
  '41,194,240',
  '70,209,138',
  '34,197,94',
  '244,112,127',
  '239,68,68',
  '235,94,85',
  '239,91,107',
  '240,180,80',
  '245,158,11',
  '245,166,35',
  '234,179,8',
  '201,162,58',
  '168,85,247',
  '220,38,38',
  '59,130,246',
  '25,118,210'
]);
for (const [f, s] of sources) {
  if (!f.endsWith('.svelte')) continue;
  const rel = path.relative(path.join(__dirname, '..'), f);
  if (RGBA_ALLOW_FILES.has(rel)) continue;
  s.split('\n').forEach((line, i) => {
    if (/inset|gradient|ds-allow-rgba/.test(line)) return;
    for (const m of line.matchAll(
      /rgba?\(\s*(\d+)\s*,\s*(\d+)\s*,\s*(\d+)\s*(?:,\s*[0-9.]+\s*)?\)/g
    )) {
      if (TOKEN_RGB.has(`${m[1]},${m[2]},${m[3]}`)) {
        problems.push(
          `${rel}:${i + 1}: rgba(${m[1]}, ${m[2]}, ${m[3]}, …) — используйте токены (accent-rgb, color-mix с --success/--danger/--warning, --surface-tint*, --border-light)`
        );
      }
    }
  });
}

if (problems.length) {
  console.error(`check-css-tokens: найдено проблем: ${problems.length}`);
  for (const p of problems) console.error('  ' + p);
  process.exit(1);
}
console.log('check-css-tokens: OK');
