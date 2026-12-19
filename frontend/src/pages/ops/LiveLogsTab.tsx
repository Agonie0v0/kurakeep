import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  ArrowDown,
  Download,
  Pause,
  Play,
  RefreshCw,
  X,
} from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Panel, SearchInput, Segmented } from '../../components/ui';
import { api } from '../../lib/api';
import { formatShortTime, formatTimestamp } from '../../lib/format';
import type { LogEntry } from '../../types/api';

const LEVEL_OPTIONS = [
  { value: 'all', label: '全部' },
  { value: 'ERROR', label: 'ERROR' },
  { value: 'WARN', label: 'WARN' },
  { value: 'INFO', label: 'INFO' },
  { value: 'DEBUG', label: 'DEBUG' },
] as const;

const normLvl = (raw: string) => {
  const u = (raw || 'INFO').toUpperCase();
  return u === 'WARNING' ? 'WARN' : u;
};

const lvlClass = (lvl: string) =>
  lvl === 'ERROR'
    ? 'b-danger'
    : lvl === 'WARN'
      ? 'b-warn'
      : lvl === 'INFO'
        ? 'b-accent'
        : '';

function logTimestampMs(ts: number | string | undefined): number {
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

function mergeAndSortLogs(history: LogEntry[], liveList: LogEntry[]): LogEntry[] {
  const byKey = new Map<string, { entry: LogEntry; tsMs: number; idGroup: 0 | 1; order: number }>();
  let order = 0;
  for (const item of [...history, ...liveList]) {
    const key =
      item.id > 0 ? `id:${item.id}` : `${item.ts}-${item.module}-${item.message}`;
    byKey.set(key, {
      entry: item,
      tsMs: logTimestampMs(item.ts),
      idGroup: item.id > 0 ? 0 : 1,
      order: order++,
    });
  }
  return Array.from(byKey.values())
    .sort((a, b) => {
      if (a.tsMs !== b.tsMs) return a.tsMs - b.tsMs;
      if (a.idGroup !== b.idGroup) return a.idGroup - b.idGroup;
      if (a.idGroup === 0 && a.entry.id !== b.entry.id) {
        return a.entry.id - b.entry.id;
      }
      return a.order - b.order;
    })
    .slice(-800)
    .map((item) => item.entry);
}

export interface LiveLogsTabProps {
  liveLogs: LogEntry[];
  runFilter: number | null;
  onClearRunFilter: () => void;
}

export function LiveLogsTab({
  liveLogs,
  runFilter,
  onClearRunFilter,
}: LiveLogsTabProps) {
  const toast = useToast();
  const [historyLogs, setHistoryLogs] = useState<LogEntry[]>([]);
  const [logsLoading, setLogsLoading] = useState(true);
  const [logsError, setLogsError] = useState('');
  const [live, setLive] = useState(true);
  const [pausedSnapshot, setPausedSnapshot] = useState<LogEntry[] | null>(null);
  const [follow, setFollow] = useState(true);
  const [levelFilter, setLevelFilter] = useState<string>('all');
  const [moduleFilter, setModuleFilter] = useState('all');
  const [query, setQuery] = useState('');
  const [debouncedQuery, setDebouncedQuery] = useState('');
  const listRef = useRef<HTMLOListElement>(null);
  const reqSeqRef = useRef(0);
  const liveRef = useRef(live);
  liveRef.current = live;
  const liveLogsRef = useRef(liveLogs);
  liveLogsRef.current = liveLogs;

  useEffect(() => {
    const trimmed = query.trim();
    if (trimmed === debouncedQuery) return;
    const timer = window.setTimeout(() => {
      setDebouncedQuery(trimmed);
    }, 250);
    return () => window.clearTimeout(timer);
  }, [query, debouncedQuery]);

  const loadHistoryLogs = useCallback(
    async (opts?: { manual?: boolean }) => {
      const seq = ++reqSeqRef.current;
      setLogsLoading(true);
      setLogsError('');
      try {
        const res = await api.getLogs({
          limit: runFilter !== null ? 500 : 300,
          run_id: runFilter ?? undefined,
          level: levelFilter !== 'all' ? levelFilter : undefined,
          q: debouncedQuery || undefined,
        });
        if (seq !== reqSeqRef.current) return;
        const nextHistory = Array.isArray(res.items) ? res.items : [];
        setHistoryLogs(nextHistory);
        if (!liveRef.current) {
          setPausedSnapshot(mergeAndSortLogs(nextHistory, liveLogsRef.current));
          if (opts?.manual) {
            toast.info(
              '已刷新暂停快照',
              '实时日志仍处于暂停状态，点击「继续」恢复实时流',
            );
          }
        }
      } catch (err) {
        if (seq !== reqSeqRef.current) return;
        const msg = err instanceof Error ? err.message : String(err);
        setLogsError(`加载日志失败：${msg}`);
        toast.error('加载日志失败', msg);
      } finally {
        if (seq === reqSeqRef.current) {
          setLogsLoading(false);
        }
      }
    },
    [debouncedQuery, levelFilter, runFilter, toast],
  );

  useEffect(() => {
    void loadHistoryLogs();
  }, [loadHistoryLogs]);

  const mergedLogs = useMemo(
    () => mergeAndSortLogs(historyLogs, liveLogs),
    [historyLogs, liveLogs],
  );

  const displayedSource = live ? mergedLogs : (pausedSnapshot ?? mergedLogs);

  const modules = useMemo(() => {
    const set = new Set<string>();
    for (const entry of displayedSource) {
      if (entry.module?.trim()) set.add(entry.module.trim());
    }
    return Array.from(set).sort();
  }, [displayedSource]);

  const needle = query.trim().toLowerCase();
  const hasActiveFilter =
    levelFilter !== 'all' ||
    moduleFilter !== 'all' ||
    runFilter !== null ||
    needle !== '';

  const filteredLogs = useMemo(
    () =>
      displayedSource.filter((entry) => {
        const lvl = normLvl(entry.level);
        if (levelFilter !== 'all' && lvl !== levelFilter) return false;
        const mod = (entry.module || 'core').trim();
        if (moduleFilter !== 'all' && mod !== moduleFilter) return false;
        if (runFilter !== null && entry.run_id !== runFilter) return false;
        if (!needle) return true;
        return `${formatShortTime(entry.ts)} ${lvl} ${mod} ${entry.run_id || ''} ${entry.message}`
          .toLowerCase()
          .includes(needle);
      }),
    [displayedSource, levelFilter, moduleFilter, runFilter, needle],
  );

  const lastEntryId = filteredLogs.at(-1)?.id;
  useEffect(() => {
    if (follow && listRef.current) {
      listRef.current.scrollTop = listRef.current.scrollHeight;
    }
  }, [lastEntryId, filteredLogs.length, follow]);

  function exportLogs() {
    const text = filteredLogs
      .map(
        (e) =>
          `[${formatTimestamp(e.ts)}] [${normLvl(e.level)}] [${e.module || 'core'}]${e.run_id ? ` [#${e.run_id}]` : ''} ${e.message}`,
      )
      .join('\n');
    const url = URL.createObjectURL(new Blob([text], { type: 'text/plain;charset=utf-8' }));
    const link = document.createElement('a');
    link.href = url;
    link.download = `kurakeep-${new Date().toISOString().replace(/[:.]/g, '-')}.log`;
    link.click();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  }

  const levelSeg = (
    <Segmented
      ariaLabel="日志级别"
      value={levelFilter as (typeof LEVEL_OPTIONS)[number]['value']}
      options={LEVEL_OPTIONS}
      onChange={setLevelFilter}
    />
  );

  return (
    <div className="stack" data-testid="logs-page">
      <Panel
        title="实时日志流"
        badge={
          <span className="u-inline-flex u-items-center u-gap-1">
            <span className="badge tnum">
              {filteredLogs.length} / {displayedSource.length}
            </span>
            {!live ? <span className="badge b-warn">已暂停</span> : null}
          </span>
        }
        actions={levelSeg}
        flush
        className="logs-live-panel"
      >
        <div className="toolbar" data-testid="logs-toolbar">
          <div className="filters">
            <select
              aria-label="日志模块"
              className="input"
              value={moduleFilter}
              onChange={(e) => setModuleFilter(e.target.value)}
            >
              <option value="all">全部模块</option>
              {modules.map((mod) => (
                <option key={mod} value={mod}>
                  {mod}
                </option>
              ))}
            </select>
            <SearchInput
              aria-label="搜索日志"
              inputClassName="u-ctl-lg"
              placeholder="搜索模块、批次或内容…"
              value={query}
              onChange={setQuery}
            />
            {runFilter !== null ? (
              <button
                type="button"
                className="chip on"
                onClick={onClearRunFilter}
              >
                批次 #{runFilter} ×
              </button>
            ) : null}
            {hasActiveFilter ? (
              <button
                type="button"
                className="btn btn-sm btn-ghost"
                onClick={() => {
                  setLevelFilter('all');
                  setModuleFilter('all');
                  onClearRunFilter();
                  setQuery('');
                }}
              >
                <X size={13} aria-hidden="true" />
                清除筛选
              </button>
            ) : null}
          </div>
          <div className="filters">
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => {
                if (live) {
                  setPausedSnapshot(mergedLogs);
                  setLive(false);
                } else {
                  setPausedSnapshot(null);
                  setLive(true);
                }
              }}
            >
              {live ? <Pause size={13} aria-hidden="true" /> : <Play size={13} aria-hidden="true" />}
              {live ? '暂停' : '继续'}
            </button>
            <button
              type="button"
              className={`chip${follow ? ' on' : ''}`}
              aria-pressed={follow}
              onClick={() => setFollow((v) => !v)}
            >
              跟随
            </button>
            <button
              type="button"
              className="btn btn-sm"
              disabled={!filteredLogs.length}
              onClick={exportLogs}
            >
              <Download size={13} aria-hidden="true" />
              导出
            </button>
            <button
              type="button"
              className="btn btn-sm btn-ghost btn-icon"
              aria-label={live ? '刷新日志' : '刷新暂停快照'}
              title={live ? '刷新日志' : '刷新当前快照（保持暂停状态）'}
              disabled={logsLoading}
              onClick={() => void loadHistoryLogs({ manual: true })}
            >
              <RefreshCw size={13} className={logsLoading ? 'kk-spin' : undefined} aria-hidden="true" />
            </button>
          </div>
        </div>

        {logsError ? (
          <div className="t-meta u-px-5 u-mb-3 u-danger" role="alert">
            {logsError}
          </div>
        ) : null}

        <div className="logs-terminal-head" aria-hidden="true">
          <span>时间</span>
          <span>级别</span>
          <span>模块</span>
          <span>批次</span>
          <span>日志内容</span>
        </div>

        <ol
          ref={listRef}
          className="logs-terminal-list"
          role="log"
          data-testid="logs-list"
          aria-label="运行日志列表"
          aria-live="off"
          onScroll={() => {
            const el = listRef.current;
            if (el && follow && el.scrollHeight - el.scrollTop - el.clientHeight > 48) {
              setFollow(false);
            }
          }}
        >
          {filteredLogs.map((entry, idx) => {
            const lvl = normLvl(entry.level);
            const mod = (entry.module || 'core').trim();
            return (
              <li
                key={`${entry.id}-${idx}`}
                className="logs-terminal-row"
                data-level={lvl.toLowerCase()}
              >
                <time
                  className="mono t-meta tnum"
                  dateTime={String(entry.ts)}
                  title={formatTimestamp(entry.ts)}
                >
                  {formatShortTime(entry.ts)}
                </time>
                <span>
                  <span className={`badge ${lvlClass(lvl)}`}>{lvl}</span>
                </span>
                <span className="mono t-meta trunc" title={mod}>
                  {mod}
                </span>
                <span className="mono t-meta tnum">
                  {entry.run_id ? `#${entry.run_id}` : '—'}
                </span>
                <span className="logs-terminal-msg">{entry.message}</span>
              </li>
            );
          })}
          {!filteredLogs.length ? (
            <li className="logs-terminal-empty">
              {logsLoading ? '正在读取日志…' : '暂无匹配日志'}
            </li>
          ) : null}
        </ol>

        {!follow ? (
          <div className="logs-terminal-foot">
            <span className="t-meta">已停止自动滚动</span>
            <button
              type="button"
              className="btn btn-sm btn-ghost"
              onClick={() => setFollow(true)}
            >
              <ArrowDown size={13} aria-hidden="true" />
              跳到最新
            </button>
          </div>
        ) : null}
      </Panel>
    </div>
  );
}
