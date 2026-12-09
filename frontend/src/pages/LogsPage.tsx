import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  ArrowDown,
  Download,
  Pause,
  Play,
  RefreshCw,
  Search,
  Square,
  Stethoscope,
  TestTube2,
  X,
} from 'lucide-react';
import { useToast } from '../components/Toast';
import { PageHeader, Panel, Segmented, Skeleton } from '../components/ui';
import { api } from '../lib/api';
import {
  formatDuration,
  formatShortTime,
  formatTimestamp,
  phaseLabel,
} from '../lib/format';
import type {
  DiagnosticsResult,
  LogEntry,
  RunRecord,
  SystemStatus,
} from '../types/api';

export type LogsTab = 'live' | 'runs';

export interface LogsPageProps {
  liveLogs: LogEntry[];
  status: SystemStatus | null;
  sseConnected: boolean;
  onCancelRun: () => Promise<void>;
  onTriggerRun?: (dryRun: boolean) => Promise<void>;
  initialTab?: LogsTab;
}

const LEVEL_OPTIONS = [
  { value: 'all', label: '全部' },
  { value: 'ERROR', label: 'ERROR' },
  { value: 'WARN', label: 'WARN' },
  { value: 'INFO', label: 'INFO' },
  { value: 'DEBUG', label: 'DEBUG' },
] as const;

const RUN_STATUS_META: Record<string, [string, string]> = {
  completed: ['已完成', 'b-ok'],
  success: ['已完成', 'b-ok'],
  running: ['运行中', 'b-accent'],
  cancelled: ['已中止', 'b-warn'],
  failed: ['异常终止', 'b-danger'],
  error: ['异常终止', 'b-danger'],
};

const LOG_COLS = '5rem 4rem 5.5rem 3.25rem max-content';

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

interface Probe {
  key: string;
  label: string;
  badge: string;
  tone: string;
  meta: string;
}

const ms = (n: number | undefined) => (n && n > 0 ? `${n} ms` : '');
const join = (...parts: Array<string | undefined>) =>
  parts.filter(Boolean).join(' · ');

function buildProbes(d: DiagnosticsResult): Probe[] {
  const aiBadge = !d.ai.enabled
    ? { badge: '未启用', tone: '' }
    : d.ai.configured
      ? { badge: '就绪', tone: 'b-ok' }
      : { badge: '未配置', tone: 'b-warn' };
  return [
    {
      key: 'storage',
      label: `存储后端${d.storage.backend ? ` ${d.storage.backend.toUpperCase()}` : ''}`,
      badge: d.storage.ok ? '在线' : '异常',
      tone: d.storage.ok ? 'b-ok' : 'b-danger',
      meta: join(ms(d.storage.latency_ms), d.storage.message),
    },
    {
      key: 'mt-internal',
      label: 'MetaTube 内网',
      badge: d.metatube_service.ok ? '在线' : '异常',
      tone: d.metatube_service.ok ? 'b-ok' : 'b-danger',
      meta: join(
        d.metatube_service.ok ? `${d.metatube_service.providers_count} 个影片源` : '',
        ms(d.metatube_service.latency_ms),
        d.metatube_service.message,
      ),
    },
    {
      key: 'mt-external',
      label: 'MetaTube 外网',
      badge: d.metatube_scrape.ok ? '在线' : '异常',
      tone: d.metatube_scrape.ok ? 'b-ok' : 'b-danger',
      meta: join(
        d.metatube_scrape.provider,
        ms(d.metatube_scrape.latency_ms),
        d.metatube_scrape.message,
      ),
    },
    {
      key: 'ffmpeg',
      label: 'FFmpeg',
      badge: d.ffmpeg.ok ? '就绪' : '不可用',
      tone: d.ffmpeg.ok ? 'b-ok' : 'b-danger',
      meta: d.ffmpeg.message,
    },
    {
      key: 'ai',
      label: 'AI 助手',
      ...aiBadge,
      meta: join(d.ai.model, d.ai.message),
    },
  ];
}

const PROBE_LABELS = [
  '存储后端',
  'MetaTube 内网',
  'MetaTube 外网',
  'FFmpeg',
  'AI 助手',
];

export function LogsPage({
  liveLogs,
  status,
  sseConnected,
  onCancelRun,
  onTriggerRun,
  initialTab = 'live',
}: LogsPageProps) {
  const toast = useToast();
  const [diag, setDiag] = useState<DiagnosticsResult | null>(null);
  const [diagLoading, setDiagLoading] = useState(false);
  const [diagFailed, setDiagFailed] = useState(false);
  const [runBusy, setRunBusy] = useState<'dry' | 'cancel' | null>(null);
  const [historyLogs, setHistoryLogs] = useState<LogEntry[]>([]);
  const [logsLoading, setLogsLoading] = useState(true);
  const [logsError, setLogsError] = useState('');
  const [live, setLive] = useState(true);
  const [pausedSnapshot, setPausedSnapshot] = useState<LogEntry[] | null>(null);
  const [follow, setFollow] = useState(true);
  const [levelFilter, setLevelFilter] = useState<string>('all');
  const [moduleFilter, setModuleFilter] = useState('all');
  const [query, setQuery] = useState('');
  const [runFilter, setRunFilter] = useState<number | null>(null);
  const [runs, setRuns] = useState<RunRecord[]>([]);
  const [runsLoading, setRunsLoading] = useState(true);
  const listRef = useRef<HTMLOListElement>(null);
  const runsPanelRef = useRef<HTMLDivElement>(null);
  const diagAutoRan = useRef(false);

  const runDiagnostics = useCallback(async () => {
    setDiagLoading(true);
    setDiagFailed(false);
    try {
      setDiag(await api.runDiagnostics());
    } catch (err) {
      setDiagFailed(true);
      toast.error('体检失败', err instanceof Error ? err.message : undefined);
    } finally {
      setDiagLoading(false);
    }
  }, [toast]);

  useEffect(() => {
    if (diagAutoRan.current) return;
    diagAutoRan.current = true;
    void runDiagnostics();
  }, [runDiagnostics]);

  const loadHistoryLogs = useCallback(async () => {
    setLogsLoading(true);
    setLogsError('');
    try {
      const res = await api.getLogs({ limit: 300 });
      setHistoryLogs(Array.isArray(res.items) ? res.items : []);
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setLogsError(`加载日志失败：${msg}`);
      toast.error('加载日志失败', msg);
    } finally {
      setLogsLoading(false);
    }
  }, [toast]);

  const loadRuns = useCallback(async () => {
    setRunsLoading(true);
    try {
      const res = await api.getRuns(30);
      setRuns(Array.isArray(res.items) ? res.items : []);
    } catch (err) {
      toast.error('加载批次失败', err instanceof Error ? err.message : undefined);
    } finally {
      setRunsLoading(false);
    }
  }, [toast]);

  useEffect(() => {
    void Promise.all([loadHistoryLogs(), loadRuns()]);
  }, [loadHistoryLogs, loadRuns]);

  useEffect(() => {
    if (status && !status.running && status.last_run_at) void loadRuns();
  }, [status?.running, status?.last_run_at, loadRuns]);

  // LogsTab = 'runs'：聚焦批次面板
  useEffect(() => {
    if (initialTab === 'runs') {
      runsPanelRef.current?.scrollIntoView({ block: 'start', behavior: 'smooth' });
    }
  }, [initialTab]);

  const mergedLogs = useMemo(() => {
    const byKey = new Map<string, LogEntry>();
    for (const item of [...historyLogs, ...liveLogs]) {
      byKey.set(
        item.id > 0 ? `id:${item.id}` : `${item.ts}-${item.module}-${item.message}`,
        item,
      );
    }
    return Array.from(byKey.values())
      .sort((a, b) => (a.id > 0 && b.id > 0 ? a.id - b.id : 0))
      .slice(-800);
  }, [historyLogs, liveLogs]);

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

  const handleDryRun = async () => {
    setRunBusy('dry');
    try {
      if (onTriggerRun) await onTriggerRun(true);
      else {
        const res = await api.triggerRun(true);
        toast.success(`已启动干跑 #${res.run_id}`);
      }
    } catch (err) {
      toast.error('触发运行失败', err instanceof Error ? err.message : undefined);
    } finally {
      setRunBusy(null);
    }
  };

  const isRunning = Boolean(status?.running);
  const progressPct =
    status && status.total > 0
      ? Math.min(100, Math.round((status.processed / status.total) * 100))
      : 0;

  const probes = diag ? buildProbes(diag) : null;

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
      <PageHeader
        title="日志与体检"
        meta={
          <span style={{ display: 'inline-flex', alignItems: 'center', gap: '0.375rem' }}>
            <span
              className={`dot ${sseConnected ? 'ok live' : 'warn'}`}
              aria-hidden="true"
            />
            {sseConnected ? '实时连接' : '重连中…'}
            {diag?.checked_at ? ` · 上次体检 ${formatShortTime(diag.checked_at)}` : ''}
          </span>
        }
        actions={
          <button
            type="button"
            className="btn btn-primary"
            disabled={diagLoading}
            onClick={() => void runDiagnostics()}
            data-testid="run-diagnostics"
          >
            {diagLoading ? (
              <RefreshCw size={14} className="kk-spin" aria-hidden="true" />
            ) : (
              <Stethoscope size={14} aria-hidden="true" />
            )}
            {diagLoading ? '体检中…' : '立即体检'}
          </button>
        }
      />

      <section className="panel health" data-testid="health-panel" aria-busy={diagLoading}>
        {probes
          ? probes.map((p) => (
              <div key={p.key}>
                <div style={{ display: 'flex', justifyContent: 'space-between', gap: '0.5rem' }}>
                  <span className="t-item">{p.label}</span>
                  <span className={`badge ${p.tone}`}>{p.badge}</span>
                </div>
                <span className="t-meta mono" style={{ overflowWrap: 'anywhere' }}>
                  {p.meta || '—'}
                </span>
              </div>
            ))
          : PROBE_LABELS.map((label) => (
              <div key={label}>
                <div style={{ display: 'flex', justifyContent: 'space-between', gap: '0.5rem' }}>
                  <span className="t-item">{label}</span>
                  <span className={`badge ${diagFailed ? 'b-danger' : ''}`}>
                    {diagFailed ? '失败' : '检测中'}
                  </span>
                </div>
                {diagFailed ? (
                  <span className="t-meta">体检请求失败，请重试</span>
                ) : (
                  <Skeleton style={{ height: '0.875rem', width: '70%' }} />
                )}
              </div>
            ))}
      </section>

      <div className="split">
        <Panel
          title="实时日志"
          badge={<span className="badge tnum">{filteredLogs.length} / {displayedSource.length}</span>}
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
                  <option key={mod} value={mod}>{mod}</option>
                ))}
              </select>
              <label style={{ position: 'relative', display: 'inline-flex', alignItems: 'center' }}>
                <Search
                  size={14}
                  aria-hidden="true"
                  style={{ position: 'absolute', left: '0.625rem', color: 'var(--muted)' }}
                />
                <input
                  aria-label="搜索日志"
                  className="input"
                  style={{ paddingLeft: '2rem', width: '14rem' }}
                  placeholder="搜索模块、批次或内容…"
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                />
              </label>
              {hasActiveFilter ? (
                <button
                  type="button"
                  className="btn btn-sm btn-ghost"
                  onClick={() => {
                    setLevelFilter('all');
                    setModuleFilter('all');
                    setRunFilter(null);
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
                aria-label="刷新日志"
                disabled={logsLoading}
                onClick={() => void loadHistoryLogs()}
              >
                <RefreshCw size={13} className={logsLoading ? 'kk-spin' : undefined} aria-hidden="true" />
              </button>
            </div>
          </div>

          {logsError ? (
            <div className="t-meta" role="alert" style={{ padding: '0 1.25rem 0.75rem', color: 'var(--danger)' }}>
              {logsError}
            </div>
          ) : null}

          <ol
            ref={listRef}
            className="list"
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
            style={{
              listStyle: 'none',
              margin: 0,
              padding: 0,
              maxHeight: '34rem',
              minHeight: '12rem',
              overflow: 'auto',
              borderTop: '1px solid var(--line-soft)',
            }}
          >
            {filteredLogs.map((entry, idx) => {
              const lvl = normLvl(entry.level);
              const mod = (entry.module || 'core').trim();
              return (
                <li
                  key={`${entry.id}-${idx}`}
                  className="log-row"
                  data-level={lvl.toLowerCase()}
                  style={{
                    gridTemplateColumns: LOG_COLS,
                    width: 'max-content',
                    minWidth: '100%',
                  }}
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
                  <span className="mono t-meta trunc" title={mod}>{mod}</span>
                  <span className="mono t-meta">{entry.run_id ? `#${entry.run_id}` : '—'}</span>
                  <span className="mono" style={{ fontSize: '0.8125rem', whiteSpace: 'pre' }}>
                    {entry.message}
                  </span>
                </li>
              );
            })}
            {!filteredLogs.length ? (
              <li
                className="t-meta"
                style={{ padding: '2.25rem 1rem', textAlign: 'center', border: 0 }}
              >
                {logsLoading ? '正在读取日志…' : '暂无匹配日志'}
              </li>
            ) : null}
          </ol>

          {!follow ? (
            <div style={{ padding: '0.5rem 1.25rem', borderTop: '1px solid var(--line-soft)' }}>
              <button type="button" className="btn btn-sm btn-ghost" onClick={() => setFollow(true)}>
                <ArrowDown size={13} aria-hidden="true" />
                跳到最新
              </button>
            </div>
          ) : null}
        </Panel>

        <div ref={runsPanelRef} data-testid="logs-runs-panel" style={{ minWidth: 0 }}>
          <Panel
            title="执行批次"
            flush
            actions={
              <>
                {runFilter !== null ? (
                  <button
                    type="button"
                    className="btn btn-sm btn-ghost"
                    onClick={() => setRunFilter(null)}
                  >
                    清除筛选
                  </button>
                ) : (
                  <span className="t-meta">{runs.length} 次</span>
                )}
                {isRunning ? (
                  <button
                    type="button"
                    className="btn btn-sm btn-danger"
                    disabled={runBusy !== null}
                    onClick={() => {
                      setRunBusy('cancel');
                      void onCancelRun().finally(() => setRunBusy(null));
                    }}
                  >
                    <Square size={12} aria-hidden="true" />
                    中止
                  </button>
                ) : (
                  <button
                    type="button"
                    className="btn btn-sm"
                    disabled={runBusy !== null}
                    onClick={() => void handleDryRun()}
                  >
                    <TestTube2 size={13} aria-hidden="true" />
                    干跑预览
                  </button>
                )}
              </>
            }
          >
            {isRunning && status ? (
              <div
                style={{
                  padding: '0.875rem 1.25rem',
                  display: 'grid',
                  gap: '0.5rem',
                  borderBottom: '1px solid var(--line-soft)',
                }}
              >
                <div className="opt-row">
                  <span className="t-item">
                    运行中 #{status.current_run_id} · {phaseLabel(status.phase)}
                  </span>
                  <span className="t-meta mono tnum">
                    {status.processed}/{status.total} ({progressPct}%)
                  </span>
                </div>
                <div className="progress">
                  <i style={{ width: `${progressPct}%` }} />
                </div>
              </div>
            ) : null}

            {runsLoading && runs.length === 0 ? (
              <div style={{ padding: '1.25rem', display: 'grid', gap: '0.5rem' }}>
                <Skeleton style={{ height: '3rem' }} />
                <Skeleton style={{ height: '3rem' }} />
                <Skeleton style={{ height: '3rem' }} />
              </div>
            ) : runs.length === 0 ? (
              <div
                className="t-meta"
                style={{ textAlign: 'center', padding: '2rem 1.25rem' }}
              >
                暂无批次。点击右上角「干跑预览」即可开始首轮测试。
              </div>
            ) : (
              <div className="list" data-testid="runs-list">
                {runs.map((run) => {
                  const [stText, stTone] =
                    RUN_STATUS_META[(run.status || '').toLowerCase()] ?? [
                      run.status || '未知',
                      'b-warn',
                    ];
                  const isDry = run.mode === 'dry_run';
                  const sel = runFilter === run.id;
                  return (
                    <button
                      key={run.id}
                      type="button"
                      className={`row${sel ? ' sel' : ''}`}
                      aria-pressed={sel}
                      title={sel ? '再次点击取消筛选' : '点击筛选该批次日志'}
                      onClick={() => setRunFilter(sel ? null : run.id)}
                    >
                      <div className="row-main">
                        <div className="row-title">
                          <span className="badge mono">#{run.id}</span>
                          <span className={`badge ${stTone}`}>{stText}</span>
                          <span className="t-meta">
                            {isDry ? '干跑' : '正式'} · {run.trigger || 'manual'}
                          </span>
                        </div>
                        <div className="t-meta mono tnum">
                          日区 {run.jav_count} · 国产 {run.cn_count} · 清理 {run.deleted_count} ·{' '}
                          {formatDuration(run.started_at, run.finished_at)}
                        </div>
                        {run.error_msg ? (
                          <div className="t-meta" style={{ color: 'var(--danger)' }}>
                            {run.error_msg}
                          </div>
                        ) : null}
                      </div>
                    </button>
                  );
                })}
              </div>
            )}
          </Panel>
        </div>
      </div>
    </div>
  );
}
