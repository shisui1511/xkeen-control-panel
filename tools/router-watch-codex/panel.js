const status = document.querySelector('#status');
const content = document.querySelector('#content');
const timeOfDay = new Intl.DateTimeFormat('ru', { hour: '2-digit', minute: '2-digit' });
const states = {
  running: ['Идёт', 'info'],
  hold: ['Стенд удержан', 'warning'],
  stopped: ['Оборван', 'warning'],
  done: ['Закончен', 'success']
};
const outcomes = { PASS: 'success', FAIL: 'danger', KNOWN: 'warning', SKIP: 'muted' };

function node(tag, className, ...children) {
  const el = document.createElement(tag);
  el.className = className;
  el.append(...children);
  return el;
}

function clock(seconds) {
  const value = Math.max(0, Math.round(seconds));
  const h = Math.floor(value / 3600);
  const m = Math.floor((value % 3600) / 60);
  const s = String(value % 60).padStart(2, '0');
  return h ? `${h}:${String(m).padStart(2, '0')}:${s}` : `${m}:${s}`;
}

function bar(value, max, label, className = '') {
  const el = node('progress', className);
  el.max = Math.max(1, max);
  el.value = Math.max(0, Math.min(value, el.max));
  el.setAttribute('aria-label', label);
  return el;
}

function stageName({ target, core, name }) {
  return [target, core, name].filter((part) => part && part !== '-').join(' · ');
}

function counts(countsByStatus) {
  return node(
    'div',
    'row pills numeric',
    ...Object.entries(outcomes).map(([label, color]) => {
      const count = countsByStatus[label] ?? 0;
      return node('span', `pill ${count ? color : 'muted'}`, `${label} ${count}`);
    })
  );
}

function setStatus(message, failed = false) {
  if (status.textContent === message) return;
  status.className = failed ? 'danger' : 'muted';
  status.textContent = message;
}

function render(p) {
  const sections = [];
  const waiting = p.queue.map(({ suite, sinceSec }) => `В очереди ${suite} · ${clock(sinceSec)}`);
  if (p.unattended) {
    const start = p.unattended.at ? ` в ${p.unattended.at}` : '';
    waiting.push(`Ночной прогон ждёт старта${start}`);
  }
  if (waiting.length) {
    sections.push(
      node('div', 'card compact warning', ...waiting.map((text) => node('p', '', text)))
    );
  }
  if (p.state === 'none') {
    content.replaceChildren(...sections, node('p', 'muted', 'Прогонов на стенде нет.'));
    return;
  }

  const running = p.state === 'running';
  const holding = p.state === 'hold';
  const [label, tone] = states[p.state];
  const verdictTone = /красный|отказ/.test(p.verdict) ? 'danger' : 'success';
  const heading = node(
    'header',
    'compact',
    node('div', 'row', node('h1', '', p.suite || 'Прогон'), node('span', `pill ${tone}`, label)),
    node('p', 'mono', p.name)
  );
  if (!running && p.verdict) heading.append(node('p', verdictTone, `Итог — ${p.verdict}`));
  sections.push(heading);

  const showPercent = (running || holding) && p.percent != null;
  const parts = [showPercent && `прошло ${clock(p.elapsedSec)}`];
  if (running && p.overSec > 0) parts.push(`дольше оценки на ${clock(p.overSec)}`);
  else if (running && p.etaSec != null) parts.push(`осталось ~${clock(p.etaSec)}`);
  if (p.estSec) parts.push(`оценка ${clock(p.estSec)}`);
  if (running && p.forecastSec && Math.abs(p.forecastSec - p.estSec) >= 30) {
    parts.push(`прогноз ${clock(p.forecastSec)}`);
  }
  const timing = node(
    'section',
    'compact numeric',
    node(
      'div',
      'row between',
      node('strong', 'metric', showPercent ? `${p.percent}%` : clock(p.elapsedSec)),
      node('span', p.overSec > 0 ? 'warning' : 'muted', parts.filter(Boolean).join(' · '))
    )
  );
  if (showPercent)
    timing.append(bar(p.percent, 100, 'Ход прогона', p.overSec > 0 ? 'warning' : ''));
  if (running && p.idleSec > 300)
    timing.append(node('p', 'warning', `Нет новых событий ${clock(p.idleSec)}`));
  sections.push(timing);

  if (holding) {
    const until = p.holdUntil ? ` до ${timeOfDay.format(p.holdUntil * 1000)}` : '';
    sections.push(
      node('p', 'warning', `Стенд удержан для ручной сессии${until} · ещё ${clock(p.holdLeftSec)}`)
    );
  }
  if (p.session) {
    const [pass, dir] = p.session.split(' → ');
    const session = node('section', 'compact', node('h2', '', 'Сессия'), node('p', '', pass));
    if (dir) session.append(node('p', 'mono', dir.replace(`build/router/${p.name}/`, '')));
    sections.push(session);
  }

  if (p.stages.length || p.blocks.length) {
    const active = node('section', 'card stack', node('h2', '', 'Сейчас'));
    for (const stage of p.stages) {
      active.append(
        node(
          'div',
          'row between',
          node('span', '', stageName(stage)),
          node('span', 'muted numeric', clock(stage.sinceSec))
        )
      );
    }
    for (const block of p.blocks) {
      const name = stageName(block);
      const eta = block.etaSec != null ? ` · ~${clock(block.etaSec)}` : '';
      const current = block.currentSec != null ? ` · ${clock(block.currentSec)}` : '';
      const run = node(
        'div',
        'compact divider',
        node(
          'div',
          'row between',
          node('strong', '', name),
          node('span', 'muted numeric', `${block.done}/${block.total}${eta}`)
        ),
        bar(block.done, block.total, name),
        counts(block.counts)
      );
      if (block.current) run.append(node('p', 'mono', `${block.current}${current}`));
      active.append(run);
    }
    sections.push(active);
  }

  sections.push(node('section', 'compact', node('h2', '', 'Результаты'), counts(p.counts)));
  if (p.fails.length) {
    const failures = p.fails.map((failure) => {
      const item = node('li', '', stageName(failure));
      if (failure.detail) item.append(node('p', 'muted', failure.detail));
      return item;
    });
    sections.push(
      node(
        'section',
        'card compact danger',
        node('h2', '', 'Падения'),
        node('ul', 'compact', ...failures)
      )
    );
  }
  content.replaceChildren(...sections);
}

const pending = new Map();
let nextId = 0;
let timer;
let refreshing = false;
let closed = false;
let previous;
let fixedHeight = false;
let lastHeight;

const resize = new ResizeObserver(() => {
  if (closed || fixedHeight || document.hidden) return;
  const height = Math.ceil(document.body.getBoundingClientRect().height);
  if (height === lastHeight) return;
  lastHeight = height;
  post({ method: 'ui/notifications/size-changed', params: { height } });
});

function post(message) {
  window.parent.postMessage({ jsonrpc: '2.0', ...message }, '*');
}

function request(method, params) {
  const id = ++nextId;
  return new Promise((resolve, reject) => {
    const timeout = setTimeout(() => {
      pending.delete(id);
      reject(new Error('Время ожидания истекло'));
    }, 12000);
    pending.set(id, { resolve, reject, timeout });
    post({ id, method, params });
  });
}

function applyContext(context) {
  if (context?.theme) document.documentElement.dataset.theme = context.theme;
  if (context?.containerDimensions) fixedHeight = 'height' in context.containerDimensions;
  for (const [name, value] of Object.entries(context?.styles?.variables ?? {})) {
    document.documentElement.style.setProperty(name, value);
  }
}

function stop() {
  closed = true;
  clearTimeout(timer);
  resize.disconnect();
  for (const call of pending.values()) {
    clearTimeout(call.timeout);
    call.reject(new Error('Вкладка закрыта'));
  }
  pending.clear();
}

window.addEventListener('message', ({ source, data }) => {
  if (source !== window.parent || data?.jsonrpc !== '2.0') return;
  if (data.method === 'ui/notifications/host-context-changed') applyContext(data.params);
  if (data.method === 'ui/resource-teardown') {
    stop();
    post({ id: data.id, result: {} });
    return;
  }
  if (data.method === 'ping') post({ id: data.id, result: {} });
  const call = pending.get(data.id);
  if (data.method || !call) return;
  pending.delete(data.id);
  clearTimeout(call.timeout);
  if (data.error) call.reject(new Error(data.error.message));
  else call.resolve(data.result);
});

async function refresh() {
  if (closed || document.hidden || refreshing) return;
  refreshing = true;
  clearTimeout(timer);
  let interval = 15000;
  try {
    const result = await request('tools/call', { name: 'read_router_progress', arguments: {} });
    const snapshot = result?.structuredContent;
    if (result?.isError || !snapshot) throw new Error('Снимок недоступен');
    render(snapshot);
    const finished =
      previous?.state === 'running' &&
      previous.started === snapshot.started &&
      snapshot.state !== 'running';
    setStatus(
      finished
        ? `Прогон ${snapshot.suite} — ${snapshot.verdict || states[snapshot.state]?.[0].toLowerCase() || 'закончен'}`
        : ''
    );
    previous = snapshot;
    if (snapshot.state === 'running' || snapshot.state === 'hold' || snapshot.queue.length)
      interval = 3000;
  } catch {
    if (!closed) setStatus('Не удалось обновить ход прогона. Повторю автоматически.', true);
  } finally {
    refreshing = false;
    if (!closed && !document.hidden) timer = setTimeout(refresh, interval);
  }
}

try {
  const { hostContext } = await request('ui/initialize', {
    protocolVersion: '2026-01-26',
    appInfo: { name: 'router-watch', version: '1.0.0' },
    appCapabilities: { availableDisplayModes: ['inline', 'fullscreen'] }
  });
  applyContext(hostContext);
  post({ method: 'ui/notifications/initialized' });
  resize.observe(document.body);
  window.addEventListener('pagehide', stop, { once: true });
  document.addEventListener('visibilitychange', refresh);
  void refresh();
} catch {
  if (!closed) setStatus('Не удалось подключиться к Codex. Откройте вкладку заново.', true);
}
