// Страж шкалы движения и GPU-композитинга (D-20, D-22):
//  1) длительности transition/transition-duration/animation/animation-duration только из
//     --duration-*/--transition-* (объявления токенов разрешены в src/styles/tokens.css);
//  2) внутри всех @keyframes по всему frontend/src/ разрешены только GPU-композитные
//     свойства opacity и transform (плюс зарегистрированные @property-переменные из tokens.css);
//  3) запрещены transition: all, transition-property: all, безымянный
//     transition: var(--transition-*), will-change, translateZ(0)/translate3d(0,0,0)/
//     backface-visibility: hidden, сырой cubic-bezier вне tokens.css (включая inline
//     style="..." и Svelte-директивы style:<prop>);
//  4) запрещены прямой matchMedia('(prefers-reduced-motion' и прямой импорт
//     svelte/(transition|animate|motion) вне src/lib/motion.svelte.ts, а также незащищённый
//     behavior: 'smooth' (без motion.reduced);
//  5) 0 сиротских глобальных @keyframes в styles/*.css;
//  6) симметрия @media (prefers-reduced-motion: reduce) <-> :root[data-motion='reduced'];
//  7) автосверка DURATION в src/lib/motion.svelte.ts с --duration-* в styles/tokens.css.
const fs = require('fs');
const path = require('path');

const FRONTEND_ROOT = path.join(__dirname, '..');
const SRC = path.join(FRONTEND_ROOT, 'src');
const STYLES_DIR = path.join(SRC, 'styles');
const TOKENS_CSS = path.join(STYLES_DIR, 'tokens.css');
const MOTION_TS = path.join(SRC, 'lib/motion.svelte.ts');

const DUR = /(?<![\w-])(\d*\.?\d+)(ms|s)\b/g;
const DECL =
  /(?<![\w-])(transition|transition-duration|animation|animation-duration)\s*:([^;{}]*)(?=[;}]|$)/g;

function walk(dir, out = []) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    if (entry.isSymbolicLink()) continue;
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) walk(full, out);
    else if (entry.isFile() && /\.(svelte|css|ts)$/.test(entry.name)) out.push(full);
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

function extractInlineStyleAttrsWithOffsets(content) {
  const attrs = [];
  const re = /\bstyle\s*=\s*(["'])/g;
  let m;
  while ((m = re.exec(content)) !== null) {
    const quote = m[1];
    const start = m.index + m[0].length;
    const end = content.indexOf(quote, start);
    if (end === -1) break;
    attrs.push({ text: content.slice(start, end), offset: start });
    re.lastIndex = end + 1;
  }
  return attrs;
}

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

function stripTagBlockPreserveLines(text, tagName) {
  const lower = text.toLowerCase();
  const openToken = '<' + tagName;
  const closeToken = '</' + tagName;
  let out = '';
  let pos = 0;
  while (pos < text.length) {
    const open = lower.indexOf(openToken, pos);
    if (open === -1) {
      out += text.slice(pos);
      break;
    }
    const after = lower[open + openToken.length];
    if (after && !/>|\s|\//.test(after)) {
      out += text.slice(pos, open + openToken.length);
      pos = open + openToken.length;
      continue;
    }
    const gt = text.indexOf('>', open + openToken.length);
    if (gt === -1) {
      out += text.slice(pos, open) + preserveNewlines(text, open, text.length);
      break;
    }
    const close = lower.indexOf(closeToken, gt + 1);
    if (close === -1) {
      out += text.slice(pos, open) + preserveNewlines(text, open, text.length);
      break;
    }
    const closeGt = text.indexOf('>', close + closeToken.length);
    const stop = closeGt === -1 ? text.length : closeGt + 1;
    out += text.slice(pos, open) + preserveNewlines(text, open, stop);
    pos = stop;
  }
  return out;
}

function stripSvelteMarkupOnly(text) {
  let res = stripHtmlCommentsPreserveLines(text);
  res = stripTagBlockPreserveLines(res, 'script');
  res = stripTagBlockPreserveLines(res, 'style');
  return res;
}

function extractStringLiteralsFromExpr(expr) {
  const literals = [];
  let i = 0;
  while (i < expr.length) {
    const ch = expr[i];
    if (ch === '"' || ch === "'" || ch === '`') {
      const quote = ch;
      let j = i + 1;
      let val = '';
      while (j < expr.length) {
        if (expr[j] === '\\') {
          val += expr.slice(j, j + 2);
          j += 2;
          continue;
        }
        if (expr[j] === quote) break;
        val += expr[j];
        j++;
      }
      literals.push(val);
      i = j + 1;
    } else {
      i++;
    }
  }
  return literals;
}

// Извлекает Svelte-директивы style:prop="..." / '...' / {...} / shorthand (включая |important).
function extractStyleDirectives(content) {
  const markup = stripSvelteMarkupOnly(content);
  const directives = [];
  const re = /(?<![\w-])style:([a-zA-Z0-9_-]+)(?:\|[a-zA-Z]+)?(?:\s*=\s*(["'{]))?/g;
  let m;
  while ((m = re.exec(markup)) !== null) {
    const prop = m[1].toLowerCase();
    const open = m[2];
    const line = lineAt(content, m.index);
    if (!open) {
      directives.push({ cssDecl: `${prop}: initial`, line });
      continue;
    }
    const start = m.index + m[0].length;
    let end = -1;
    if (open === '{') {
      let depth = 1;
      let quote = '';
      for (let i = start; i < markup.length; i++) {
        const ch = markup[i];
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
      if (end === -1) break;
      const expr = markup.slice(start, end);
      const literals = extractStringLiteralsFromExpr(expr);
      if (literals.length === 0) {
        directives.push({ cssDecl: `${prop}: initial`, line });
      } else {
        for (const lit of literals) {
          const cleanVal = lit.replace(/[\r\n;{}]/g, ' ');
          directives.push({ cssDecl: `${prop}: ${cleanVal}`, line });
        }
      }
      re.lastIndex = end + 1;
    } else {
      end = markup.indexOf(open, start);
      if (end === -1) break;
      const cleanVal = markup.slice(start, end).replace(/[\r\n;{}]/g, ' ');
      directives.push({ cssDecl: `${prop}: ${cleanVal}`, line });
      re.lastIndex = end + 1;
    }
  }
  return directives;
}

function lineAt(text, idx) {
  return text.slice(0, idx).split('\n').length;
}

function relPath(file) {
  return path.relative(FRONTEND_ROOT, file).split(path.sep).join('/');
}

function parseRegisteredProperties(tokensCss) {
  const props = new Set();
  for (const m of tokensCss.matchAll(/@property\s+(--[a-zA-Z0-9-]+)/g)) {
    props.add(m[1]);
  }
  return props;
}

function extractKeyframes(css) {
  const results = [];
  const re = /@keyframes\s+([a-zA-Z0-9_-]+)\s*\{/g;
  let m;
  while ((m = re.exec(css)) !== null) {
    const name = m[1];
    const bodyStart = m.index + m[0].length;
    let depth = 1;
    let i = bodyStart;
    while (i < css.length && depth > 0) {
      if (css[i] === '{') depth++;
      else if (css[i] === '}') depth--;
      i++;
    }
    const body = css.slice(bodyStart, i - 1);
    results.push({ name, index: m.index, bodyStart, body });
    re.lastIndex = i;
  }
  return results;
}

function checkKeyframeProperties(kf, allowedProps, rel, baseOffset, fullText, problems) {
  const body = kf.body;
  const len = body.length;
  let i = 0;
  while (i < len) {
    const brace = body.indexOf('{', i);
    if (brace === -1) break;
    let depth = 1;
    let j = brace + 1;
    while (j < len && depth > 0) {
      if (body[j] === '{') depth++;
      else if (body[j] === '}') depth--;
      j++;
    }
    const stopBody = body.slice(brace + 1, j - 1);
    let declOffset = 0;
    for (const rawDecl of stopBody.split(';')) {
      const colon = rawDecl.indexOf(':');
      if (colon !== -1) {
        const prop = rawDecl.slice(0, colon).trim().toLowerCase();
        if (prop && !allowedProps.has(prop)) {
          const line = lineAt(fullText, baseOffset + kf.bodyStart + brace + 1 + declOffset);
          problems.push(
            `${rel}:${line}: некомпозитное свойство «${prop}» внутри @keyframes ${kf.name} (разрешены только opacity и transform)`
          );
        }
      }
      declOffset += rawDecl.length + 1;
    }
    i = j;
  }
}

function checkCssMotionRules(cssRaw, rel, file, baseOffset, fullText, allowedKfProps, problems) {
  const css = stripCssCommentsPreserveLines(cssRaw);

  // 1) Сырые длительности в transition/transition-duration/animation
  let m;
  DECL.lastIndex = 0;
  while ((m = DECL.exec(css)) !== null) {
    const [, prop, value] = m;
    const trimmedVal = value.trim().replace(/\s+/g, ' ');
    const line = lineAt(fullText, baseOffset + m.index);

    if (prop === 'transition') {
      if (/(^|,)\s*all(?![\w-])/i.test(trimmedVal)) {
        problems.push(
          `${rel}:${line}: запрещено transition: all — перечислите конкретные свойства`
        );
      }
      if (/(^|,)\s*var\(\s*--transition-/i.test(trimmedVal)) {
        problems.push(
          `${rel}:${line}: безымянный transition: var(--transition-*) — укажите имя свойства перед токеном`
        );
      }
    }

    const raw = [...value.matchAll(DUR)].filter((d) => Number(d[1]) !== 0);
    if (raw.length === 0) continue;
    if (file === TOKENS_CSS) {
      const lineStart = css.lastIndexOf('\n', m.index) + 1;
      if (/^\s*--/.test(css.slice(lineStart, m.index))) continue;
      // Глобальный сброс reduced-motion в tokens.css использует 1ms, чтобы не ломать animationend.
      if (prop === 'animation-duration' && /^0?\.?0*1ms\s+!important$/i.test(trimmedVal)) {
        continue;
      }
    }
    problems.push(
      `${rel}:${line}: длительность числом вместо токена шкалы движения (${prop}: ${trimmedVal})`
    );
  }

  // 1b) Запрет transition-property: all
  for (const hit of css.matchAll(/(?<![\w-])transition-property\s*:\s*([^;{}]+)(?=[;}]|$)/gi)) {
    const propVal = hit[1].replace(/\s*!important\s*$/i, '').trim();
    if (/(^|,)\s*all(?![\w-])/i.test(propVal)) {
      const line = lineAt(fullText, baseOffset + hit.index);
      problems.push(
        `${rel}:${line}: запрещено transition-property: all — перечислите конкретные свойства`
      );
    }
  }

  // 2) GPU-композитные @keyframes
  for (const kf of extractKeyframes(css)) {
    checkKeyframeProperties(kf, allowedKfProps, rel, baseOffset, fullText, problems);
  }

  // 3) will-change, translateZ(0), translate3d(0,0,0), backface-visibility: hidden
  for (const hit of css.matchAll(/(?<![\w-])will-change\s*:/gi)) {
    const line = lineAt(fullText, baseOffset + hit.index);
    problems.push(`${rel}:${line}: запрещено will-change (D-20)`);
  }
  for (const hit of css.matchAll(
    /\btranslateZ\(\s*0(?:px)?\s*\)|\btranslate3d\(\s*0(?:px)?\s*,\s*0(?:px)?\s*,\s*0(?:px)?\s*\)/gi
  )) {
    const line = lineAt(fullText, baseOffset + hit.index);
    problems.push(`${rel}:${line}: запрещён хаковый слой композиции ${hit[0]} (D-20)`);
  }
  for (const hit of css.matchAll(/(?<![\w-])backface-visibility\s*:\s*hidden\b/gi)) {
    const line = lineAt(fullText, baseOffset + hit.index);
    problems.push(`${rel}:${line}: запрещено backface-visibility: hidden (D-20)`);
  }

  // 4) Сырой cubic-bezier вне styles/tokens.css
  if (file !== TOKENS_CSS) {
    for (const hit of css.matchAll(/\bcubic-bezier\s*\(/gi)) {
      const line = lineAt(fullText, baseOffset + hit.index);
      problems.push(
        `${rel}:${line}: сырой cubic-bezier(...) запрещён — используйте var(--ease-*) из tokens.css`
      );
    }
  }
}

function checkJsMotionRules(text, rel, file, problems) {
  const lines = text.split('\n');
  const isMotionModule = file === MOTION_TS;
  lines.forEach((line, idx) => {
    const trimmed = line.trim();
    if (trimmed.startsWith('//') || trimmed.startsWith('*')) return;
    if (!isMotionModule && /matchMedia\(\s*['"]\(prefers-reduced-motion/.test(line)) {
      problems.push(
        `${rel}:${idx + 1}: прямой matchMedia('(prefers-reduced-motion') запрещён — используйте motion.reduced из lib/motion.svelte.ts`
      );
    }
    if (
      !isMotionModule &&
      /(?:from\s+|\bimport\s*\(\s*)['"]svelte\/(transition|animate|motion)['"]/.test(line)
    ) {
      problems.push(
        `${rel}:${idx + 1}: прямой импорт svelte/(transition|animate|motion) запрещён — используйте обёртки из lib/motion.svelte.ts`
      );
    }
    if (/\bbehavior\s*:\s*['"]smooth['"]/.test(line)) {
      problems.push(
        `${rel}:${idx + 1}: незащищённый behavior: 'smooth' запрещён — используйте motion.reduced ? 'auto' : 'smooth'`
      );
    }
  });
}

function checkDurationParity(tokensCss, motionTs, problems) {
  const tokenDurations = Object.create(null);
  for (const m of tokensCss.matchAll(/--duration-([a-z0-9-]+)\s*:\s*(\d+)ms\s*;/g)) {
    tokenDurations[m[1]] = Number(m[2]);
  }

  const blockMatch = /export const DURATION\s*=\s*\{([\s\S]*?)\}\s*as const/.exec(motionTs);
  if (!blockMatch) {
    problems.push('src/lib/motion.svelte.ts: не найдена константа export const DURATION');
    return;
  }

  const tsDurations = Object.create(null);
  for (const m of blockMatch[1].matchAll(/\b([a-z0-9_]+)\s*:\s*(\d+)\b/gi)) {
    tsDurations[m[1]] = Number(m[2]);
  }

  const allKeys = new Set([...Object.keys(tokenDurations), ...Object.keys(tsDurations)]);
  for (const key of allKeys) {
    const hasCss = Object.hasOwn(tokenDurations, key);
    const hasTs = Object.hasOwn(tsDurations, key);
    if (!hasCss) {
      problems.push(
        `src/lib/motion.svelte.ts: DURATION.${key} (${tsDurations[key]}ms) отсутствует в styles/tokens.css (--duration-${key})`
      );
    } else if (!hasTs) {
      problems.push(
        `src/styles/tokens.css: --duration-${key} (${tokenDurations[key]}ms) отсутствует в DURATION (src/lib/motion.svelte.ts)`
      );
    } else if (tokenDurations[key] !== tsDurations[key]) {
      problems.push(
        `Расхождение длительности ${key}: tokens.css=${tokenDurations[key]}ms vs DURATION.${key}=${tsDurations[key]}ms`
      );
    }
  }
}

function checkOrphanGlobalKeyframes(globalKeyframes, sources, problems) {
  for (const kf of globalKeyframes) {
    const escaped = kf.name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    const usageRe = new RegExp(`(?:animation(?:-name)?\\s*:[^;{}]*|['"\`])\\b${escaped}\\b`);
    let used = false;
    for (const [, text] of sources) {
      if (usageRe.test(text)) {
        used = true;
        break;
      }
    }
    if (!used) {
      problems.push(
        `${kf.rel}:${kf.line}: сиротский глобальный @keyframes ${kf.name} нигде не используется`
      );
    }
  }
}

function splitTopLevelSelectors(rawSelector) {
  const parts = [];
  let parenDepth = 0;
  let bracketDepth = 0;
  let start = 0;
  for (let i = 0; i < rawSelector.length; i++) {
    const ch = rawSelector[i];
    if (ch === '(') parenDepth++;
    else if (ch === ')' && parenDepth > 0) parenDepth--;
    else if (ch === '[') bracketDepth++;
    else if (ch === ']' && bracketDepth > 0) bracketDepth--;
    else if (ch === ',' && parenDepth === 0 && bracketDepth === 0) {
      const item = rawSelector.slice(start, i).replace(/\s+/g, ' ').trim();
      if (item) parts.push(item);
      start = i + 1;
    }
  }
  const tail = rawSelector.slice(start).replace(/\s+/g, ' ').trim();
  if (tail) parts.push(tail);
  return parts;
}

function addCount(map, key) {
  map.set(key, (map.get(key) || 0) + 1);
}

function collectReducedMotionSelectors(css, inReducedMedia, prmSelectors, dmSelectors) {
  const len = css.length;
  let i = 0;
  let selStart = 0;
  while (i < len) {
    const ch = css[i];
    if (ch === '{') {
      const rawSel = css.slice(selStart, i).replace(/\s+/g, ' ').trim();
      const blockStart = i + 1;
      let depth = 1;
      let j = blockStart;
      while (j < len && depth > 0) {
        if (css[j] === '{') depth++;
        else if (css[j] === '}') depth--;
        j++;
      }
      const body = css.slice(blockStart, j - 1);
      if (/^@media\s*\(\s*prefers-reduced-motion\s*:\s*reduce\s*\)$/i.test(rawSel)) {
        collectReducedMotionSelectors(body, true, prmSelectors, dmSelectors);
      } else if (/^@(?:media|supports)\b/i.test(rawSel)) {
        collectReducedMotionSelectors(body, inReducedMedia, prmSelectors, dmSelectors);
      } else if (!rawSel.startsWith('@')) {
        for (const sel of splitTopLevelSelectors(rawSel)) {
          if (inReducedMedia) {
            addCount(prmSelectors, sel);
          } else {
            const dmPrefixRe =
              /^(?::global\(\s*)?:root\[data-motion=['"]reduced['"]\](?:\s*\))?\s*/;
            if (dmPrefixRe.test(sel)) {
              const target = sel.replace(dmPrefixRe, '').replace(/\s+/g, ' ').trim() || '*';
              addCount(dmSelectors, target);
            }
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

function checkReducedMotionSymmetry(cssToCheck, rel, problems) {
  const prmSelectors = new Map();
  const dmSelectors = new Map();
  collectReducedMotionSelectors(cssToCheck, false, prmSelectors, dmSelectors);

  for (const [sel, count] of prmSelectors) {
    if ((dmSelectors.get(sel) || 0) < count) {
      problems.push(
        `${rel}: селектор «${sel}» в @media (prefers-reduced-motion: reduce) не имеет симметричного :root[data-motion='reduced']`
      );
    }
  }
  for (const [sel, count] of dmSelectors) {
    if ((prmSelectors.get(sel) || 0) < count) {
      problems.push(
        `${rel}: селектор «${sel}» в :root[data-motion='reduced'] не имеет симметричного @media (prefers-reduced-motion: reduce)`
      );
    }
  }
}

function main() {
  const files = walk(SRC);
  const sources = new Map();
  for (const f of files) {
    sources.set(f, fs.readFileSync(f, 'utf8'));
  }

  const tokensCss = stripCssCommentsPreserveLines(fs.readFileSync(TOKENS_CSS, 'utf8'));
  const motionTs = fs.readFileSync(MOTION_TS, 'utf8');
  const registeredProps = parseRegisteredProperties(tokensCss);
  const allowedKfProps = new Set(['opacity', 'transform', ...registeredProps]);

  const problems = [];
  const globalKeyframes = [];

  for (const [file, text] of sources) {
    const rel = relPath(file);
    if (file.endsWith('.css')) {
      checkCssMotionRules(text, rel, file, 0, text, allowedKfProps, problems);
      if (path.dirname(file) === STYLES_DIR) {
        const clean = stripCssCommentsPreserveLines(text);
        for (const kf of extractKeyframes(clean)) {
          globalKeyframes.push({ name: kf.name, rel, line: lineAt(text, kf.index) });
        }
      }
    } else if (file.endsWith('.svelte')) {
      for (const block of extractStyleBlocksWithOffsets(text)) {
        checkCssMotionRules(block.text, rel, file, block.offset, text, allowedKfProps, problems);
      }
      for (const attr of extractInlineStyleAttrsWithOffsets(text)) {
        checkCssMotionRules(attr.text, rel, file, attr.offset, text, allowedKfProps, problems);
      }
      for (const dir of extractStyleDirectives(text)) {
        const padded = '\n'.repeat(dir.line - 1) + dir.cssDecl;
        checkCssMotionRules(dir.cssDecl, rel, file, 0, padded, allowedKfProps, problems);
      }
      checkJsMotionRules(text, rel, file, problems);
    } else if (file.endsWith('.ts')) {
      checkJsMotionRules(text, rel, file, problems);
    }

    // Симметрия @media (prefers-reduced-motion: reduce) <-> :root[data-motion='reduced'] по каждому селектору
    if (file.endsWith('.css') || file.endsWith('.svelte')) {
      const cssToCheck = file.endsWith('.css')
        ? stripCssCommentsPreserveLines(text)
        : extractStyleBlocksWithOffsets(text)
            .map((b) => stripCssCommentsPreserveLines(b.text))
            .join('\n');
      checkReducedMotionSymmetry(cssToCheck, rel, problems);
    }
  }

  checkOrphanGlobalKeyframes(globalKeyframes, sources, problems);
  checkDurationParity(tokensCss, motionTs, problems);

  if (problems.length > 0) {
    console.error(`check-motion: найдено проблем: ${problems.length}`);
    for (const p of problems) console.error('  ' + p);
    process.exit(1);
  }
  console.log(
    `check-motion: OK (${globalKeyframes.length} global @keyframes active, GPU-only, DURATION synced)`
  );
}

if (require.main === module) {
  main();
}

module.exports = {
  extractKeyframes,
  extractStyleDirectives,
  parseRegisteredProperties,
  checkCssMotionRules,
  checkJsMotionRules
};
