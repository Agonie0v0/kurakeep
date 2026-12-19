import type { BadgeVariant } from '../components/ui';
import type { LogEntry } from '../types/api';

export function normalizeLogLevel(raw: string): string {
  const upper = (raw || 'INFO').trim().toUpperCase();
  return upper === 'WARNING' ? 'WARN' : upper;
}

export function logLevelBadgeVariant(level: string): BadgeVariant {
  switch (normalizeLogLevel(level)) {
    case 'ERROR':
      return 'danger';
    case 'WARN':
      return 'warn';
    case 'INFO':
      return 'brand';
    default:
      return 'neutral';
  }
}

export function logTimestampMs(ts: number | string | undefined): number {
  if (typeof ts === 'number') {
    if (!Number.isFinite(ts) || ts <= 0) return 0;
    return ts < 1e12 ? ts * 1000 : ts;
  }
  if (typeof ts === 'string') {
    const trimmed = ts.trim();
    if (!trimmed) return 0;
    const asNum = Number(trimmed);
    if (Number.isFinite(asNum) && asNum > 0) {
      return asNum < 1e12 ? asNum * 1000 : asNum;
    }
    const parsed = Date.parse(trimmed);
    return Number.isFinite(parsed) ? parsed : 0;
  }
  return 0;
}

export function mergeAndSortLogs(
  history: LogEntry[],
  liveList: LogEntry[],
  cap = 3000,
): LogEntry[] {
  const byKey = new Map<
    string,
    { entry: LogEntry; tsMs: number; idGroup: 0 | 1; order: number }
  >();
  let order = 0;
  for (const item of [...history, ...liveList]) {
    const key =
      item.id > 0
        ? `id:${item.id}`
        : `${item.ts}-${item.module}-${item.run_id}-${item.message}`;
    byKey.set(key, {
      entry: item,
      tsMs: logTimestampMs(item.ts),
      idGroup: item.id > 0 ? 0 : 1,
      order: order++,
    });
  }
  const sorted = Array.from(byKey.values()).sort((a, b) => {
    if (a.tsMs !== b.tsMs) return a.tsMs - b.tsMs;
    if (a.idGroup !== b.idGroup) return a.idGroup - b.idGroup;
    if (a.idGroup === 0 && a.entry.id !== b.entry.id) {
      return a.entry.id - b.entry.id;
    }
    return a.order - b.order;
  });
  const sliced = cap > 0 && sorted.length > cap ? sorted.slice(-cap) : sorted;
  return sliced.map((item) => item.entry);
}
