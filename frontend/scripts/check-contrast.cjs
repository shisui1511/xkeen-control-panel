const fs = require('fs');
const path = require('path');

const STYLES_DIR = path.join(__dirname, '../src/styles');
const TOKENS_CSS_PATH = path.join(STYLES_DIR, 'tokens.css');
const THEMES_CSS_PATH = path.join(STYLES_DIR, 'themes.css');
const PRIMITIVES_CSS_PATH = path.join(STYLES_DIR, 'primitives.css');
const LAYOUT_CSS_PATH = path.join(STYLES_DIR, 'layout.css');
const PAIRS_PATH = path.join(__dirname, 'contrast-pairs.json');
const TOAST_PATH = path.join(__dirname, '../src/components/Toast.svelte');
const AUTH_LAYOUT_PATH = path.join(__dirname, '../src/components/AuthLayout.svelte');
const STATUS_CAPSULE_PATH = path.join(
  __dirname,
  '../src/components/status/SystemStatusCapsule.svelte'
);
const THEME_TS_PATH = path.join(__dirname, '../src/lib/theme.ts');
const THEME_INIT_PATH = path.join(__dirname, '../public/theme-init.js');
const MANIFEST_PATH = path.join(__dirname, '../public/manifest.json');

const SCOPED_SELECTORS = [
  '.alert-success',
  '.alert-error',
  '.alert-warning',
  '.alert-info',
  '.alert-close-btn',
  '.badge',
  '.badge-neutral',
  '.badge-emphasis',
  '.badge-success',
  '.badge-warning',
  '.badge-danger',
  '.badge-info',
  '.badge--tag',
  '.badge--status',
  '.badge-dot',
  '.btn-danger-soft',
  '.btn-warning-soft',
  '.api-offline'
];

function stripCssComments(css) {
  let out = '';
  let i = 0;
  const len = css.length;
  while (i < len) {
    if (css[i] === '/' && css[i + 1] === '*') {
      const end = css.indexOf('*/', i + 2);
      if (end === -1) break;
      i = end + 2;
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
  const marker = '@media';
  while (i < len) {
    const idx = css.indexOf(marker, i);
    if (idx === -1) {
      out += css.slice(i);
      break;
    }
    const brace = css.indexOf('{', idx + marker.length);
    if (brace === -1) {
      out += css.slice(i);
      break;
    }
    const prelude = css
      .slice(idx + marker.length, brace)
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

function isIdentChar(ch) {
  if (!ch) return false;
  const code = ch.charCodeAt(0);
  return (
    (code >= 48 && code <= 57) ||
    (code >= 65 && code <= 90) ||
    (code >= 97 && code <= 122) ||
    ch === '-' ||
    ch === '_'
  );
}

function extractExactSelectorBlocks(css, targetSelector) {
  const blocks = [];
  const normalizedTarget = targetSelector.replace(/\s+/g, ' ').trim();
  const len = css.length;
  let i = 0;
  let depth = 0;
  let selStart = 0;

  while (i < len) {
    const ch = css[i];
    if (ch === '{') {
      if (depth === 0) {
        const rawSel = css.slice(selStart, i).trim();
        const blockStart = i + 1;
        let innerDepth = 1;
        let j = blockStart;
        while (j < len && innerDepth > 0) {
          if (css[j] === '{') innerDepth++;
          else if (css[j] === '}') innerDepth--;
          j++;
        }
        const body = css.slice(blockStart, j - 1);
        const selectors = rawSel.split(',').map((s) => s.replace(/\s+/g, ' ').trim());
        if (selectors.includes(normalizedTarget)) {
          blocks.push(body);
        } else if (rawSel.startsWith('@media')) {
          blocks.push(...extractExactSelectorBlocks(body, normalizedTarget));
        }
        i = j;
        selStart = j;
        continue;
      }
      depth++;
    } else if (ch === '}') {
      depth = Math.max(0, depth - 1);
      if (depth === 0) selStart = i + 1;
    } else if (ch === ';' && depth === 0) {
      selStart = i + 1;
    }
    i++;
  }
  return blocks;
}

function extractBlocksMatchingClass(css, classSelector) {
  const blocks = [];
  const len = css.length;
  let i = 0;
  let selStart = 0;

  while (i < len) {
    const ch = css[i];
    if (ch === '{') {
      const rawSel = css.slice(selStart, i).trim();
      const blockStart = i + 1;
      let innerDepth = 1;
      let j = blockStart;
      while (j < len && innerDepth > 0) {
        if (css[j] === '{') innerDepth++;
        else if (css[j] === '}') innerDepth--;
        j++;
      }
      const body = css.slice(blockStart, j - 1);
      if (rawSel.startsWith('@media') || rawSel.startsWith('@supports')) {
        blocks.push(...extractBlocksMatchingClass(body, classSelector));
      } else {
        let pos = 0;
        let matched = false;
        while (pos < rawSel.length) {
          const found = rawSel.indexOf(classSelector, pos);
          if (found === -1) break;
          const after = rawSel[found + classSelector.length];
          if (!isIdentChar(after)) {
            matched = true;
            break;
          }
          pos = found + classSelector.length;
        }
        if (matched) blocks.push(body);
      }
      i = j;
      selStart = j;
      continue;
    }
    if (ch === ';') selStart = i + 1;
    i++;
  }
  return blocks;
}

function extractBlock(css, selectorRegex) {
  const blocks = [];
  const re = new RegExp(selectorRegex.source, 'g');
  let match;
  while ((match = re.exec(css)) !== null) {
    const startIndex = match.index + match[0].length;
    let braceCount = 1;
    let endIndex = startIndex;
    while (braceCount > 0 && endIndex < css.length) {
      const char = css[endIndex];
      if (char === '{') braceCount++;
      else if (char === '}') braceCount--;
      endIndex++;
    }
    if (braceCount === 0) {
      blocks.push(css.slice(startIndex, endIndex - 1));
    }
  }
  return blocks.join('\n');
}

function extractStyleBlock(content) {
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
    blocks.push(content.slice(gt + 1, close));
    pos = close + 8;
  }
  return blocks.join('\n');
}

function parseTokens(blockText) {
  const tokens = Object.create(null);
  let i = 0;
  const len = blockText.length;
  while (i < len) {
    const idx = blockText.indexOf('--', i);
    if (idx === -1) break;
    const prev = idx > 0 ? blockText[idx - 1] : '\n';
    if (isIdentChar(prev)) {
      i = idx + 2;
      continue;
    }
    let nameEnd = idx + 2;
    while (nameEnd < len && isIdentChar(blockText[nameEnd])) nameEnd++;
    let colon = nameEnd;
    while (colon < len && (blockText[colon] === ' ' || blockText[colon] === '\t')) colon++;
    if (blockText[colon] !== ':') {
      i = nameEnd;
      continue;
    }
    const semi = blockText.indexOf(';', colon + 1);
    if (semi === -1) break;
    const name = blockText.slice(idx, nameEnd);
    const val = blockText
      .slice(colon + 1, semi)
      .replace(/\s+/g, ' ')
      .trim();
    tokens[name] = val;
    i = semi + 1;
  }
  return tokens;
}

function mergeTokens(base, override) {
  const merged = Object.create(null);
  for (const k of Object.keys(base)) merged[k] = base[k];
  for (const k of Object.keys(override)) merged[k] = override[k];
  return merged;
}

function splitTopLevelCommas(str) {
  const parts = [];
  let depth = 0;
  let start = 0;
  for (let i = 0; i < str.length; i++) {
    const ch = str[i];
    if (ch === '(') depth++;
    else if (ch === ')') depth = Math.max(0, depth - 1);
    else if (ch === ',' && depth === 0) {
      parts.push(str.slice(start, i).trim());
      start = i + 1;
    }
  }
  parts.push(str.slice(start).trim());
  return parts;
}

function findMatchingParen(str, openIdx) {
  let depth = 1;
  for (let i = openIdx + 1; i < str.length; i++) {
    if (str[i] === '(') depth++;
    else if (str[i] === ')') {
      depth--;
      if (depth === 0) return i;
    }
  }
  return -1;
}

function expandVars(expr, tokens, depth = 0) {
  if (typeof expr !== 'string' || depth > 8) return expr;
  let result = '';
  let i = 0;
  let changed = false;
  while (i < expr.length) {
    const idx = expr.indexOf('var(', i);
    if (idx === -1) {
      result += expr.slice(i);
      break;
    }
    const close = findMatchingParen(expr, idx + 3);
    if (close === -1) {
      result += expr.slice(i);
      break;
    }
    result += expr.slice(i, idx);
    const inner = expr.slice(idx + 4, close).trim();
    const parts = splitTopLevelCommas(inner);
    const tokenName = parts[0];
    const fallback = parts.length > 1 ? parts.slice(1).join(', ').trim() : null;
    if (Object.hasOwn(tokens, tokenName)) {
      result += tokens[tokenName];
      changed = true;
    } else if (fallback !== null) {
      result += fallback;
      changed = true;
    } else {
      result += expr.slice(idx, close + 1);
    }
    i = close + 1;
  }
  return changed ? expandVars(result, tokens, depth + 1) : result;
}

function resolve(value, tokens, depth = 0) {
  return expandVars(value, tokens, depth);
}

function parseHexRgba(hex) {
  if (!hex || typeof hex !== 'string') return null;
  let clean = hex.trim();
  if (!clean.startsWith('#')) return null;
  clean = clean.slice(1);
  if (clean.length === 3) {
    clean = clean[0] + clean[0] + clean[1] + clean[1] + clean[2] + clean[2];
  } else if (clean.length === 4) {
    clean = clean[0] + clean[0] + clean[1] + clean[1] + clean[2] + clean[2] + clean[3] + clean[3];
  }
  if (clean.length === 6 && /^[0-9a-fA-F]{6}$/.test(clean)) {
    return [
      parseInt(clean.slice(0, 2), 16),
      parseInt(clean.slice(2, 4), 16),
      parseInt(clean.slice(4, 6), 16),
      1
    ];
  }
  if (clean.length === 8 && /^[0-9a-fA-F]{8}$/.test(clean)) {
    return [
      parseInt(clean.slice(0, 2), 16),
      parseInt(clean.slice(2, 4), 16),
      parseInt(clean.slice(4, 6), 16),
      parseInt(clean.slice(6, 8), 16) / 255
    ];
  }
  return null;
}

function hexToRgb(hex) {
  const rgba = parseSimpleColor(hex);
  return rgba ? [rgba[0], rgba[1], rgba[2]] : null;
}

function parseSimpleColor(str) {
  if (!str || typeof str !== 'string') return null;
  const trimmed = str.trim();
  const lower = trimmed.toLowerCase();
  if (lower === 'transparent') return [0, 0, 0, 0];
  if (lower === 'white') return [255, 255, 255, 1];
  if (lower === 'black') return [0, 0, 0, 1];
  if (trimmed.startsWith('#')) return parseHexRgba(trimmed);

  const isRgba = lower.startsWith('rgba(');
  const isRgb = lower.startsWith('rgb(');
  if ((isRgba || isRgb) && trimmed.endsWith(')')) {
    const inner = trimmed.slice(isRgba ? 5 : 4, -1).trim();
    const parts = splitTopLevelCommas(inner);
    if (parts.length === 3 || parts.length === 4) {
      const r = Number(parts[0]);
      const g = Number(parts[1]);
      const b = Number(parts[2]);
      const a = parts.length === 4 ? Number(parts[3]) : 1;
      if ([r, g, b, a].every((n) => Number.isFinite(n))) {
        return [r, g, b, Math.max(0, Math.min(1, a))];
      }
    }
  }
  return null;
}

function compositeOver(fgRgb, alpha, bgRgb) {
  return fgRgb.map((c, i) => Math.round(alpha * c + (1 - alpha) * bgRgb[i]));
}

function parseColorMixComponent(part) {
  const trimmed = part.trim();
  const lastSpace = trimmed.lastIndexOf(' ');
  if (lastSpace !== -1) {
    const tail = trimmed.slice(lastSpace + 1).trim();
    if (tail.endsWith('%')) {
      const pct = Number(tail.slice(0, -1));
      if (Number.isFinite(pct)) {
        return { colorExpr: trimmed.slice(0, lastSpace).trim(), pct };
      }
    }
  }
  return { colorExpr: trimmed, pct: null };
}

function resolveColor(expr, tokens, bgRgb = null, depth = 0) {
  if (!expr || typeof expr !== 'string' || depth > 8) return null;
  const expanded = expandVars(expr.trim(), tokens, 0).trim();
  const simple = parseSimpleColor(expanded);
  if (simple) return simple;

  const lower = expanded.toLowerCase();
  if (lower.startsWith('color-mix(') && expanded.endsWith(')')) {
    const inner = expanded.slice(10, -1).trim();
    const parts = splitTopLevelCommas(inner);
    if (parts.length !== 3) return null;
    if (parts[0].trim().toLowerCase() !== 'in srgb') return null;

    const c1 = parseColorMixComponent(parts[1]);
    const c2 = parseColorMixComponent(parts[2]);
    let p1 = c1.pct;
    let p2 = c2.pct;
    if (p1 === null && p2 === null) {
      p1 = 50;
      p2 = 50;
    } else if (p1 === null) {
      p1 = 100 - p2;
    } else if (p2 === null) {
      p2 = 100 - p1;
    }

    const rgba1 = resolveColor(c1.colorExpr, tokens, bgRgb, depth + 1);
    const rgba2 = resolveColor(c2.colorExpr, tokens, bgRgb, depth + 1);
    if (!rgba1 || !rgba2) return null;

    const w1 = p1 / 100;
    const w2 = p2 / 100;
    const alpha = w1 * rgba1[3] + w2 * rgba2[3];
    if (alpha <= 0) return [0, 0, 0, 0];

    const r = Math.round((w1 * rgba1[3] * rgba1[0] + w2 * rgba2[3] * rgba2[0]) / alpha);
    const g = Math.round((w1 * rgba1[3] * rgba1[1] + w2 * rgba2[3] * rgba2[1]) / alpha);
    const b = Math.round((w1 * rgba1[3] * rgba1[2] + w2 * rgba2[3] * rgba2[2]) / alpha);
    return [r, g, b, Math.max(0, Math.min(1, alpha))];
  }
  return null;
}

function flattenOver(rgba, bgRgb) {
  if (!rgba) return null;
  const rgb = [rgba[0], rgba[1], rgba[2]];
  if (rgba[3] >= 0.999) return rgb;
  if (!bgRgb) return rgb;
  return compositeOver(rgb, rgba[3], bgRgb);
}

function srgbChannel(c8bit) {
  const c = c8bit / 255;
  return c <= 0.04045 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4);
}

function relativeLuminance([r, g, b]) {
  return 0.2126 * srgbChannel(r) + 0.7152 * srgbChannel(g) + 0.0722 * srgbChannel(b);
}

function contrastRatio(rgbA, rgbB) {
  if (!rgbA || !rgbB) return 1;
  const lA = relativeLuminance(rgbA);
  const lB = relativeLuminance(rgbB);
  const [lighter, darker] = lA > lB ? [lA, lB] : [lB, lA];
  return (lighter + 0.05) / (darker + 0.05);
}

function checkRawColors(blockText, contextName) {
  let hasRaw = false;
  const colorProps = new Set([
    'color',
    'background',
    'background-color',
    'border-color',
    'scrollbar-color'
  ]);
  const decls = blockText.split(';');
  for (const rawDecl of decls) {
    const colon = rawDecl.indexOf(':');
    if (colon === -1) continue;
    const prop = rawDecl.slice(0, colon).trim().toLowerCase();
    if (!colorProps.has(prop)) continue;
    const val = rawDecl.slice(colon + 1).trim();
    if (/(#[0-9a-fA-F]{3,8}\b|rgba?\(\s*\d)/.test(val)) {
      console.error(
        `❌ Ошибка [D-12]: Селектор ${contextName} содержит сырой цвет в свойстве ${prop}: ${val}`
      );
      hasRaw = true;
    }
  }
  return hasRaw;
}

function parseRgbTriplet(str) {
  if (!str) return null;
  const parts = str.split(',').map((s) => Number(s.trim()));
  if (parts.length !== 3 || parts.some((n) => !Number.isInteger(n) || n < 0 || n > 255)) {
    return null;
  }
  return parts;
}

function parseThemeInitData(source) {
  const themes = new Map();
  const themeLines = source.matchAll(/^\s*(\w+):\s*\['(light|dark)',\s*'(#[0-9a-fA-F]{6})'\]/gm);
  for (const m of themeLines) {
    themes.set(m[1], { scheme: m[2], themeColor: m[3].toLowerCase() });
  }
  const accents = new Set();
  const accentMatch = /var\s+ACCENTS\s*=\s*\[([^\]]+)\]/.exec(source);
  if (accentMatch) {
    for (const m of accentMatch[1].matchAll(/'(\w+)'/g)) {
      accents.add(m[1]);
    }
  }
  return { themes, accents };
}

function parseThemeTsData(source) {
  const themes = new Map();
  const blockMatch = /export const THEMES\s*:[^=]+=\s*\[([\s\S]*?)\n\];/.exec(source);
  if (blockMatch) {
    const entries = blockMatch[1].matchAll(
      /id:\s*'(\w+)'[\s\S]*?scheme:\s*'(light|dark)'[\s\S]*?themeColor:\s*'(#[0-9a-fA-F]{6})'[\s\S]*?preview:\s*\{\s*bg:\s*'(#[0-9a-fA-F]{6})',\s*card:\s*'(#[0-9a-fA-F]{6})',\s*accent:\s*'(#[0-9a-fA-F]{6})',\s*text:\s*'(#[0-9a-fA-F]{6})'\s*\}/g
    );
    for (const m of entries) {
      themes.set(m[1], {
        scheme: m[2],
        themeColor: m[3].toLowerCase(),
        preview: {
          bg: m[4].toLowerCase(),
          card: m[5].toLowerCase(),
          accent: m[6].toLowerCase(),
          text: m[7].toLowerCase()
        }
      });
    }
  }
  const accents = new Set();
  const accentMatch = /export const ACCENTS\s*=\s*\[([^\]]+)\]/.exec(source);
  if (accentMatch) {
    for (const m of accentMatch[1].matchAll(/'(\w+)'/g)) {
      accents.add(m[1]);
    }
  }
  return { themes, accents };
}

function parseThemesCssInventory(themesCss) {
  const themes = new Set(['dark', 'light']);
  for (const m of themesCss.matchAll(/\[data-theme=['"](\w+)['"]\]/g)) {
    themes.add(m[1]);
  }
  const accents = new Set(['blue']);
  const darkAccents = new Set();
  const lightAccents = new Set();
  for (const m of themesCss.matchAll(
    /\[data-accent=['"](\w+)['"]\]:not\(\[data-scheme=['"]light['"]\]\)/g
  )) {
    accents.add(m[1]);
    darkAccents.add(m[1]);
  }
  for (const m of themesCss.matchAll(
    /\[data-scheme=['"]light['"]\]\[data-accent=['"](\w+)['"]\]/g
  )) {
    accents.add(m[1]);
    lightAccents.add(m[1]);
  }
  return { themes, accents, darkAccents, lightAccents };
}

function sameSet(a, b) {
  if (a.size !== b.size) return false;
  for (const item of a) {
    if (!b.has(item)) return false;
  }
  return true;
}

function verifyParity(themesCss, themeTokenMap, themeTsSrc, themeInitSrc, manifestJson) {
  const errors = [];
  const cssInv = parseThemesCssInventory(themesCss);
  const tsData = parseThemeTsData(themeTsSrc);
  const initData = parseThemeInitData(themeInitSrc);

  const tsThemes = new Set(tsData.themes.keys());
  const initThemes = new Set(initData.themes.keys());

  if (!sameSet(cssInv.themes, tsThemes)) {
    errors.push(
      `Расхождение списка тем themes.css (${[...cssInv.themes].join(',')}) vs lib/theme.ts (${[...tsThemes].join(',')})`
    );
  }
  if (!sameSet(tsThemes, initThemes)) {
    errors.push(
      `Расхождение списка тем lib/theme.ts (${[...tsThemes].join(',')}) vs public/theme-init.js (${[...initThemes].join(',')})`
    );
  }

  if (!sameSet(cssInv.accents, tsData.accents)) {
    errors.push(
      `Расхождение списка акцентов themes.css (${[...cssInv.accents].join(',')}) vs lib/theme.ts (${[...tsData.accents].join(',')})`
    );
  }
  if (!sameSet(tsData.accents, initData.accents)) {
    errors.push(
      `Расхождение списка акцентов lib/theme.ts (${[...tsData.accents].join(',')}) vs public/theme-init.js (${[...initData.accents].join(',')})`
    );
  }

  for (const accent of cssInv.accents) {
    if (accent === 'blue') continue;
    if (!cssInv.darkAccents.has(accent)) {
      errors.push(
        `В themes.css нет тёмного блока [data-accent='${accent}']:not([data-scheme='light'])`
      );
    }
    if (!cssInv.lightAccents.has(accent)) {
      errors.push(`В themes.css нет светлого блока [data-scheme='light'][data-accent='${accent}']`);
    }
  }

  for (const [id, tsInfo] of tsData.themes.entries()) {
    const initInfo = initData.themes.get(id);
    if (!initInfo) continue;
    if (tsInfo.scheme !== initInfo.scheme) {
      errors.push(
        `Схема темы '${id}' различается: lib/theme.ts=${tsInfo.scheme}, theme-init.js=${initInfo.scheme}`
      );
    }
    if (tsInfo.themeColor !== initInfo.themeColor) {
      errors.push(
        `themeColor темы '${id}' различается: lib/theme.ts=${tsInfo.themeColor}, theme-init.js=${initInfo.themeColor}`
      );
    }
    const tokens = themeTokenMap.get(id);
    if (tokens && Object.hasOwn(tokens, '--bg-deep')) {
      const deepHex = resolve(tokens['--bg-deep'], tokens).toLowerCase();
      if (deepHex !== tsInfo.themeColor) {
        errors.push(
          `themeColor темы '${id}' (${tsInfo.themeColor}) не совпадает с --bg-deep в themes.css (${deepHex})`
        );
      }
    }
    if (tokens && tsInfo.preview) {
      const previewTokenPairs = [
        ['bg', '--bg-page'],
        ['card', '--bg-card'],
        ['accent', '--accent'],
        ['text', '--fg-primary']
      ];
      for (const [field, tokenName] of previewTokenPairs) {
        if (!Object.hasOwn(tokens, tokenName)) continue;
        const expectedHex = resolve(tokens[tokenName], tokens).toLowerCase();
        const actualHex = tsInfo.preview[field];
        if (actualHex !== expectedHex) {
          errors.push(
            `preview.${field} темы '${id}' в lib/theme.ts (${actualHex}) не совпадает с ${tokenName} в themes.css (${expectedHex})`
          );
        }
      }
    }
  }

  const darkThemeColor = tsData.themes.get('dark')?.themeColor;
  if (darkThemeColor) {
    const mfTheme = String(manifestJson.theme_color || '').toLowerCase();
    const mfBg = String(manifestJson.background_color || '').toLowerCase();
    if (mfTheme !== darkThemeColor) {
      errors.push(
        `manifest.json theme_color (${mfTheme}) не совпадает с dark themeColor (${darkThemeColor})`
      );
    }
    if (mfBg !== darkThemeColor) {
      errors.push(
        `manifest.json background_color (${mfBg}) не совпадает с dark themeColor (${darkThemeColor})`
      );
    }
  }

  return errors;
}

function buildCombinations(themesCss, tokensCss, tsThemes, accentList) {
  const rootTokens = mergeTokens(
    parseTokens(extractExactSelectorBlocks(tokensCss, ':root').join('\n')),
    parseTokens(extractExactSelectorBlocks(themesCss, ':root').join('\n'))
  );
  const lightBlock = extractExactSelectorBlocks(themesCss, "[data-scheme='light']").join('\n');
  const lightTokens = mergeTokens(rootTokens, parseTokens(lightBlock));

  const themeTokenMap = new Map();
  for (const [themeId, info] of tsThemes.entries()) {
    const base = info.scheme === 'light' ? lightTokens : rootTokens;
    if (themeId === 'dark' || themeId === 'light') {
      themeTokenMap.set(themeId, base);
    } else {
      const themeBlock = extractExactSelectorBlocks(themesCss, `[data-theme='${themeId}']`).join(
        '\n'
      );
      if (!themeBlock) {
        throw new Error(`В themes.css отсутствует блок [data-theme='${themeId}']`);
      }
      themeTokenMap.set(themeId, mergeTokens(base, parseTokens(themeBlock)));
    }
  }

  const combinations = [];
  for (const [themeId, info] of tsThemes.entries()) {
    const baseThemeTokens = themeTokenMap.get(themeId);
    for (const accent of accentList) {
      let comboTokens = baseThemeTokens;
      if (accent !== 'blue') {
        const sel =
          info.scheme === 'light'
            ? `[data-scheme='light'][data-accent='${accent}']`
            : `[data-accent='${accent}']:not([data-scheme='light'])`;
        const accentBlock = extractExactSelectorBlocks(themesCss, sel).join('\n');
        if (!accentBlock) {
          throw new Error(`В themes.css отсутствует блок ${sel}`);
        }
        comboTokens = mergeTokens(baseThemeTokens, parseTokens(accentBlock));
      }
      combinations.push({
        id: `${themeId}/${accent}`,
        theme: themeId,
        scheme: info.scheme,
        accent,
        tokens: comboTokens
      });
    }
  }

  return { combinations, themeTokenMap };
}

function resolvePairBg(pairBg, tokens) {
  if (typeof pairBg === 'string') {
    const expr = pairBg.startsWith('--') ? tokens[pairBg] : pairBg;
    if (!expr) return { error: `Токен ${pairBg} не найден` };
    const rgba = resolveColor(expr, tokens);
    if (!rgba) return { error: `Не удалось вычислить цвет фона ${pairBg} (${expr})` };
    return { rgb: [rgba[0], rgba[1], rgba[2]], desc: pairBg };
  }

  if (pairBg && typeof pairBg === 'object') {
    const overExpr = pairBg.over.startsWith('--') ? tokens[pairBg.over] : pairBg.over;
    if (!overExpr) return { error: `Базовый токен фона ${pairBg.over} не найден` };
    const overRgba = resolveColor(overExpr, tokens);
    if (!overRgba) return { error: `Не удалось вычислить базовый фон ${pairBg.over}` };
    const overRgb = [overRgba[0], overRgba[1], overRgba[2]];

    if (pairBg.layer) {
      const layerExpr = pairBg.layer.startsWith('--') ? tokens[pairBg.layer] : pairBg.layer;
      if (!layerExpr) return { error: `Токен слоя ${pairBg.layer} не найден` };
      const layerRgba = resolveColor(layerExpr, tokens, overRgb);
      if (!layerRgba) return { error: `Не удалось вычислить слой ${pairBg.layer} (${layerExpr})` };
      return {
        rgb: flattenOver(layerRgba, overRgb),
        desc: `var(${pairBg.layer}) over var(${pairBg.over})`
      };
    }

    if (pairBg.mixToken) {
      const mixExpr = pairBg.mixToken.startsWith('--') ? tokens[pairBg.mixToken] : pairBg.mixToken;
      if (!mixExpr) return { error: `Токен смешивания ${pairBg.mixToken} не найден` };
      const pct = pairBg.mixPercent ?? 0;
      const mixRgba = resolveColor(
        `color-mix(in srgb, ${mixExpr} ${pct}%, transparent)`,
        tokens,
        overRgb
      );
      if (!mixRgba) return { error: `Не удалось смешать ${pairBg.mixToken} (${pct}%)` };
      return {
        rgb: flattenOver(mixRgba, overRgb),
        desc: `${pct}% var(${pairBg.mixToken}) over var(${pairBg.over})`
      };
    }
  }
  return { error: 'Некорректное описание фона' };
}

function main() {
  const verbose = process.argv.includes('--verbose');
  try {
    let failed = false;
    const tokensCss = stripCssComments(fs.readFileSync(TOKENS_CSS_PATH, 'utf8'));
    const themesCssRaw = stripCssComments(fs.readFileSync(THEMES_CSS_PATH, 'utf8'));
    const themesCss = stripMediaPrint(themesCssRaw);
    const primitivesCss = stripCssComments(fs.readFileSync(PRIMITIVES_CSS_PATH, 'utf8'));
    const layoutCss = stripCssComments(fs.readFileSync(LAYOUT_CSS_PATH, 'utf8'));
    const stylesCombined = primitivesCss + '\n' + layoutCss;

    const themeTsSrc = fs.readFileSync(THEME_TS_PATH, 'utf8');
    const themeInitSrc = fs.readFileSync(THEME_INIT_PATH, 'utf8');
    const manifestJson = JSON.parse(fs.readFileSync(MANIFEST_PATH, 'utf8'));
    const pairs = JSON.parse(fs.readFileSync(PAIRS_PATH, 'utf8'));

    const tsData = parseThemeTsData(themeTsSrc);
    const accentList = [...tsData.accents];
    const { combinations, themeTokenMap } = buildCombinations(
      themesCss,
      tokensCss,
      tsData.themes,
      accentList
    );

    // 1. Паритет 4 файлов (themes.css <-> lib/theme.ts <-> theme-init.js <-> manifest.json)
    const parityErrors = verifyParity(
      themesCss,
      themeTokenMap,
      themeTsSrc,
      themeInitSrc,
      manifestJson
    );
    for (const err of parityErrors) {
      console.error(`❌ Паритет тем: ${err}`);
      failed = true;
    }

    // 2. Сверка --accent-rgb === hexToRgb(--accent) во всех 20 комбинациях
    for (const combo of combinations) {
      const accentHex = resolve(combo.tokens['--accent'], combo.tokens);
      const accentRgb = hexToRgb(accentHex);
      const declaredTriplet = parseRgbTriplet(combo.tokens['--accent-rgb']);
      if (
        !accentRgb ||
        !declaredTriplet ||
        accentRgb[0] !== declaredTriplet[0] ||
        accentRgb[1] !== declaredTriplet[1] ||
        accentRgb[2] !== declaredTriplet[2]
      ) {
        console.error(
          `❌ FAIL [${combo.id}] --accent-rgb (${combo.tokens['--accent-rgb']}) !== hexToRgb(--accent ${accentHex} -> ${accentRgb ? accentRgb.join(', ') : 'null'})`
        );
        failed = true;
      }
    }

    // 3. Проверка всех пар контраста по 20 комбинациям (5 тем x 4 акцента)
    let totalChecks = 0;
    let failureCount = 0;
    let minTextRatio = Infinity;
    let minBorderRatio = Infinity;

    for (const pair of pairs) {
      for (const combo of combinations) {
        if (pair.theme !== 'all' && pair.theme !== combo.scheme && pair.theme !== combo.theme) {
          continue;
        }
        totalChecks++;

        const bgResolved = resolvePairBg(pair.bg, combo.tokens);
        if (bgResolved.error || !bgResolved.rgb) {
          console.error(`❌ FAIL [${combo.id}] ${pair.id}: ${bgResolved.error}`);
          failed = true;
          failureCount++;
          continue;
        }

        const fgExpr = pair.fg.startsWith('--') ? combo.tokens[pair.fg] : pair.fg;
        if (!fgExpr) {
          console.error(`❌ FAIL [${combo.id}] ${pair.id}: Токен ${pair.fg} не найден`);
          failed = true;
          failureCount++;
          continue;
        }
        const fgRgba = resolveColor(fgExpr, combo.tokens, bgResolved.rgb);
        const fgRgb = flattenOver(fgRgba, bgResolved.rgb);
        if (!fgRgb) {
          console.error(
            `❌ FAIL [${combo.id}] ${pair.id}: Не удалось вычислить цвет ${pair.fg} (${fgExpr})`
          );
          failed = true;
          failureCount++;
          continue;
        }

        const ratio = contrastRatio(fgRgb, bgResolved.rgb);
        if (pair.minRatio >= 4.5 && ratio < minTextRatio) minTextRatio = ratio;
        if (pair.minRatio < 4.5 && ratio < minBorderRatio) minBorderRatio = ratio;

        if (ratio < pair.minRatio) {
          failed = true;
          failureCount++;
          console.error(
            `❌ FAIL [${combo.id}] ${pair.id} (${pair.fg} vs ${bgResolved.desc}): ${ratio.toFixed(2)}:1 < ${pair.minRatio}:1`
          );
        } else if (verbose) {
          console.log(
            `✅ PASS [${combo.id}] ${pair.id} (${pair.fg} vs ${bgResolved.desc}): ${ratio.toFixed(2)}:1`
          );
        }
      }
    }

    // 4. Проверка отсутствия сырых цветов и обязательного наличия всех scopedSelectors в styles/{primitives,layout}.css
    for (const sel of SCOPED_SELECTORS) {
      const blocks = extractBlocksMatchingClass(stylesCombined, sel);
      if (blocks.length === 0) {
        console.error(
          `❌ Ошибка [D-12]: Селектор ${sel} из scopedSelectors не найден в styles/{primitives,layout}.css`
        );
        failed = true;
        continue;
      }
      if (checkRawColors(blocks.join('\n'), sel)) {
        failed = true;
      }
    }

    // 5. Проверка Toast.svelte (.toast), AuthLayout.svelte (.login-card) и SystemStatusCapsule.svelte
    const componentChecks = [
      { filePath: TOAST_PATH, label: 'Toast.svelte', selector: '.toast' },
      { filePath: AUTH_LAYOUT_PATH, label: 'AuthLayout.svelte', selector: '.login-card' },
      {
        filePath: STATUS_CAPSULE_PATH,
        label: 'SystemStatusCapsule.svelte',
        selector: '.capsule-mobile'
      },
      {
        filePath: STATUS_CAPSULE_PATH,
        label: 'SystemStatusCapsule.svelte',
        selector: '.mobile-traffic',
        requiredColorToken: '--on-deep-dim'
      }
    ];
    for (const chk of componentChecks) {
      if (!fs.existsSync(chk.filePath)) {
        console.error(`❌ Ошибка [D-12]: Файл ${chk.label} не найден (${chk.filePath})`);
        failed = true;
        continue;
      }
      const style = stripCssComments(extractStyleBlock(fs.readFileSync(chk.filePath, 'utf8')));
      const blocks = extractBlocksMatchingClass(style, chk.selector);
      if (blocks.length === 0) {
        console.error(`❌ Ошибка [D-12]: Селектор ${chk.selector} не найден в ${chk.label}`);
        failed = true;
        continue;
      }
      const joined = blocks.join('\n');
      if (checkRawColors(joined, `${chk.label} (${chk.selector})`)) {
        failed = true;
      }
      if (chk.requiredColorToken) {
        const expected = `var(${chk.requiredColorToken})`;
        const hasExpectedColor = joined.split(';').some((rawDecl) => {
          const colon = rawDecl.indexOf(':');
          if (colon === -1) return false;
          const prop = rawDecl.slice(0, colon).trim().toLowerCase();
          const val = rawDecl
            .slice(colon + 1)
            .replace(/\s+/g, '')
            .trim();
          return prop === 'color' && val === expected;
        });
        if (!hasExpectedColor) {
          console.error(
            `❌ Ошибка [D-13]: Селектор ${chk.selector} в ${chk.label} обязан использовать color: ${expected}`
          );
          failed = true;
        }
      }
    }

    if (failed) {
      console.error(
        `❌ check-contrast: ${combinations.length} combinations, ${totalChecks} checks, ${failureCount} contrast failures`
      );
      process.exit(1);
    }

    const minTextStr = Number.isFinite(minTextRatio) ? `${minTextRatio.toFixed(2)}:1` : 'n/a';
    const minBorderStr = Number.isFinite(minBorderRatio) ? `${minBorderRatio.toFixed(2)}:1` : 'n/a';
    console.log(
      `✅ check-contrast: ${combinations.length} combinations (${tsData.themes.size} themes × ${accentList.length} accents), ${totalChecks} checks, 0 failures (min text ${minTextStr}, min border ${minBorderStr}, ${SCOPED_SELECTORS.length} scoped selectors, 4-file parity OK)`
    );
    process.exit(0);
  } catch (err) {
    console.error('❌ Системная ошибка при проверке контраста:', err.stack || err.message);
    process.exit(1);
  }
}

if (require.main === module) {
  main();
}

module.exports = {
  stripCssComments,
  stripMediaPrint,
  hexToRgb,
  compositeOver,
  srgbChannel,
  relativeLuminance,
  contrastRatio,
  resolve,
  resolveColor,
  parseTokens,
  extractBlock,
  extractStyleBlock,
  checkRawColors
};
