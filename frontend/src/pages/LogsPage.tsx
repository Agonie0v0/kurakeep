import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertTriangle,
  ArrowDown,
  Download,
  FileText,
  History,
  Pause,
  Play,
  RefreshCw,
  RotateCcw,
  Search,
  Square,
  Stethoscope,
  TestTube2,
  X,
} from 'lucide-react';
import { useToast } from '../components/Toast';
import {
  Button,
  ConfirmDialog,
  EmptyState,
  PageHeader,
  Panel,
  SectionTabs,
  Segmented,
  Skeleton,
} from '../components/ui';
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
  NavPage,
  OpsTabId,
  RunActionRecord,
  RunRecord,
  SettingsTabId,
  SystemStatus,
} from '../types/api';
import { BackupPanel } from './ops/BackupPanel';

export type LogsTab = 'live' | 'runs';
export type OpsSubRoute = OpsTabId;

export interface LogsPageProps {
  activeTab?: OpsTabId;
  subRoute?: OpsSubRoute;
  onTabChange?: (tab: OpsTabId) => void;
  counts?: {
    hasError?: boolean;
    isRunning?: boolean;
  };
  liveLogs: LogEntry[];
  status: SystemStatus | null;
  sseConnected: boolean;
  onCancelRun: () => Promise<void>;
  onTriggerRun?: (dryRun: boolean) => Promise<void>;
  onNavigate?: (page: NavPage, subTab?: string) => void;
  onRefreshAll?: () => Promise<void>;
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
  actionRoute?: NavPage;
  actionTab?: SettingsTabId;
  actionLabel?: string;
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

  const probes: Probe[] = [
    {
      key: 'storage',
      label: `存储后端${d.storage.backend ? ` ${d.storage.backend.toUpperCase()}` : ''}`,
      badge: d.storage.ok ? '在线' : '异常',
      tone: d.storage.ok ? 'b-ok' : 'b-danger',
      meta: join(ms(d.storage.latency_ms), d.storage.message),
      actionRoute: 'settings',
      actionTab: 'storage',
      actionLabel: '存储设置',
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
      actionRoute: 'settings',
      actionTab: 'storage',
      actionLabel: '刮削源设置',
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
      actionRoute: 'settings',
      actionTab: 'media',
      actionLabel: '封面设置',
    },
    {
      key: 'ai',
      label: 'AI 助手',
      ...aiBadge,
      meta: join(d.ai.model, d.ai.message),
      actionRoute: 'settings',
      actionTab: 'media',
      actionLabel: 'AI 设置',
    },
  ];

  if (d.notify) {
    const notifyTone = !d.notify.enabled
      ? ''
      : d.notify.configured
        ? 'b-ok'
        : 'b-warn';
    const notifyBadge = !d.notify.enabled
      ? '未开启'
      : d.notify.configured
        ? '已启用'
        : '待配置';
    probes.push({
      key: 'notify',
      label: '推送通知',
      badge: notifyBadge,
      tone: notifyTone,
      meta: join(
        d.notify.channels?.length ? d.notify.channels.join(' / ') : '',
        d.notify.message,
      ),
      actionRoute: 'settings',
      actionTab: 'notify',
      actionLabel: '推送设置',
    });
  } else {
    probes.push({
      key: 'notify',
      label: '推送通知',
      badge: '未开启',
      tone: '',
      meta: 'Telegram / Bark / Webhook（默认关闭）',
      actionRoute: 'settings',
      actionTab: 'notify',
      actionLabel: '推送设置',
    });
  }

  if (d.emby) {
    const embyTone = !d.emby.enabled
      ? ''
      : !d.emby.configured
        ? 'b-warn'
        : d.emby.ok
          ? 'b-ok'
          : 'b-danger';
    const embyBadge = !d.emby.enabled
      ? '未开启'
      : !d.emby.configured
        ? '待配置'
        : d.emby.ok
          ? '在线'
          : '异常';
    probes.push({
      key: 'emby',
      label: 'Emby 联动',
      badge: embyBadge,
      tone: embyTone,
      meta: d.emby.message || '定点刷新与入库验收',
      actionRoute: 'settings',
      actionTab: 'emby',
      actionLabel: 'Emby 设置',
    });
  } else {
    probes.push({
      key: 'emby',
      label: 'Emby 联动',
      badge: '未开启',
      tone: '',
      meta: '定点刷新与异步验收（默认关闭）',
      actionRoute: 'settings',
      actionTab: 'emby',
      actionLabel: 'Emby 设置',
    });
  }

  probes.push({
    key: 'scheduler',
    label: '后台定时调度',
    badge: d.scheduler.enabled ? '已启用' : '手动模式',
    tone: d.scheduler.enabled ? 'b-ok' : '',
    meta: join(
      d.scheduler.last_run_at ? `上次 ${formatShortTime(d.scheduler.last_run_at)}` : '',
      d.scheduler.next_run_at ? `下次 ${formatShortTime(d.scheduler.next_run_at)}` : '',
    ),
    actionRoute: 'settings',
    actionTab: 'engine',
    actionLabel: '调度设置',
  });

  return probes;
}

const PROBE_LABELS = [
  '存储后端',
  'MetaTube 内网',
  'MetaTube 外网',
  'FFmpeg',
  'AI 助手',
  '推送通知',
  'Emby 联动',
  '后台定时调度',
];

export function LogsPage({
  activeTab,
  subRoute,
  onTabChange,
  counts,
  liveLogs,
  status,
  sseConnected,
  onCancelRun,
  onTriggerRun,
  onNavigate,
  onRefreshAll,
  initialTab = 'live',
}: LogsPageProps) {
  const toast = useToast();
  const [localRoute, setLocalRoute] = useState<OpsSubRoute>(
    () => activeTab ?? subRoute ?? (initialTab === 'runs' ? 'runs' : 'logs'),
  );
  const activeRoute: OpsSubRoute = activeTab ?? subRoute ?? localRoute;

  useEffect(() => {
    if (activeTab) setLocalRoute(activeTab);
    else if (subRoute) setLocalRoute(subRoute);
  }, [activeTab, subRoute]);

  const handleTabChange = (next: OpsTabId) => {
    setLocalRoute(next);
    if (onTabChange) onTabChange(next);
    else onNavigate?.('ops', next);
  };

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
  const [selectedRun, setSelectedRun] = useState<RunRecord | null>(null);
  const [runActions, setRunActions] = useState<RunActionRecord[]>([]);
  const [actionsLoading, setActionsLoading] = useState(false);
  const [rollbackTarget, setRollbackTarget] = useState<RunRecord | null>(null);
  const [rollingBack, setRollingBack] = useState(false);

  const listRef = useRef<HTMLOListElement>(null);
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

  const loadActionsForRun = useCallback(
    async (run: RunRecord) => {
      setSelectedRun(run);
      setActionsLoading(true);
      try {
        const res = await api.listRunActions(run.id);
        setRunActions(Array.isArray(res.items) ? res.items : []);
      } catch (err) {
        setRunActions([]);
        toast.error('加载批次操作流水失败', err instanceof Error ? err.message : undefined);
      } finally {
        setActionsLoading(false);
      }
    },
    [toast],
  );

  useEffect(() => {
    if (activeRoute === 'health' && !diagAutoRan.current) {
      diagAutoRan.current = true;
      void runDiagnostics();
    }
    if (activeRoute === 'logs') {
      void loadHistoryLogs();
    }
    if (activeRoute === 'runs') {
      void loadRuns();
    }
  }, [activeRoute, loadHistoryLogs, loadRuns, runDiagnostics]);

  useEffect(() => {
    if (status && !status.running && status.last_run_at && activeRoute === 'runs') {
      void loadRuns();
    }
  }, [activeRoute, status?.running, status?.last_run_at, loadRuns]);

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
    if (activeRoute === 'logs' && follow && listRef.current) {
      listRef.current.scrollTop = listRef.current.scrollHeight;
    }
  }, [activeRoute, lastEntryId, filteredLogs.length, follow]);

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

  const handleConfirmRollback = async () => {
    if (!rollbackTarget) return;
    setRollingBack(true);
    try {
      const res = await api.rollbackRun(rollbackTarget.id);
      if (res.failed > 0 || res.errors?.length > 0) {
        toast.warning(
          `批次 #${rollbackTarget.id} 回滚部分完成：还原 ${res.reverted}，失败 ${res.failed}`,
          res.errors?.slice(0, 2).join('；') || res.note,
        );
      } else {
        toast.success(
          `批次 #${rollbackTarget.id} 回滚完成`,
          `已逆序还原 ${res.reverted} 项保留文件${res.note ? ` · ${res.note}` : ''}`,
        );
      }
      setRollbackTarget(null);
      await loadRuns();
      if (selectedRun?.id === rollbackTarget.id) {
        await loadActionsForRun(rollbackTarget);
      }
    } catch (err) {
      toast.error('回滚失败', err instanceof Error ? err.message : undefined);
    } finally {
      setRollingBack(false);
    }
  };

  const isRunning = Boolean(counts?.isRunning ?? status?.running);
  const hasError = Boolean(counts?.hasError ?? status?.last_error);
  const progressPct =
    status && status.total > 0
      ? Math.min(100, Math.round((status.processed / status.total) * 100))
      : 0;

  const headerMeta = (
    <span style={{ display: 'inline-flex', alignItems: 'center', gap: '0.375rem' }}>
      <span
        className={`dot ${sseConnected ? 'ok live' : 'warn'}`}
        aria-hidden="true"
      />
      {sseConnected ? '实时连接' : '重连中…'}
      {activeRoute === 'logs' && runFilter !== null ? ` · 仅显示批次 #${runFilter}` : ''}
      {activeRoute === 'runs' ? ` · ${runs.length} 个历史批次` : ''}
      {activeRoute === 'health' && diag?.checked_at
        ? ` · 上次体检 ${formatShortTime(diag.checked_at)}`
        : ''}
    </span>
  );

  const headerActions =
    activeRoute === 'health' ? (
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
        {diagLoading ? '体检中…' : '一键重新体检'}
      </button>
    ) : activeRoute === 'runs' ? (
      <>
        <Button size="sm" loading={runsLoading} onClick={() => void loadRuns()}>
          <RefreshCw size={13} aria-hidden="true" />
          刷新
        </Button>
        {isRunning ? (
          <Button
            size="sm"
            variant="danger"
            disabled={runBusy !== null}
            onClick={() => {
              setRunBusy('cancel');
              void onCancelRun().finally(() => setRunBusy(null));
            }}
          >
            <Square size={12} aria-hidden="true" />
            中止当前任务
          </Button>
        ) : (
          <Button
            size="sm"
            variant="primary"
            loading={runBusy === 'dry'}
            disabled={runBusy !== null}
            onClick={() => void handleDryRun()}
          >
            <TestTube2 size={13} aria-hidden="true" />
            干跑预览
          </Button>
        )}
      </>
    ) : undefined;

  const sectionTabsEl = (
    <SectionTabs<OpsTabId>
      id="ops"
      label="日志与体检标签"
      active={activeRoute}
      onChange={handleTabChange}
      tabs={[
        { id: 'logs', label: '实时日志' },
        {
          id: 'runs',
          label: '运行记录与回滚',
          dot: isRunning,
          dotTone: 'ok',
        },
        {
          id: 'health',
          label: '系统体检',
          dot: hasError,
          dotTone: 'danger',
        },
        { id: 'backup', label: '备份与配置迁移' },
      ]}
    />
  );

  const renderBody = () => {
    if (activeRoute === 'backup') {
      return <BackupPanel embedded onRefreshAll={onRefreshAll} />;
    }

    if (activeRoute === 'health') {
      const probes = diag ? buildProbes(diag) : null;
      return (
        <div className="stack" data-testid="ops-health-page">
          <Panel title="全链路健康检查" aria-busy={diagLoading}>
            <div className="health-grid" data-testid="health-panel">
              {probes
                ? probes.map((p) => (
                    <div className="kv" key={p.key} style={{ gap: '0.375rem' }}>
                      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '0.5rem' }}>
                        <span className="t-item">{p.label}</span>
                        <span className={`badge ${p.tone}`}>{p.badge}</span>
                      </div>
                      <span className="t-meta mono" style={{ overflowWrap: 'anywhere' }}>
                        {p.meta || '—'}
                      </span>
                      {p.actionRoute && onNavigate ? (
                        <div>
                          <button
                            type="button"
                            className="text-button"
                            onClick={() => onNavigate(p.actionRoute!, p.actionTab)}
                          >
                            {p.actionLabel} →
                          </button>
                        </div>
                      ) : null}
                    </div>
                  ))
                : PROBE_LABELS.map((label) => (
                    <div className="kv" key={label} style={{ gap: '0.375rem' }}>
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
            </div>
          </Panel>
        </div>
      );
    }

    if (activeRoute === 'runs') {
      return (
        <div className="stack" data-testid="ops-runs-page">
          <div className="notice-bar" role="note">
            <span style={{ display: 'inline-flex', alignItems: 'center', gap: '0.5rem' }}>
              <AlertTriangle size={15} aria-hidden="true" />
              <span>
                <strong>有限可逆回滚说明：</strong>
                回滚仅按审计流水逆序将本轮保留的文件移回原目录并恢复原名，<strong>不包含</strong>回收站中已清理垃圾文件的恢复，也不提供全库每日快照。
              </span>
            </span>
          </div>

          <div className="split">
            <Panel title="执行批次列表" flush>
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
                <div className="panel-body">
                  <Skeleton style={{ height: '3.25rem' }} />
                  <Skeleton style={{ height: '3.25rem' }} />
                  <Skeleton style={{ height: '3.25rem' }} />
                </div>
              ) : runs.length === 0 ? (
                <div className="panel-body">
                  <EmptyState
                    compact
                    icon={<History size={20} />}
                    title="暂无执行批次"
                    description="点击右上角「干跑预览」即可开始首轮试运行。"
                  />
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
                    const isSel = selectedRun?.id === run.id;
                    const canRollback =
                      !isDry &&
                      run.status !== 'running' &&
                      (run.jav_count > 0 || run.cn_count > 0 || run.ops_used > 0);
                    return (
                      <div
                        key={run.id}
                        className={`row${isSel ? ' sel' : ''}`}
                        style={{ cursor: 'pointer' }}
                        onClick={() => void loadActionsForRun(run)}
                      >
                        <div className="row-main">
                          <div className="row-title" style={{ flexWrap: 'wrap' }}>
                            <span className="badge mono">#{run.id}</span>
                            <span className={`badge ${stTone}`}>{stText}</span>
                            <span className="badge">{isDry ? '干跑' : '正式'}</span>
                            <span className="t-meta mono">{formatShortTime(run.started_at)}</span>
                          </div>
                          <div className="t-meta mono tnum">
                            日区 {run.jav_count} · 国产 {run.cn_count} · 跳过 {run.skipped_count} · 清理 {run.deleted_count} · ops {run.ops_used} ·{' '}
                            {formatDuration(run.started_at, run.finished_at)}
                          </div>
                          {run.error_msg ? (
                            <div className="t-meta" style={{ color: 'var(--danger)' }}>
                              {run.error_msg}
                            </div>
                          ) : null}
                        </div>
                        <div
                          className="row-act"
                          onClick={(e) => e.stopPropagation()}
                        >
                          <Button
                            size="sm"
                            variant="ghost"
                            onClick={() => {
                              setRunFilter(run.id);
                              handleTabChange('logs');
                            }}
                          >
                            <FileText size={13} aria-hidden="true" />
                            日志
                          </Button>
                          {canRollback ? (
                            <Button
                              size="sm"
                              className="btn-danger"
                              onClick={() => setRollbackTarget(run)}
                            >
                              <RotateCcw size={13} aria-hidden="true" />
                              回滚保留文件
                            </Button>
                          ) : null}
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}
            </Panel>

            <Panel
              title={selectedRun ? `批次 #${selectedRun.id} 操作流水` : '批次操作流水'}
              badge={
                selectedRun ? (
                  <span className="badge tnum">{runActions.length} 条动作</span>
                ) : undefined
              }
              className="sticky"
              flush
            >
              {!selectedRun ? (
                <div className="panel-body">
                  <EmptyState
                    compact
                    icon={<History size={20} />}
                    title="选择左侧运行批次查看审计动作"
                    description="点击任意批次行，可查看该轮执行的云端移动与重命名流水记录。"
                  />
                </div>
              ) : actionsLoading ? (
                <div className="panel-body">
                  <Skeleton style={{ height: '2.5rem' }} />
                  <Skeleton style={{ height: '2.5rem' }} />
                </div>
              ) : runActions.length === 0 ? (
                <div className="panel-body">
                  <EmptyState
                    compact
                    icon={<History size={20} />}
                    title="该批次无文件变更流水"
                    description="干跑预览或无新文件移动的批次不会产生可回滚的文件动作记录。"
                  />
                </div>
              ) : (
                <div className="list">
                  {runActions.map((act) => (
                    <div className="row" key={act.id}>
                      <div className="row-main">
                        <div className="row-title" style={{ flexWrap: 'wrap' }}>
                          <span className="badge mono">#{act.seq}</span>
                          <span className="badge b-accent">{act.action_type}</span>
                          <span className="badge">{act.status}</span>
                        </div>
                        <div className="t-meta mono" style={{ wordBreak: 'break-all' }}>
                          {act.old_name} → {act.new_name}
                        </div>
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </Panel>
          </div>

          <ConfirmDialog
            open={rollbackTarget !== null}
            title={`确认回滚批次 #${rollbackTarget?.id ?? ''} 的保留文件`}
            tone="danger"
            confirmLabel="确认执行有限回滚"
            busyLabel="正在逆序回滚…"
            busy={rollingBack}
            description={`将按审计流水逆序还原批次 #${rollbackTarget?.id ?? ''} 中所有已移动或重命名的保留文件。注意：已清理的垃圾文件不会从回收站恢复，且该操作受网盘限速保护。`}
            onCancel={() => {
              if (!rollingBack) setRollbackTarget(null);
            }}
            onConfirm={() => void handleConfirmRollback()}
          />
        </div>
      );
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
          title="日志流"
          badge={
            <span className="badge tnum">
              {filteredLogs.length} / {displayedSource.length}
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
              maxHeight: '38rem',
              minHeight: '14rem',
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
                  <span className="mono t-meta trunc" title={mod}>
                    {mod}
                  </span>
                  <span className="mono t-meta">{entry.run_id ? `#${entry.run_id}` : '—'}</span>
                  <span className="mono" style={{ fontSize: '0.8125rem', whiteSpace: 'pre' }}>
                    {entry.message}
                  </span>
                </li>
              );
            })}
            {!filteredLogs.length ? (
              <li className="t-meta" style={{ padding: '2.25rem 1rem', textAlign: 'center', border: 0 }}>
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
      </div>
    );
  };

  return (
    <div className="stack" data-testid="ops-page">
      <PageHeader title="日志与体检" meta={headerMeta} actions={headerActions} />
      {sectionTabsEl}
      {renderBody()}
    </div>
  );
}
