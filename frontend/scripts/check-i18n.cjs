// Страж интернационализации:
//  1) паритет базовых ключей, непустые значения и паритет {param} в src/i18n.ts (ru/en);
//  2) отсутствие дублей ключей в сыром JSON, паритет ключей, непустые "" и паритет {param}
//     в src/locales/ru.json и src/locales/en.json;
//  3) сканирование .svelte, .ts и .svelte.ts: все ключи $t()/t() и формы _one/_few/_many
//     для всех вызовов $tp()/tp() обязаны существовать в обоих словарях;
//  4) запрет фолбэков $t(...) || 'кириллица' и хардкодной кириллицы в .svelte.
const fs = require('fs');
const path = require('path');

const frontendDir = path.resolve(__dirname, '..');
const i18nPath = path.join(frontendDir, 'src/i18n.ts');
const ruJsonPath = path.join(frontendDir, 'src/locales/ru.json');
const enJsonPath = path.join(frontendDir, 'src/locales/en.json');
const srcDir = path.join(frontendDir, 'src');

function preserveNewlines(text, start, end) {
  let out = '';
  for (let i = start; i < end; i++) {
    out += text[i] === '\n' ? '\n' : ' ';
  }
  return out;
}

function stripHtmlCommentsPreserveLines(text) {
  let out = '';
  let pos = 0;
  while (pos < text.length) {
    const start = text.indexOf('<!--', pos);
    if (start === -1) {
      out += text.slice(pos);
      break;
    }
    const end = text.indexOf('-->', start + 4);
    const stop = end === -1 ? text.length : end + 3;
    out += text.slice(pos, start) + preserveNewlines(text, start, stop);
    pos = stop;
  }
  return out;
}

function stripBlockCommentsPreserveLines(text) {
  let out = '';
  let i = 0;
  const len = text.length;
  while (i < len) {
    if (text[i] === '/' && text[i + 1] === '*') {
      const end = text.indexOf('*/', i + 2);
      const stop = end === -1 ? len : end + 2;
      out += preserveNewlines(text, i, stop);
      i = stop;
    } else {
      out += text[i];
      i++;
    }
  }
  return out;
}

function stripSingleLineComment(line) {
  let quote = '';
  for (let i = 0; i < line.length; i++) {
    const ch = line[i];
    if (quote) {
      if (ch === '\\') {
        i++;
      } else if (ch === quote) {
        quote = '';
      }
      continue;
    }
    if (ch === "'" || ch === '"' || ch === '`') {
      quote = ch;
    } else if (ch === '/' && line[i + 1] === '/') {
      return line.slice(0, i);
    }
  }
  return line;
}

function lineAt(text, idx) {
  let line = 1;
  for (let i = 0; i < idx && i < text.length; i++) {
    if (text.charCodeAt(i) === 10) line++;
  }
  return line;
}

// Линейное чтение строкового литерала JS/TS ('...' или "...") начиная с открывающей кавычки
function readQuotedString(text, start) {
  const quote = text[start];
  let value = '';
  let i = start + 1;
  while (i < text.length) {
    const ch = text[i];
    if (ch === '\\' && i + 1 < text.length) {
      const next = text[i + 1];
      if (next === 'n') value += '\n';
      else if (next === 't') value += '\t';
      else if (next === 'r') value += '\r';
      else value += next;
      i += 2;
      continue;
    }
    if (ch === quote) {
      return { value, end: i + 1 };
    }
    value += ch;
    i++;
  }
  return null;
}

// Извлекает пары ключ -> значение из блока ru: { ... } / en: { ... } в src/i18n.ts
function extractBaseEntries(content, lang) {
  const startRegex = new RegExp(`(?:^|\\s)${lang}:\\s*\\{`);
  const match = content.match(startRegex);
  if (!match) {
    throw new Error(`Block not found for language: ${lang}`);
  }

  const startIndex = match.index + match[0].length;
  let braceCount = 1;
  let endIndex = startIndex;
  let quote = '';

  while (braceCount > 0 && endIndex < content.length) {
    const char = content[endIndex];
    if (quote) {
      if (char === '\\') {
        endIndex += 2;
        continue;
      }
      if (char === quote) quote = '';
    } else if (char === "'" || char === '"' || char === '`') {
      quote = char;
    } else if (char === '{') {
      braceCount++;
    } else if (char === '}') {
      braceCount--;
    }
    endIndex++;
  }

  if (braceCount > 0) {
    throw new Error(`Closing brace not found for language block: ${lang}`);
  }

  const blockText = content.slice(startIndex, endIndex - 1);
  const entries = Object.create(null);
  const keys = [];
  const duplicates = [];

  let i = 0;
  while (i < blockText.length) {
    const ch = blockText[i];
    if (ch === '/' && blockText[i + 1] === '/') {
      const nl = blockText.indexOf('\n', i + 2);
      i = nl === -1 ? blockText.length : nl + 1;
      continue;
    }
    if (ch === '/' && blockText[i + 1] === '*') {
      const close = blockText.indexOf('*/', i + 2);
      i = close === -1 ? blockText.length : close + 2;
      continue;
    }
    if (ch === "'" || ch === '"') {
      const k = readQuotedString(blockText, i);
      if (!k) break;
      let j = k.end;
      while (j < blockText.length && /\s/.test(blockText[j])) j++;
      if (blockText[j] === ':') {
        j++;
        while (j < blockText.length && /\s/.test(blockText[j])) j++;
        let val = '';
        if (blockText[j] === "'" || blockText[j] === '"') {
          const v = readQuotedString(blockText, j);
          if (v) {
            val = v.value;
            j = v.end;
          }
        }
        if (Object.hasOwn(entries, k.value)) {
          duplicates.push(k.value);
        }
        entries[k.value] = val;
        keys.push(k.value);
        i = j;
        continue;
      }
      i = k.end;
      continue;
    }
    i++;
  }

  return { keys, entries, duplicates };
}

// Линейный сканер дублей ключей верхнего уровня в сыром JSON
function findDuplicateJsonKeys(rawText) {
  const seen = new Set();
  const duplicates = [];
  let depth = 0;
  let i = 0;
  const len = rawText.length;

  while (i < len) {
    const ch = rawText[i];
    if (ch === '{') {
      depth++;
      i++;
      continue;
    }
    if (ch === '}') {
      if (depth > 0) depth--;
      i++;
      continue;
    }
    if (ch === '"') {
      const start = i;
      let j = i + 1;
      while (j < len) {
        if (rawText[j] === '\\') {
          j += 2;
          continue;
        }
        if (rawText[j] === '"') break;
        j++;
      }
      const rawToken = rawText.slice(start, j + 1);
      let after = j + 1;
      while (after < len && /\s/.test(rawText[after])) after++;
      if (depth === 1 && rawText[after] === ':') {
        const key = JSON.parse(rawToken);
        if (seen.has(key)) {
          duplicates.push({ key, line: lineAt(rawText, start) });
        } else {
          seen.add(key);
        }
      }
      i = j + 1;
      continue;
    }
    i++;
  }
  return duplicates;
}

function toNullProtoDict(obj) {
  const out = Object.create(null);
  for (const [k, v] of Object.entries(obj)) out[k] = v;
  return out;
}

function extractPlaceholders(value) {
  const params = new Set();
  const str = String(value);
  let i = 0;
  while (i < str.length) {
    const open = str.indexOf('{', i);
    if (open === -1) break;
    const close = str.indexOf('}', open + 1);
    if (close === -1) break;
    const inner = str.slice(open + 1, close);
    if (/^[a-zA-Z0-9_]+$/.test(inner)) {
      params.add(inner);
      i = close + 1;
    } else {
      i = open + 1;
    }
  }
  return [...params].sort();
}

function checkDictValuesAndParams(ruDict, enDict, label) {
  const emptyErrors = [];
  const paramMismatches = [];
  for (const key of Object.keys(ruDict)) {
    const ruVal = ruDict[key];
    if (typeof ruVal !== 'string' || ruVal.trim() === '') {
      emptyErrors.push(`${label} [ru] ${key}`);
    }
    if (!Object.hasOwn(enDict, key)) continue;
    const enVal = enDict[key];
    if (typeof enVal !== 'string' || enVal.trim() === '') {
      emptyErrors.push(`${label} [en] ${key}`);
    }
    const ruParams = extractPlaceholders(ruVal);
    const enParams = extractPlaceholders(enVal);
    if (ruParams.join(',') !== enParams.join(',')) {
      paramMismatches.push(
        `${label} ${key}: ru=[${ruParams.join(', ')}] vs en=[${enParams.join(', ')}]`
      );
    }
  }
  return { emptyErrors, paramMismatches };
}

function walkSourceFiles(dir, acc = []) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    if (entry.isSymbolicLink()) continue;
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      if (full === path.join(srcDir, 'locales')) continue;
      walkSourceFiles(full, acc);
    } else if (entry.isFile()) {
      if (entry.name.endsWith('.d.ts')) continue;
      if (
        entry.name.endsWith('.svelte') ||
        entry.name.endsWith('.ts') ||
        entry.name.endsWith('.svelte.ts')
      ) {
        acc.push(full);
      }
    }
  }
  return acc;
}

try {
  let hasError = false;
  const content = fs.readFileSync(i18nPath, 'utf8');

  // 1. Base keys in src/i18n.ts
  const ruBase = extractBaseEntries(content, 'ru');
  const enBase = extractBaseEntries(content, 'en');
  const ruBaseSet = new Set(ruBase.keys);
  const enBaseSet = new Set(enBase.keys);

  if (ruBase.duplicates.length > 0 || enBase.duplicates.length > 0) {
    console.error('❌ Error: Duplicate base keys in i18n.ts:');
    for (const k of ruBase.duplicates) console.error(`  - [ru] ${k}`);
    for (const k of enBase.duplicates) console.error(`  - [en] ${k}`);
    hasError = true;
  }

  const missingBaseInEn = ruBase.keys.filter((key) => !enBaseSet.has(key));
  if (missingBaseInEn.length > 0) {
    console.error('❌ Error: Base keys in i18n.ts present in RU but missing in EN:');
    missingBaseInEn.forEach((key) => console.error(`  - ${key}`));
    hasError = true;
  }

  const missingBaseInRu = enBase.keys.filter((key) => !ruBaseSet.has(key));
  if (missingBaseInRu.length > 0) {
    console.error('❌ Error: Base keys in i18n.ts present in EN but missing in RU:');
    missingBaseInRu.forEach((key) => console.error(`  - ${key}`));
    hasError = true;
  }

  const baseCheck = checkDictValuesAndParams(ruBase.entries, enBase.entries, 'i18n.ts');

  // 2. JSON locale files: duplicate keys, parity, empty values, {param} parity
  const ruRawText = fs.readFileSync(ruJsonPath, 'utf8');
  const enRawText = fs.readFileSync(enJsonPath, 'utf8');

  const ruJsonDupes = findDuplicateJsonKeys(ruRawText);
  const enJsonDupes = findDuplicateJsonKeys(enRawText);
  if (ruJsonDupes.length > 0) {
    console.error('❌ Error: Duplicate keys in src/locales/ru.json:');
    for (const d of ruJsonDupes) console.error(`  - line ${d.line}: ${d.key}`);
    hasError = true;
  }
  if (enJsonDupes.length > 0) {
    console.error('❌ Error: Duplicate keys in src/locales/en.json:');
    for (const d of enJsonDupes) console.error(`  - line ${d.line}: ${d.key}`);
    hasError = true;
  }

  const ruJson = toNullProtoDict(JSON.parse(ruRawText));
  const enJson = toNullProtoDict(JSON.parse(enRawText));

  const ruJsonKeys = Object.keys(ruJson);
  const enJsonKeys = Object.keys(enJson);
  const ruJsonSet = new Set(ruJsonKeys);
  const enJsonSet = new Set(enJsonKeys);

  console.log(`Checking i18n keys: RU = ${ruJsonKeys.length}, EN = ${enJsonKeys.length}`);

  const missingJsonInEn = ruJsonKeys.filter((key) => !enJsonSet.has(key));
  if (missingJsonInEn.length > 0) {
    console.error('❌ Error: Keys in ru.json missing in en.json:');
    missingJsonInEn.forEach((key) => console.error(`  - ${key}`));
    hasError = true;
  }

  const missingJsonInRu = enJsonKeys.filter((key) => !ruJsonSet.has(key));
  if (missingJsonInRu.length > 0) {
    console.error('❌ Error: Keys in en.json missing in ru.json:');
    missingJsonInRu.forEach((key) => console.error(`  - ${key}`));
    hasError = true;
  }

  const jsonCheck = checkDictValuesAndParams(ruJson, enJson, 'locales');
  const emptyErrors = [...baseCheck.emptyErrors, ...jsonCheck.emptyErrors];
  const paramMismatches = [...baseCheck.paramMismatches, ...jsonCheck.paramMismatches];

  if (emptyErrors.length > 0) {
    console.error('❌ Error: Empty translation values ("") detected:');
    emptyErrors.forEach((e) => console.error(`  - ${e}`));
    hasError = true;
  }

  if (paramMismatches.length > 0) {
    console.error('❌ Error: Placeholder {param} mismatch between RU and EN:');
    paramMismatches.forEach((e) => console.error(`  - ${e}`));
    hasError = true;
  }

  const ruTotalSet = new Set([...ruBase.keys, ...ruJsonKeys]);
  const enTotalSet = new Set([...enBase.keys, ...enJsonKeys]);

  // 3. Scan .svelte, .ts, .svelte.ts files for $t/$tp keys, fallbacks, Cyrillic literals
  const sourceFiles = walkSourceFiles(srcDir);
  const usedKeys = new Set();
  const usedPluralKeys = new Set();
  const keyRe = /(?<![\w$])\$?t\(\s*['"]([a-zA-Z0-9_]+(?:\.[a-zA-Z0-9_]+)+)['"]/g;
  const pluralKeyRe = /(?<![\w$])\$?tp\(\s*['"]([a-zA-Z0-9_]+(?:\.[a-zA-Z0-9_]+)+)['"]/g;
  const fallbackRe = /\$?t\([^)]+\)\s*\|\|\s*['"][^'"]*[\u0400-\u04FF]/;
  const cyrillicCharRe = /[\u0400-\u04FF]/;

  const cyrillicErrors = [];
  const fallbackErrors = [];

  for (const f of sourceFiles) {
    const txt = fs.readFileSync(f, 'utf8');
    const relativePath = path.relative(frontendDir, f).split(path.sep).join('/');
    const isSvelte = f.endsWith('.svelte');

    if (f !== i18nPath) {
      let m;
      keyRe.lastIndex = 0;
      while ((m = keyRe.exec(txt)) !== null) {
        usedKeys.add(m[1]);
      }
      pluralKeyRe.lastIndex = 0;
      while ((m = pluralKeyRe.exec(txt)) !== null) {
        usedPluralKeys.add(m[1]);
      }
    }

    if (!isSvelte) continue;

    const cleanedTxt = stripBlockCommentsPreserveLines(stripHtmlCommentsPreserveLines(txt));
    const lines = cleanedTxt.split('\n');
    const rawLines = txt.split('\n');

    lines.forEach((line, index) => {
      const lineNum = index + 1;
      const rawLine = rawLines[index] || line;

      if (fallbackRe.test(line)) {
        fallbackErrors.push({ file: relativePath, line: lineNum, text: rawLine.trim() });
      }

      const cleaned = stripSingleLineComment(line);
      if (cyrillicCharRe.test(cleaned)) {
        cyrillicErrors.push({ file: relativePath, line: lineNum, text: rawLine.trim() });
      }
    });
  }

  // Verify $t/t key presence
  const missingInRu = [];
  const missingInEn = [];
  for (const k of usedKeys) {
    if (!ruTotalSet.has(k)) missingInRu.push(k);
    if (!enTotalSet.has(k)) missingInEn.push(k);
  }

  // Verify $tp/tp plural forms (_one, _few, _many)
  const PLURAL_FORMS = ['_one', '_few', '_many'];
  for (const baseKey of usedPluralKeys) {
    for (const suffix of PLURAL_FORMS) {
      const fullKey = `${baseKey}${suffix}`;
      if (!ruTotalSet.has(fullKey)) missingInRu.push(`${fullKey} (from $tp('${baseKey}'))`);
      if (!enTotalSet.has(fullKey)) missingInEn.push(`${fullKey} (from $tp('${baseKey}'))`);
    }
  }

  if (missingInRu.length > 0) {
    console.error('\n❌ Error: Keys used in src/ missing in RU dictionary:');
    missingInRu.sort().forEach((k) => console.error(`  - ${k}`));
    hasError = true;
  }

  if (missingInEn.length > 0) {
    console.error('\n❌ Error: Keys used in src/ missing in EN dictionary:');
    missingInEn.sort().forEach((k) => console.error(`  - ${k}`));
    hasError = true;
  }

  if (fallbackErrors.length > 0) {
    console.error('\n❌ Error: $t(...) || "кириллица" fallbacks detected in .svelte components:');
    fallbackErrors.forEach((e) => console.error(`  ${e.file}:${e.line} -> ${e.text}`));
    hasError = true;
  }

  if (cyrillicErrors.length > 0) {
    console.error(
      `\n❌ Error: ${cyrillicErrors.length} hardcoded Cyrillic string(s) detected in .svelte components:`
    );
    cyrillicErrors.slice(0, 30).forEach((e) => console.error(`  ${e.file}:${e.line} -> ${e.text}`));
    if (cyrillicErrors.length > 30) {
      console.error(`  ... and ${cyrillicErrors.length - 30} more`);
    }
    hasError = true;
  }

  if (hasError) {
    console.error('\n❌ i18n verification failed!');
    process.exit(1);
  } else {
    console.log('✅ All i18n checks passed cleanly!');
    process.exit(0);
  }
} catch (err) {
  console.error('❌ System error during i18n verification:', err.stack || err.message);
  process.exit(1);
}
