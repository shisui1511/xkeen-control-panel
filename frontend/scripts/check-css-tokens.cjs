// Страж токенов дизайн-системы 3.0 (4-слойная архитектура CSS):
//  1) ровно 4 плоских @import в src/styles/global.css и 0 импортов global.css в .svelte;
//  2) var(--x) без запасного значения, где --x нигде не объявлен — ошибка;
//  3) все удалённые фантомные и устаревшие токены (DEPRECATED + --code-*) запрещены;
//  4) var(--x, запасное) для токена из :root (tokens.css + themes.css) запрещено;
//  5) color: var(--fg-faint) запрещён (используйте --fg-dim / --fg-terminal-dim);
//  6) запрет layout/paint containment (включая шорткат container), transform/translate/scale/rotate,
//     filter, backdrop-filter на каркасных обёртках (.dashboard-layout, .main-content, .container,
//     .page-sections, .card) в styles/*.css и *.svelte;
//  7) запрет селекторов [data-theme/scheme/accent/density] в styles/primitives.css и styles/layout.css;
//  8) автоматическая сверка всех упомянутых --токенов в frontend/DESIGN_SYSTEM.md с tokens.css + themes.css.
const fs = require('fs');
const path = require('path');

const FRONTEND_ROOT = path.join(__dirname, '..');
const SRC = path.join(FRONTEND_ROOT, 'src');
const STYLES_DIR = path.join(SRC, 'styles');
const GLOBAL = path.join(STYLES_DIR, 'global.css');
const TOKENS_CSS = path.join(STYLES_DIR, 'tokens.css');
const THEMES_CSS = path.join(STYLES_DIR, 'themes.css');
const DESIGN_SYSTEM_MD = path.join(FRONTEND_ROOT, 'DESIGN_SYSTEM.md');

const EXPECTED_GLOBAL_IMPORTS = [
  './tokens.css',
  './themes.css',
  './primitives.css',
  './layout.css'
];

const DEPRECATED = Object.assign(Object.create(null), {
  '--primary': '--accent',
  '--color-primary': '--accent',
  '--fg-muted': '--fg-dim',
  '--text-muted': '--fg-dim',
  '--text': '--fg-primary',
  '--text-secondary': '--fg-secondary',
  '--bg-surface': '--bg-card',
  '--card-bg': '--bg-card',
  '--bg-secondary': '--bg-elevated',
  '--bg-hover': '--hover',
  '--bg-input': '--bg-elevated',
  '--bg-card-hover': '--bg-elevated',
  '--bg-surface-elevated': '--bg-elevated',
  '--bg-card-subtle': '--surface-tint',
  '--bg-surface-active': '--accent-soft',
  '--border-color': '--border',
  '--border-subtle': '--border',
  '--border-hover': '--border-strong',
  '--border-focus': '--accent',
  '--accent-border': '--accent-line',
  '--accent-dim': '--accent-2',
  '--error': '--danger',
  '--font-mono': '--font-family-mono',
  '--idle': '--fg-dim',
  '--purple-bg': 'color-mix(in srgb, var(--purple) 14%, transparent)',
  '--purple-border': 'color-mix(in srgb, var(--purple) 35%, transparent)',
  '--z-overlay': '--z-modal',
  '--font-size-table': '--font-size-sm',
  '--spacing-sm': '--spacing-2',
  '--spacing-xs': '--spacing-1',
  '--space-lg': '--spacing-6'
});

const SHELL_CLASSES = new Set([
  '.dashboard-layout',
  '.main-content',
  '.container',
  '.page-sections',
  '.card'
]);

function walk(dir, out = []) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    if (entry.isSymbolicLink()) continue;
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) walk(full, out);
    else if (entry.isFile() && /\.(svelte|css|ts)$/.test(entry.name)) out.push(full);
  }
  return out;
}

// Линейное удаление /* ... */ комментариев с сохранением переносов строк для точных номеров строк.
function stripCssCommentsPreserveLines(css) {
  let out = '';
  let i = 0;
  const len = css.length;
  while (i < len) {
    if (css[i] === '/' && css[i + 1] === '*') {
      const end = css.indexOf('*/', i + 2);
      const stop = end === -1 ? len : end + 2;
      for (let j = i; j < stop; j++) {
        out += css[j] === '\n' ? '\n' : ' ';
      }
      i = stop;
    } else {
      out += css[i];
      i++;
    }
  }
  return out;
}

function stripMediaPrint(css) {
  let out = '';
  let i = 0;
  const len = css.length;
  while (i < len) {
    const idx = css.indexOf('@media', i);
    if (idx === -1) {
      out += css.slice(i);
      break;
    }
    const brace = css.indexOf('{', idx + 6);
    if (brace === -1) {
      out += css.slice(i);
      break;
    }
    const prelude = css
      .slice(idx + 6, brace)
      .trim()
      .toLowerCase();
    if (prelude === 'print') {
      out += css.slice(i, idx);
      let depth = 1;
      let j = brace + 1;
      while (j < len && depth > 0) {
        if (css[j] === '{') depth++;
        else if (css[j] === '}') depth--;
        j++;
      }
      i = j;
    } else {
      out += css.slice(i, brace + 1);
      i = brace + 1;
    }
  }
  return out;
}

function extractRootBlocks(css) {
  const blocks = [];
  const len = css.length;
  let i = 0;
  let selStart = 0;
  while (i < len) {
    const ch = css[i];
    if (ch === '{') {
      const rawSel = css.slice(selStart, i).trim();
      const blockStart = i + 1;
      let depth = 1;
      let j = blockStart;
      while (j < len && depth > 0) {
        if (css[j] === '{') depth++;
        else if (css[j] === '}') depth--;
        j++;
      }
      const body = css.slice(blockStart, j - 1);
      const selectors = rawSel.split(',').map((s) => s.replace(/\s+/g, ' ').trim());
      if (selectors.includes(':root')) {
        blocks.push(body);
      }
      i = j;
      selStart = j;
      continue;
    }
    if (ch === ';') selStart = i + 1;
    i++;
  }
  return blocks.join('\n');
}

function extractStyleBlocksWithOffsets(content) {
  const blocks = [];
  const lower = content.toLowerCase();
  let pos = 0;
  while (pos < content.length) {
    const open = lower.indexOf('<style', pos);
    if (open === -1) break;
    const gt = content.indexOf('>', open + 6);
    if (gt === -1) break;
    const close = lower.indexOf('</style>', gt + 1);
    if (close === -1) break;
    blocks.push({ text: content.slice(gt + 1, close), offset: gt + 1 });
    pos = close + 8;
  }
  return blocks;
}

function lineAt(text, idx) {
  return text.slice(0, idx).split('\n').length;
}

function getDeprecatedReplacement(name) {
  if (Object.hasOwn(DEPRECATED, name)) return DEPRECATED[name];
  if (name.startsWith('--code-')) return '--cm-* / --fg-terminal*';
  return null;
}

function checkGlobalImports(globalSrc, problems) {
  const stripped = stripCssCommentsPreserveLines(globalSrc);
  if (/\b@layer\b/i.test(stripped)) {
    problems.push('src/styles/global.css: запрещён @layer — используйте 4 плоских @import');
  }
  const statements = stripped
    .split(';')
    .map((s) => s.trim())
    .filter((s) => s.length > 0);
  const foundImports = [];
  for (const stmt of statements) {
    const m = /^@import\s+['"]([^'"]+)['"]$/.exec(stmt);
    if (!m) {
      problems.push(
        `src/styles/global.css: допускаются только 4 плоских @import без собственных правил (найдено: ${stmt.slice(0, 60)})`
      );
    } else {
      foundImports.push(m[1]);
    }
  }
  const exactMatch =
    foundImports.length === EXPECTED_GLOBAL_IMPORTS.length &&
    foundImports.every((imp, idx) => imp === EXPECTED_GLOBAL_IMPORTS[idx]);
  if (!exactMatch) {
    problems.push(
      `src/styles/global.css: ожидаются ровно 4 @import (${EXPECTED_GLOBAL_IMPORTS.join(' -> ')}), найдено: ${foundImports.join(' -> ') || 'пусто'}`
    );
  }
}

function splitTopLevel(input, delimiterRe) {
  const out = [];
  let paren = 0;
  let bracket = 0;
  let quote = '';
  let start = 0;
  for (let i = 0; i < input.length; i++) {
    const ch = input[i];
    if (quote) {
      if (ch === '\\') i++;
      else if (ch === quote) quote = '';
      continue;
    }
    if (ch === '"' || ch === "'") quote = ch;
    else if (ch === '(') paren++;
    else if (ch === ')' && paren > 0) paren--;
    else if (ch === '[') bracket++;
    else if (ch === ']' && bracket > 0) bracket--;
    else if (paren === 0 && bracket === 0 && delimiterRe.test(ch)) {
      const seg = input.slice(start, i).trim();
      if (seg) out.push(seg);
      start = i + 1;
    }
  }
  const tail = input.slice(start).trim();
  if (tail) out.push(tail);
  return out;
}

function unwrapGlobalPseudo(sel) {
  let out = '';
  let i = 0;
  while (i < sel.length) {
    if (sel.startsWith(':global(', i)) {
      i += ':global('.length;
      let depth = 1;
      let quote = '';
      const start = i;
      while (i < sel.length && depth > 0) {
        const ch = sel[i];
        if (quote) {
          if (ch === '\\') i++;
          else if (ch === quote) quote = '';
        } else if (ch === '"' || ch === "'") {
          quote = ch;
        } else if (ch === '(') {
          depth++;
        } else if (ch === ')') {
          depth--;
        }
        i++;
      }
      out += unwrapGlobalPseudo(sel.slice(start, depth === 0 ? i - 1 : i));
    } else {
      out += sel[i++];
    }
  }
  return out;
}

// Проверяет, относится ли одиночный CSS-селектор напрямую к каркасной обёртке
// (а не к вложенному потомку вида `.card .btn`, отрицанию `:not(.card)` или дочернему `.card-title`).
function selectorTargetsShellWrapper(singleSelector) {
  const unwrapped = unwrapGlobalPseudo(singleSelector).trim();
  if (!unwrapped || unwrapped.startsWith('@')) return null;
  // Разбиваем по комбинаторам только на верхнем уровне скобок: проверяем субъектный сегмент.
  const parts = splitTopLevel(unwrapped, /[\s>+~]/);
  if (parts.length === 0) return null;
  const subject = parts[parts.length - 1];

  // Отделяем аргументы функциональных псевдоклассов и атрибутных селекторов субъекта:
  // :is()/:where() проверяем рекурсивно по веткам, а :not()/:has()/[attr] исключаем.
  const forgivingArgs = [];
  let strippedSubject = '';
  let i = 0;
  while (i < subject.length) {
    const forgivingMatch = /^:(?:is|where|matches|-webkit-any)\(/i.exec(subject.slice(i));
    if (forgivingMatch) {
      strippedSubject += forgivingMatch[0].slice(0, -1);
      i += forgivingMatch[0].length;
      const argStart = i;
      let depth = 1;
      let quote = '';
      while (i < subject.length && depth > 0) {
        const ch = subject[i];
        if (quote) {
          if (ch === '\\') i++;
          else if (ch === quote) quote = '';
        } else if (ch === '"' || ch === "'") {
          quote = ch;
        } else if (ch === '(') {
          depth++;
        } else if (ch === ')') {
          depth--;
        }
        i++;
      }
      forgivingArgs.push(subject.slice(argStart, depth === 0 ? i - 1 : i));
    } else if (subject[i] === '(' || subject[i] === '[') {
      const open = subject[i];
      const close = open === '(' ? ')' : ']';
      let depth = 1;
      let quote = '';
      i++;
      while (i < subject.length && depth > 0) {
        const ch = subject[i];
        if (quote) {
          if (ch === '\\') i++;
          else if (ch === quote) quote = '';
        } else if (ch === '"' || ch === "'") {
          quote = ch;
        } else if (ch === open) {
          depth++;
        } else if (ch === close) {
          depth--;
        }
        i++;
      }
    } else {
      strippedSubject += subject[i++];
    }
  }

  // Не ловим псевдоэлементы (::before/::after) на самом субъекте.
  if (
    strippedSubject.includes('::') ||
    /:(?:before|after|first-line|first-letter)\b/i.test(strippedSubject)
  ) {
    return null;
  }

  // Извлекаем все имена классов из очищенного субъекта: `.card.card-flush` -> ['.card', '.card-flush']
  const classes = strippedSubject.match(/\.[a-zA-Z0-9_-]+/g) || [];
  for (const cls of classes) {
    if (SHELL_CLASSES.has(cls)) return cls;
  }

  for (const arg of forgivingArgs) {
    for (const branch of splitTopLevel(arg, /,/)) {
      const hit = selectorTargetsShellWrapper(branch);
      if (hit) return hit;
    }
  }

  return null;
}

function checkShellContainment(css, rel, baseOffset, fullText, problems) {
  const len = css.length;
  let i = 0;
  let selStart = 0;
  while (i < len) {
    const ch = css[i];
    if (ch === '{') {
      const rawSel = css.slice(selStart, i).trim();
      const blockStart = i + 1;
      let depth = 1;
      let j = blockStart;
      while (j < len && depth > 0) {
        if (css[j] === '{') depth++;
        else if (css[j] === '}') depth--;
        j++;
      }
      const body = css.slice(blockStart, j - 1);
      if (rawSel.startsWith('@media') || rawSel.startsWith('@supports')) {
        checkShellContainment(body, rel, baseOffset + blockStart, fullText, problems);
      } else if (!rawSel.startsWith('@')) {
        const matchedShell = splitTopLevel(rawSel, /,/)
          .map((s) => selectorTargetsShellWrapper(s))
          .find(Boolean);
        if (matchedShell) {
          let declPos = 0;
          for (const rawDecl of body.split(';')) {
            const colon = rawDecl.indexOf(':');
            if (colon !== -1) {
              const prop = rawDecl.slice(0, colon).trim().toLowerCase();
              const val = rawDecl
                .slice(colon + 1)
                .replace(/\s+/g, ' ')
                .trim()
                .toLowerCase();
              const valClean = val.replace(/\s*!important\s*$/, '').trim();
              let reason = null;
              if (
                (prop === 'container-type' || prop === 'container') &&
                /\b(inline-size|size)\b/.test(valClean)
              ) {
                reason = `${prop}: ${val}`;
              } else if (prop === 'content-visibility' && valClean === 'auto') {
                reason = `content-visibility: ${val}`;
              } else if (prop === 'contain' && /\b(layout|paint|strict|content)\b/.test(valClean)) {
                reason = `contain: ${val}`;
              } else if (
                (prop === 'transform' ||
                  prop === 'translate' ||
                  prop === 'scale' ||
                  prop === 'rotate') &&
                valClean !== 'none'
              ) {
                reason = `${prop}: ${val}`;
              } else if (prop === 'filter' && valClean !== 'none') {
                reason = `filter: ${val}`;
              } else if (
                (prop === 'backdrop-filter' || prop === '-webkit-backdrop-filter') &&
                valClean !== 'none'
              ) {
                reason = `${prop}: ${val}`;
              }
              if (reason) {
                const line = lineAt(fullText, baseOffset + blockStart + declPos);
                problems.push(
                  `${rel}:${line}: запрещено ${reason} на каркасной обёртке ${matchedShell} (D-20)`
                );
              }
            }
            declPos += rawDecl.length + 1;
          }
        }
      }
      i = j;
      selStart = j;
      continue;
    }
    if (ch === ';') selStart = i + 1;
    i++;
  }
}

function checkFgFaintInCss(cssText, rel, baseOffset, fullText, problems) {
  const clean = stripCssCommentsPreserveLines(cssText);
  const re = /(^|[;{\s])color\s*:\s*([^;{}]+)/gi;
  let m;
  while ((m = re.exec(clean)) !== null) {
    if (/\bvar\(\s*--fg-faint\b/.test(m[2])) {
      const line = lineAt(fullText, baseOffset + m.index);
      problems.push(
        `${rel}:${line}: запрещено color: var(--fg-faint) — используйте var(--fg-dim) или var(--fg-terminal-dim) (D-15)`
      );
    }
  }
}

function checkDesignSystemDocs(designSystemTokens, problems) {
  if (!fs.existsSync(DESIGN_SYSTEM_MD)) {
    problems.push('DESIGN_SYSTEM.md: файл не найден');
    return;
  }
  const md = fs.readFileSync(DESIGN_SYSTEM_MD, 'utf8');
  const lines = md.split('\n');
  const checked = new Set();
  lines.forEach((line, idx) => {
    // 1) Точные имена токенов в обратных кавычках: `--spacing-12`, `--z-fullscreen` и т.п.
    for (const m of line.matchAll(/`(--[a-z][a-z0-9-]*)`/g)) {
      const name = m[1];
      if (checked.has(`${idx}:${name}`)) continue;
      checked.add(`${idx}:${name}`);
      const repl = getDeprecatedReplacement(name);
      if (repl) {
        problems.push(
          `DESIGN_SYSTEM.md:${idx + 1}: устаревший/фантомный токен ${name} (уберите из документации → ${repl})`
        );
      } else if (!designSystemTokens.has(name)) {
        problems.push(
          `DESIGN_SYSTEM.md:${idx + 1}: токен ${name} не объявлен в tokens.css или themes.css`
        );
      }
    }
    // 2) Также проверяем var(--token) внутри обратных кавычек (например, `var(--spacing-2)`)
    for (const m of line.matchAll(/`[^`]*\bvar\(\s*(--[a-z][a-z0-9-]*)\s*[,)]/g)) {
      const name = m[1];
      if (checked.has(`${idx}:${name}`)) continue;
      checked.add(`${idx}:${name}`);
      const repl = getDeprecatedReplacement(name);
      if (repl) {
        problems.push(
          `DESIGN_SYSTEM.md:${idx + 1}: устаревший/фантомный токен ${name} (уберите из документации → ${repl})`
        );
      } else if (!designSystemTokens.has(name)) {
        problems.push(
          `DESIGN_SYSTEM.md:${idx + 1}: токен ${name} не объявлен в tokens.css или themes.css`
        );
      }
    }
  });
}

function main() {
  const files = walk(SRC);
  const defined = new Set();
  const sources = new Map();
  for (const f of files) {
    const s = fs.readFileSync(f, 'utf8');
    sources.set(f, s);
    for (const m of s.matchAll(/(?:^|[\s;{"'`])(--[a-zA-Z0-9-]+)\s*:/g)) defined.add(m[1]);
    for (const m of s.matchAll(/@property\s+(--[a-zA-Z0-9-]+)/g)) defined.add(m[1]);
    for (const m of s.matchAll(/setProperty\(\s*['"](--[a-zA-Z0-9-]+)/g)) defined.add(m[1]);
    for (const m of s.matchAll(/['"`](--[a-zA-Z0-9-]+)['"`]\s*[:,\]]/g)) defined.add(m[1]);
  }

  const tokensCssRaw = fs.readFileSync(TOKENS_CSS, 'utf8');
  const themesCssRaw = fs.readFileSync(THEMES_CSS, 'utf8');
  const tokensCssClean = stripCssCommentsPreserveLines(tokensCssRaw);
  const themesCssClean = stripMediaPrint(stripCssCommentsPreserveLines(themesCssRaw));

  const ROOT_TOKENS = new Set();
  for (const rootText of [extractRootBlocks(tokensCssClean), extractRootBlocks(themesCssClean)]) {
    for (const m of rootText.matchAll(/(--[a-zA-Z0-9-]+)\s*:/g)) {
      ROOT_TOKENS.add(m[1]);
    }
  }

  const DESIGN_SYSTEM_TOKENS = new Set();
  for (const layerText of [tokensCssClean, stripCssCommentsPreserveLines(themesCssRaw)]) {
    for (const m of layerText.matchAll(/(--[a-zA-Z0-9-]+)\s*:/g)) {
      DESIGN_SYSTEM_TOKENS.add(m[1]);
    }
    for (const m of layerText.matchAll(/@property\s+(--[a-zA-Z0-9-]+)/g)) {
      DESIGN_SYSTEM_TOKENS.add(m[1]);
    }
  }

  const problems = [];

  // 1) 4 плоских @import в global.css + 0 импортов global.css в .svelte
  checkGlobalImports(fs.readFileSync(GLOBAL, 'utf8'), problems);
  for (const [f, s] of sources) {
    if (!f.endsWith('.svelte')) continue;
    const rel = path.relative(FRONTEND_ROOT, f).split(path.sep).join('/');
    s.split('\n').forEach((line, i) => {
      if (/import\s+['"][^'"]*styles\/global\.css['"]/.test(line)) {
        problems.push(
          `${rel}:${i + 1}: импорт styles/global.css в .svelte запрещён — единая точка входа src/main.ts (D-01)`
        );
      }
    });
  }

  // 2) Проверка var(--x), DEPRECATED, fallback у :root-токенов
  for (const [f, s] of sources) {
    const rel = path.relative(FRONTEND_ROOT, f).split(path.sep).join('/');
    const lines = s.split('\n');
    lines.forEach((line, i) => {
      for (const m of line.matchAll(/var\(\s*(--[a-zA-Z0-9-]+)\s*([,)])/g)) {
        const name = m[1];
        const hasFallback = m[2] === ',';
        const deprecatedRepl = getDeprecatedReplacement(name);
        if (deprecatedRepl) {
          problems.push(`${rel}:${i + 1}: устаревший/фантомный токен ${name} → ${deprecatedRepl}`);
        } else if (hasFallback && ROOT_TOKENS.has(name)) {
          problems.push(
            `${rel}:${i + 1}: у ${name} запасное значение не нужно — токен объявлен в :root`
          );
        } else if (!defined.has(name) && !hasFallback) {
          problems.push(
            `${rel}:${i + 1}: токен ${name} нигде не объявлен (добавьте в tokens.css/themes.css или задайте запасное значение)`
          );
        }
      }
    });
  }

  // 3) Запрет color: var(--fg-faint) по всему src/**/*.{svelte,css}
  for (const [f, s] of sources) {
    const rel = path.relative(FRONTEND_ROOT, f).split(path.sep).join('/');
    if (f.endsWith('.css')) {
      checkFgFaintInCss(s, rel, 0, s, problems);
    } else if (f.endsWith('.svelte')) {
      for (const block of extractStyleBlocksWithOffsets(s)) {
        checkFgFaintInCss(block.text, rel, block.offset, s, problems);
      }
    }
  }

  // 4) Запрет layout/paint containment, transform, filter, backdrop-filter на каркасных обёртках в styles/*.css и *.svelte
  for (const [f, s] of sources) {
    const rel = path.relative(FRONTEND_ROOT, f).split(path.sep).join('/');
    if (f.endsWith('.css') && path.dirname(f) === STYLES_DIR && f !== GLOBAL) {
      const clean = stripCssCommentsPreserveLines(s);
      checkShellContainment(clean, rel, 0, s, problems);
    } else if (f.endsWith('.svelte')) {
      for (const block of extractStyleBlocksWithOffsets(s)) {
        const clean = stripCssCommentsPreserveLines(block.text);
        checkShellContainment(clean, rel, block.offset, s, problems);
      }
    }
  }

  // 5) Запрет селекторов [data-theme/scheme/accent/density] в primitives.css и layout.css
  for (const layerName of ['primitives.css', 'layout.css']) {
    const layerPath = path.join(STYLES_DIR, layerName);
    const raw = sources.get(layerPath) ?? fs.readFileSync(layerPath, 'utf8');
    const clean = stripCssCommentsPreserveLines(raw);
    for (const m of clean.matchAll(/\[data-(?:theme|scheme|accent|density)\b[^\]]*\]/gi)) {
      problems.push(
        `src/styles/${layerName}:${lineAt(raw, m.index)}: селектор ${m[0]} запрещён в ${layerName} (допустим только в tokens.css / themes.css)`
      );
    }
  }

  // 6) Автосверка frontend/DESIGN_SYSTEM.md с tokens.css + themes.css
  checkDesignSystemDocs(DESIGN_SYSTEM_TOKENS, problems);

  if (problems.length) {
    console.error(`check-css-tokens: найдено проблем: ${problems.length}`);
    for (const p of problems) console.error('  ' + p);
    process.exit(1);
  }
  console.log(
    `check-css-tokens: OK (${ROOT_TOKENS.size} :root tokens, 4 CSS layers, DESIGN_SYSTEM.md synced)`
  );
}

if (require.main === module) {
  main();
}

module.exports = {
  DEPRECATED,
  SHELL_CLASSES,
  EXPECTED_GLOBAL_IMPORTS,
  splitTopLevel,
  selectorTargetsShellWrapper
};
