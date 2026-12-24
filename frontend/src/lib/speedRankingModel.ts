import { LATENCY_DEGRADED_MS, LATENCY_FAST_MS } from './proxyClassification';
import type { RuntimeGroup, RuntimeMember } from './configProxies';
import type { SpeedCatalogNode, SpeedCatalogSource, SpeedQueueRow, SpeedResult } from './speedtest';

export const SPEED_ALL_SCOPE = '__all__';
const BYTES_PER_MIB = 1048576;

export interface RankRow {
  node: SpeedCatalogNode;
  result?: SpeedResult;
  rank: number | null;
  catalogIndex: number;
}

export interface RankBlock {
  id: string;
  title: string;
  total: number;
  rows: RankRow[];
}

export function formatSpeedNumber(value: number, precision = 1, lang?: string): string {
  return new Intl.NumberFormat(lang || undefined, { maximumFractionDigits: precision }).format(
    value
  );
}

export function formatTrafficMb(bytes: number, lang?: string): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return formatSpeedNumber(0, 2, lang);
  return formatSpeedNumber(bytes / BYTES_PER_MIB, 2, lang);
}

export function isFiniteMetric(value: number | null | undefined): value is number {
  return value != null && Number.isFinite(value);
}

export function changedFingerprint(node: SpeedCatalogNode, result?: SpeedResult): boolean {
  if (!result) return false;
  if (result.stale) return true;
  return (
    node.fingerprint !== '' && result.fingerprint !== '' && node.fingerprint !== result.fingerprint
  );
}

function isComparableNode(node: SpeedCatalogNode, result?: SpeedResult): boolean {
  if (!result || result.status !== 'ok' || changedFingerprint(node, result)) return false;
  return isFiniteMetric(result.mbps);
}

function compareBySpeed(a: RankRow, b: RankRow): number {
  const left = a.result?.mbps;
  const right = b.result?.mbps;
  if (!isFiniteMetric(left) || !isFiniteMetric(right) || left !== right) {
    if (!isFiniteMetric(left) || !isFiniteMetric(right)) return 0;
    return right - left;
  }
  const latencyLeft = a.result?.latency_ms;
  const latencyRight = b.result?.latency_ms;
  if (!isFiniteMetric(latencyLeft) && !isFiniteMetric(latencyRight)) return 0;
  if (!isFiniteMetric(latencyLeft)) return 1;
  if (!isFiniteMetric(latencyRight)) return -1;
  return latencyLeft - latencyRight;
}

export function buildRankedRows(
  catalogNodes: SpeedCatalogNode[],
  results: SpeedResult[],
  selected: string,
  allScope = SPEED_ALL_SCOPE
): RankRow[] {
  const byRef = new Map<string, SpeedResult>();
  for (const result of results) {
    if (!byRef.has(result.ref)) byRef.set(result.ref, result);
  }
  const subset =
    selected === allScope
      ? catalogNodes
      : catalogNodes.filter((node) => node.groups.includes(selected));
  const ranked = subset
    .map((node, catalogIndex) => ({
      node,
      result: byRef.get(node.ref),
      rank: null as number | null,
      catalogIndex
    }))
    .filter((row) => isComparableNode(row.node, row.result))
    .sort(compareBySpeed);
  const rankOf = new Map(ranked.map((row, index) => [row.node.ref, index + 1]));
  return subset.map((node, catalogIndex) => ({
    node,
    result: byRef.get(node.ref),
    rank: rankOf.get(node.ref) ?? null,
    catalogIndex
  }));
}

export function orderRankedRows(rows: RankRow[]): RankRow[] {
  const ranked = rows
    .filter((row) => row.rank != null)
    .sort((a, b) => (a.rank ?? 0) - (b.rank ?? 0));
  const rest = rows.filter((row) => row.rank == null);
  return [...ranked, ...rest];
}

export function computeMaxMbps(
  rows: RankRow[],
  directResult: SpeedResult | undefined,
  directComparable: boolean,
  liveBatchMbps: number | null
): number {
  let max = 0;
  for (const row of rows) {
    const mbps = row.result?.mbps;
    if (row.rank != null && isFiniteMetric(mbps)) max = Math.max(max, mbps);
  }
  const directMbps = directResult?.mbps;
  if (directComparable && isFiniteMetric(directMbps)) max = Math.max(max, directMbps);
  if (liveBatchMbps !== null) max = Math.max(max, liveBatchMbps);
  return max;
}

export function buildSourceBlocks(
  scopeRows: RankRow[],
  sources: SpeedCatalogSource[],
  selected: string,
  limit: number,
  allScope = SPEED_ALL_SCOPE
): RankBlock[] {
  if (selected !== allScope) {
    return [
      {
        id: selected,
        title: '',
        total: scopeRows.length,
        rows: scopeRows.slice(0, limit)
      }
    ];
  }
  const groupsOf = new Map<string, RankRow[]>();
  for (const row of scopeRows) {
    const id = row.node.source_id || row.node.source_name || row.node.ref;
    const existing = groupsOf.get(id);
    if (existing) existing.push(row);
    else groupsOf.set(id, [row]);
  }
  const known = new Set(sources.map((source) => source.id));
  const heads = [
    ...sources.map((source) => ({
      id: source.id,
      title: source.name,
      rows: groupsOf.get(source.id) ?? []
    })),
    ...[...groupsOf.entries()]
      .filter(([id]) => !known.has(id))
      .map(([id, list]) => ({
        id,
        title: list[0]?.node.source_name || id,
        rows: list
      }))
  ];
  let left = limit;
  const visible: RankBlock[] = [];
  for (const head of heads) {
    if (head.rows.length === 0 || left <= 0) continue;
    const slice = head.rows.slice(0, left);
    left -= slice.length;
    visible.push({ id: head.id, title: head.title, total: head.rows.length, rows: slice });
  }
  return visible;
}

export function barWidthPct(value: number | null | undefined, maxMbps: number): number {
  if (!isFiniteMetric(value) || maxMbps <= 0) return 0;
  return Math.min(100, (value / maxMbps) * 100);
}

export function speedLatencyClass(value: number | null | undefined): string {
  if (!isFiniteMetric(value) || value <= 0) return '';
  if (value < LATENCY_FAST_MS) return 'is-ok';
  if (value < LATENCY_DEGRADED_MS) return 'is-mid';
  return 'is-bad';
}

export function routerClassKey(value: string): string {
  switch (value) {
    case 'strong':
      return 'routerclass.strong';
    case 'medium':
      return 'routerclass.medium';
    case 'weak':
      return 'routerclass.weak';
    case 'minimal':
      return 'routerclass.minimal';
    default:
      return 'routerclass.unknown';
  }
}

export function agoUnitKey(unit: string): string {
  switch (unit) {
    case 'minutes':
      return 'cfg.nodes.ago_minutes';
    case 'hours':
      return 'cfg.nodes.ago_hours';
    case 'days':
      return 'cfg.nodes.ago_days';
    default:
      return 'cfg.nodes.ago_now';
  }
}

export function findRuntimeMember(
  group: RuntimeGroup,
  node: SpeedCatalogNode
): RuntimeMember | undefined {
  return group.members.find(
    (member) => member.kind === 'node' && (member.ref === node.ref || member.member === node.ref)
  );
}

const QUEUE_REASON_STATUSES = new Set(['skipped', 'failed', 'cancelled', 'interrupted']);

export function resolveNodeReasonCode(row: RankRow, queueRow: SpeedQueueRow | undefined): string {
  if (queueRow?.reason && QUEUE_REASON_STATUSES.has(queueRow.status)) {
    return queueRow.reason;
  }
  const result = row.result;
  if (result?.reason) return result.reason;
  if (result && result.status !== 'ok' && result.status !== 'running') {
    return result.status;
  }
  if (!row.node.availability.available) {
    return row.node.availability.reason || 'adapter_unverified';
  }
  return '';
}
