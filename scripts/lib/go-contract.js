"use strict";

const sameSorted = (a, b) =>
  JSON.stringify([...a].sort()) === JSON.stringify([...b].sort());

/**
 * Разбирает объявления Go-структур из списка файлов:
 * Map<имя, { fields: [{ name, type, tag, omit }], embedded: [имя] }>.
 */
function parseGoStructs(files, options) {
  const {
    read,
    exists,
    onMissingFile = null,
    allowPkgEmbed = false,
    skipEmptyStruct = false,
  } = options;
  const embedRe = allowPkgEmbed
    ? /^\s*\*?(?:\w+\.)?(\w+)\s*(\/\/.*)?$/
    : /^\s*\*?(\w+)\s*(\/\/.*)?$/;
  const structs = new Map();

  for (const file of files) {
    if (!exists(file)) {
      if (onMissingFile) onMissingFile(file);
      continue;
    }
    const src = read(file);
    for (const m of src.matchAll(/^type (\w+) struct \{\n([\s\S]*?)\n\}/gm)) {
      const fields = [];
      const embedded = [];
      for (const line of m[2].split("\n")) {
        const f = line.match(
          /^\s*(\w+)\s+(\S+)\s+`[^`]*json:"([^",]+)(,[^"]*)?"[^`]*`/,
        );
        if (f) {
          if (f[3] !== "-") {
            fields.push({
              name: f[1],
              type: f[2],
              tag: f[3],
              omit: (f[4] || "").includes("omitempty"),
            });
          }
          continue;
        }
        const e = line.match(embedRe);
        if (e) embedded.push(e[1]);
      }
      if (skipEmptyStruct && fields.length === 0 && embedded.length === 0) {
        continue;
      }
      structs.set(m[1], { fields, embedded });
    }
  }
  return structs;
}

/** Разворачивает встроенные структуры (поля встроенного идут первыми). */
function resolveStructFields(structs, name, seen = new Set()) {
  const s = structs.get(name);
  if (!s || seen.has(name)) return null;
  seen.add(name);
  const out = [];
  for (const e of s.embedded) {
    const inner = resolveStructFields(structs, e, seen);
    if (inner) out.push(...inner);
  }
  out.push(...s.fields);
  return out;
}

/** Тип поля Go → «Тип», «Тип[]», «Тип{}» (карта по ключам) или null для скаляров. */
function resolveChildType(goType, known, contractNameMap) {
  let t = goType;
  let suffix = "";
  if (t.startsWith("[]")) {
    suffix = "[]";
    t = t.slice(2);
  } else if (/^map\[string\]/.test(t)) {
    suffix = "{}";
    t = t.replace(/^map\[string\]/, "");
  }
  t = t.replace(/^\*/, "").replace(/^\w+\./, "");
  if (contractNameMap && contractNameMap[t]) t = contractNameMap[t];
  return known.has(t) ? t + suffix : null;
}

/**
 * Проверяет JSON-контракт ответов против разобранных Go-структур:
 * обязательные поля (без omitempty), необязательные (с omitempty) и вложенные children.
 * Возвращает число типов контракта.
 */
function verifyContractAgainstStructs({
  contractPath,
  contract,
  goFiles,
  structs,
  errors,
  goNameMap = {},
}) {
  const contractNameMap = Object.fromEntries(
    Object.entries(goNameMap).map(([c, g]) => [g, c]),
  );
  const known = new Set(Object.keys(contract));

  for (const [name, spec] of Object.entries(contract)) {
    const goName = goNameMap[name] || name;
    const fields = resolveStructFields(structs, goName);
    if (!fields) {
      errors.push(
        `${contractPath}: тип ${name} не найден в Go (${goFiles.join(", ")})`,
      );
      continue;
    }
    const required = fields.filter((f) => !f.omit).map((f) => f.tag);
    const optional = fields.filter((f) => f.omit).map((f) => f.tag);
    if (!sameSorted(required, spec.required || [])) {
      errors.push(
        `${contractPath}: ${name}.required = [${spec.required}], в Go [${required}]`,
      );
    }
    if (!sameSorted(optional, spec.optional || [])) {
      errors.push(
        `${contractPath}: ${name}.optional = [${spec.optional}], в Go [${optional}]`,
      );
    }
    const children = {};
    for (const f of fields) {
      const c = resolveChildType(f.type, known, contractNameMap);
      if (c) children[f.tag] = c;
    }
    const declared = spec.children || {};
    if (!sameSorted(Object.keys(children), Object.keys(declared))) {
      errors.push(
        `${contractPath}: ${name}.children — ключи [${Object.keys(declared)}], в Go [${Object.keys(children)}]`,
      );
    } else {
      for (const [k, v] of Object.entries(children)) {
        if (declared[k] !== v) {
          errors.push(
            `${contractPath}: ${name}.children.${k} = ${declared[k]}, в Go ${v}`,
          );
        }
      }
    }
  }
  return known.size;
}

module.exports = {
  parseGoStructs,
  verifyContractAgainstStructs,
};
