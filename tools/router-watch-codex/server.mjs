#!/usr/bin/env node
import { execFile } from 'node:child_process';
import { readFile } from 'node:fs/promises';
import { createInterface } from 'node:readline';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';

const exec = promisify(execFile);
const root = fileURLToPath(new URL('../..', import.meta.url));
const title = 'Прогон стенда';
const resource = {
  uri: 'ui://router-watch/panel.html',
  name: title,
  mimeType: 'text/html;profile=mcp-app'
};
const inputSchema = { type: 'object', properties: {}, additionalProperties: false };
const tools = [
  {
    name: 'open_router_watch',
    title,
    description: 'Открыть панель хода прогона на стенде.',
    inputSchema,
    annotations: { readOnlyHint: true, openWorldHint: false },
    _meta: {
      ui: { resourceUri: resource.uri },
      'openai/ui': { entrypoints: [{ type: 'thread' }] }
    }
  },
  {
    name: 'read_router_progress',
    description: 'Прочитать текущий снимок для панели прогона.',
    inputSchema,
    annotations: { readOnlyHint: true, openWorldHint: false },
    _meta: { ui: { visibility: ['app'] } }
  }
];

const protocolVersions = ['2025-11-25', '2025-06-18', '2025-03-26', '2024-11-05'];
let snapshotRequest;

function progress() {
  snapshotRequest ??= exec(process.execPath, ['scripts/router/progress.mjs', '--json'], {
    cwd: root,
    timeout: 8000,
    windowsHide: true
  })
    .then(({ stdout }) => JSON.parse(stdout))
    .finally(() => {
      snapshotRequest = undefined;
    });
  return snapshotRequest;
}

function rpcError(code, message) {
  return Object.assign(new Error(message), { code });
}

async function dispatch({ method, params }) {
  switch (method) {
    case 'initialize':
      return {
        protocolVersion: protocolVersions.includes(params?.protocolVersion)
          ? params.protocolVersion
          : protocolVersions[0],
        capabilities: { tools: {}, resources: {} },
        serverInfo: { name: 'router-watch', title, version: '1.0.0' }
      };
    case 'ping':
      return {};
    case 'tools/list':
      return { tools };
    case 'resources/list':
      return { resources: [resource] };
    case 'resources/templates/list':
      return { resourceTemplates: [] };
    case 'resources/read': {
      if (params?.uri !== resource.uri) throw rpcError(-32002, 'Ресурс не найден');
      const [html, script] = await Promise.all([
        readFile(new URL('panel.html', import.meta.url), 'utf8'),
        readFile(new URL('panel.js', import.meta.url), 'utf8')
      ]);
      const text = html.replace(
        '<!-- panel.js -->',
        () => `<script type="module">${script}</script>`
      );
      return { contents: [{ uri: resource.uri, mimeType: resource.mimeType, text }] };
    }
    case 'tools/call': {
      if (Object.keys(params?.arguments ?? {}).length)
        throw rpcError(-32602, 'Аргументы не поддерживаются');
      if (params?.name === 'open_router_watch') {
        return { content: [{ type: 'text', text: title }] };
      }
      if (params?.name !== 'read_router_progress') throw rpcError(-32602, 'Инструмент не найден');
      try {
        const { report, line, ...snapshot } = await progress();
        return { content: [], structuredContent: snapshot };
      } catch {
        return {
          content: [{ type: 'text', text: 'Не удалось прочитать ход прогона.' }],
          isError: true
        };
      }
    }
    default:
      throw rpcError(-32601, 'Метод не поддерживается');
  }
}

function send(message) {
  process.stdout.write(JSON.stringify({ jsonrpc: '2.0', ...message }) + '\n');
}

async function receive(line) {
  let request;
  try {
    request = JSON.parse(line);
  } catch {
    send({ id: null, error: { code: -32700, message: 'Некорректный JSON' } });
    return;
  }
  if (request?.jsonrpc !== '2.0' || typeof request.method !== 'string') {
    send({ id: request?.id ?? null, error: { code: -32600, message: 'Некорректный запрос' } });
    return;
  }
  if (request.id === undefined) return;
  try {
    send({ id: request.id, result: await dispatch(request) });
  } catch (error) {
    send({
      id: request.id,
      error: Number.isInteger(error.code)
        ? { code: error.code, message: error.message }
        : { code: -32603, message: 'Внутренняя ошибка' }
    });
  }
}

createInterface({ input: process.stdin, crlfDelay: Infinity }).on('line', receive);
