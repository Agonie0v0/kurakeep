import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import {
  ArrowDown,
  ArrowRight,
  FolderGit2,
  FolderOpen,
  History,
  Play,
  RefreshCw,
  RotateCcw,
  Save,
  Square,
  Terminal,
  TestTube2,
} from 'lucide-react';
import { DirPickerDialog } from '../components/DirPickerDialog';
import { useToast } from '../components/Toast';
import {
  Badge,
  Button,
  Callout,
  ConfirmDialog,
  EmptyState,
  InlineRow,
  PageHeader,
  Panel,
  ProgressBar,
  SectionTabs,
  Skeleton,
  StatusDot,
  TableWrap,
  Toggle,
  type BadgeVariant,
} from '../components/ui';
import { api } from '../lib/api';
import {
  cloneCategories,
  getCategoryColorMeta,
  pipelineLabel,
  scraperLabel,
  useCategories,
} from '../lib/categories';
import {
  formatDuration,
  formatShortTime,
  formatTimestamp,
  phaseLabel,
} from '../lib/format';
import '../styles/settings-anchor.css';
import '../styles/organize-workbench.css';
import type {
  CategoryConfig,
  EngineConfig,
  LogEntry,
  NavPage,
  PublicAppConfig,
  RunRecord,
  SystemStatus,
} from '../types/api';
import { RunsRollbackTab } from './ops/RunsRollbackTab';
import { CategorySection, type PickDirHandler } from './settings/CategorySection';
import {
  EngineCoreSection,
  EnginePolicySection,
} from './settings/EngineSection';
import {
  applyCategoriesSync,
  resolveFallbackCategories,
} from './settings/StorageSection';
import { Block, Divider, Field, TextInput } from './settings/fields';

export type AutoOrganizeTabId = 'run' | 'routes' | 'schedule' | 'runs';

export interface AutoOrganizePageProps {
  activeTab: AutoOrganizeTabId;
  onTabChange: (tab: AutoOrganizeTabId) => void;
  status: SystemStatus | null;
  liveLogs: LogEntry[];
  sseConnected: boolean;
  onTriggerRun: (dryRun: boolean) => Promise<void>;
  onCancelRun: () => Promise<void>;
  onNavigate: (page: NavPage, subTab?: string) => void;
  onRefreshAll: () => Promise<void>;
}

const RUN_STATUS_META: Record<string, [string, string]> = {
  completed: ['已完成', 'b-ok'],
  success: ['已完成', 'b-ok'],
  running: ['运行中', 'b-accent'],
  cancelled: ['已中止', 'b-warn'],
  failed: ['异常终止', 'b-danger'],
  error: ['异常终止', 'b-danger'],
};

function errMsg(err: unknown): string | undefined {
  return err instanceof Error ? err.message : undefined;
}

function normalizeLogLevel(raw: string): string {
  const upper = (raw || 'INFO').trim().toUpperCase();
  return upper === 'WARNING' ? 'WARN' : upper;
}

function logLevelBadgeVariant(level: string): BadgeVariant {
  switch (level) {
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

function triggerLabel(trigger: string): string {
  switch ((trigger || '').trim().toLowerCase()) {
    case 'scheduler':
    case 'schedule':
      return '定时巡检';
    case 'auto':
      return '自动整理';
    case 'offline_auto':
      return '离线自动';
    case 'telegram':
      return 'TG 触发';
    case 'inbox_organize':
      return '手动整理';
    case 'review_approve':
      return '待确认批准';
    case 'review_batch':
      return '批量批准';
    case 'manual':
      return '手动触发';
    default:
      return trigger || '手动触发';
  }
}

function runIngestedCount(run: RunRecord): number {
  if (typeof run.ingested_count === 'number') {
    return run.ingested_count;
  }
  if (run.category_counts) {
    const sum = Object.values(run.category_counts).reduce(
      (acc, n) => acc + (typeof n === 'number' ? n : 0),
      0,
    );
    if (sum > 0) return sum;
  }
  return (run.jav_count || 0) + (run.cn_count || 0);
}

function normalizeAppConfig(rawCfg: PublicAppConfig): PublicAppConfig {
  const normalizedCategories = cloneCategories(resolveFallbackCategories(rawCfg));
  return applyCategoriesSync(
    {
      ...rawCfg,
      engine: {
        ...rawCfg.engine,
        diagnostics_cache_min: rawCfg.engine?.diagnostics_cache_min ?? 30,
      },
    },
    normalizedCategories,
  );
}

function serializeRoutes(cfg: PublicAppConfig): string {
  const cats = resolveFallbackCategories(cfg);
  const synced = applyCategoriesSync(cfg, cats);
  return JSON.stringify({
    mixed_inbox: synced.mixed_inbox,
    jav_inbox: synced.jav_inbox,
    cn_inbox: synced.cn_inbox,
    jav_library: synced.jav_library,
    cn_library: synced.cn_library,
    categories: cats,
  });
}

function serializeEngine(engine: EngineConfig): string {
  return JSON.stringify({
    dry_run: Boolean(engine.dry_run),
    scheduler_enabled: Boolean(engine.scheduler_enabled),
    poll_seconds: engine.poll_seconds,
    min_video_mb: engine.min_video_mb,
    op_delay_min_sec: engine.op_delay_min_sec,
    op_delay_max_sec: engine.op_delay_max_sec,
    max_ops_per_run: engine.max_ops_per_run,
    max_items_per_run: engine.max_items_per_run,
    settle_minutes: engine.settle_minutes,
    blocked_source_policy: engine.blocked_source_policy ?? 'review',
    duplicate_intercept: Boolean(engine.duplicate_intercept),
    cross_run_backoff: Boolean(engine.cross_run_backoff),
    backoff_max_multiplier: engine.backoff_max_multiplier ?? 3,
    diagnostics_cache_min: engine.diagnostics_cache_min ?? 30,
    auto_organize_offline: Boolean(engine.auto_organize_offline),
  });
}

export function AutoOrganizePage({
  activeTab,
  onTabChange,
  status,
  liveLogs,
  sseConnected,
  onTriggerRun,
  onCancelRun,
  onNavigate,
  onRefreshAll,
}: AutoOrganizePageProps) {
  const toast = useToast();
  const { setCategories: syncGlobalCategories } = useCategories();

  const currentTab: AutoOrganizeTabId =
    activeTab === 'routes' || activeTab === 'schedule' || activeTab === 'runs'
      ? activeTab
      : 'run';

  const [config, setConfig] = useState<PublicAppConfig | null>(null);
  const [baselineConfig, setBaselineConfig] = useState<PublicAppConfig | null>(null);
  const [configLoading, setConfigLoading] = useState(true);
  const [configError, setConfigError] = useState('');

  const [recentRuns, setRecentRuns] = useState<RunRecord[]>([]);
  const [runsLoading, setRunsLoading] = useState(true);
  const [runsError, setRunsError] = useState('');

  const [runBusy, setRunBusy] = useState<'dry' | 'live' | 'cancel' | null>(null);
  const [confirmLiveOpen, setConfirmLiveOpen] = useState(false);

  const [schedulerSaving, setSchedulerSaving] = useState(false);
  const [schedulerOverride, setSchedulerOverride] = useState<boolean | null>(null);

  const [savingRoutes, setSavingRoutes] = useState(false);
  const [savingSchedule, setSavingSchedule] = useState(false);

  const [pickerTarget, setPickerTarget] = useState<{
    initialRef: string;
    label: string;
    onSelect: (ref: string) => void;
  } | null>(null);

  const [autoFollowLogs, setAutoFollowLogs] = useState(true);
  const logListRef = useRef<HTMLOListElement>(null);
  const prevRunningRef = useRef<boolean | null>(null);
  const prevLastRunAtRef = useRef<string | number | null | undefined>(undefined);
  const configReqSeqRef = useRef(0);
  const runsReqSeqRef = useRef(0);

  const loadConfig = useCallback(async () => {
    const seq = ++configReqSeqRef.current;
    setConfigLoading(true);
    setConfigError('');
    try {
      const raw = await api.getConfig();
      if (seq !== configReqSeqRef.current) return;
      const normalized = normalizeAppConfig(raw);
      setConfig(normalized);
      setBaselineConfig(normalizeAppConfig(raw));
    } catch (err) {
      if (seq !== configReqSeqRef.current) return;
      const msg = errMsg(err) ?? '无法获取系统配置';
      setConfigError(msg);
      toast.error('加载自动整理配置失败', msg);
    } finally {
      if (seq === configReqSeqRef.current) {
        setConfigLoading(false);
      }
    }
  }, [toast]);

  const loadRecentRuns = useCallback(async () => {
    const seq = ++runsReqSeqRef.current;
    setRunsLoading(true);
    setRunsError('');
    try {
      const res = await api.getRuns(5);
      if (seq !== runsReqSeqRef.current) return;
      setRecentRuns(Array.isArray(res.items) ? res.items.slice(0, 5) : []);
    } catch (err) {
      if (seq !== runsReqSeqRef.current) return;
      const msg = errMsg(err) ?? '无法获取运行记录';
      setRunsError(msg);
      toast.error('加载最近运行记录失败', msg);
    } finally {
      if (seq === runsReqSeqRef.current) {
        setRunsLoading(false);
      }
    }
  }, [toast]);

  useEffect(() => {
    void loadConfig();
  }, [loadConfig]);

  useEffect(() => {
    if (currentTab === 'run') {
      void loadRecentRuns();
    }
  }, [currentTab, loadRecentRuns]);

  useEffect(() => {
    if (!status) return;
    const finished = prevRunningRef.current === true && !status.running;
    const runAtChanged =
      prevLastRunAtRef.current !== undefined &&
      status.last_run_at !== prevLastRunAtRef.current;
    prevRunningRef.current = status.running;
    prevLastRunAtRef.current = status.last_run_at;
    if ((finished || runAtChanged) && currentTab === 'run') {
      void loadRecentRuns();
    }
  }, [status, currentTab, loadRecentRuns]);

  const recentLiveLogs = useMemo(() => liveLogs.slice(-30), [liveLogs]);
  const lastLogId = recentLiveLogs.at(-1)?.id;

  useEffect(() => {
    if (currentTab === 'run' && autoFollowLogs && logListRef.current) {
      logListRef.current.scrollTop = logListRef.current.scrollHeight;
    }
  }, [currentTab, autoFollowLogs, lastLogId, recentLiveLogs.length]);

  const routesDirty = Boolean(
    config &&
      baselineConfig &&
      serializeRoutes(config) !== serializeRoutes(baselineConfig),
  );

  const scheduleDirty = Boolean(
    config &&
      baselineConfig &&
      serializeEngine(config.engine) !== serializeEngine(baselineConfig.engine),
  );

  const isTabDirty =
    (currentTab === 'routes' && routesDirty) ||
    (currentTab === 'schedule' && scheduleDirty);

  const isRunning = Boolean(status?.running);
  const hasError = Boolean(status?.last_error);
  const unconfigured = status ? !status.configured : false;

  const processed = status?.processed ?? 0;
  const totalItems = status?.total ?? 0;
  const progressPct =
    totalItems > 0
      ? Math.min(100, Math.round((processed / totalItems) * 100))
      : isRunning
        ? 8
        : 0;

  const opsUsed = status?.ops_used ?? 0;
  const maxOps = status?.max_ops ?? 0;
  const opsPct =
    maxOps > 0 ? Math.min(100, Math.round((opsUsed / maxOps) * 100)) : 0;
  const opsTone: 'accent' | 'warn' | 'danger' =
    opsPct >= 90 ? 'danger' : opsPct >= 70 ? 'warn' : 'accent';

  const schedulerEnabled =
    schedulerOverride ??
    status?.scheduler_enabled ??
    config?.engine.scheduler_enabled ??
    false;

  const handleToggleScheduler = async (next: boolean) => {
    if (schedulerSaving) return;
    const wasScheduleDirty = scheduleDirty;
    setSchedulerSaving(true);
    setSchedulerOverride(next);
    try {
      const updated = await api.updateConfig({
        engine: { scheduler_enabled: next },
      });
      const nextBase = normalizeAppConfig(updated);
      const nextDraftEngine = normalizeAppConfig(updated).engine;
      setBaselineConfig(nextBase);
      setConfig((prevCfg) => {
        if (!prevCfg) return normalizeAppConfig(updated);
        return {
          ...prevCfg,
          engine: wasScheduleDirty
            ? {
                ...prevCfg.engine,
                scheduler_enabled: nextDraftEngine.scheduler_enabled,
              }
            : nextDraftEngine,
        };
      });
      toast.success(next ? '已开启后台定时巡检' : '已关闭后台定时巡检');
      await onRefreshAll();
    } catch (err) {
      toast.error('切换后台定时巡检失败', errMsg(err));
    } finally {
      setSchedulerOverride(null);
      setSchedulerSaving(false);
    }
  };

  const handleDryRun = async () => {
    setRunBusy('dry');
    try {
      await onTriggerRun(true);
      if (currentTab === 'run') {
        void loadRecentRuns();
      }
    } catch (err) {
      toast.error('触发试运行失败', errMsg(err));
    } finally {
      setRunBusy(null);
    }
  };

  const handleConfirmLiveRun = async () => {
    setRunBusy('live');
    try {
      await onTriggerRun(false);
      setConfirmLiveOpen(false);
      if (currentTab === 'run') {
        void loadRecentRuns();
      }
    } catch (err) {
      toast.error('触发正式整理失败', errMsg(err));
    } finally {
      setRunBusy(null);
    }
  };

  const handleCancelRun = async () => {
    setRunBusy('cancel');
    try {
      await onCancelRun();
      if (currentTab === 'run') {
        void loadRecentRuns();
      }
    } catch (err) {
      toast.error('中止整理失败', errMsg(err));
    } finally {
      setRunBusy(null);
    }
  };

  const handleDiscardRoutes = () => {
    if (!baselineConfig) return;
    const baseCats = cloneCategories(resolveFallbackCategories(baselineConfig));
    setConfig((prev) =>
      prev
        ? applyCategoriesSync(
            {
              ...prev,
              mixed_inbox: baselineConfig.mixed_inbox,
            },
            baseCats,
          )
        : normalizeAppConfig(baselineConfig),
    );
  };

  const handleSaveRoutes = async () => {
    if (!config || savingRoutes) return;
    setSavingRoutes(true);
    try {
      const categoriesPayload = resolveFallbackCategories(config);
      const syncedConfig = applyCategoriesSync(config, categoriesPayload);
      const updated = await api.updateConfig({
        mixed_inbox: syncedConfig.mixed_inbox.trim(),
        jav_inbox: syncedConfig.jav_inbox,
        cn_inbox: syncedConfig.cn_inbox,
        jav_library: syncedConfig.jav_library,
        cn_library: syncedConfig.cn_library,
        categories: categoriesPayload,
      });
      const savedNormalized = normalizeAppConfig(updated);
      const savedDraft = normalizeAppConfig(updated);
      const savedCategories = cloneCategories(
        resolveFallbackCategories(savedNormalized),
      );
      setBaselineConfig(savedNormalized);
      setConfig((prev) =>
        prev
          ? {
              ...savedDraft,
              engine: prev.engine,
            }
          : savedDraft,
      );
      syncGlobalCategories(savedCategories);
      await onRefreshAll();
      toast.success('路由与分类设置已保存');
    } catch (err) {
      toast.error('保存路由与分类失败', errMsg(err));
    } finally {
      setSavingRoutes(false);
    }
  };

  const handleDiscardSchedule = () => {
    if (!baselineConfig) return;
    setConfig((prev) =>
      prev
        ? {
            ...prev,
            engine: { ...baselineConfig.engine },
          }
        : normalizeAppConfig(baselineConfig),
    );
  };

  const handleSaveSchedule = async () => {
    if (!config || savingSchedule) return;
    setSavingSchedule(true);
    try {
      const updated = await api.updateConfig({
        engine: config.engine,
      });
      const savedNormalized = normalizeAppConfig(updated);
      const savedDraft = normalizeAppConfig(updated);
      setBaselineConfig(savedNormalized);
      setConfig((prev) =>
        prev
          ? {
              ...prev,
              engine: savedDraft.engine,
            }
          : savedDraft,
      );
      await onRefreshAll();
      toast.success('调度与风控设置已保存');
    } catch (err) {
      toast.error('保存调度与风控失败', errMsg(err));
    } finally {
      setSavingSchedule(false);
    }
  };

  const handlePickDir: PickDirHandler = useCallback(
    (fieldPath, label, options) => {
      if (!config) return;
      const hasSavedCreds =
        Boolean(status?.configured) ||
        (config.backend === 'cd2'
          ? Boolean(config.cd2_address?.trim())
          : Boolean(config.cookies_115_set));
      if (!hasSavedCreds) {
        toast.warning(
          '尚未配置存储凭据',
          '请先前往「系统设置 → 存储与刮削」配置并保存存储后端凭据后再浏览目录',
        );
        return;
      }
      const initialRef =
        options?.initialRef ??
        (fieldPath === 'mixed_inbox' ? config.mixed_inbox : '');
      const onSelect =
        options?.onSelected ??
        ((ref: string) => {
          if (fieldPath === 'mixed_inbox') {
            setConfig((prev) => (prev ? { ...prev, mixed_inbox: ref } : prev));
          }
        });
      setPickerTarget({ initialRef, label, onSelect });
    },
    [config, status?.configured, toast],
  );

  const allCategories = useMemo<CategoryConfig[]>(
    () => (config ? resolveFallbackCategories(config) : []),
    [config],
  );
  const enabledCategories = useMemo(
    () => allCategories.filter((c) => c.enabled),
    [allCategories],
  );

  const savedConfig = baselineConfig ?? config;
  const savedAllCategories = useMemo<CategoryConfig[]>(
    () => (savedConfig ? resolveFallbackCategories(savedConfig) : []),
    [savedConfig],
  );
  const savedEnabledCategories = useMemo(
    () => savedAllCategories.filter((c) => c.enabled),
    [savedAllCategories],
  );
  const savedDisabledCategoriesCount =
    savedAllCategories.length - savedEnabledCategories.length;

  const enginePill = (() => {
    if (isRunning) {
      return (
        <span className="ow-pill is-brand">
          <StatusDot tone="ok" live />
          运行中 · {phaseLabel(status?.phase ?? '')}
        </span>
      );
    }
    if (hasError) {
      return (
        <span className="ow-pill is-danger">
          <StatusDot tone="danger" />
          异常
        </span>
      );
    }
    if (unconfigured) {
      return (
        <span className="ow-pill is-warn">
          <StatusDot tone="warn" />
          待配置
        </span>
      );
    }
    return (
      <span className="ow-pill is-ok">
        <StatusDot tone="ok" />
        就绪
      </span>
    );
  })();

  const renderConfigStateFallback = () => {
    if (configLoading) {
      return (
        <div className="settings-grid-2">
          <Panel>
            <Skeleton size="title" width="sm" />
            <Skeleton size="panel" />
          </Panel>
          <Panel>
            <Skeleton size="title" width="sm" />
            <Skeleton size="tall" />
          </Panel>
        </div>
      );
    }
    return (
      <Panel>
        <EmptyState
          compact
          icon={<FolderGit2 size={20} />}
          title="配置加载失败"
          description={configError || '未能读取自动整理配置，请重试。'}
          actions={
            <Button size="sm" variant="primary" onClick={() => void loadConfig()}>
              <RefreshCw size={13} aria-hidden="true" />
              重新加载
            </Button>
          }
        />
      </Panel>
    );
  };

  return (
    <div
      className={`ow-page${isTabDirty ? ' is-dirty' : ''}`}
      data-testid="auto-organize-page"
    >
      <PageHeader
        title="自动整理"
        meta={isTabDirty ? '当前页签有未保存更改' : undefined}
      />

      <SectionTabs<AutoOrganizeTabId>
        id="auto-organize"
        label="自动整理工作台标签"
        active={currentTab}
        onChange={onTabChange}
        tabs={[
          {
            id: 'run',
            label: '执行与监控',
            dot: isRunning || hasError,
            dotTone: isRunning ? 'ok' : 'danger',
          },
          {
            id: 'routes',
            label: '路由与分类',
            dot: routesDirty,
            dotTone: 'warn',
          },
          {
            id: 'schedule',
            label: '调度与风控',
            dot: scheduleDirty,
            dotTone: 'warn',
          },
          {
            id: 'runs',
            label: '批次与回滚',
          },
        ]}
      />

      {currentTab === 'run' ? (
        <div className="stack" data-testid="auto-organize-run-tab">
          {/* 1. 自动整理控制面板 */}
          <Panel flush data-testid="auto-organize-control-panel">
            <div className="ow-control-head">
              <div className="ow-control-badges">
                {enginePill}
                <span className={`ow-pill ${sseConnected ? 'is-ok' : 'is-warn'}`}>
                  <StatusDot
                    tone={sseConnected ? 'ok' : 'warn'}
                    live={sseConnected}
                  />
                  {sseConnected ? 'SSE 实时连接' : 'SSE 重连中'}
                </span>
                <Badge variant={status?.dry_run ? 'warn' : 'ok'}>
                  {status ? (status.dry_run ? '试运行模式' : '正式整理模式') : '模式待获取'}
                </Badge>
              </div>

              <div className="ow-control-actions">
                {isRunning ? (
                  <Button
                    size="sm"
                    variant="danger"
                    loading={runBusy === 'cancel'}
                    disabled={runBusy !== null}
                    data-testid="auto-organize-cancel-btn"
                    onClick={() => void handleCancelRun()}
                  >
                    <Square size={13} aria-hidden="true" />
                    安全中止
                  </Button>
                ) : (
                  <>
                    <Button
                      size="sm"
                      loading={runBusy === 'dry'}
                      disabled={runBusy !== null}
                      data-testid="auto-organize-dry-btn"
                      onClick={() => void handleDryRun()}
                    >
                      <TestTube2 size={13} aria-hidden="true" />
                      试运行预览
                    </Button>
                    <Button
                      size="sm"
                      variant="primary"
                      loading={runBusy === 'live'}
                      disabled={runBusy !== null}
                      data-testid="auto-organize-live-btn"
                      onClick={() => setConfirmLiveOpen(true)}
                    >
                      <Play size={13} aria-hidden="true" />
                      立即执行正式整理
                    </Button>
                  </>
                )}
              </div>
            </div>

            {hasError || unconfigured ? (
              <div className="ow-control-alert u-grid u-gap-2">
                {hasError ? (
                  <Callout tone="danger" title="最近运行异常" role="alert">
                    {status?.last_error}
                  </Callout>
                ) : null}
                {unconfigured ? (
                  <Callout
                    tone="warn"
                    title="尚未配置存储后端"
                    actions={
                      <Button
                        size="sm"
                        onClick={() => onNavigate('settings', 'storage')}
                      >
                        前往存储设置
                      </Button>
                    }
                  >
                    请先在系统设置中完成存储连接配置并保存，再触发自动整理。
                  </Callout>
                ) : null}
              </div>
            ) : null}

            <div className="ow-control-metrics">
              <div className="ow-metric">
                <span className="ow-metric-label">下次调度时间</span>
                <span className="ow-metric-value mono">
                  {schedulerEnabled
                    ? status?.next_run_at
                      ? formatShortTime(status.next_run_at)
                      : '等待下次调度'
                    : '未启用定时'}
                </span>
              </div>

              <div className="ow-metric">
                <span className="ow-metric-label">上次运行时间</span>
                <span className="ow-metric-value mono">
                  {formatShortTime(status?.last_run_at)}
                </span>
              </div>

              <div className="ow-metric">
                <div className="ow-metric-head">
                  <span className="ow-metric-label">本轮风控配额</span>
                  <span className="t-meta mono tnum">
                    {opsUsed} / {maxOps > 0 ? maxOps : '∞'}
                  </span>
                </div>
                <div className="ow-quota-row">
                  <ProgressBar
                    value={opsPct}
                    tone={opsTone}
                    ariaLabel="本轮风控配额"
                  />
                </div>
              </div>

              <div className="ow-metric">
                <div className="ow-scheduler-wrap">
                  <Toggle
                    checked={schedulerEnabled}
                    disabled={schedulerSaving || (!status && !config)}
                    ariaLabel="后台定时巡检"
                    label="后台定时巡检"
                    description={
                      schedulerSaving
                        ? '正在保存…'
                        : schedulerEnabled
                          ? `每 ${savedConfig?.engine.poll_seconds ?? '—'}s 自动巡检`
                          : '当前仅手动触发'
                    }
                    onChange={(next) => void handleToggleScheduler(next)}
                  />
                </div>
              </div>
            </div>
          </Panel>

          {/* 2. 实时进度日志流 + 目录路由总览 */}
          <div className="ow-monitor-grid">
            <Panel
              title="实时执行进度与日志流"
              icon={<Terminal size={15} aria-hidden="true" />}
              badge={
                <Badge variant={isRunning ? 'brand' : 'neutral'}>
                  {phaseLabel(status?.phase ?? '')}
                </Badge>
              }
              actions={
                <Button
                  size="sm"
                  variant="ghost"
                  onClick={() => onNavigate('logs', 'logs')}
                >
                  运行日志
                  <ArrowRight size={13} aria-hidden="true" />
                </Button>
              }
              flush
            >
              <div className="ow-progress-section">
                <div className="ow-progress-head">
                  <span className="ow-progress-stage">
                    <StatusDot
                      tone={isRunning ? 'ok' : hasError ? 'danger' : 'neutral'}
                      live={isRunning}
                    />
                    {isRunning && status?.current_run_id
                      ? `批次 #${status.current_run_id} · ${phaseLabel(status.phase)}`
                      : `当前阶段：${phaseLabel(status?.phase ?? '')}`}
                  </span>
                  <span className="ow-progress-counts mono">
                    {processed} / {totalItems} ({progressPct}%)
                  </span>
                </div>
                <ProgressBar
                  value={progressPct}
                  tone={isRunning ? 'accent' : hasError ? 'danger' : 'ok'}
                  minVisible={isRunning}
                  ariaLabel="自动整理进度"
                />
              </div>

              <div className="ow-log-head" aria-hidden="true">
                <span>时间</span>
                <span>级别</span>
                <span>模块</span>
                <span>日志消息</span>
              </div>

              <ol
                ref={logListRef}
                className="ow-log-list"
                role="log"
                aria-label="最近 30 条实时日志"
                aria-live="off"
                data-testid="auto-organize-live-logs"
                onScroll={() => {
                  const el = logListRef.current;
                  if (
                    el &&
                    autoFollowLogs &&
                    el.scrollHeight - el.scrollTop - el.clientHeight > 32
                  ) {
                    setAutoFollowLogs(false);
                  }
                }}
              >
                {recentLiveLogs.length === 0 ? (
                  <li className="ow-log-empty">
                    <EmptyState
                      compact
                      icon={<Terminal size={18} />}
                      title="暂无实时日志流"
                      description="启动试运行或正式整理后，SSE 将在此处实时显示最近 30 条日志。"
                      actions={
                        <Button
                          size="sm"
                          onClick={() => onNavigate('logs', 'logs')}
                        >
                          查看完整运行日志
                        </Button>
                      }
                    />
                  </li>
                ) : (
                  recentLiveLogs.map((entry, idx) => {
                    const lvl = normalizeLogLevel(entry.level);
                    const mod = (entry.module || 'core').trim();
                    return (
                      <li
                        key={`${entry.id}-${idx}`}
                        className="ow-log-row"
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
                          <Badge variant={logLevelBadgeVariant(lvl)}>
                            {lvl}
                          </Badge>
                        </span>
                        <span className="mono t-meta trunc" title={mod}>
                          {mod}
                        </span>
                        <span className="ow-log-msg">
                          {entry.run_id ? `[#${entry.run_id}] ` : ''}
                          {entry.message}
                        </span>
                      </li>
                    );
                  })
                )}
              </ol>

              <div className="ow-log-foot">
                <span>展示最近 {recentLiveLogs.length} / 30 条实时日志</span>
                {!autoFollowLogs && recentLiveLogs.length > 0 ? (
                  <Button
                    size="xs"
                    variant="ghost"
                    onClick={() => setAutoFollowLogs(true)}
                  >
                    <ArrowDown size={13} aria-hidden="true" />
                    跳到最新
                  </Button>
                ) : null}
              </div>
            </Panel>

            <Panel
              title="自动整理目录路由总览"
              icon={<FolderGit2 size={15} aria-hidden="true" />}
              badge={
                savedConfig ? (
                  <Badge variant="neutral">
                    已启用 {savedEnabledCategories.length} / {savedAllCategories.length}
                  </Badge>
                ) : undefined
              }
              actions={
                <>
                  <Button
                    size="sm"
                    variant="secondary"
                    onClick={() => onNavigate('inbox', 'browse')}
                  >
                    打开手动整理
                  </Button>
                  <Button
                    size="sm"
                    variant="primary"
                    onClick={() => onTabChange('routes')}
                  >
                    编辑路由与分类
                  </Button>
                </>
              }
              flush
            >
              {configLoading && !savedConfig ? (
                <div className="panel-body">
                  <Skeleton size="row" />
                  <Skeleton size="row" />
                  <Skeleton size="row" />
                </div>
              ) : configError && !savedConfig ? (
                <div className="panel-body">
                  <EmptyState
                    compact
                    icon={<FolderGit2 size={18} />}
                    title="路由配置加载失败"
                    description={configError}
                    actions={
                      <Button size="sm" onClick={() => void loadConfig()}>
                        重试
                      </Button>
                    }
                  />
                </div>
              ) : savedConfig ? (
                <>
                  <div className="ow-route-list" data-testid="auto-organize-routes-overview">
                    <div className="ow-route-row">
                      <div className="ow-route-head">
                        <span className="ow-route-title">
                          <span
                            className="ow-route-dot"
                            style={{ backgroundColor: 'var(--accent)' }}
                            aria-hidden="true"
                          />
                          <span className="ow-route-name">混合收件箱</span>
                          <Badge variant="brand">默认统一入口</Badge>
                        </span>
                      </div>
                      <div className="ow-route-flow">
                        <span
                          className={
                            savedConfig.mixed_inbox
                              ? 'ow-route-path'
                              : 'ow-route-path is-missing'
                          }
                        >
                          {savedConfig.mixed_inbox || '未配置混合收件箱'}
                        </span>
                        <span className="ow-route-arrow" aria-hidden="true">
                          →
                        </span>
                        <span className="t-meta">按已启用分类顺序自动分流</span>
                      </div>
                    </div>

                    {savedEnabledCategories.length === 0 ? (
                      <div className="panel-body">
                        <EmptyState
                          compact
                          icon={<FolderGit2 size={18} />}
                          title="暂无已启用分类"
                          description="请前往「路由与分类」启用至少一个媒体分类管线。"
                          actions={
                            <Button
                              size="sm"
                              variant="primary"
                              onClick={() => onTabChange('routes')}
                            >
                              编辑路由与分类
                            </Button>
                          }
                        />
                      </div>
                    ) : (
                      savedEnabledCategories.map((cat) => {
                        const colorMeta = getCategoryColorMeta(cat.color);
                        const pipeSummary =
                          cat.pipeline === 'scrape' && cat.scraper
                            ? `${pipelineLabel(cat.pipeline)} · ${scraperLabel(cat.scraper)}`
                            : pipelineLabel(cat.pipeline);
                        const sourceInbox = cat.inbox_dir
                          ? cat.inbox_dir
                          : savedConfig.mixed_inbox
                            ? `${savedConfig.mixed_inbox} (混合分流)`
                            : '混合收件箱';
                        return (
                          <div key={cat.id} className="ow-route-row">
                            <div className="ow-route-head">
                              <span className="ow-route-title">
                                <span
                                  className="ow-route-dot"
                                  style={{ backgroundColor: colorMeta.dot }}
                                  aria-hidden="true"
                                />
                                <span className="ow-route-name">{cat.name}</span>
                                <span className="mono t-meta">{cat.id}</span>
                              </span>
                              <Badge variant="neutral">{pipeSummary}</Badge>
                            </div>
                            <div className="ow-route-flow">
                              <span className="ow-route-path">{sourceInbox}</span>
                              <span className="ow-route-arrow" aria-hidden="true">
                                →
                              </span>
                              <span
                                className={
                                  cat.library_dir
                                    ? 'ow-route-path'
                                    : 'ow-route-path is-missing'
                                }
                              >
                                {cat.library_dir || '未配置目标媒体库'}
                              </span>
                            </div>
                          </div>
                        );
                      })
                    )}
                  </div>
                  {savedDisabledCategoriesCount > 0 ? (
                    <div className="ow-route-foot">
                      <span>另有 {savedDisabledCategoriesCount} 个分类已停用</span>
                      <button
                        type="button"
                        className="text-button"
                        onClick={() => onTabChange('routes')}
                      >
                        管理全部路由
                      </button>
                    </div>
                  ) : null}
                </>
              ) : null}
            </Panel>
          </div>

          {/* 3. 最近 5 轮运行记录摘要 */}
          <Panel
            title="最近 5 轮运行记录摘要"
            icon={<History size={15} aria-hidden="true" />}
            actions={
              <>
                <Button
                  size="sm"
                  variant="ghost"
                  loading={runsLoading}
                  onClick={() => void loadRecentRuns()}
                >
                  <RefreshCw size={13} aria-hidden="true" />
                  刷新
                </Button>
                <Button
                  size="sm"
                  variant="secondary"
                  onClick={() => onTabChange('runs')}
                >
                  查看全部与回滚
                  <ArrowRight size={13} aria-hidden="true" />
                </Button>
              </>
            }
            flush
          >
            {runsLoading && recentRuns.length === 0 ? (
              <div className="panel-body">
                <Skeleton size="row" />
                <Skeleton size="row" />
                <Skeleton size="row" />
              </div>
            ) : runsError && recentRuns.length === 0 ? (
              <div className="panel-body">
                <EmptyState
                  compact
                  icon={<History size={18} />}
                  title="运行记录加载失败"
                  description={runsError}
                  actions={
                    <Button size="sm" onClick={() => void loadRecentRuns()}>
                      重试
                    </Button>
                  }
                />
              </div>
            ) : recentRuns.length === 0 ? (
              <div className="panel-body">
                <EmptyState
                  compact
                  icon={<History size={18} />}
                  title="暂无运行记录"
                  description="点击上方「试运行预览」或「立即执行正式整理」开始首轮执行。"
                />
              </div>
            ) : (
              <TableWrap>
                <table
                  className="ow-table"
                  data-testid="auto-organize-recent-runs"
                >
                  <thead>
                    <tr>
                      <th>批次</th>
                      <th>触发方式</th>
                      <th>状态</th>
                      <th>耗时</th>
                      <th>处理统计（入库 / 待确认 / 跳过）</th>
                    </tr>
                  </thead>
                  <tbody>
                    {recentRuns.slice(0, 5).map((run) => {
                      const [stText, stTone] =
                        RUN_STATUS_META[(run.status || '').toLowerCase()] ?? [
                          run.status || '未知',
                          'b-warn',
                        ];
                      const ingested = runIngestedCount(run);
                      const isDry = run.mode === 'dry_run';
                      return (
                        <tr key={run.id}>
                          <td>
                            <div className="u-flex u-items-center u-gap-2 u-wrap">
                              <span className="badge mono">#{run.id}</span>
                              <span className="t-meta mono tnum">
                                {formatShortTime(run.started_at)}
                              </span>
                            </div>
                          </td>
                          <td>
                            <div className="u-flex u-items-center u-gap-2 u-wrap">
                              <span>{triggerLabel(run.trigger)}</span>
                              <Badge variant={isDry ? 'warn' : 'neutral'}>
                                {isDry ? '试运行' : '正式'}
                              </Badge>
                            </div>
                          </td>
                          <td>
                            <span className={`badge ${stTone}`}>{stText}</span>
                          </td>
                          <td className="mono tnum t-meta">
                            {run.status === 'running'
                              ? '进行中'
                              : formatDuration(run.started_at, run.finished_at)}
                          </td>
                          <td>
                            <div className="ow-run-stats mono">
                              <span>入库 {ingested}</span>
                              <span>待确认 {run.review_count}</span>
                              <span>跳过 {run.skipped_count}</span>
                            </div>
                            {run.error_msg ? (
                              <div className="t-meta u-danger u-break-word u-mt-1">
                                {run.error_msg}
                              </div>
                            ) : null}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </TableWrap>
            )}
          </Panel>
        </div>
      ) : null}

      {currentTab === 'routes' ? (
        <div className="ow-routes-stack" data-testid="auto-organize-routes-tab">
          <div className="ow-toolbar">
            <div className="ow-toolbar-group">
              {config ? (
                <Badge variant="brand">
                  {config.backend === '115' ? '115 网盘' : 'CloudDrive2'}
                </Badge>
              ) : null}
              {config ? (
                <Badge variant="neutral">
                  已启用 {enabledCategories.length} / {allCategories.length} 个分类
                </Badge>
              ) : null}
              {routesDirty ? (
                <Badge variant="warn">有未保存的路由与分类更改</Badge>
              ) : (
                <span className="t-meta">所有路由与分类配置已同步</span>
              )}
            </div>

            <div className="ow-toolbar-group">
              {routesDirty ? (
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={savingRoutes}
                  onClick={handleDiscardRoutes}
                >
                  <RotateCcw size={14} aria-hidden="true" />
                  还原
                </Button>
              ) : null}
              <Button
                size="sm"
                variant="primary"
                loading={savingRoutes}
                disabled={!config || !routesDirty}
                data-testid="auto-organize-save-routes"
                onClick={() => void handleSaveRoutes()}
              >
                <Save size={14} aria-hidden="true" />
                保存路由与分类
              </Button>
            </div>
          </div>

          {config ? (
            <Panel>
              <Block
                title="混合收件箱"
                hint="未分类文件统一入口，将按下方分类识别规则与顺序自动分流"
              >
                <div className="field-grid">
                  <div className="field-span-2">
                    <Field label="混合收件箱目录" htmlFor="ow-route-mixed-inbox">
                      <InlineRow gap="2">
                        <TextInput
                          id="ow-route-mixed-inbox"
                          type="text"
                          mono
                          value={config.mixed_inbox}
                          onChange={(e) =>
                            setConfig((prev) =>
                              prev
                                ? { ...prev, mixed_inbox: e.target.value }
                                : prev,
                            )
                          }
                          placeholder="/downloads/mixed"
                        />
                        <Button
                          size="sm"
                          onClick={() =>
                            handlePickDir('mixed_inbox', '混合收件箱', {
                              initialRef: config.mixed_inbox,
                              onSelected: (ref) =>
                                setConfig((prev) =>
                                  prev ? { ...prev, mixed_inbox: ref } : prev,
                                ),
                            })
                          }
                        >
                          <FolderOpen size={14} aria-hidden="true" />
                          浏览
                        </Button>
                      </InlineRow>
                    </Field>
                  </div>
                </div>
              </Block>

              <Divider />

              <CategorySection
                categories={allCategories}
                onChange={(nextCats) =>
                  setConfig((prev) =>
                    prev ? applyCategoriesSync(prev, nextCats) : prev,
                  )
                }
                onPickDir={handlePickDir}
              />
            </Panel>
          ) : (
            renderConfigStateFallback()
          )}
        </div>
      ) : null}

      {currentTab === 'schedule' ? (
        <div
          className="ow-schedule-stack"
          data-testid="auto-organize-schedule-tab"
        >
          <div className="ow-toolbar">
            <div className="ow-toolbar-group">
              {config ? (
                <>
                  <Badge variant={config.engine.dry_run ? 'warn' : 'ok'}>
                    {config.engine.dry_run ? '默认试运行' : '正式整理'}
                  </Badge>
                  <Badge
                    variant={
                      config.engine.scheduler_enabled ? 'ok' : 'neutral'
                    }
                  >
                    {config.engine.scheduler_enabled
                      ? `每 ${config.engine.poll_seconds}s 巡检`
                      : '手动触发'}
                  </Badge>
                </>
              ) : null}
              {scheduleDirty ? (
                <Badge variant="warn">有未保存的调度与风控更改</Badge>
              ) : (
                <span className="t-meta">调度与风控参数已同步</span>
              )}
            </div>

            <div className="ow-toolbar-group">
              {scheduleDirty ? (
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={savingSchedule}
                  onClick={handleDiscardSchedule}
                >
                  <RotateCcw size={14} aria-hidden="true" />
                  还原
                </Button>
              ) : null}
              <Button
                size="sm"
                variant="primary"
                loading={savingSchedule}
                disabled={!config || !scheduleDirty}
                data-testid="auto-organize-save-schedule"
                onClick={() => void handleSaveSchedule()}
              >
                <Save size={14} aria-hidden="true" />
                保存调度与风控
              </Button>
            </div>
          </div>

          {config ? (
            <div className="settings-grid-2 ow-schedule-grid">
              <Panel>
                <EngineCoreSection config={config} onChange={setConfig} />
              </Panel>
              <Panel>
                <EnginePolicySection config={config} onChange={setConfig} />
              </Panel>
            </div>
          ) : (
            renderConfigStateFallback()
          )}
        </div>
      ) : null}

      {currentTab === 'runs' ? (
        <RunsRollbackTab
          status={status}
          isRunning={isRunning}
          onCancelRun={onCancelRun}
          onTriggerRun={onTriggerRun}
          onOpenRunLogs={() => onNavigate('logs', 'logs')}
          onRefreshAll={onRefreshAll}
        />
      ) : null}

      {currentTab === 'routes' && routesDirty ? (
        <div className="kk-dirty-bar" role="region" aria-label="未保存的路由与分类更改">
          <span className="kk-dirty-bar-text">路由与分类有未保存更改</span>
          <div className="kk-dirty-bar-actions">
            <Button
              size="sm"
              variant="secondary"
              disabled={savingRoutes}
              onClick={handleDiscardRoutes}
            >
              <RotateCcw size={14} aria-hidden="true" />
              还原
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={savingRoutes}
              onClick={() => void handleSaveRoutes()}
            >
              <Save size={14} aria-hidden="true" />
              保存路由与分类
            </Button>
          </div>
        </div>
      ) : null}

      {currentTab === 'schedule' && scheduleDirty ? (
        <div className="kk-dirty-bar" role="region" aria-label="未保存的调度与风控更改">
          <span className="kk-dirty-bar-text">调度与风控有未保存更改</span>
          <div className="kk-dirty-bar-actions">
            <Button
              size="sm"
              variant="secondary"
              disabled={savingSchedule}
              onClick={handleDiscardSchedule}
            >
              <RotateCcw size={14} aria-hidden="true" />
              还原
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={savingSchedule}
              onClick={() => void handleSaveSchedule()}
            >
              <Save size={14} aria-hidden="true" />
              保存调度与风控
            </Button>
          </div>
        </div>
      ) : null}

      <ConfirmDialog
        open={confirmLiveOpen}
        title="确认立即执行正式整理"
        tone="warning"
        confirmLabel="立即执行"
        busyLabel="正在启动…"
        busy={runBusy === 'live'}
        description="确定立即执行一次正式整理吗？引擎将扫描所有已启用收件箱并执行识别、刮削、重命名与云端入库操作。"
        onCancel={() => {
          if (runBusy !== 'live') setConfirmLiveOpen(false);
        }}
        onConfirm={() => void handleConfirmLiveRun()}
      />

      {config ? (
        <DirPickerDialog
          open={pickerTarget !== null}
          title={pickerTarget ? `选择${pickerTarget.label}` : '选择目录'}
          initialRef={pickerTarget ? pickerTarget.initialRef : ''}
          backend={config.backend}
          onClose={() => setPickerTarget(null)}
          onSelect={(ref) => {
            if (!pickerTarget) return;
            pickerTarget.onSelect(ref);
            setPickerTarget(null);
          }}
        />
      ) : null}
    </div>
  );
}

export default AutoOrganizePage;
