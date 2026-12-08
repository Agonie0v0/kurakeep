import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  Activity, ArrowDown, BarChart3, Download, History as HistoryIcon,
  Pause, Play, RefreshCw, ScrollText, Search, Square, TestTube2,
} from 'lucide-react';
import { useToast } from '../components/Toast';
import { Badge, Button, EmptyState, IconChip, Skeleton } from '../components/ui';
import { useMediaQuery } from '../hooks/useMediaQuery';
import { api } from '../lib/api';
import { formatDuration, formatShortTime, formatTimestamp, phaseLabel } from '../lib/format';
import type { DashboardResponse, LogEntry, RunRecord, SystemStatus } from '../types/api';

export type LogsTab = 'live' | 'runs';

export interface LogsPageProps {
  liveLogs: LogEntry[];
  status: SystemStatus | null;
  sseConnected: boolean;
  onCancelRun: () => Promise<void>;
  onTriggerRun?: (dryRun: boolean) => Promise<void>;
  initialTab?: LogsTab;
}

const LOG_TABS = [['live', '实时日志', ScrollText], ['runs', '任务批次', HistoryIcon]] as const;
const LEVEL_OPTIONS = [
  ['all', '全部级别'], ['problems', '错误与警告'],
  ['ERROR', 'ERROR'], ['WARN', 'WARN'], ['INFO', 'INFO'], ['DEBUG', 'DEBUG'],
] as const;
const LEVEL_BUCKETS = ['ERROR', 'WARN', 'INFO', 'DEBUG'] as const;
type LevelBucket = (typeof LEVEL_BUCKETS)[number];
const RUN_STATUS_META: Record<string, [string, string]> = {
  completed: ['已完成', 'is-ok'], success: ['已完成', 'is-ok'],
  running: ['运行中', 'is-running'], cancelled: ['已中止', 'is-warn'],
  failed: ['异常终止', 'is-error'], error: ['异常终止', 'is-error'],
};

const normLvl = (raw: string) => {
  const u = (raw || 'INFO').toUpperCase();
  return u === 'WARNING' ? 'WARN' : u;
};

const lvlBadge = (lvl: string): 'danger' | 'warn' | 'brand' | 'neutral' =>
  lvl === 'ERROR' ? 'danger' : lvl === 'WARN' ? 'warn' : lvl === 'INFO' ? 'brand' : 'neutral';

const lvlEntryClass = (lvl: string): string =>
  lvl === 'ERROR' ? 'is-error' : lvl === 'WARN' ? 'is-warn' : lvl === 'INFO' ? 'is-info' : 'is-debug';

const lvlFillClass = (lvl: LevelBucket): string =>
  lvl === 'ERROR' ? 'is-error' : lvl === 'WARN' ? 'is-warn' : lvl === 'DEBUG' ? 'is-debug' : '';

export function LogsPage({
  liveLogs, status, sseConnected, onCancelRun, onTriggerRun, initialTab = 'live',
}: LogsPageProps) {
  const toast = useToast();
  const isWideSplit = useMediaQuery('(min-width: 1280px)');
  const [activeTab, setActiveTab] = useState<LogsTab>(initialTab);
  const [dash, setDash] = useState<DashboardResponse | null>(null);
  const [runBusy, setRunBusy] = useState<'dry' | 'live' | 'cancel' | null>(null);
  const [historyLogs, setHistoryLogs] = useState<LogEntry[]>([]);
  const [logsLoading, setLogsLoading] = useState(true);
  const [logsError, setLogsError] = useState('');
  const [live, setLive] = useState(true);
  const [pausedSnapshot, setPausedSnapshot] = useState<LogEntry[] | null>(null);
  const [follow, setFollow] = useState(true);
  const [levelFilter, setLevelFilter] = useState('all');
  const [moduleFilter, setModuleFilter] = useState('all');
  const [query, setQuery] = useState('');
  const [runs, setRuns] = useState<RunRecord[]>([]);
  const [runsLoading, setRunsLoading] = useState(true);
  const listRef = useRef<HTMLOListElement>(null);

  useEffect(() => { setActiveTab(initialTab); }, [initialTab]);

  const loadDashboard = useCallback(async () => {
    try { setDash(await api.getDashboard()); } catch { /* ignore */ }
  }, []);

  const loadHistoryLogs = useCallback(async () => {
    setLogsLoading(true); setLogsError('');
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

  useEffect(() => { void Promise.all([loadDashboard(), loadHistoryLogs(), loadRuns()]); }, [loadDashboard, loadHistoryLogs, loadRuns]);
  useEffect(() => {
    if (status && !status.running && status.last_run_at) void Promise.all([loadDashboard(), loadRuns()]);
  }, [status?.running, status?.last_run_at, loadDashboard, loadRuns]);

  const mergedLogs = useMemo(() => {
    const byKey = new Map<string, LogEntry>();
    for (const item of [...historyLogs, ...liveLogs]) {
      byKey.set(item.id > 0 ? `id:${item.id}` : `${item.ts}-${item.module}-${item.message}`, item);
    }
    return Array.from(byKey.values()).sort((a, b) => (a.id > 0 && b.id > 0 ? a.id - b.id : 0)).slice(-800);
  }, [historyLogs, liveLogs]);

  const displayedSource = live ? mergedLogs : (pausedSnapshot ?? mergedLogs);
  const modules = useMemo(() => {
    const set = new Set<string>();
    for (const entry of displayedSource) if (entry.module?.trim()) set.add(entry.module.trim());
    return Array.from(set).sort();
  }, [displayedSource]);

  const logStats = useMemo(() => {
    const levels: Record<LevelBucket, number> = {
      ERROR: 0,
      WARN: 0,
      INFO: 0,
      DEBUG: 0,
    };
    const moduleCounts = new Map<string, number>();
    for (const entry of displayedSource) {
      const lvl = normLvl(entry.level);
      if (lvl === 'ERROR' || lvl === 'WARN' || lvl === 'INFO' || lvl === 'DEBUG') {
        levels[lvl] += 1;
      }
      const mod = (entry.module || 'core').trim() || 'core';
      moduleCounts.set(mod, (moduleCounts.get(mod) ?? 0) + 1);
    }
    const topModules = Array.from(moduleCounts.entries())
      .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
      .slice(0, 6);
    return {
      total: displayedSource.length,
      levels,
      topModules,
    };
  }, [displayedSource]);

  const hasActiveFilter =
    levelFilter !== 'all' || moduleFilter !== 'all' || query.trim() !== '';

  const needle = query.trim().toLowerCase();
  const filteredLogs = useMemo(
    () => displayedSource.filter((entry) => {
      const lvl = normLvl(entry.level);
      if (levelFilter === 'problems' && lvl !== 'ERROR' && lvl !== 'WARN') return false;
      if (levelFilter !== 'all' && levelFilter !== 'problems' && lvl !== levelFilter) return false;
      const mod = (entry.module || 'core').trim();
      if (moduleFilter !== 'all' && mod !== moduleFilter) return false;
      if (!needle) return true;
      return `${formatShortTime(entry.ts)} ${lvl} ${mod} ${entry.run_id || ''} ${entry.message}`.toLowerCase().includes(needle);
    }),
    [displayedSource, levelFilter, moduleFilter, needle],
  );

  const lastEntryId = filteredLogs.at(-1)?.id;
  useEffect(() => {
    if ((isWideSplit || activeTab === 'live') && follow && listRef.current) {
      listRef.current.scrollTop = listRef.current.scrollHeight;
    }
  }, [isWideSplit, activeTab, lastEntryId, filteredLogs.length, follow]);

  function exportLogs() {
    const text = filteredLogs
      .map((e) => `[${formatTimestamp(e.ts)}] [${normLvl(e.level)}] [${e.module || 'core'}]${e.run_id ? ` [#${e.run_id}]` : ''} ${e.message}`)
      .join('\n');
    const url = URL.createObjectURL(new Blob([text], { type: 'text/plain;charset=utf-8' }));
    const link = document.createElement('a');
    link.href = url; link.download = `kurakeep-${new Date().toISOString().replace(/[:.]/g, '-')}.log`; link.click();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  }

  const handleTrigger = async (dryRun: boolean) => {
    setRunBusy(dryRun ? 'dry' : 'live');
    try {
      if (onTriggerRun) await onTriggerRun(dryRun);
      else {
        const res = await api.triggerRun(dryRun);
        toast.success(dryRun ? `已启动干跑 #${res.run_id}` : `已启动正式整理 #${res.run_id}`);
      }
    } catch (err) {
      toast.error('触发运行失败', err instanceof Error ? err.message : undefined);
    } finally {
      setRunBusy(null);
    }
  };

  const eff = status ?? dash?.status ?? null;
  const isRunning = Boolean(eff?.running);
  const engineDot = isRunning ? 'is-running' : eff?.last_error ? 'is-error' : eff?.configured ? 'is-ok' : 'is-warn';
  const engineTone = isRunning ? 'brand' : eff?.last_error ? 'coral' : eff?.configured ? 'ok' : 'warn';
  const engineText = isRunning
    ? `运行中 · ${phaseLabel(eff?.phase ?? '')}${eff && eff.total > 0 ? ` ${eff.processed}/${eff.total}` : ''}`
    : eff?.last_error ? '最近执行异常' : eff?.configured ? '就绪' : '待配置';
  const storageDot = dash?.storage_ok ? 'is-ok' : eff?.configured ? 'is-warn' : '';
  const mtDot = !eff?.metatube_enabled ? '' : dash?.metatube_ok ? 'is-ok' : 'is-error';
  const progressPct = eff && eff.total > 0 ? Math.min(100, Math.round((eff.processed / eff.total) * 100)) : 0;
  const opsPct = eff && eff.max_ops > 0 ? Math.min(100, Math.round((eff.ops_used / eff.max_ops) * 100)) : 0;
  const meterPct = isRunning ? progressPct : opsPct;

  const liveFilterControls = (
    <>
      <select aria-label="日志级别" className="kk-select" value={levelFilter} onChange={(e) => setLevelFilter(e.target.value)}>
        {LEVEL_OPTIONS.map(([val, lbl]) => <option key={val} value={val}>{lbl}</option>)}
      </select>
      <select aria-label="日志模块" className="kk-select" value={moduleFilter} onChange={(e) => setModuleFilter(e.target.value)}>
        <option value="all">全部模块</option>
        {modules.map((mod) => <option key={mod} value={mod}>{mod}</option>)}
      </select>
      <div className="kk-search">
        <Search aria-hidden="true" />
        <input aria-label="搜索日志" placeholder="搜索模块、批次或内容…" value={query} onChange={(e) => setQuery(e.target.value)} />
      </div>
    </>
  );

  const liveActionControls = (
    <>
      <span className="kk-health-chip tabular-nums" role="status">
        <span className={`kk-health-dot ${!sseConnected ? 'is-error' : live ? 'is-ok' : 'is-warn'}`} aria-hidden="true" />{displayedSource.length} 条
      </span>
      <Button size="sm" variant="secondary" onClick={() => { if (live) { setPausedSnapshot(mergedLogs); setLive(false); } else { setPausedSnapshot(null); setLive(true); } }}>
        {live ? <Pause size={13} aria-hidden="true" /> : <Play size={13} aria-hidden="true" />}{live ? '暂停' : '继续'}
      </Button>
      <label className="kk-check-label"><input type="checkbox" checked={follow} onChange={(e) => setFollow(e.target.checked)} />跟随</label>
      <Button size="sm" variant="secondary" disabled={!filteredLogs.length} onClick={exportLogs}><Download size={13} aria-hidden="true" />导出</Button>
      <Button size="sm" variant="ghost" loading={logsLoading} onClick={() => void loadHistoryLogs()}><RefreshCw size={13} className={logsLoading ? 'kk-spin' : undefined} aria-hidden="true" />刷新</Button>
    </>
  );

  const liveTerminalCard = (
    <section
      className="logs-terminal-card runtime-logs"
      role={isWideSplit ? undefined : 'tabpanel'}
      id="logs-panel-live"
      aria-labelledby={isWideSplit ? undefined : 'logs-tab-live'}
    >
      {logsError ? <div className="update-alert" role="alert">{logsError}</div> : null}
      <div className="log-heading" aria-hidden="true"><span>时间</span><span>级别</span><span>模块</span><span>批次</span><span>日志内容</span></div>
      <ol
        ref={listRef}
        className="log-list"
        role="log"
        data-testid="logs-list"
        aria-label="运行日志列表"
        aria-live="off"
        onScroll={() => { const el = listRef.current; if (el && follow && el.scrollHeight - el.scrollTop - el.clientHeight > 48) setFollow(false); }}
      >
        {filteredLogs.map((entry, idx) => {
          const lvl = normLvl(entry.level);
          const mod = (entry.module || 'core').trim();
          return (
            <li key={`${entry.id}-${idx}`} className={`log-row log-entry ${lvlEntryClass(lvl)}`} data-level={lvl.toLowerCase()}>
              <time className="muted tabular-nums" dateTime={String(entry.ts)} title={formatTimestamp(entry.ts)}>{formatShortTime(entry.ts)}</time>
              <span><Badge variant={lvlBadge(lvl)}>{lvl}</Badge></span>
              <span className="kk-truncate muted" title={mod}>{mod}</span>
              <code className="kk-mono muted tabular-nums">{entry.run_id ? `#${entry.run_id}` : '—'}</code>
              <pre className="log-msg">{entry.message}</pre>
            </li>
          );
        })}
        {!filteredLogs.length ? (
          <li className="muted kk-bar-meta" style={{ padding: '2.25rem 1rem', textAlign: 'center' }}>{logsLoading ? '正在读取日志…' : '暂无匹配日志'}</li>
        ) : null}
      </ol>
      <div className="kk-bar" style={{ marginTop: '0.5rem', flexShrink: 0 }}>
        <span className="kk-bar-meta tabular-nums">显示 {filteredLogs.length} / {displayedSource.length} 条</span>
        {!follow ? <button type="button" className="text-button" onClick={() => setFollow(true)}><ArrowDown size={13} aria-hidden="true" />跳到最新</button> : null}
      </div>
    </section>
  );

  const runsPanelBody = (
    <>
      {isRunning && eff ? (
        <div className={isWideSplit ? 'kk-stack' : 'kk-split-2'}>
          {[[`进度 #${eff.current_run_id}`, `${eff.processed}/${eff.total} (${progressPct}%)`, progressPct, 'is-brand'], ['风控配额', `${eff.ops_used}/${eff.max_ops} (${opsPct}%)`, opsPct, opsPct >= 80 ? 'is-warn' : 'is-ok']].map(([lbl, val, pct, toneClass]) => (
            <div key={String(lbl)} className="kk-card-subtle kk-section-body kk-stack">
              <div className="kk-bar"><span className="kk-bar-meta">{lbl}</span><strong className="tabular-nums">{val}</strong></div>
              <div className="bento-meter"><div className={`bento-meter-fill ${toneClass}`} style={{ width: `${pct}%` }} /></div>
            </div>
          ))}
        </div>
      ) : null}
      {runsLoading && runs.length === 0 ? (
        <div className="kk-stack"><Skeleton style={{ height: '3.25rem' }} /><Skeleton style={{ height: '3.25rem' }} /><Skeleton style={{ height: '3.25rem' }} /></div>
      ) : runs.length === 0 ? (
        <EmptyState icon={<Activity size={20} />} title="暂无任务批次" compact={isWideSplit} />
      ) : (
        <div className="run-list" data-testid="runs-list">
          {runs.map((run) => {
            const isDry = run.mode === 'dry_run';
            const [stText, stDot] = RUN_STATUS_META[(run.status || '').toLowerCase()] ?? [run.status || '未知', 'is-warn'];
            const errCount = run.ai_failures + (run.error_msg ? 1 : 0);
            return (
              <div key={run.id} className="run-row">
                <div className="kk-stack">
                  <div className="kk-bar-group">
                    <strong className="kk-mono tabular-nums">#{run.id}</strong>
                    <Badge variant={isDry ? 'warn' : 'brand'}>{isDry ? 'Dry-Run' : '正式'}</Badge>
                    <Badge variant="neutral">{run.trigger || 'manual'}</Badge>
                    <span className="kk-health-chip"><span className={`kk-health-dot ${stDot}`} aria-hidden="true" />{stText}</span>
                    <span className="kk-bar-meta tabular-nums">{formatShortTime(run.started_at)} · {formatDuration(run.started_at, run.finished_at)}</span>
                  </div>
                  {run.error_msg ? <span className="kk-bar-meta">{run.error_msg}</span> : null}
                </div>
                <div className="kk-bar-group tabular-nums">
                  <Badge variant="coral">JAV {run.jav_count}</Badge>
                  <Badge variant="brand">CN {run.cn_count}</Badge>
                  <Badge variant="neutral">跳过 {run.skipped_count}</Badge>
                  <Badge variant="warn">待确认 {run.review_count}</Badge>
                  <Badge variant={errCount > 0 ? 'danger' : 'neutral'}>异常 {errCount}</Badge>
                  <span className="kk-bar-meta">条目 {run.entries_total} · 清理 {run.deleted_count} · ops {run.ops_used}</span>
                </div>
              </div>
            );
          })}
        </div>
      )}
    </>
  );

  return (
    <div className={isWideSplit ? 'view logs-view-full' : 'view'} data-testid="logs-page">
      <section className="logs-deck" data-testid="logs-deck">
        <div className="kk-bar">
          <div className="kk-bar-group">
            <IconChip icon={<Activity size={16} />} tone={engineTone} size="md" />
            <span className="kk-health-chip">
              <span className={`kk-health-dot ${sseConnected ? (isRunning ? 'is-running' : 'is-ok') : 'is-error'}`} aria-hidden="true" />
              <span>{sseConnected ? 'SSE 实时' : 'SSE 重连'}</span>
            </span>
            <span className="kk-health-chip">
              <span className={`kk-health-dot ${engineDot}`} aria-hidden="true" />
              <strong>{engineText}</strong>
            </span>
            {eff?.last_run_at ? <span className="kk-bar-meta tabular-nums">上次 {formatShortTime(eff.last_run_at)}</span> : null}
          </div>

          <div className="kk-bar-group">
            <span className="kk-health-chip"><span className={`kk-health-dot ${storageDot}`} aria-hidden="true" />存储</span>
            <span className="kk-health-chip"><span className={`kk-health-dot ${mtDot}`} aria-hidden="true" />MetaTube</span>
            {eff?.scheduler_enabled ? (
              <span className="kk-health-chip tabular-nums"><span className="kk-health-dot is-ok" aria-hidden="true" />定时 {formatShortTime(eff.next_run_at)}</span>
            ) : (
              <span className="kk-health-chip"><span className="kk-health-dot" aria-hidden="true" />定时未开</span>
            )}
            {isRunning ? (
              <Button size="sm" variant="danger" loading={runBusy === 'cancel'} disabled={runBusy !== null} onClick={() => { setRunBusy('cancel'); void onCancelRun().finally(() => setRunBusy(null)); }}>
                <Square size={13} aria-hidden="true" />中止
              </Button>
            ) : (
              <>
                <Button size="sm" variant="secondary" loading={runBusy === 'dry'} disabled={runBusy !== null} onClick={() => void handleTrigger(true)}>
                  <TestTube2 size={14} aria-hidden="true" />干跑
                </Button>
                <Button size="sm" variant="primary" loading={runBusy === 'live'} disabled={runBusy !== null} onClick={() => void handleTrigger(false)}>
                  <Play size={14} aria-hidden="true" />正式整理
                </Button>
              </>
            )}
          </div>
        </div>

        <div className="kk-bar">
          <div className="bento-meter kk-bar-spacer" aria-label={isRunning ? '任务进度' : '风控配额'}>
            <div
              className={`bento-meter-fill ${isRunning ? 'is-brand' : opsPct >= 80 ? 'is-warn' : 'is-ok'}`}
              style={{ width: `${meterPct}%` }}
            />
          </div>
          <span className="kk-bar-meta tabular-nums">
            {isRunning && eff
              ? `#${eff.current_run_id} · ${eff.processed}/${eff.total} (${progressPct}%) · ops ${eff.ops_used}/${eff.max_ops}`
              : eff ? `ops ${eff.ops_used}/${eff.max_ops}` : '—'}
          </span>
        </div>

        {eff?.last_error ? <div className="update-alert" role="alert">{eff.last_error}</div> : null}
      </section>

      {isWideSplit ? (
        <div className="logs-split" data-testid="logs-split">
          <div>
            <div className="kk-bar" data-testid="logs-toolbar">
              <div className="kk-bar-group">{liveFilterControls}</div>
              <div className="kk-bar-group">{liveActionControls}</div>
            </div>
            {liveTerminalCard}
          </div>

          <div className="logs-right-stack">
            <aside
              className="logs-runs-card"
              data-testid="logs-runs-panel"
              aria-label="任务批次"
            >
              <header className="split-detail-head">
                <span className="kk-bar-group">
                  <IconChip icon={<HistoryIcon size={14} />} tone="brand" size="sm" />
                  <strong>任务批次</strong>
                  <Badge variant="neutral" className="tabular-nums">{runs.length}</Badge>
                </span>
                <Button size="xs" variant="ghost" loading={runsLoading} onClick={() => void loadRuns()}>
                  <RefreshCw size={13} className={runsLoading ? 'kk-spin' : undefined} aria-hidden="true" />刷新
                </Button>
              </header>
              <div className="split-detail-body kk-stack">
                {runsPanelBody}
              </div>
            </aside>

            <section
              className="logs-stats-card"
              data-testid="logs-stats-panel"
              aria-label="日志分布与模块统计"
            >
              <div className="kk-bar">
                <span className="kk-bar-group">
                  <IconChip icon={<BarChart3 size={14} />} tone="violet" size="sm" />
                  <strong>日志分布与模块</strong>
                </span>
                <div className="kk-bar-group">
                  <Badge variant="neutral" className="tabular-nums">{logStats.total} 条</Badge>
                  {hasActiveFilter ? (
                    <button
                      type="button"
                      className="text-button"
                      onClick={() => {
                        setLevelFilter('all');
                        setModuleFilter('all');
                        setQuery('');
                      }}
                    >
                      重置
                    </button>
                  ) : null}
                </div>
              </div>

              <div className="logs-level-bars" aria-label="日志级别分布">
                {LEVEL_BUCKETS.map((lvl) => {
                  const count = logStats.levels[lvl];
                  const pct = logStats.total > 0 ? Math.round((count / logStats.total) * 100) : 0;
                  const active = levelFilter === lvl;
                  return (
                    <button
                      key={lvl}
                      type="button"
                      className={`logs-level-row${active ? ' is-active' : ''}`}
                      aria-pressed={active}
                      onClick={() => setLevelFilter((prev) => (prev === lvl ? 'all' : lvl))}
                    >
                      <span><Badge variant={lvlBadge(lvl)}>{lvl}</Badge></span>
                      <span className="logs-level-track" aria-hidden="true">
                        <span className={`logs-level-fill ${lvlFillClass(lvl)}`} style={{ width: `${pct}%` }} />
                      </span>
                      <span>{count}</span>
                    </button>
                  );
                })}
              </div>

              {logStats.topModules.length > 0 ? (
                <div className="logs-module-chips" aria-label="活跃模块统计">
                  {logStats.topModules.map(([mod, count]) => {
                    const active = moduleFilter === mod;
                    return (
                      <button
                        key={mod}
                        type="button"
                        className={`logs-module-chip${active ? ' is-active' : ''}`}
                        aria-pressed={active}
                        onClick={() => setModuleFilter((prev) => (prev === mod ? 'all' : mod))}
                      >
                        <span className="kk-mono">{mod}</span>
                        <span className="tabular-nums">· {count}</span>
                      </button>
                    );
                  })}
                </div>
              ) : null}
            </section>
          </div>
        </div>
      ) : (
        <>
          <div className="kk-bar" data-testid="logs-toolbar">
            <div className="kk-bar-group">
              <div className="kk-pill-group" role="tablist" aria-label="运行日志视图">
                {LOG_TABS.map(([key, label, Icon]) => (
                  <button
                    key={key} type="button" role="tab" id={`logs-tab-${key}`}
                    aria-selected={activeTab === key} aria-controls={`logs-panel-${key}`}
                    className={`kk-pill${activeTab === key ? ' active' : ''}`}
                    onClick={() => setActiveTab(key)}
                  >
                    <Icon size={14} aria-hidden="true" />{label}
                  </button>
                ))}
              </div>
              {activeTab === 'live' ? liveFilterControls : null}
            </div>
            <div className="kk-bar-group">
              {activeTab === 'live' ? liveActionControls : (
                <Button size="sm" variant="ghost" loading={runsLoading} onClick={() => void loadRuns()}>
                  <RefreshCw size={13} className={runsLoading ? 'kk-spin' : undefined} aria-hidden="true" />刷新
                </Button>
              )}
            </div>
          </div>

          {activeTab === 'live' ? (
            liveTerminalCard
          ) : (
            <div role="tabpanel" id="logs-panel-runs" aria-labelledby="logs-tab-runs">
              <div className="split-scroll">
                <div className="kk-stack">
                  {runsPanelBody}
                </div>
              </div>
            </div>
          )}
        </>
      )}
    </div>
  );
}
