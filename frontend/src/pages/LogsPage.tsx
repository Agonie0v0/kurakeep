import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  Activity,
  ArrowDown,
  Download,
  History as HistoryIcon,
  Pause,
  Play,
  RefreshCw,
  ScrollText,
  Search,
  Square,
} from 'lucide-react';
import { useToast } from '../components/Toast';
import { WorkspaceTabs } from '../components/WorkspaceTabs';
import {
  Badge,
  Button,
  EmptyState,
  SectionCard,
  Skeleton,
} from '../components/ui';
import { api } from '../lib/api';
import {
  formatDuration,
  formatShortTime,
  formatTimestamp,
  phaseLabel,
} from '../lib/format';
import type { LogEntry, RunRecord, SystemStatus } from '../types/api';

export type LogsTab = 'live' | 'runs';

export interface LogsPageProps {
  liveLogs: LogEntry[];
  status: SystemStatus | null;
  sseConnected: boolean;
  onCancelRun: () => Promise<void>;
  initialTab?: LogsTab;
}

const LOG_TABS = [
  ['live', '实时日志', ScrollText],
  ['runs', '任务批次', HistoryIcon],
] as const;

function normalizeLevel(raw: string): string {
  const upper = (raw || 'INFO').toUpperCase();
  if (upper === 'WARNING') return 'WARN';
  return upper;
}

function levelBadgeVariant(
  lvl: string,
): 'danger' | 'warn' | 'brand' | 'neutral' {
  if (lvl === 'ERROR') return 'danger';
  if (lvl === 'WARN') return 'warn';
  if (lvl === 'INFO') return 'brand';
  return 'neutral';
}

function runStatusText(status: string): string {
  switch ((status || '').toLowerCase()) {
    case 'completed':
    case 'success':
      return '已完成';
    case 'running':
      return '运行中';
    case 'cancelled':
      return '已中止';
    case 'failed':
    case 'error':
      return '异常终止';
    default:
      return status || '未知';
  }
}

export function LogsPage({
  liveLogs,
  status,
  sseConnected,
  onCancelRun,
  initialTab = 'live',
}: LogsPageProps) {
  const toast = useToast();
  const [activeTab, setActiveTab] = useState<LogsTab>(initialTab);

  useEffect(() => {
    setActiveTab(initialTab);
  }, [initialTab]);

  // Live logs state
  const [historyLogs, setHistoryLogs] = useState<LogEntry[]>([]);
  const [logsLoading, setLogsLoading] = useState(true);
  const [logsError, setLogsError] = useState('');
  const [live, setLive] = useState(true);
  const [pausedSnapshot, setPausedSnapshot] = useState<LogEntry[] | null>(null);
  const [follow, setFollow] = useState(true);
  const [levelFilter, setLevelFilter] = useState('all');
  const [moduleFilter, setModuleFilter] = useState('all');
  const [query, setQuery] = useState('');
  const listRef = useRef<HTMLOListElement>(null);

  // Runs state
  const [runs, setRuns] = useState<RunRecord[]>([]);
  const [runsLoading, setRunsLoading] = useState(true);
  const [cancellingRun, setCancellingRun] = useState(false);

  const loadHistoryLogs = useCallback(async () => {
    setLogsLoading(true);
    setLogsError('');
    try {
      const res = await api.getLogs({ limit: 300 });
      setHistoryLogs(Array.isArray(res.items) ? res.items : []);
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setLogsError(`加载历史日志失败：${msg}`);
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
      toast.error(
        '加载任务批次失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setRunsLoading(false);
    }
  }, [toast]);

  useEffect(() => {
    void loadHistoryLogs();
    void loadRuns();
  }, [loadHistoryLogs, loadRuns]);

  // Refresh runs table when an active run finishes
  useEffect(() => {
    if (status && !status.running && status.last_run_at) {
      void loadRuns();
    }
  }, [status?.running, status?.last_run_at, loadRuns]);

  const mergedLogs = useMemo(() => {
    const byKey = new Map<string, LogEntry>();
    for (const item of historyLogs) {
      const key =
        item.id > 0
          ? `id:${item.id}`
          : `${item.ts}-${item.module}-${item.message}`;
      byKey.set(key, item);
    }
    for (const item of liveLogs) {
      const key =
        item.id > 0
          ? `id:${item.id}`
          : `${item.ts}-${item.module}-${item.message}`;
      byKey.set(key, item);
    }
    return Array.from(byKey.values())
      .sort((a, b) => {
        if (a.id > 0 && b.id > 0) return a.id - b.id;
        return 0;
      })
      .slice(-800);
  }, [historyLogs, liveLogs]);

  const displayedSource = live ? mergedLogs : (pausedSnapshot ?? mergedLogs);

  const toggleLive = () => {
    if (live) {
      setPausedSnapshot(mergedLogs);
      setLive(false);
    } else {
      setPausedSnapshot(null);
      setLive(true);
    }
  };

  const modules = useMemo(() => {
    const set = new Set<string>();
    for (const entry of displayedSource) {
      const mod = (entry.module || 'core').trim();
      if (mod) set.add(mod);
    }
    return Array.from(set).sort();
  }, [displayedSource]);

  const needle = query.trim().toLowerCase();
  const filteredLogs = useMemo(
    () =>
      displayedSource.filter((entry) => {
        const lvl = normalizeLevel(entry.level);
        if (levelFilter === 'problems') {
          if (lvl !== 'ERROR' && lvl !== 'WARN') return false;
        } else if (levelFilter !== 'all' && lvl !== levelFilter) {
          return false;
        }
        const mod = (entry.module || 'core').trim();
        if (moduleFilter !== 'all' && mod !== moduleFilter) return false;
        if (!needle) return true;
        return `${formatShortTime(entry.ts)} ${lvl} ${mod} ${entry.run_id || ''} ${entry.message}`
          .toLowerCase()
          .includes(needle);
      }),
    [displayedSource, levelFilter, moduleFilter, needle],
  );

  const lastEntryId = filteredLogs.at(-1)?.id;
  useEffect(() => {
    if (activeTab === 'live' && follow && listRef.current) {
      listRef.current.scrollTop = listRef.current.scrollHeight;
    }
  }, [activeTab, lastEntryId, filteredLogs.length, follow]);

  function exportLogs() {
    const text = filteredLogs
      .map(
        (entry) =>
          `[${formatTimestamp(entry.ts)}] [${normalizeLevel(entry.level)}] [${entry.module || 'core'}]${entry.run_id ? ` [#${entry.run_id}]` : ''} ${entry.message}`,
      )
      .join('\n');
    const url = URL.createObjectURL(
      new Blob([text], { type: 'text/plain;charset=utf-8' }),
    );
    const link = document.createElement('a');
    link.href = url;
    link.download = `kurakeep-${new Date().toISOString().replace(/[:.]/g, '-')}.log`;
    link.click();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  }

  const handleCancel = async () => {
    setCancellingRun(true);
    try {
      await onCancelRun();
    } finally {
      setCancellingRun(false);
    }
  };

  const progressPct =
    status && status.total > 0
      ? Math.min(100, Math.round((status.processed / status.total) * 100))
      : 0;
  const opsPct =
    status && status.max_ops > 0
      ? Math.min(100, Math.round((status.ops_used / status.max_ops) * 100))
      : 0;

  return (
    <div className="view kk-stack">
      <div className="kk-page-head" style={{ marginBottom: 0 }}>
        <div>
          <h1 className="kk-page-title">运行日志与任务批次</h1>
          <p className="kk-page-sub">
            通过 SSE 实时追踪整理引擎日志流、筛选排障，并审计历史执行批次统计
          </p>
        </div>

        <WorkspaceTabs
          id="logs"
          label="运行日志视图"
          tabs={LOG_TABS}
          active={activeTab}
          change={(tab) => setActiveTab(tab)}
        />
      </div>

      {activeTab === 'live' ? (
        <section
          className="runtime-logs"
          role="tabpanel"
          id="logs-panel-live"
          aria-labelledby="logs-tab-live"
        >
          <div className="log-controls">
            <div className="log-connection" role="status">
              <span
                className={`log-dot ${
                  !sseConnected ? 'failed' : !live ? 'paused' : ''
                }`}
                aria-hidden="true"
              />
              <span>
                {!sseConnected
                  ? 'SSE 断线重连中'
                  : !live
                    ? '更新已暂停'
                    : '实时更新中'}
              </span>
              <span className="muted tabular-nums">
                {displayedSource.length} 条记录
              </span>
            </div>

            <div
              className="log-actions"
              style={{
                display: 'flex',
                alignItems: 'center',
                gap: 8,
                flexWrap: 'wrap',
              }}
            >
              <Button size="sm" variant="secondary" onClick={toggleLive}>
                {live ? (
                  <Pause size={14} aria-hidden="true" />
                ) : (
                  <Play size={14} aria-hidden="true" />
                )}
                {live ? '暂停更新' : '继续更新'}
              </Button>
              <Button
                size="sm"
                variant="secondary"
                disabled={!filteredLogs.length}
                onClick={exportLogs}
              >
                <Download size={14} aria-hidden="true" />
                导出当前日志
              </Button>
              <Button
                size="sm"
                variant="secondary"
                loading={logsLoading}
                onClick={() => void loadHistoryLogs()}
              >
                <RefreshCw
                  size={14}
                  className={logsLoading ? 'kk-spin' : undefined}
                  aria-hidden="true"
                />
                重载历史
              </Button>
            </div>
          </div>

          <div className="log-filters">
            <label className="log-search">
              <Search size={14} className="muted" aria-hidden="true" />
              <input
                aria-label="搜索日志"
                placeholder="搜索模块、批次编号或日志内容…"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
              />
            </label>

            <select
              aria-label="日志级别"
              value={levelFilter}
              onChange={(e) => setLevelFilter(e.target.value)}
            >
              <option value="all">全部级别</option>
              <option value="problems">错误与警告</option>
              <option value="ERROR">ERROR</option>
              <option value="WARN">WARN</option>
              <option value="INFO">INFO</option>
              <option value="DEBUG">DEBUG</option>
            </select>

            <select
              aria-label="日志模块"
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

            <label className="kk-check-label">
              <input
                type="checkbox"
                checked={follow}
                onChange={(e) => setFollow(e.target.checked)}
              />
              自动跟随底部
            </label>
          </div>

          {logsError ? (
            <div
              className="update-alert"
              role="alert"
              style={{ marginBottom: 12 }}
            >
              {logsError}
            </div>
          ) : null}

          <div className="log-heading" aria-hidden="true">
            <span>时间</span>
            <span>级别</span>
            <span>模块</span>
            <span>批次</span>
            <span>日志内容</span>
          </div>

          <ol
            ref={listRef}
            className="log-list"
            role="log"
            aria-label="运行日志列表"
            aria-live="off"
            onScroll={() => {
              const el = listRef.current;
              if (
                el &&
                follow &&
                el.scrollHeight - el.scrollTop - el.clientHeight > 48
              ) {
                setFollow(false);
              }
            }}
          >
            {filteredLogs.map((entry, idx) => {
              const lvl = normalizeLevel(entry.level);
              const mod = (entry.module || 'core').trim();
              return (
                <li
                  key={`${entry.id}-${idx}`}
                  className="log-row"
                  data-level={lvl.toLowerCase()}
                >
                  <time
                    className="muted tabular-nums"
                    dateTime={String(entry.ts)}
                    title={formatTimestamp(entry.ts)}
                  >
                    {formatShortTime(entry.ts)}
                  </time>
                  <span>
                    <Badge variant={levelBadgeVariant(lvl)}>{lvl}</Badge>
                  </span>
                  <span className="kk-truncate muted" title={mod}>
                    {mod}
                  </span>
                  <code className="kk-mono muted tabular-nums">
                    {entry.run_id ? `#${entry.run_id}` : '—'}
                  </code>
                  <pre className="log-msg">{entry.message}</pre>
                </li>
              );
            })}
            {!filteredLogs.length ? (
              <li
                className="muted"
                style={{ padding: '42px 16px', textAlign: 'center', fontSize: 12.5 }}
              >
                {logsLoading
                  ? '正在读取历史日志…'
                  : displayedSource.length
                    ? '没有匹配的日志，请调整筛选条件。'
                    : '暂无运行日志，触发扫描或整理任务后将在此实时显示。'}
              </li>
            ) : null}
          </ol>

          <div
            style={{
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              gap: 12,
              marginTop: 10,
              fontSize: 12,
            }}
          >
            <span className="muted tabular-nums">
              显示 {filteredLogs.length} / {displayedSource.length} 条 · 保留最近 800 条缓冲
            </span>
            {!follow ? (
              <button
                type="button"
                className="text-button"
                onClick={() => setFollow(true)}
              >
                <ArrowDown size={13} aria-hidden="true" />
                跳到最新
              </button>
            ) : null}
          </div>
        </section>
      ) : (
        <div
          className="kk-stack"
          role="tabpanel"
          id="logs-panel-runs"
          aria-labelledby="logs-tab-runs"
        >
          {status?.running ? (
            <SectionCard
              title={`正在执行任务批次 #${status.current_run_id}`}
              subtitle={`当前阶段：${phaseLabel(status.phase)} · 模式：${status.dry_run ? 'Dry-Run 预演' : '正式入库'}`}
              actions={
                <Button
                  size="sm"
                  variant="danger"
                  loading={cancellingRun}
                  onClick={() => void handleCancel()}
                >
                  <Square size={14} aria-hidden="true" />
                  安全中止
                </Button>
              }
            >
              <div className="kk-grid-2">
                <div className="kk-card-subtle" style={{ padding: '12px 14px' }}>
                  <div
                    style={{
                      display: 'flex',
                      justifyContent: 'space-between',
                      fontSize: 12,
                      marginBottom: 8,
                    }}
                  >
                    <span className="muted">处理进度</span>
                    <strong className="tabular-nums">
                      {status.processed} / {status.total} ({progressPct}%)
                    </strong>
                  </div>
                  <div className="update-progress-track">
                    <div
                      className="update-progress-fill"
                      style={{ width: `${progressPct}%` }}
                    />
                  </div>
                </div>

                <div className="kk-card-subtle" style={{ padding: '12px 14px' }}>
                  <div
                    style={{
                      display: 'flex',
                      justifyContent: 'space-between',
                      fontSize: 12,
                      marginBottom: 8,
                    }}
                  >
                    <span className="muted">风控写操作配额</span>
                    <strong className="tabular-nums">
                      {status.ops_used} / {status.max_ops} ({opsPct}%)
                    </strong>
                  </div>
                  <div className="update-progress-track">
                    <div
                      className="update-progress-fill"
                      style={{
                        width: `${opsPct}%`,
                        background:
                          opsPct >= 85 ? 'var(--coral)' : 'var(--emerald)',
                      }}
                    />
                  </div>
                </div>
              </div>
            </SectionCard>
          ) : null}

          <SectionCard
            title="历史运行批次"
            subtitle="展示最近 30 次手动触发、自动巡检或复核入库批次统计"
            actions={
              <Button
                size="xs"
                variant="secondary"
                loading={runsLoading}
                onClick={() => void loadRuns()}
              >
                <RefreshCw
                  size={13}
                  className={runsLoading ? 'kk-spin' : undefined}
                  aria-hidden="true"
                />
                刷新批次
              </Button>
            }
          >
            {runsLoading && runs.length === 0 ? (
              <div className="kk-stack" style={{ gap: 8 }}>
                <Skeleton style={{ height: 52 }} />
                <Skeleton style={{ height: 52 }} />
                <Skeleton style={{ height: 52 }} />
              </div>
            ) : runs.length === 0 ? (
              <EmptyState
                icon={<Activity size={20} />}
                title="暂无运行批次记录"
                description="触发「干跑」或「正式整理」后，每次执行的计数、耗时与风控操作数都将在此留存。"
              />
            ) : (
              <div className="run-list">
                {runs.map((run) => {
                  const isDry = run.mode === 'dry_run';
                  const st = (run.status || '').toLowerCase();
                  return (
                    <div key={run.id} className="run-row">
                      <div
                        style={{
                          display: 'grid',
                          gap: 4,
                          minWidth: 0,
                          flex: '1 1 280px',
                        }}
                      >
                        <div
                          style={{
                            display: 'flex',
                            flexWrap: 'wrap',
                            alignItems: 'center',
                            gap: 8,
                          }}
                        >
                          <strong className="kk-mono tabular-nums">
                            #{run.id}
                          </strong>
                          <Badge variant={isDry ? 'warn' : 'brand'}>
                            {isDry ? 'Dry-Run' : '正式入库'}
                          </Badge>
                          <Badge variant="neutral">
                            {run.trigger || 'manual'}
                          </Badge>
                          <span className={`status-dot-label is-${st}`}>
                            <span className="status-dot" aria-hidden="true" />
                            {runStatusText(run.status)}
                          </span>
                          <span className="muted tabular-nums" style={{ fontSize: 12 }}>
                            {formatShortTime(run.started_at)} · 耗时{' '}
                            {formatDuration(run.started_at, run.finished_at)}
                          </span>
                        </div>
                        {run.error_msg ? (
                          <div
                            style={{
                              fontSize: 12,
                              color: 'var(--danger)',
                              overflowWrap: 'anywhere',
                            }}
                          >
                            异常信息：{run.error_msg}
                          </div>
                        ) : null}
                      </div>

                      <div
                        className="tabular-nums"
                        style={{
                          display: 'flex',
                          flexWrap: 'wrap',
                          alignItems: 'center',
                          gap: '6px 14px',
                          fontSize: 12,
                        }}
                      >
                        <span>
                          条目 <strong>{run.entries_total}</strong>
                        </span>
                        <span style={{ color: 'var(--coral)' }}>
                          日区 <strong>{run.jav_count}</strong>
                        </span>
                        <span style={{ color: 'var(--accent)' }}>
                          国产 <strong>{run.cn_count}</strong>
                        </span>
                        <span className="muted">
                          跳过 <strong>{run.skipped_count}</strong>
                        </span>
                        <span style={{ color: 'var(--amber)' }}>
                          待确认 <strong>{run.review_count}</strong>
                        </span>
                        <span>
                          清垃圾 <strong>{run.deleted_count}</strong>
                        </span>
                        <span>
                          ops <strong>{run.ops_used}</strong>
                        </span>
                        <span className="muted">
                          AI {run.ai_calls}/{run.ai_failures}
                        </span>
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </SectionCard>
        </div>
      )}
    </div>
  );
}
