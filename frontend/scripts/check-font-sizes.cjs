// Страж типографических шкал: проверяет белый список значений font-size, font-family и font-weight
// во всех frontend/src/**/*.{svelte,css} (исключая @font-face в src/styles/fonts.css и
// объявления токенов --font-* в src/styles/tokens.css).
//   font-size   — только var(--font-size-*), относительные единицы >= 1em / 100%, inherit и 0.
//   font-family — только var(--font-family-*), inherit и 'TwemojiMozilla' (или их стек).
//   font-weight — только 400, 500, 600, normal, inherit или var(--font-weight-*); 700/800
//                 допускаются исключительно для логотипа (.brand-text / .login-brand).
const fs = require('fs');
const path = require('path');

const SRC_ROOT = path.join(__dirname, '../src');

const ALLOWED_FONT_SIZE =
  /^(?:var\(\s*--font-size-[a-z0-9-]+\s*\)|(?:[1-9]\d*(?:\.\d+)?)em|100%|inherit|0)$/;
const ALLOWED_FONT_FAMILY_ITEM =
  /^(?:var\(\s*--font-family-[a-z0-9-]+\s*\)|inherit|['"]TwemojiMozilla['"])$/;
const ALLOWED_FONT_WEIGHT =
  /^(?:400|500|600|normal|inherit|var\(\s*--font-weight-[a-z0-9-]+\s*\))$/i;
const ALLOWED_BRAND_FONT_WEIGHT = /^(?:700|800)$/;
const BRAND_WEIGHT_SELECTOR = /(?:\.brand-text|\.login-brand)\b/;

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

// Вырезает блоки @font-face { ... } с сохранением переносов строк
function stripFontFaceBlocks(css) {
  const lower = css.toLowerCase();
  let out = '';
  let pos = 0;
  while (pos < css.length) {
    const idx = lower.indexOf('@font-face', pos);
    if (idx === -1) {
      out += css.slice(pos);
      break;
    }
    const brace = css.indexOf('{', idx + 10);
    if (brace === -1) {
      out += css.slice(pos);
      break;
    }
    let depth = 1;
    let j = brace + 1;
    while (j < css.length && depth > 0) {
      if (css[j] === '{') depth++;
      else if (css[j] === '}') depth--;
      j++;
    }
    out += css.slice(pos, idx) + preserveNewlines(css, idx, j);
    pos = j;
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

function extractSelectorBefore(css, openBraceIndex) {
  let start = openBraceIndex - 1;
  while (start >= 0 && css[start] !== '{' && css[start] !== '}' && css[start] !== ';') {
    start--;
  }
  return css.slice(start + 1, openBraceIndex).trim();
}

function collectLeafBlocks(css) {
  const blocks = [];
  const stack = [];
  for (let i = 0; i < css.length; i++) {
    if (css[i] === '{') {
      if (stack.length > 0) stack[stack.length - 1].hasChild = true;
      stack.push({ start: i + 1, selector: extractSelectorBefore(css, i), hasChild: false });
    } else if (css[i] === '}') {
      const top = stack.pop();
      if (top && !top.hasChild) {
        blocks.push({ start: top.start, selector: top.selector, text: css.slice(top.start, i) });
      }
    }
  }
  return blocks;
}

function isAllowedFontWeight(value, selector) {
  if (ALLOWED_FONT_WEIGHT.test(value)) return true;
  return BRAND_WEIGHT_SELECTOR.test(selector) && ALLOWED_BRAND_FONT_WEIGHT.test(value);
}

function isAllowedFontFamily(value) {
  const parts = value
    .split(',')
    .map((p) => p.trim())
    .filter(Boolean);
  if (parts.length === 0) return false;
  return parts.every((p) => ALLOWED_FONT_FAMILY_ITEM.test(p));
}

const findings = [];
for (const file of walk(SRC_ROOT)) {
  const rel = path.relative(SRC_ROOT, file).split(path.sep).join('/');
  const raw = fs.readFileSync(file, 'utf8');
  let css = file.endsWith('.svelte') ? extractStyleCssPreserveLines(raw) : raw;
  css = stripFontFaceBlocks(stripCssCommentsPreserveLines(css));

  for (const block of collectLeafBlocks(css)) {
    let start = 0;
    let parenDepth = 0;
    const text = block.text;
    const checkSegment = (end) => {
      const segment = text.slice(start, end);
      const colon = segment.indexOf(':');
      if (colon !== -1) {
        const rawProp = segment.slice(0, colon);
        const prop = rawProp.trim();
        const val = segment
          .slice(colon + 1)
          .replace(/!important/i, '')
          .trim();
        if (prop === 'font-size' && !ALLOWED_FONT_SIZE.test(val)) {
          const offset = block.start + start + rawProp.indexOf(prop);
          findings.push(`${rel}:${lineAt(css, offset)}  font-size: ${val}`);
        } else if (prop === 'font-family' && !isAllowedFontFamily(val)) {
          const offset = block.start + start + rawProp.indexOf(prop);
          findings.push(`${rel}:${lineAt(css, offset)}  font-family: ${val}`);
        } else if (prop === 'font-weight' && !isAllowedFontWeight(val, block.selector)) {
          const offset = block.start + start + rawProp.indexOf(prop);
          findings.push(`${rel}:${lineAt(css, offset)}  font-weight: ${val}`);
        }
      }
    };
    for (let i = 0; i < text.length; i++) {
      const ch = text[i];
      if (ch === '(') parenDepth++;
      else if (ch === ')' && parenDepth > 0) parenDepth--;
      else if (ch === ';' && parenDepth === 0) {
        checkSegment(i);
        start = i + 1;
      }
    }
    checkSegment(text.length);
  }
}

if (findings.length > 0) {
  console.error(
    'Нарушение белого списка типографики — используйте var(--font-size-*) / var(--font-family-*) и рабочие веса 400/500/600:'
  );
  for (const f of findings) console.error('  ' + f);
  process.exit(1);
}
console.log('check-font-sizes: OK');
