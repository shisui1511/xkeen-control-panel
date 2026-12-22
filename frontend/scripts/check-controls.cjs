// Страж элементов управления и a11y: кнопки, поля, флажки, переключатели и списки идут через
// компоненты Button, Input, Select, Checkbox, Toggle (src/components), вид — классы
// .btn / .input / .checkbox / .toggle-switch из src/styles/primitives.css.
//  Запрещено сразу:
//   - класс .form-input (слит с .input; плотное поле — .input.input-sm);
//   - битые классы .font-mono, .alert-danger, .btn-icon, .mt-3;
//   - переключатель .toggle-switch без role="switch" у флажка;
//   - сырой <select> вне src/components/Select.svelte;
//   - класс .mono на <input>/<textarea>/<Input> (использовать .input-mono / <Input mono>);
//   - .btn-icon-only и <Button iconOnly> без aria-label / ariaLabel / aria-labelledby;
//   - <button> внутри <form> без явного атрибута type;
//   - <a target="_blank"> без rel="…noopener…";
//   - голый <summary> без маркера раскрытия (.disclosure-summary, .immediate-summary, .nav-group, chevron / <Icon>);
//   - нативные поля форм без id и name в Settings.svelte и components/settings/UpdatesPanel.svelte;
//   - иконки src/lib/components/icons/*.svelte без aria-hidden="true";
//   - переопределения .btn* / .input* в src/styles/layout.css.
//  Храповик (scripts/controls-baseline.json, строгий: stale > 0, <= 0 или отсутствие файла
//  без --update = exit 1):
//   - button, input, checkbox, override, svg, field-id.
//  После чистки: node scripts/check-controls.cjs --update (снижает базу).
const fs = require('fs');
const path = require('path');

const SRC = path.join(__dirname, '../src');
const LAYOUT_CSS = path.join(SRC, 'styles/layout.css');
const BASELINE = path.join(__dirname, 'controls-baseline.json');
const KINDS = ['button', 'input', 'checkbox', 'override', 'svg', 'field-id'];
const ZERO_FIELD_ID_FILES = new Set(['Settings.svelte', 'components/settings/UpdatesPanel.svelte']);
const SVG_OWN = /^(lib\/components\/icons\/|components\/BrandMark\.svelte$)/;
const OWN = new Set([
  'components/Button.svelte',
  'components/Input.svelte',
  'components/Select.svelte',
  'components/Checkbox.svelte',
  'components/Toggle.svelte',
  'components/PasswordField.svelte'
]);
const SYSTEM_CLASS =
  /\.(btn|btn-(primary|secondary|ghost|danger|danger-soft|warning|warning-soft|sm|xs|icon-only)|input|input-sm|input-mono)(?![\w-])/;
const LAYOUT_FORBIDDEN_CLASS = /\.(btn|input)(-[a-zA-Z0-9_-]+)?(?![\w-])/;
const BROKEN_CLASSES = new Set(['font-mono', 'alert-danger', 'btn-icon', 'mt-3']);
const TEXT_TYPES = new Set(['text', 'number', 'search', 'url', 'email', 'password', 'tel']);

function walk(dir, out = []) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    if (entry.isSymbolicLink()) continue;
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) walk(full, out);
    else if (entry.isFile() && entry.name.endsWith('.svelte')) out.push(full);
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

function stripMarkupOnly(text) {
  let res = stripHtmlCommentsPreserveLines(text);
  res = stripTagBlockPreserveLines(res, 'script');
  res = stripTagBlockPreserveLines(res, 'style');
  return res;
}

function lineAt(text, idx) {
  let line = 1;
  for (let i = 0; i < idx && i < text.length; i++) {
    if (text.charCodeAt(i) === 10) line++;
  }
  return line;
}

function isIdentChar(code) {
  return (
    (code >= 65 && code <= 90) ||
    (code >= 97 && code <= 122) ||
    (code >= 48 && code <= 57) ||
    code === 45 ||
    code === 95
  );
}

function isAsciiLetter(code) {
  return (code >= 65 && code <= 90) || (code >= 97 && code <= 122);
}

// Линейный сбор селекторов CSS
function extractSelectors(css) {
  const selectors = [];
  let start = 0;
  let afterOpenBrace = false;
  for (let i = 0; i < css.length; i++) {
    const ch = css[i];
    if (ch === '{') {
      const sel = css.slice(start, i);
      if (!/^\s*@/.test(sel)) selectors.push({ text: sel, offset: start, afterOpenBrace });
      start = i + 1;
      afterOpenBrace = true;
    } else if (ch === '}' || ch === ';') {
      start = i + 1;
      afterOpenBrace = false;
    }
  }
  return selectors;
}

function extractClassNamesFromSelector(selText, baseOffset) {
  const out = [];
  for (let i = 0; i < selText.length; i++) {
    if (selText[i] !== '.') continue;
    if (i + 1 >= selText.length || !isAsciiLetter(selText.charCodeAt(i + 1))) continue;
    let end = i + 2;
    while (end < selText.length && isIdentChar(selText.charCodeAt(end))) end++;
    out.push({ name: selText.slice(i + 1, end), offset: baseOffset + i });
    i = end - 1;
  }
  return out;
}

function findTagEnd(markup, startIdx) {
  let depth = 0;
  let quote = '';
  for (let j = startIdx; j < markup.length; j++) {
    const c = markup[j];
    if (quote) {
      if (c === '\\' && depth > 0) {
        j++;
        continue;
      }
      if (c === quote) quote = '';
    } else if (depth > 0) {
      if (c === '{') depth++;
      else if (c === '}') depth--;
      else if (c === '"' || c === "'" || c === '`') quote = c;
    } else if (c === '{') {
      depth++;
    } else if (c === '"' || c === "'") {
      quote = c;
    } else if (c === '>') {
      return j;
    }
  }
  return -1;
}

function hasVisibleButtonText(inner) {
  // 1. Удаляем декоративные графические поддеревья <svg>...</svg>, <Icon .../>, <Spinner .../>
  let s = '';
  let i = 0;
  while (i < inner.length) {
    const lt = inner.indexOf('<', i);
    if (lt === -1) {
      s += inner.slice(i);
      break;
    }
    s += inner.slice(i, lt);
    if (inner[lt + 1] === '/') {
      const gt = inner.indexOf('>', lt + 2);
      if (gt === -1) break;
      i = gt + 1;
      continue;
    }
    if (lt + 1 >= inner.length || !isAsciiLetter(inner.charCodeAt(lt + 1))) {
      s += '<';
      i = lt + 1;
      continue;
    }
    let nameEnd = lt + 2;
    while (nameEnd < inner.length && isIdentChar(inner.charCodeAt(nameEnd))) nameEnd++;
    const tagName = inner.slice(lt + 1, nameEnd);
    const gt = findTagEnd(inner, nameEnd);
    if (gt === -1) break;
    const selfClosing = gt > nameEnd && inner[gt - 1] === '/';
    if ((tagName === 'svg' || tagName === 'Icon' || tagName === 'Spinner') && !selfClosing) {
      const closeIdx = inner.indexOf(`</${tagName}`, gt + 1);
      if (closeIdx === -1) break;
      const closeGt = inner.indexOf('>', closeIdx + 2 + tagName.length);
      i = closeGt === -1 ? inner.length : closeGt + 1;
      continue;
    }
    i = gt + 1;
  }

  // 2. Удаляем управляющие блоки Svelte {#...}, {:...}, {/...} и {@const ...}
  let out = '';
  let k = 0;
  while (k < s.length) {
    const lb = s.indexOf('{', k);
    if (lb === -1) {
      out += s.slice(k);
      break;
    }
    out += s.slice(k, lb);
    let depth = 1;
    let quote = '';
    let m = lb + 1;
    for (; m < s.length && depth > 0; m++) {
      const c = s[m];
      if (quote) {
        if (c === '\\') {
          m++;
          continue;
        }
        if (c === quote) quote = '';
      } else if (c === '"' || c === "'" || c === '`') {
        quote = c;
      } else if (c === '{') {
        depth++;
      } else if (c === '}') {
        depth--;
      }
    }
    const expr = s.slice(lb + 1, m - 1).trim();
    if (!/^(?:[#:/]|@const\b)/.test(expr)) {
      out += s.slice(lb, m);
    }
    k = m;
  }

  return out.trim().length > 0;
}

function readBracedExpr(str, openBraceIdx) {
  let depth = 1;
  let quote = '';
  const tplDepthStack = [];
  let i = openBraceIdx + 1;
  const n = str.length;
  while (i < n && depth > 0) {
    const c = str[i];
    if (quote) {
      if (c === '\\') {
        i += 2;
        continue;
      }
      if (quote === '`' && c === '$' && str[i + 1] === '{') {
        tplDepthStack.push(depth);
        depth++;
        quote = '';
        i += 2;
        continue;
      }
      if (c === quote) quote = '';
    } else if (c === '"' || c === "'" || c === '`') {
      quote = c;
    } else if (c === '{') {
      depth++;
    } else if (c === '}') {
      depth--;
      if (tplDepthStack.length > 0 && depth === tplDepthStack[tplDepthStack.length - 1]) {
        tplDepthStack.pop();
        quote = '`';
      } else if (depth === 0) {
        break;
      }
    }
    i++;
  }
  return {
    expr: str.slice(openBraceIdx + 1, i).trim(),
    next: i < n && str[i] === '}' ? i + 1 : i
  };
}

function parseTopLevelAttrs(attrs) {
  const map = new Map();
  let i = 0;
  const n = attrs.length;
  while (i < n) {
    while (i < n && /\s/.test(attrs[i])) i++;
    if (i >= n || attrs[i] === '/') break;
    if (attrs[i] === '{') {
      const { expr, next } = readBracedExpr(attrs, i);
      i = next;
      if (expr.startsWith('...')) map.set('...spread', { kind: 'spread', value: expr });
      else if (/^[a-zA-Z_$][\w$]*$/.test(expr)) map.set(expr, { kind: 'expr', value: expr });
      continue;
    }
    const nameStart = i;
    while (i < n && !/[\s=/>]/.test(attrs[i])) i++;
    const name = attrs.slice(nameStart, i);
    if (!name) {
      i++;
      continue;
    }
    while (i < n && /\s/.test(attrs[i])) i++;
    if (attrs[i] !== '=') {
      map.set(name, { kind: 'boolean', value: 'true' });
      continue;
    }
    i++;
    while (i < n && /\s/.test(attrs[i])) i++;
    if (attrs[i] === '"' || attrs[i] === "'") {
      const q = attrs[i++];
      const valStart = i;
      while (i < n && attrs[i] !== q) {
        if (attrs[i] === '{') {
          i = readBracedExpr(attrs, i).next;
          continue;
        }
        i++;
      }
      map.set(name, { kind: 'string', value: attrs.slice(valStart, i) });
      if (i < n && attrs[i] === q) i++;
    } else if (attrs[i] === '{') {
      const { expr, next } = readBracedExpr(attrs, i);
      map.set(name, { kind: 'expr', value: expr });
      i = next;
    } else {
      const valStart = i;
      while (i < n && !/[\s/>]/.test(attrs[i])) i++;
      map.set(name, { kind: 'string', value: attrs.slice(valStart, i) });
    }
  }
  return map;
}

// Проверяет наличие хотя бы одного верхнеуровневого атрибута из names с непустым значением
// (отклоняет пустые литералы "", '   ', {""}, {''}, {``}, {null}, {undefined}).
function hasNonEmptyAttr(attrs, names) {
  const map = attrs instanceof Map ? attrs : parseTopLevelAttrs(attrs);
  for (const name of names) {
    const entry = map.get(name);
    if (!entry) continue;
    if (entry.kind === 'string') {
      const cleaned = entry.value
        .replace(/\{\s*(?:"\s*"|'\s*'|`\s*`|null|undefined)\s*\}/g, '')
        .trim();
      if (cleaned.length > 0) return true;
      continue;
    }
    if (entry.kind === 'expr') {
      const cleanedExpr = entry.value.replace(
        /\$\{\s*(?:"\s*"|'\s*'|`\s*`|null|undefined)\s*\}/g,
        ''
      );
      if (
        cleanedExpr.length > 0 &&
        cleanedExpr !== 'undefined' &&
        cleanedExpr !== 'null' &&
        !/^(?:"\s*"|'\s*'|`\s*`)$/.test(cleanedExpr)
      ) {
        return true;
      }
    }
  }
  return false;
}

// Линейный сканер всех открывающих/закрывающих HTML/Svelte тегов с отслеживанием <form> и <details>
function scanElements(markup) {
  const elements = [];
  const detailsNavGroupStack = [];
  let formDepth = 0;
  let i = 0;
  const len = markup.length;

  while (i < len) {
    const lt = markup.indexOf('<', i);
    if (lt === -1) break;

    if (markup[lt + 1] === '/') {
      let nameEnd = lt + 2;
      while (nameEnd < len && isIdentChar(markup.charCodeAt(nameEnd))) nameEnd++;
      const closeName = markup.slice(lt + 2, nameEnd);
      if (closeName === 'form' && formDepth > 0) formDepth--;
      if (closeName === 'details' && detailsNavGroupStack.length > 0) detailsNavGroupStack.pop();
      const gt = markup.indexOf('>', nameEnd);
      i = gt === -1 ? len : gt + 1;
      continue;
    }

    if (lt + 1 >= len || !isAsciiLetter(markup.charCodeAt(lt + 1))) {
      i = lt + 1;
      continue;
    }

    let nameEnd = lt + 2;
    while (nameEnd < len && isIdentChar(markup.charCodeAt(nameEnd))) nameEnd++;
    const tag = markup.slice(lt + 1, nameEnd);
    const afterName = markup[nameEnd];
    if (afterName && afterName !== '>' && afterName !== '/' && !/\s/.test(afterName)) {
      i = nameEnd;
      continue;
    }

    let depth = 0;
    let quote = '';
    let j = nameEnd;
    for (; j < len; j++) {
      const c = markup[j];
      if (quote) {
        if (c === '\\' && depth > 0) {
          j++;
          continue;
        }
        if (c === quote) quote = '';
      } else if (depth > 0) {
        if (c === '{') depth++;
        else if (c === '}') depth--;
        else if (c === '"' || c === "'" || c === '`') quote = c;
      } else if (c === '{') {
        depth++;
      } else if (c === '"' || c === "'") {
        quote = c;
      } else if (c === '>') {
        break;
      }
    }

    const attrs = markup.slice(nameEnd, j);
    const selfClosing = j > nameEnd && markup[j - 1] === '/';
    const inForm = formDepth > 0;
    const inNavGroupDetails =
      detailsNavGroupStack.length > 0 && detailsNavGroupStack[detailsNavGroupStack.length - 1];
    elements.push({ tag, attrs, index: lt, end: j, inForm, inNavGroupDetails });
    if (tag === 'form' && !selfClosing) formDepth++;
    if (tag === 'details' && !selfClosing) {
      const { allClasses } = extractAttrClasses(attrs);
      detailsNavGroupStack.push(allClasses.includes('nav-group'));
    }
    i = j + 1;
  }

  return elements;
}

// Рекурсивно извлекает статические токены CSS-классов из JS-выражения внутри class={...}:
// игнорирует строковые операнды сравнений (===, !==, ==, !=) и разбирает статические сегменты
// шаблонных литералов `...` (включая вложенные выражения ${...}, но отбрасывая склеенные префиксы/суффиксы).
function collectClassExprTokens(expr, out) {
  const len = expr.length;
  let i = 0;
  while (i < len) {
    const ch = expr[i];
    if (ch === "'" || ch === '"') {
      const start = i;
      i++;
      let val = '';
      while (i < len && expr[i] !== ch) {
        if (expr[i] === '\\' && i + 1 < len) {
          val += expr[i + 1];
          i += 2;
        } else {
          val += expr[i];
          i++;
        }
      }
      const end = i < len ? i + 1 : len;
      i = end;
      const before = expr.slice(0, start);
      const after = expr.slice(end);
      if (/(?:===|!==|==|!=)\s*$/.test(before) || /^\s*(?:===|!==|==|!=)/.test(after)) {
        continue;
      }
      if (/^[a-zA-Z0-9_\s-]+$/.test(val)) {
        for (const tok of val.split(/\s+/)) {
          if (tok) out.push(tok);
        }
      }
    } else if (ch === '`') {
      const start = i;
      i++;
      let staticChunk = '';
      const chunks = [];
      const innerExprs = [];
      while (i < len && expr[i] !== '`') {
        if (expr[i] === '\\' && i + 1 < len) {
          staticChunk += expr[i + 1];
          i += 2;
        } else if (expr[i] === '$' && expr[i + 1] === '{') {
          chunks.push({ text: staticChunk, gluedRight: true });
          staticChunk = '';
          i += 2;
          const innerStart = i;
          let d = 1;
          let q = '';
          while (i < len && d > 0) {
            const ic = expr[i];
            if (q) {
              if (ic === '\\') i++;
              else if (ic === q) q = '';
            } else if (ic === "'" || ic === '"' || ic === '`') {
              q = ic;
            } else if (ic === '{') {
              d++;
            } else if (ic === '}') {
              d--;
              if (d === 0) break;
            }
            i++;
          }
          innerExprs.push(expr.slice(innerStart, i));
          if (i < len && expr[i] === '}') i++;
          chunks.push({ markerAfterInterpolation: true });
        } else {
          staticChunk += expr[i];
          i++;
        }
      }
      chunks.push({ text: staticChunk, gluedRight: false });
      const end = i < len ? i + 1 : len;
      i = end;
      const before = expr.slice(0, start);
      const after = expr.slice(end);
      const isCompared =
        /(?:===|!==|==|!=)\s*$/.test(before) || /^\s*(?:===|!==|==|!=)/.test(after);
      if (!isCompared) {
        let gluedLeft = false;
        for (const item of chunks) {
          if (item.markerAfterInterpolation) {
            gluedLeft = true;
            continue;
          }
          let t = item.text;
          if (gluedLeft) {
            t = t.replace(/^\S+/, '');
          }
          if (item.gluedRight) {
            t = t.replace(/\S+$/, '');
          }
          gluedLeft = false;
          for (const tok of t.split(/\s+/)) {
            if (tok && /^[a-zA-Z0-9_-]+$/.test(tok)) {
              out.push(tok);
            }
          }
        }
      }
      for (const inner of innerExprs) {
        collectClassExprTokens(inner, out);
      }
    } else {
      i++;
    }
  }
}

// Извлекает токены классов из class="..." (staticClasses) + директив class:foo и class={[...]}
function extractAttrClasses(attrs) {
  const staticClasses = [];
  const allClasses = [];
  const staticMatch = attrs.match(/(?:^|\s)class\s*=\s*"([^"]*)"/);
  if (staticMatch) {
    const raw = staticMatch[1];
    let cleaned = '';
    let depth = 0;
    for (let i = 0; i < raw.length; i++) {
      if (raw[i] === '{') depth++;
      else if (raw[i] === '}' && depth > 0) depth--;
      else if (depth === 0) cleaned += raw[i];
      else cleaned += ' ';
    }
    for (const tok of cleaned.split(/\s+/)) {
      if (tok) {
        staticClasses.push(tok);
        allClasses.push(tok);
      }
    }
  }
  const singleMatch = attrs.match(/(?:^|\s)class\s*=\s*'([^']*)'/);
  if (singleMatch) {
    for (const tok of singleMatch[1].split(/\s+/)) {
      if (tok) {
        staticClasses.push(tok);
        allClasses.push(tok);
      }
    }
  }
  for (const m of attrs.matchAll(/(?:^|\s)class:([a-zA-Z0-9_-]+)/g)) {
    allClasses.push(m[1]);
  }
  // Svelte 5 class={[...]} — извлекаем строковые и шаблонные литералы внутри выражения class={...}
  const exprIdx = attrs.search(/(?:^|\s)class\s*=\s*\{/);
  if (exprIdx !== -1) {
    const openBrace = attrs.indexOf('{', exprIdx);
    let depth = 1;
    let quote = '';
    let j = openBrace + 1;
    for (; j < attrs.length && depth > 0; j++) {
      const c = attrs[j];
      if (quote) {
        if (c === '\\') j++;
        else if (c === quote) quote = '';
      } else if (c === "'" || c === '"' || c === '`') {
        quote = c;
      } else if (c === '{') {
        depth++;
      } else if (c === '}') {
        depth--;
      }
    }
    const expr = attrs.slice(openBrace + 1, j - 1);
    collectClassExprTokens(expr, allClasses);
  }
  return { staticClasses, allClasses };
}

// Линейный поиск статических <svg>...</svg> (без {выражений})
function findStaticSvgs(markup) {
  const lines = [];
  const lower = markup.toLowerCase();
  let pos = 0;
  while (pos < markup.length) {
    const open = lower.indexOf('<svg', pos);
    if (open === -1) break;
    const after = lower[open + 4];
    if (after && !/>|\s|\//.test(after)) {
      pos = open + 4;
      continue;
    }
    const close = lower.indexOf('</svg', open + 4);
    if (close === -1) break;
    const closeGt = markup.indexOf('>', close + 5);
    const end = closeGt === -1 ? markup.length : closeGt + 1;
    const snippet = markup.slice(open, end);
    if (!snippet.includes('{')) {
      lines.push(lineAt(markup, open));
    }
    pos = end;
  }
  return lines;
}

function makeKindMap() {
  const obj = Object.create(null);
  for (const k of KINDS) obj[k] = Object.create(null);
  return obj;
}

const counts = makeKindMap();
const where = makeKindMap();
const problems = [];

function addCount(kind, rel, line) {
  const bucket = counts[kind];
  bucket[rel] = (Object.hasOwn(bucket, rel) ? bucket[rel] : 0) + 1;
  const loc = where[kind];
  if (!Object.hasOwn(loc, rel)) loc[rel] = [];
  loc[rel].push(line);
}

// 1. Проверка src/styles/layout.css на запрет переопределений .btn* / .input*
if (fs.existsSync(LAYOUT_CSS)) {
  const layoutCss = stripCssCommentsPreserveLines(fs.readFileSync(LAYOUT_CSS, 'utf8'));
  for (const sel of extractSelectors(layoutCss)) {
    const unwrapped = sel.text.replace(/:global\(([^)]*)\)/g, '$1');
    if (LAYOUT_FORBIDDEN_CLASS.test(unwrapped)) {
      problems.push(
        `  src/styles/layout.css:${lineAt(layoutCss, sel.offset)}: переопределение .btn*/.input* запрещено в layout.css (владелец — styles/primitives.css)`
      );
    }
    for (const cls of extractClassNamesFromSelector(sel.text, sel.offset)) {
      if (BROKEN_CLASSES.has(cls.name)) {
        problems.push(
          `  src/styles/layout.css:${lineAt(layoutCss, cls.offset)}: запрещённый битый класс .${cls.name}`
        );
      }
    }
  }
}

// 2. Проверка всех *.svelte файлов
for (const file of walk(SRC)) {
  const rel = path.relative(SRC, file).split(path.sep).join('/');
  const text = fs.readFileSync(file, 'utf8');
  const markup = stripMarkupOnly(text);
  const isOwn = OWN.has(rel);

  // Все иконки в src/lib/components/icons/*.svelte обязаны иметь aria-hidden="true"
  if (rel.startsWith('lib/components/icons/')) {
    if (!/\baria-hidden\s*=\s*["']true["']/.test(markup)) {
      problems.push(
        `  src/${rel}:1: иконка в lib/components/icons/ обязана иметь aria-hidden="true"`
      );
    }
  }

  for (const el of scanElements(markup)) {
    const { tag, attrs, index, inForm } = el;
    const line = lineAt(markup, index);
    const { staticClasses, allClasses } = extractAttrClasses(attrs);
    const staticClsSet = new Set(staticClasses);
    const clsSet = new Set(allClasses);

    // Запрет битых классов на любом теге
    for (const bad of BROKEN_CLASSES) {
      if (clsSet.has(bad)) {
        problems.push(`  src/${rel}:${line}: запрещённый битый класс .${bad}`);
      }
    }

    // Запрет form-input
    if (clsSet.has('form-input')) {
      problems.push(`  src/${rel}:${line}: класс form-input → input (input-sm)`);
    }

    // Запрет сырого <select> вне components/Select.svelte
    if (tag === 'select' && rel !== 'components/Select.svelte') {
      problems.push(`  src/${rel}:${line}: сырой <select> запрещён → используйте <Select>`);
    }

    // Запрет .mono на полях ввода (<input>, <textarea>, <Input>)
    if ((tag === 'input' || tag === 'textarea' || tag === 'Input') && clsSet.has('mono')) {
      problems.push(
        `  src/${rel}:${line}: класс .mono на <${tag}> запрещён → используйте .input-mono (или <Input mono>)`
      );
    }

    // Обязательный rel="...noopener..." на <a target="_blank">
    if (tag === 'a' && /\btarget\s*=\s*["']_blank["']/.test(attrs)) {
      const relMatch = attrs.match(/\brel\s*=\s*["']([^"']*)["']/);
      if (!relMatch || !/\bnoopener\b/.test(relMatch[1])) {
        problems.push(
          `  src/${rel}:${line}: <a target="_blank"> обязан иметь rel="noopener noreferrer"`
        );
      }
    }

    // Обязательный непустой aria-label / ariaLabel на .btn-icon-only, <Button> и <ActionMenu>
    if (tag === 'Button' && !isOwn) {
      const attrMap = parseTopLevelAttrs(attrs);
      const iconOnlyAttr = attrMap.get('iconOnly');
      const isIconOnly = Boolean(iconOnlyAttr && iconOnlyAttr.value !== 'false');
      const hasAriaName = hasNonEmptyAttr(attrMap, ['ariaLabel', 'aria-label', 'aria-labelledby']);
      if (isIconOnly && !hasAriaName) {
        problems.push(
          `  src/${rel}:${line}: <Button iconOnly> обязан задавать непустой ariaLabel / aria-label`
        );
      } else if (
        !hasAriaName &&
        !attrMap.has('...spread') &&
        attrMap.get('aria-hidden')?.value !== 'true' &&
        !hasNonEmptyAttr(attrMap, ['children'])
      ) {
        const selfClosing = el.end > index && markup[el.end - 1] === '/';
        const closeBtn = selfClosing ? el.end + 1 : markup.indexOf('</Button>', el.end + 1);
        const inner = selfClosing || closeBtn === -1 ? '' : markup.slice(el.end + 1, closeBtn);
        if (!hasVisibleButtonText(inner)) {
          problems.push(
            `  src/${rel}:${line}: <Button> без текстового содержимого обязан задавать непустой ariaLabel / aria-label`
          );
        }
      }
    }
    if (tag === 'ActionMenu' && !isOwn) {
      if (!hasNonEmptyAttr(attrs, ['ariaLabel'])) {
        problems.push(`  src/${rel}:${line}: <ActionMenu> обязан задавать непустой ariaLabel`);
      }
    }
    if (tag === 'button' && !isOwn && !/\baria-hidden\s*=\s*["']true["']/.test(attrs)) {
      const hasAriaName = hasNonEmptyAttr(attrs, ['aria-label', 'aria-labelledby']);
      if (clsSet.has('btn-icon-only') && !hasAriaName) {
        problems.push(
          `  src/${rel}:${line}: .btn-icon-only обязан задавать непустой aria-label / aria-labelledby`
        );
      } else if (!hasAriaName) {
        const selfClosing = el.end > index && markup[el.end - 1] === '/';
        const closeBtn = selfClosing ? el.end + 1 : markup.indexOf('</button>', el.end + 1);
        const inner = selfClosing || closeBtn === -1 ? '' : markup.slice(el.end + 1, closeBtn);
        if (!hasVisibleButtonText(inner)) {
          problems.push(
            `  src/${rel}:${line}: <button> без текстового содержимого обязан задавать непустой aria-label / aria-labelledby`
          );
        }
      }
    }

    // Обязательный явный type на <button> внутри <form>
    if (tag === 'button' && inForm && !/\btype\s*=/.test(attrs)) {
      problems.push(
        `  src/${rel}:${line}: <button> внутри <form> обязан задавать явный атрибут type`
      );
    }

    // Обязательный визуальный маркер раскрытия на каждом <summary> (zero-tolerance)
    if (tag === 'summary') {
      const selfClosing = el.end > index && markup[el.end - 1] === '/';
      const closeSummary = selfClosing ? -1 : markup.indexOf('</summary>', el.end + 1);
      const inner = closeSummary === -1 ? '' : markup.slice(el.end + 1, closeSummary);
      const hasChevronIcon =
        /<Icon\b[^>]*\b(?:name\s*=\s*(?:["'][^"']*(?:chevron|arrow|caret)[^"']*["']|\{[^}]*(?:chevron|arrow|caret)[^}]*\})|class\s*=\s*(?:["'][^"']*(?:chevron|arrow)[^"']*["']|\{[^}]*(?:chevron|arrow)[^}]*\}))/.test(
          inner
        );
      const hasMarker =
        clsSet.has('disclosure-summary') ||
        clsSet.has('immediate-summary') ||
        el.inNavGroupDetails ||
        /\bclass\s*=\s*["'][^"']*(?:chevron-turn|chevron|nav-group-arrow)[^"']*["']/.test(inner) ||
        hasChevronIcon;
      if (!hasMarker) {
        problems.push(
          `  src/${rel}:${line}: голый <summary> без маркера раскрытия → используйте <Disclosure>`
        );
      }
    }

    if (isOwn) continue;

    if (tag === 'input' || tag === 'select' || tag === 'textarea') {
      const typeMatch = attrs.match(/(?:^|\s)type\s*=\s*["']([a-zA-Z]+)["']/);
      const fieldType = typeMatch ? typeMatch[1].toLowerCase() : '';
      const isHiddenInput = tag === 'input' && fieldType === 'hidden';
      const hasRestSpread = /\{\s*\.\.\.[a-zA-Z_$][\w$]*\s*\}/.test(attrs);
      if (!isHiddenInput && !hasRestSpread) {
        const hasIdOrName =
          /(?:^|\s)(?:id|name)\s*=/.test(attrs) || /\{\s*(?:id|name)\s*\}/.test(attrs);
        if (!hasIdOrName) {
          addCount('field-id', rel, line);
        }
      }
    }

    if (tag === 'button') {
      if (staticClsSet.has('btn')) addCount('button', rel, line);
      continue;
    }

    if (tag === 'input') {
      const typeMatch = attrs.match(/(?:^|\s)type\s*=\s*["']([a-zA-Z]+)["']/);
      const type = typeMatch ? typeMatch[1].toLowerCase() : 'text';
      if (type === 'checkbox') {
        addCount('checkbox', rel, line);
        const before = markup.slice(Math.max(0, index - 120), index);
        if (/class="toggle-switch[^"]*"[^<]*$/.test(before) && !/\srole="switch"/.test(attrs)) {
          problems.push(
            `  src/${rel}:${line}: флажок в .toggle-switch без role="switch" → <Toggle>`
          );
        }
      } else if (TEXT_TYPES.has(type) && !/(?:^|\s)type\s*=\s*\{/.test(attrs)) {
        addCount('input', rel, line);
      }
    }
  }

  if (!isOwn && !SVG_OWN.test(rel)) {
    for (const line of findStaticSvgs(markup)) {
      addCount('svg', rel, line);
    }
  }

  // Проверка <style>: битые классы и перекраска системных .btn*/.input*
  const css = stripCssCommentsPreserveLines(extractStyleCssPreserveLines(text));
  for (const sel of extractSelectors(css)) {
    for (const cls of extractClassNamesFromSelector(sel.text, sel.offset)) {
      if (BROKEN_CLASSES.has(cls.name)) {
        problems.push(
          `  src/${rel}:${lineAt(css, cls.offset)}: запрещённый битый класс .${cls.name} в <style>`
        );
      }
    }
    if (!isOwn && !sel.afterOpenBrace) {
      const unwrapped = sel.text.replace(/:global\(([^)]*)\)/g, '$1');
      if (SYSTEM_CLASS.test(unwrapped)) {
        addCount('override', rel, lineAt(css, sel.offset));
      }
    }
  }
}

function toNullProtoBaseline(raw) {
  const out = makeKindMap();
  if (!raw || typeof raw !== 'object') return out;
  for (const k of KINDS) {
    if (!Object.hasOwn(raw, k) || !raw[k] || typeof raw[k] !== 'object') continue;
    for (const [f, n] of Object.entries(raw[k])) {
      out[k][f] = n;
    }
  }
  return out;
}

function readBaseline(allowMissing) {
  try {
    return toNullProtoBaseline(JSON.parse(fs.readFileSync(BASELINE, 'utf8')));
  } catch (e) {
    if (e && e.code === 'ENOENT') {
      if (allowMissing) return makeKindMap();
      console.error(
        `check-controls: отсутствует файл храповика ${path.relative(process.cwd(), BASELINE)}`
      );
      process.exit(1);
    }
    throw e;
  }
}

const isUpdate = process.argv.includes('--update');
const baseline = readBaseline(isUpdate);
const total = (k) => Object.values(counts[k]).reduce((a, b) => a + b, 0);
const summary = () => KINDS.map((k) => `${k} ${total(k)}`).join(', ');

for (const forbidden of ZERO_FIELD_ID_FILES) {
  if (Object.hasOwn(counts['field-id'], forbidden)) {
    problems.push(
      `  [field-id] src/${forbidden}: ${counts['field-id'][forbidden]} → нативные поля без id/name в ${forbidden} запрещены (zero-tolerance); строки ${where['field-id'][forbidden].join(', ')}`
    );
  }
  if (!isUpdate && Object.hasOwn(baseline['field-id'], forbidden)) {
    problems.push(
      `  [field-id] controls-baseline.json: запрещена запись ${forbidden} в секции field-id`
    );
  }
}

if (isUpdate) {
  if (problems.length > 0) {
    console.error('check-controls: обновление базы прервано из-за нарушений:');
    for (const p of problems) console.error(p);
    process.exit(1);
  }
  const next = Object.create(null);
  for (const k of KINDS) {
    next[k] = Object.create(null);
    for (const f of Object.keys(counts[k]).sort()) {
      if (k === 'field-id' && ZERO_FIELD_ID_FILES.has(f)) continue;
      const n = counts[k][f];
      const prev = Object.hasOwn(baseline[k], f) && baseline[k][f] > 0 ? baseline[k][f] : n;
      next[k][f] = Math.min(n, prev);
    }
  }
  fs.writeFileSync(BASELINE, JSON.stringify(next, null, 2) + '\n');
  console.log(`check-controls: база обновлена — ${summary()}`);
  process.exit(0);
}

const HINT = Object.assign(Object.create(null), {
  button: '<Button>',
  input: '<Input>',
  checkbox: '<Checkbox> или <Toggle>',
  override: 'вариант или размер Button/Input вместо перекраски .btn/.input',
  svg: '<Icon name=…> (новая иконка — файл в lib/components/icons)',
  'field-id': 'задайте id/name или оберните в <FormField> / <Input> / <Select> / <Checkbox>'
});

let stale = 0;
for (const k of KINDS) {
  for (const [f, n] of Object.entries(baseline[k])) {
    if (typeof n !== 'number' || !Number.isInteger(n) || n <= 0) {
      problems.push(`  [${k}] controls-baseline.json содержит некорректное значение ${f}: ${n}`);
      continue;
    }
    const actual = Object.hasOwn(counts[k], f) ? counts[k][f] : 0;
    if (actual < n) stale++;
  }
  for (const [f, n] of Object.entries(counts[k])) {
    const allowed = Object.hasOwn(baseline[k], f) ? baseline[k][f] : 0;
    if (n > allowed) {
      problems.push(
        `  [${k}] src/${f}: ${n} (было ${allowed}) → ${HINT[k]}; строки ${where[k][f].join(', ')}`
      );
    }
  }
}

if (problems.length > 0) {
  console.error('check-controls: нарушения элементов управления и a11y:');
  for (const p of problems) console.error(p);
  process.exit(1);
}
if (stale > 0) {
  console.error(
    `check-controls: храповик устарел — база выше факта в ${stale} месте(ах); выполните node scripts/check-controls.cjs --update`
  );
  process.exit(1);
}
console.log(`check-controls: OK (осталось ${summary()})`);
