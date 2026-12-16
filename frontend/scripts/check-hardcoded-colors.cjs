// Sibling script to check-contrast.cjs — детектор литеральных цветов
// в исходниках frontend/src/**/*.svelte и не-цветовых CSS-слоях
// (styles/tokens.css, styles/primitives.css, styles/layout.css).
// Единственный файл, где разрешены цветовые литералы — frontend/src/styles/themes.css.
// Подключён к npm run check:contrast (frontend/package.json) и запускается в CI.
const fs = require('fs');
const path = require('path');

const SRC_ROOT = path.join(__dirname, '../src');
const SCANNED_STYLE_LAYERS = new Set([
  'styles/tokens.css',
  'styles/primitives.css',
  'styles/layout.css'
]);

// Хешевая запись цвета: # + 3/4/6/8 hex-знаков, на границе слова.
const HEX_VALUE_RE = /#[0-9a-fA-F]{8}\b|#[0-9a-fA-F]{6}\b|#[0-9a-fA-F]{4}\b|#[0-9a-fA-F]{3}\b/g;
// Сырые числовые rgb()/rgba()/hsl()/hsla()/oklch(); rgba(var(--accent-rgb), a) использует var(...) и пропускается.
const RAW_RGB_RE = /\brgba?\(\s*\d{1,3}[\s,]+[^)]*\)/gi;
const RAW_FUNC_COLOR_RE = /\b(?:hsla?|oklch)\(\s*(?!var\()[^)]+\)/gi;

// Декларация CSS "property: value" (включая --custom-prop_1) до ';', '}' или конца строки.
const DECLARATION_RE = /(?:--[a-zA-Z0-9_-]+|[a-zA-Z-]+)\s*:\s*([^;{}]+)(?=[;}]|$)/g;

// Нулевой белый список (D-14, D-22): любые цветовые литералы вне themes.css запрещены.
const WHITELIST = [];

// Линейная замена /* ... */ комментариев пробелами с сохранением переносов строк.
function stripCssComments(text) {
  let out = '';
  let i = 0;
  const len = text.length;
  while (i < len) {
    if (text[i] === '/' && text[i + 1] === '*') {
      const end = text.indexOf('*/', i + 2);
      const stop = end === -1 ? len : end + 2;
      for (let j = i; j < stop; j++) {
        out += text[j] === '\n' ? '\n' : ' ';
      }
      i = stop;
    } else {
      out += text[i];
      i++;
    }
  }
  return out;
}

function findColorsInValue(value, valueStart, includeRawRgb, results) {
  let hexMatch;
  HEX_VALUE_RE.lastIndex = 0;
  while ((hexMatch = HEX_VALUE_RE.exec(value)) !== null) {
    results.push({ value: hexMatch[0], index: valueStart + hexMatch.index });
  }
  if (includeRawRgb) {
    let rgbMatch;
    RAW_RGB_RE.lastIndex = 0;
    while ((rgbMatch = RAW_RGB_RE.exec(value)) !== null) {
      results.push({ value: rgbMatch[0], index: valueStart + rgbMatch.index });
    }
    let funcMatch;
    RAW_FUNC_COLOR_RE.lastIndex = 0;
    while ((funcMatch = RAW_FUNC_COLOR_RE.exec(value)) !== null) {
      results.push({ value: funcMatch[0], index: valueStart + funcMatch.index });
    }
  }
}

function findColorsInDeclarations(text, includeRawRgb) {
  const results = [];
  const stripped = stripCssComments(text);
  let declMatch;
  DECLARATION_RE.lastIndex = 0;
  while ((declMatch = DECLARATION_RE.exec(stripped)) !== null) {
    const value = declMatch[1];
    const valueStart = declMatch.index + declMatch[0].length - value.length;
    findColorsInValue(value, valueStart, includeRawRgb, results);
  }
  return results;
}

// Линейное извлечение блоков <style>...</style> без backtracking-регулярок.
function extractStyleBlocks(content) {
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
    blocks.push({ text: content.slice(gt + 1, close), start: gt + 1 });
    pos = close + 8;
  }
  return blocks;
}

// Линейное извлечение значений inline-атрибутов style="..." / style='...'.
function extractInlineStyleAttrs(content) {
  const attrs = [];
  const re = /\bstyle\s*=\s*(["'])/g;
  let m;
  while ((m = re.exec(content)) !== null) {
    const quote = m[1];
    const start = m.index + m[0].length;
    const end = content.indexOf(quote, start);
    if (end === -1) break;
    attrs.push({ text: content.slice(start, end), start });
    re.lastIndex = end + 1;
  }
  return attrs;
}

// Извлечение значений директив Svelte style:prop="..." / '...' / {...} (включая |important).
function extractStyleDirectives(content) {
  const directives = [];
  const re = /\bstyle:[a-zA-Z0-9_-]+(?:\|[a-zA-Z]+)?\s*=\s*(["'{])/g;
  let m;
  while ((m = re.exec(content)) !== null) {
    const open = m[1];
    const start = m.index + m[0].length;
    let end = -1;
    if (open === '{') {
      let depth = 1;
      let quote = '';
      for (let i = start; i < content.length; i++) {
        const ch = content[i];
        if (quote) {
          if (ch === '\\') i++;
          else if (ch === quote) quote = '';
        } else if (ch === '"' || ch === "'" || ch === '`') {
          quote = ch;
        } else if (ch === '{') {
          depth++;
        } else if (ch === '}') {
          depth--;
          if (depth === 0) {
            end = i;
            break;
          }
        }
      }
    } else {
      end = content.indexOf(open, start);
    }
    if (end === -1) break;
    directives.push({ text: content.slice(start, end), start });
    re.lastIndex = end + 1;
  }
  return directives;
}

function isWhitelisted(file, value) {
  const lowerValue = value.toLowerCase();
  return WHITELIST.some((w) => w.file === file && w.value.toLowerCase() === lowerValue);
}

function lineAt(content, index) {
  return content.slice(0, index).split('\n').length;
}

function scanContent(content, relFile) {
  const findings = [];

  if (relFile.endsWith('.css')) {
    for (const hit of findColorsInDeclarations(content, true)) {
      if (isWhitelisted(relFile, hit.value)) continue;
      findings.push({ file: relFile, line: lineAt(content, hit.index), value: hit.value });
    }
    return findings;
  }

  for (const block of extractStyleBlocks(content)) {
    for (const hit of findColorsInDeclarations(block.text, true)) {
      if (isWhitelisted(relFile, hit.value)) continue;
      findings.push({
        file: relFile,
        line: lineAt(content, block.start + hit.index),
        value: hit.value
      });
    }
  }

  for (const attr of extractInlineStyleAttrs(content)) {
    for (const hit of findColorsInDeclarations(attr.text, true)) {
      if (isWhitelisted(relFile, hit.value)) continue;
      findings.push({
        file: relFile,
        line: lineAt(content, attr.start + hit.index),
        value: hit.value
      });
    }
  }

  for (const dir of extractStyleDirectives(content)) {
    const hits = [];
    findColorsInValue(stripCssComments(dir.text), 0, true, hits);
    for (const hit of hits) {
      if (isWhitelisted(relFile, hit.value)) continue;
      findings.push({
        file: relFile,
        line: lineAt(content, dir.start + hit.index),
        value: hit.value
      });
    }
  }

  return findings;
}

function toSrcRelative(filePath) {
  const abs = path.resolve(filePath);
  return path.relative(SRC_ROOT, abs).split(path.sep).join('/');
}

function scanFile(filePath) {
  const relFile = toSrcRelative(filePath);
  const content = fs.readFileSync(filePath, 'utf8');
  return scanContent(content, relFile);
}

// Сканирует все *.svelte + 3 не-цветовых слоя CSS (tokens.css, primitives.css, layout.css).
// Единственный файл, исключённый из скана — styles/themes.css (источник истины палитр 5x4).
function walkTargetFiles(dir) {
  const results = [];
  const entries = fs.readdirSync(dir, { withFileTypes: true });
  for (const entry of entries) {
    if (entry.isSymbolicLink()) continue;
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      results.push(...walkTargetFiles(full));
    } else if (entry.isFile()) {
      if (entry.name.endsWith('.svelte')) {
        results.push(full);
      } else if (entry.name.endsWith('.css')) {
        const rel = toSrcRelative(full);
        if (SCANNED_STYLE_LAYERS.has(rel)) {
          results.push(full);
        }
      }
    }
  }
  return results;
}

function scanDir(dir) {
  const findings = [];
  for (const file of walkTargetFiles(dir)) {
    findings.push(...scanFile(file));
  }
  return findings;
}

function main() {
  const args = process.argv.slice(2);
  const pathIndex = args.indexOf('--path');
  const findings =
    pathIndex !== -1 && args[pathIndex + 1] ? scanFile(args[pathIndex + 1]) : scanDir(SRC_ROOT);

  for (const f of findings) {
    console.log(`${f.file}:${f.line} ${f.value}`);
  }
  console.log(`\nВсего находок: ${findings.length}`);

  process.exit(findings.length > 0 ? 1 : 0);
}

module.exports = { scanContent, scanFile, scanDir, WHITELIST, SRC_ROOT, SCANNED_STYLE_LAYERS };

if (require.main === module) {
  main();
}
