/* eslint-disable */
const fs = require('fs');
const path = require('path');

const STYLES_DIR = path.join(__dirname, '../src/styles');
const STYLE_LAYERS = ['tokens.css', 'themes.css', 'primitives.css', 'layout.css'];
const PAIRS_PATH = path.join(__dirname, 'contrast-pairs.json');
const TOAST_PATH = path.join(__dirname, '../src/components/Toast.svelte');
const LOGIN_PATH = path.join(__dirname, '../src/Login.svelte');
const CAPSULE_PATH = path.join(__dirname, '../src/components/status/SystemStatusCapsule.svelte');
const THEME_INIT_PATH = path.join(__dirname, '../public/theme-init.js');

const ACCENTS = ['default', 'indigo', 'steel', 'graphite'];

const D06_SCOPED_SELECTORS = [
  '.alert-info',
  '.alert-success',
  '.alert-error',
  '.alert-warning',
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
  '.status-dot',
  '.status-badge-value',
  '.version-badge',
  '.api-offline'
];

function readStylesCss() {
  return STYLE_LAYERS.map((name) => fs.readFileSync(path.join(STYLES_DIR, name), 'utf8')).join(
    '\n'
  );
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
  const re = /<style\b[^>]*>([\s\S]*?)<\/style>/gi;
  let match;
  while ((match = re.exec(content)) !== null) {
    blocks.push(match[1]);
  }
  return blocks.join('\n');
}

function parseTokens(blockText) {
  const tokens = {};
  const re = /--([\w-]+)\s*:\s*([^;\r\n]+);/g;
  let match;
  while ((match = re.exec(blockText)) !== null) {
    tokens[`--${match[1]}`] = match[2].trim();
  }
  return tokens;
}

function resolve(value, tokens, depth = 0) {
  if (typeof value !== 'string' || depth > 6) return value;
  const trimmed = value.trim();
  if (!trimmed.includes('var(')) return trimmed;
  let changed = false;
  const replaced = trimmed.replace(/var\((--[\w-]+)\)/g, (full, name) => {
    if (tokens[name] === undefined) return full;
    changed = true;
    return tokens[name];
  });
  return changed ? resolve(replaced, tokens, depth + 1) : replaced;
}

function expandShortHex(clean) {
  if (clean.length === 3 || clean.length === 4) {
    return clean
      .split('')
      .map((c) => c + c)
      .join('');
  }
  return clean;
}

function parseHexColor(raw) {
  const clean = expandShortHex(raw.replace(/^#/, ''));
  if (!/^[0-9a-fA-F]+$/.test(clean)) return null;
  if (clean.length !== 6 && clean.length !== 8) return null;
  const r = parseInt(clean.slice(0, 2), 16);
  const g = parseInt(clean.slice(2, 4), 16);
  const b = parseInt(clean.slice(4, 6), 16);
  const alpha = clean.length === 8 ? parseInt(clean.slice(6, 8), 16) / 255 : 1;
  return { rgb: [r, g, b], alpha };
}

function parseRgbColor(raw) {
  const m = /^rgba?\(\s*(\d+)\s*,\s*(\d+)\s*,\s*(\d+)(?:\s*,\s*([\d.]+))?\s*\)$/i.exec(raw);
  if (!m) return null;
  const rgb = [parseInt(m[1], 10), parseInt(m[2], 10), parseInt(m[3], 10)];
  const alpha = m[4] !== undefined ? parseFloat(m[4]) : 1;
  return { rgb, alpha };
}

function parseColorWithAlpha(value) {
  if (typeof value !== 'string') return null;
  const trimmed = value.trim();
  if (!trimmed) return null;
  if (/^rgba?\(/i.test(trimmed)) {
    return parseRgbColor(trimmed);
  }
  return parseHexColor(trimmed);
}

function hexToRgb(hex) {
  const parsed = parseColorWithAlpha(hex);
  if (!parsed) return null;
  if (parsed.alpha < 1) {
    console.warn(
      `⚠️ Предупреждение: Получен цвет с прозрачностью (alpha = ${parsed.alpha.toFixed(2)}): ${hex}. Альфа-канал будет проигнорирован при расчете контраста.`
    );
  }
  return parsed.rgb;
}

function compositeOver(fgRgb, alpha, bgRgb) {
  return fgRgb.map((c, i) => Math.round(alpha * c + (1 - alpha) * bgRgb[i]));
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
  const propRegex =
    /^\s*(color|background|background-color|border-color|scrollbar-color)\s*:\s*([^;]+);/gim;
  let match;
  while ((match = propRegex.exec(blockText)) !== null) {
    const prop = match[1].toLowerCase();
    const val = match[2].trim();
    if (/(#[0-9a-fA-F]{3,8}\b|rgba?\(\s*\d)/.test(val)) {
      console.error(
        `❌ Ошибка [D-06]: Селектор ${contextName} содержит сырой цвет в свойстве ${prop}: ${val}`
      );
      hasRaw = true;
    }
  }
  return hasRaw;
}

function buildThemeVariants(css, themeInit) {
  let failed = false;
  const rootText = extractBlock(css, /:root\s*\{/);
  const lightText = extractBlock(css, /\[data-scheme=['"]light['"]\]\s*\{/);
  const darkTokens = parseTokens(rootText);
  const lightTokens = { ...darkTokens, ...parseTokens(lightText) };

  const variants = [
    { name: 'dark', scheme: 'dark', tokens: darkTokens },
    { name: 'light', scheme: 'light', tokens: lightTokens }
  ];

  for (const m of themeInit.matchAll(/^\s*(\w+): \['(light|dark)'/gm)) {
    const [, name, scheme] = m;
    if (name === 'dark' || name === 'light') continue;
    const block = extractBlock(css, new RegExp(`\\[data-theme=['"]${name}['"]\\]\\s*\\{`));
    if (!block) {
      console.error(`❌ Ошибка: в styles/themes.css нет блока [data-theme='${name}']`);
      failed = true;
      continue;
    }
    const base = scheme === 'light' ? lightTokens : darkTokens;
    variants.push({ name, scheme, tokens: { ...base, ...parseTokens(block) } });
  }

  return { variants, failed };
}

function extractAccentTokens(css, accent, scheme) {
  if (accent === 'default') return { tokens: {}, found: true };
  const selectorRe =
    scheme === 'light'
      ? new RegExp(`\\[data-scheme=['"]light['"]\\]\\[data-accent=['"]${accent}['"]\\]\\s*\\{`)
      : new RegExp(
          `\\[data-accent=['"]${accent}['"]\\]:not\\(\\[data-scheme=['"]light['"]\\]\\)\\s*\\{`
        );
  const block = extractBlock(css, selectorRe);
  if (!block) return { tokens: {}, found: false };
  return { tokens: parseTokens(block), found: true };
}

function buildThemeAccentMatrix(css, themeInit) {
  const { variants, failed: themesFailed } = buildThemeVariants(css, themeInit);
  let failed = themesFailed;
  const combos = [];
  const accentCache = new Map();

  for (const scheme of ['dark', 'light']) {
    for (const accent of ACCENTS) {
      const key = `${scheme}:${accent}`;
      const res = extractAccentTokens(css, accent, scheme);
      if (!res.found) {
        console.error(
          `❌ Ошибка: в styles/themes.css нет блока акцента '${accent}' для схемы '${scheme}'`
        );
        failed = true;
      }
      accentCache.set(key, res.tokens);
    }
  }

  for (const variant of variants) {
    for (const accent of ACCENTS) {
      const accentTokens = accentCache.get(`${variant.scheme}:${accent}`) || {};
      combos.push({
        name: `${variant.name}/${accent}`,
        themeName: variant.name,
        accent,
        scheme: variant.scheme,
        tokens: { ...variant.tokens, ...accentTokens }
      });
    }
  }

  return { combos, expectedCount: variants.length * ACCENTS.length, failed };
}

function resolveTokenColor(tokenName, tokens) {
  const raw = tokens[tokenName];
  if (!raw) return { error: `Токен ${tokenName} не найден` };
  const resolved = resolve(raw, tokens);
  const color = parseColorWithAlpha(resolved);
  if (!color) {
    return { error: `Не удалось распарсить цвет токена ${tokenName} (${resolved})` };
  }
  return { color, resolved };
}

function resolveMixBackground(bgSpec, base, tokens) {
  const mixRes = resolveTokenColor(bgSpec.mixToken, tokens);
  if (mixRes.error) return mixRes;
  const alpha = ((bgSpec.mixPercent ?? 0) / 100) * mixRes.color.alpha;
  return {
    rgb: compositeOver(mixRes.color.rgb, alpha, base.rgb),
    desc: `${bgSpec.mixPercent}% var(${bgSpec.mixToken}) over ${base.desc}`
  };
}

function resolveOverlayBackground(bgSpec, base, tokens) {
  if (bgSpec.overlayToken) {
    const ovRes = resolveTokenColor(bgSpec.overlayToken, tokens);
    if (ovRes.error) return ovRes;
    return {
      rgb: compositeOver(ovRes.color.rgb, ovRes.color.alpha, base.rgb),
      desc: `var(${bgSpec.overlayToken}) over ${base.desc}`
    };
  }
  if (bgSpec.overlayRgba) {
    const ovColor = parseColorWithAlpha(bgSpec.overlayRgba);
    if (!ovColor) {
      return { error: `Не удалось распарсить overlayRgba (${bgSpec.overlayRgba})` };
    }
    return {
      rgb: compositeOver(ovColor.rgb, ovColor.alpha, base.rgb),
      desc: `${bgSpec.overlayRgba} over ${base.desc}`
    };
  }
  return { error: 'Объект bg должен содержать mixToken, overlayToken или overlayRgba' };
}

function resolveBackground(bgSpec, tokens) {
  if (typeof bgSpec === 'string') {
    const res = resolveTokenColor(bgSpec, tokens);
    if (res.error) return res;
    if (res.color.alpha < 1) {
      return {
        error: `Фоновый токен ${bgSpec} (${res.resolved}) имеет альфа-канал ${res.color.alpha} без подложки over`
      };
    }
    return { rgb: res.color.rgb, desc: bgSpec };
  }
  if (!bgSpec || typeof bgSpec !== 'object' || !bgSpec.over) {
    return { error: 'Некорректное описание bg в contrast-pairs.json' };
  }
  const base = resolveBackground(bgSpec.over, tokens);
  if (base.error) return base;
  if (bgSpec.mixToken) {
    return resolveMixBackground(bgSpec, base, tokens);
  }
  return resolveOverlayBackground(bgSpec, base, tokens);
}

function evaluatePair(pair, combo) {
  const bgRes = resolveBackground(pair.bg, combo.tokens);
  if (bgRes.error) {
    return { ok: false, error: `[${combo.name}] ${pair.id}: ${bgRes.error}` };
  }
  const fgRes = resolveTokenColor(pair.fg, combo.tokens);
  if (fgRes.error) {
    return { ok: false, error: `[${combo.name}] ${pair.id}: ${fgRes.error}` };
  }
  const effectiveFgRgb =
    fgRes.color.alpha < 1
      ? compositeOver(fgRes.color.rgb, fgRes.color.alpha, bgRes.rgb)
      : fgRes.color.rgb;
  const ratio = contrastRatio(effectiveFgRgb, bgRes.rgb);
  if (ratio < pair.minRatio) {
    return {
      ok: false,
      ratio,
      error: `FAIL [${combo.name}] ${pair.id} (${pair.fg} vs ${bgRes.desc}): ${ratio.toFixed(2)}:1 < ${pair.minRatio}:1`
    };
  }
  return { ok: true, ratio, bgDesc: bgRes.desc };
}

function runContrastMatrix(pairs, combos) {
  let failed = false;
  let totalChecks = 0;

  for (const combo of combos) {
    let comboChecks = 0;
    let minRatio = Infinity;
    let comboFailed = false;

    for (const pair of pairs) {
      if (pair.theme !== combo.scheme) continue;
      comboChecks++;
      totalChecks++;
      const res = evaluatePair(pair, combo);
      if (!res.ok) {
        console.error(`❌ ${res.error}`);
        failed = true;
        comboFailed = true;
      } else if (res.ratio < minRatio) {
        minRatio = res.ratio;
      }
    }

    if (comboChecks === 0) {
      console.error(`❌ Ошибка: Для комбинации [${combo.name}] проверено 0 пар`);
      failed = true;
    } else if (!comboFailed) {
      console.log(`✅ PASS [${combo.name}] (${comboChecks} пар, мин. ${minRatio.toFixed(2)}:1)`);
    }
  }

  return { failed, totalChecks };
}

function checkSvelteSelectorRawColors(filePath, selectorRe, label) {
  if (!fs.existsSync(filePath)) return false;
  const content = fs.readFileSync(filePath, 'utf8');
  const style = extractStyleBlock(content);
  const block = extractBlock(style, selectorRe);
  return Boolean(block && checkRawColors(block, label));
}

function checkCapsuleMobileTraffic() {
  if (!fs.existsSync(CAPSULE_PATH)) {
    console.error('❌ Ошибка [D-06]: Не найден файл SystemStatusCapsule.svelte');
    return true;
  }
  const content = fs.readFileSync(CAPSULE_PATH, 'utf8');
  const style = extractStyleBlock(content);
  const block = extractBlock(style, /\.mobile-traffic(?![a-zA-Z0-9_-])[^{]*\{/);
  if (!block) {
    console.error(
      '❌ Ошибка [D-06]: В SystemStatusCapsule.svelte не найден селектор .mobile-traffic'
    );
    return true;
  }
  let failed = checkRawColors(block, 'SystemStatusCapsule.svelte (.mobile-traffic)');
  if (/color\s*:\s*[^;]*var\(--fg-secondary\)/i.test(block)) {
    console.error(
      '❌ Ошибка [D-06]: SystemStatusCapsule.svelte (.mobile-traffic) не должен использовать var(--fg-secondary) поверх фиксированного тёмного стекла'
    );
    failed = true;
  }
  return failed;
}

function runD06Checks(css) {
  let failed = false;
  console.log('🔄 Запуск проверки отсутствия сырых hex/rgba в D-05 селекторах...');

  for (const sel of D06_SCOPED_SELECTORS) {
    const escapedSelector = sel.replace(/[-/\\^$*+?.()|[\]{}]/g, '\\$&');
    const regex = new RegExp(escapedSelector + '(?![a-zA-Z0-9_-])[^{]*\\{');
    const block = extractBlock(css, regex);
    if (block && checkRawColors(block, sel)) {
      failed = true;
    }
  }

  if (
    checkSvelteSelectorRawColors(
      TOAST_PATH,
      /\.toast(?![a-zA-Z0-9_-])[^{]*\{/,
      'Toast.svelte (.toast)'
    )
  ) {
    failed = true;
  }
  if (
    checkSvelteSelectorRawColors(
      LOGIN_PATH,
      /\.login-card(?![a-zA-Z0-9_-])[^{]*\{/,
      'Login.svelte (.login-card)'
    )
  ) {
    failed = true;
  }
  if (checkCapsuleMobileTraffic()) {
    failed = true;
  }

  return failed;
}

function main() {
  try {
    const css = readStylesCss();
    const themeInit = fs.readFileSync(THEME_INIT_PATH, 'utf8');
    const pairs = JSON.parse(fs.readFileSync(PAIRS_PATH, 'utf8'));

    console.log('🔄 Запуск проверки контраста WCAG AA (5 тем × 4 акцента)...');

    const {
      combos,
      expectedCount,
      failed: matrixBuildFailed
    } = buildThemeAccentMatrix(css, themeInit);
    let failed = matrixBuildFailed;

    if (combos.length < 20 || combos.length !== expectedCount) {
      console.error(
        `❌ Ошибка: Ожидалось 20 комбинаций (5 тем × 4 акцента), получено ${combos.length}`
      );
      failed = true;
    }

    const { failed: matrixFailed, totalChecks } = runContrastMatrix(pairs, combos);
    if (matrixFailed) failed = true;

    if (runD06Checks(css)) failed = true;

    if (failed) {
      console.error('\n❌ Проверка контраста не пройдена!');
      process.exit(1);
    } else {
      console.log(
        `\n✅ Все проверки контраста успешно пройдены! (${combos.length} комбинаций, ${totalChecks} проверок)`
      );
      process.exit(0);
    }
  } catch (err) {
    console.error('❌ Системная ошибка при проверке контраста:', err.stack || err.message);
    process.exit(1);
  }
}

if (require.main === module) {
  main();
}

module.exports = {
  hexToRgb,
  parseColorWithAlpha,
  compositeOver,
  srgbChannel,
  relativeLuminance,
  contrastRatio,
  resolve,
  parseTokens,
  extractBlock,
  extractStyleBlock,
  checkRawColors,
  readStylesCss,
  buildThemeAccentMatrix,
  resolveBackground,
  evaluatePair
};
