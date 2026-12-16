const fs = require('fs');
const path = require('path');
const zlib = require('zlib');

const DIST_DIR = path.join(__dirname, '../dist');
const DIST_ASSETS_DIR = path.join(DIST_DIR, 'assets');
const MANIFEST_PATH = path.join(DIST_DIR, '.vite/manifest.json');
const SRC_INDEX_HTML_PATH = path.join(__dirname, '../index.html');
const DIST_INDEX_HTML_PATH = path.join(DIST_DIR, 'index.html');
const FONTS_CSS_PATH = path.join(__dirname, '../src/styles/fonts.css');
const BUDGET_BYTES = 200 * 1024; // 200 KB gzip JS первого экрана
const CSS_BUDGET_BYTES = 32 * 1024; // 32 KB gzip критического CSS
const CSS_ANCHORS = ['@font-face', '--spacing-4', '--bg-card', '.btn', '.sidebar', '.svelte-'];

function findEntryChunk(manifest) {
  const keys = Object.keys(manifest);
  for (const key of keys) {
    if (!Object.hasOwn(manifest, key)) continue;
    const entry = manifest[key];
    if (entry && entry.isEntry === true) return entry;
  }
  return null;
}

// Чанки первого экрана: entry и его статические импорты (транзитивно) — их
// браузер грузит сразу (<script> + <link rel="modulepreload">). Динамические
// импорты (ленивые вкладки) не учитываются.
function collectFirstScreenChunks(manifest, entry) {
  const files = [];
  const seen = new Set();
  const walk = (chunk) => {
    if (!chunk || seen.has(chunk.file)) return;
    seen.add(chunk.file);
    files.push(chunk.file);
    for (const key of chunk.imports || []) {
      if (Object.hasOwn(manifest, key)) walk(manifest[key]);
    }
  };
  walk(entry);
  return files;
}

function collectFirstScreenCss(manifest, entry) {
  const cssFiles = [];
  const seen = new Set();
  const visited = new Set();
  const walk = (chunk) => {
    if (!chunk || visited.has(chunk.file)) return;
    visited.add(chunk.file);
    for (const css of chunk.css || []) {
      if (!seen.has(css)) {
        seen.add(css);
        cssFiles.push(css);
      }
    }
    for (const key of chunk.imports || []) {
      if (Object.hasOwn(manifest, key)) walk(manifest[key]);
    }
  };
  walk(entry);
  return cssFiles;
}

function gzipSize(buffer) {
  return zlib.gzipSync(buffer, { level: 9 }).length;
}

function formatKb(bytes) {
  return (bytes / 1024).toFixed(2);
}

// Проверка D-06: в index.html не должно быть внешних абсолютных ссылок
// (http://, https:// или схемо-относительных //) в href/src тегов <link>/<script>.
// data: URI и относительные пути нарушением не считаются.
function checkNoExternalResources(html) {
  const violations = [];
  const tagRegex = /<(link|script)\b[^>]*>/gi;
  let tagMatch;
  while ((tagMatch = tagRegex.exec(html)) !== null) {
    const tag = tagMatch[0];
    const attrRegex = /\b(href|src)\s*=\s*(?:"([^"]*)"|'([^']*)')/gi;
    let attrMatch;
    while ((attrMatch = attrRegex.exec(tag)) !== null) {
      const value = attrMatch[2] ?? attrMatch[3];
      if (/^(https?:)?\/\//i.test(value)) {
        violations.push(value);
      }
    }
  }
  return violations;
}

// Проверка D-02: CSP `script-src 'self'` запрещает inline-скрипты, поэтому каждый
// <script> обязан иметь src и пустое тело. Возвращает фрагменты-нарушения.
function checkNoInlineScripts(html) {
  const violations = [];
  const scriptRegex = /<script\b([^>]*)>([\s\S]*?)<\/script[^>]*>/gi;
  let match;
  while ((match = scriptRegex.exec(html)) !== null) {
    const hasSrc = /\bsrc\s*=/i.test(match[1]);
    if (!hasSrc || match[2].trim() !== '') {
      violations.push(match[0].slice(0, 80));
    }
  }
  return violations;
}

// Проверка D-02: в dist лежит theme-init.js, и index.html подключает его.
function checkThemeInitPresent(distDir) {
  const scriptPath = path.join(distDir, 'theme-init.js');
  const htmlPath = path.join(distDir, 'index.html');
  if (!fs.existsSync(scriptPath) || !fs.existsSync(htmlPath)) return false;
  return fs.readFileSync(htmlPath, 'utf8').includes('theme-init.js');
}

function stripCssComments(css) {
  let out = '';
  let i = 0;
  const len = css.length;
  while (i < len) {
    if (css[i] === '/' && css[i + 1] === '*') {
      const end = css.indexOf('*/', i + 2);
      i = end === -1 ? len : end + 2;
      out += ' ';
    } else {
      out += css[i++];
    }
  }
  return out;
}

// Проверка D-05: в @font-face блоках src должен ссылаться только на .woff2.
// Локальные fallback-объявления `src: local(...)` без `url(...)` разрешены.
function checkWoff2Only(css) {
  const violations = [];
  const cleanCss = stripCssComments(css);
  const fontFaceRegex = /@font-face\s*\{([^}]*)\}/gi;
  let faceMatch;
  while ((faceMatch = fontFaceRegex.exec(cleanCss)) !== null) {
    const block = faceMatch[1];
    const srcRegex = /(?<![\w-])src\s*:\s*([^;}]+)/gi;
    let srcMatch;
    while ((srcMatch = srcRegex.exec(block)) !== null) {
      const urlRegex = /url\(\s*['"]?([^'")]+)['"]?\s*\)/gi;
      let urlMatch;
      while ((urlMatch = urlRegex.exec(srcMatch[1])) !== null) {
        const value = urlMatch[1].trim();
        const cleanPath = value.split(/[?#]/)[0].trim().toLowerCase();
        if (!cleanPath.endsWith('.woff2')) {
          violations.push(value);
        }
      }
    }
  }
  return violations;
}

function listDistAssetFiles(assetsDir) {
  if (!fs.existsSync(assetsDir)) return [];
  const files = [];
  for (const entry of fs.readdirSync(assetsDir, { withFileTypes: true })) {
    if (entry.isSymbolicLink() || !entry.isFile()) continue;
    files.push(entry.name);
  }
  return files;
}

// Проверка D-01 / D-22 / T-157-01: в собранном CSS не должно быть
// неинлайненных @import, внешних url(http/https/...) и встроенных url(data:...).
function checkCssContentViolations(css) {
  const violations = [];
  if (/@import\b/i.test(css)) {
    violations.push('обнаружен неинлайненный @import');
  }
  const urlRegex = /url\(\s*['"]?([^'")]+)['"]?\s*\)/gi;
  let m;
  while ((m = urlRegex.exec(css)) !== null) {
    const raw = m[1].trim();
    if (/^(https?:)?\/\//i.test(raw)) {
      violations.push(`внешний URL: ${raw.slice(0, 80)}`);
    } else if (/^data:/i.test(raw)) {
      violations.push(`встроенный data-URI: ${raw.slice(0, 60)}`);
    }
  }
  return violations;
}

// Проверка D-01: строгий монотонный порядок якорей в dist/assets/index-*.css
function checkAnchorOrder(css) {
  const positions = Object.create(null);
  const errors = [];
  let prevAnchor = null;
  let prevPos = -1;
  for (const anchor of CSS_ANCHORS) {
    const pos = css.indexOf(anchor);
    positions[anchor] = pos;
    if (pos === -1) {
      errors.push(`якорь «${anchor}» не найден в критическом CSS`);
    } else if (prevPos !== -1 && pos <= prevPos) {
      errors.push(`нарушен порядок каскада: «${prevAnchor}» (${prevPos}) >= «${anchor}» (${pos})`);
    }
    if (pos !== -1) {
      prevAnchor = anchor;
      prevPos = pos;
    }
  }
  return { ok: errors.length === 0, errors, positions };
}

function checkTwemojiPresent(assetsDir) {
  const files = listDistAssetFiles(assetsDir);
  return files.some((name) => /twemojimozilla.*\.woff2$/i.test(name));
}

function main(argv) {
  try {
    const args = argv || [];
    const reportOnly = args.includes('--report');
    let failed = false;
    let manifest = null;
    let entry = null;

    // Группа 1: бюджет размера JS первого экрана (entry + статические импорты)
    console.log('🔄 Проверка бюджета размера бандла...');
    if (!fs.existsSync(MANIFEST_PATH)) {
      console.error('❌ Не найден dist/.vite/manifest.json — сначала выполните npm run build');
      failed = true;
    } else {
      manifest = JSON.parse(fs.readFileSync(MANIFEST_PATH, 'utf8'));
      entry = findEntryChunk(manifest);
      if (!entry) {
        console.error('❌ Не найден entry-чанк в dist/.vite/manifest.json');
        failed = true;
      } else {
        const budgetKb = formatKb(BUDGET_BYTES);
        let gzipBytes = 0;
        for (const file of collectFirstScreenChunks(manifest, entry)) {
          const chunkBytes = gzipSize(fs.readFileSync(path.join(DIST_DIR, file)));
          gzipBytes += chunkBytes;
          console.log(`chunk: ${file} — ${formatKb(chunkBytes)} KB gzip`);
        }
        const kb = formatKb(gzipBytes);

        console.log(`gzip первого экрана: ${kb} KB (бюджет ${budgetKb} KB)`);

        if (gzipBytes > BUDGET_BYTES) {
          console.error(`❌ FAIL: первый экран = ${kb} KB gzip > ${budgetKb} KB бюджет`);
          failed = true;
        } else {
          console.log(`✅ PASS: первый экран = ${kb} KB gzip ≤ ${budgetKb} KB бюджет`);
        }
      }
    }

    // Группа 1б (D-01, D-22, T-157-01): критический CSS <= 32 KB gzip, порядок якорей,
    // 0 @import, 0 внешних url(http/https/...) и 0 url(data:...)
    console.log('🔄 Проверка критического CSS, порядка каскада и чистоты URL...');
    const assetFiles = listDistAssetFiles(DIST_ASSETS_DIR);
    const allCssFiles = assetFiles.filter((name) => name.endsWith('.css'));
    const entryCssRel = manifest && entry ? collectFirstScreenCss(manifest, entry) : [];
    const indexCssFiles =
      entryCssRel.length > 0
        ? entryCssRel
        : allCssFiles.filter((name) => /^index-.*\.css$/i.test(name)).map((n) => `assets/${n}`);

    let cssOk = true;
    if (indexCssFiles.length === 0) {
      console.error('❌ Не найден критический CSS (dist/assets/index-*.css)');
      cssOk = false;
    } else {
      let cssGzipBytes = 0;
      let combinedEntryCss = '';
      for (const relCss of indexCssFiles) {
        const fullCssPath = path.join(DIST_DIR, relCss);
        if (!fs.existsSync(fullCssPath)) {
          console.error(`❌ Отсутствует CSS-файл из manifest: ${relCss}`);
          cssOk = false;
          continue;
        }
        const buf = fs.readFileSync(fullCssPath);
        const gz = gzipSize(buf);
        cssGzipBytes += gz;
        combinedEntryCss += buf.toString('utf8');
        console.log(`css: ${relCss} — ${formatKb(gz)} KB gzip`);
      }
      const cssKb = formatKb(cssGzipBytes);
      const cssBudgetKb = formatKb(CSS_BUDGET_BYTES);
      if (cssGzipBytes > CSS_BUDGET_BYTES) {
        console.error(`❌ FAIL: критический CSS = ${cssKb} KB gzip > ${cssBudgetKb} KB бюджет`);
        cssOk = false;
      } else {
        console.log(`✅ PASS: критический CSS = ${cssKb} KB gzip ≤ ${cssBudgetKb} KB бюджет`);
      }

      const anchorCheck = checkAnchorOrder(combinedEntryCss);
      if (!anchorCheck.ok) {
        for (const err of anchorCheck.errors) {
          console.error(`❌ Каскад CSS: ${err}`);
        }
        cssOk = false;
      } else {
        console.log(`✅ PASS: порядок якорей каскада соблюдён (${CSS_ANCHORS.join(' < ')})`);
      }
    }

    for (const cssName of allCssFiles) {
      const content = fs.readFileSync(path.join(DIST_ASSETS_DIR, cssName), 'utf8');
      for (const v of checkCssContentViolations(content)) {
        console.error(`❌ dist/assets/${cssName}: ${v}`);
        cssOk = false;
      }
    }
    if (!cssOk) {
      failed = true;
    }

    // Группа 2 (D-06): index.html и собранный dist/index.html не должны содержать
    // ссылок на внешние хосты.
    console.log('🔄 Проверка отсутствия внешних CDN-ресурсов (D-06)...');
    let externalOk = true;
    if (fs.existsSync(SRC_INDEX_HTML_PATH)) {
      const html = fs.readFileSync(SRC_INDEX_HTML_PATH, 'utf8');
      for (const violation of checkNoExternalResources(html)) {
        console.error(`❌ Внешний ресурс в index.html: ${violation}`);
        externalOk = false;
      }
    }
    if (fs.existsSync(DIST_INDEX_HTML_PATH)) {
      const html = fs.readFileSync(DIST_INDEX_HTML_PATH, 'utf8');
      for (const violation of checkNoExternalResources(html)) {
        console.error(`❌ Внешний ресурс в dist/index.html: ${violation}`);
        externalOk = false;
      }
    }
    if (externalOk) {
      console.log('✅ PASS: внешних CDN-ресурсов в index.html не найдено');
    } else {
      failed = true;
    }

    // Группа (D-02): без inline-скриптов (CSP) и с head-скриптом темы в dist.
    console.log('🔄 Проверка inline-скриптов и head-скрипта темы (D-02)...');
    let themeOk = true;
    for (const [label, file] of [
      ['index.html', SRC_INDEX_HTML_PATH],
      ['dist/index.html', DIST_INDEX_HTML_PATH]
    ]) {
      if (!fs.existsSync(file)) continue;
      for (const violation of checkNoInlineScripts(fs.readFileSync(file, 'utf8'))) {
        console.error(`❌ Inline-скрипт в ${label}: ${violation}`);
        themeOk = false;
      }
    }
    if (!checkThemeInitPresent(DIST_DIR)) {
      console.error('❌ В dist нет theme-init.js или index.html его не подключает');
      themeOk = false;
    }
    if (themeOk) {
      console.log('✅ PASS: inline-скриптов нет, theme-init.js подключён');
    } else {
      failed = true;
    }

    // Группа 3 (D-05, D-22): все @font-face в fonts.css ссылаются только на .woff2,
    // и шрифт TwemojiMozilla собран в dist/assets/.
    console.log('🔄 Проверка woff2-only политики шрифтов и TwemojiMozilla...');
    let fontsOk = true;
    if (fs.existsSync(FONTS_CSS_PATH)) {
      const css = fs.readFileSync(FONTS_CSS_PATH, 'utf8');
      for (const violation of checkWoff2Only(css)) {
        console.error(`❌ Шрифт не в формате woff2 в fonts.css: ${violation}`);
        fontsOk = false;
      }
    }
    if (!checkTwemojiPresent(DIST_ASSETS_DIR)) {
      console.error('❌ В dist/assets/ не найден шрифт TwemojiMozilla (*.woff2)');
      fontsOk = false;
    }
    if (fontsOk) {
      console.log('✅ PASS: все @font-face используют woff2/local, TwemojiMozilla присутствует');
    } else {
      failed = true;
    }

    if (reportOnly) {
      process.exit(0);
      return;
    }

    if (failed) {
      console.error('\n❌ Проверка бюджета бандла и политики ассетов не пройдена!');
      process.exit(1);
    } else {
      console.log('\n✅ Все проверки бюджета бандла и политики ассетов успешно пройдены!');
      process.exit(0);
    }
  } catch (err) {
    console.error('❌ Системная ошибка при проверке размера бандла:', err.stack || err.message);
    process.exit(1);
  }
}

if (require.main === module) {
  main(process.argv.slice(2));
}

module.exports = {
  BUDGET_BYTES,
  CSS_BUDGET_BYTES,
  CSS_ANCHORS,
  findEntryChunk,
  gzipSize,
  formatKb,
  checkNoExternalResources,
  checkNoInlineScripts,
  checkThemeInitPresent,
  checkWoff2Only,
  checkCssContentViolations,
  checkAnchorOrder,
  checkTwemojiPresent
};
