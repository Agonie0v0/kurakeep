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
  Check,
  Clock3,
  FolderCheck,
  FolderGit2,
  History,
  Inbox,
  Layers,
  Play,
  RefreshCw,
  RotateCcw,
  Save,
  ScanEye,
  SlidersHorizontal,
  Sparkles,
  Square,
  Terminal,
  Tv,
} from 'lucide-react';
import { DirPickerDialog } from '../components/DirPickerDialog';
import { useToast } from '../components/Toast';
import {
  Badge,
  Button,
  Callout,
  ConfirmDialog,
  EmptyState,
  PageHeader,
  Panel,
  SectionTabs,
  Skeleton,
  StatusDot,
  TableWrap,
  Toggle,
} from '../components/ui';
import { changedFields } from '../lib/changedFields';
import { api } from '../lib/api';
import { notifyConfigUpdated, onConfigUpdated } from '../lib/configSync';
import {
  cloneCategories,
  getCategoryColorMeta,
  useCategories,
} from '../lib/categories';
import {
  formatDuration,
  formatShortTime,
  formatTimestamp,
  phaseLabel,
} from '../lib/format';
import {
  logLevelBadgeVariant,
  mergeAndSortLogs,
  normalizeLogLevel,
} from '../lib/logs';
import '../styles/settings-anchor.css';
import '../styles/organize-progress.css';
import '../styles/organize-workbench.css';
import type {
  CategoryConfig,
  LogEntry,
  NavPage,
  OrganizeTabId,
  PublicAppConfig,
  RegisterDirtyGuard,
  RunRecord,
  SystemStatus,
} from '../types/api';
import ArticlePage from './ArticlePage';
import { InboxPage } from './InboxPage';
import { RunsRollbackTab } from './ops/RunsRollbackTab';
import './settings/setup.css';
import {
  EngineCoreSection,
  EngineDeadlinkSection,
  EnginePolicySection,
} from './settings/EngineSection';
import {
  applyCategoriesSync,
  resolveFallbackCategories,
  hasDriveAccess,
  hasOrganizingFolders,
  OrganizingFolders,
  type PickDirHandler,
} from './settings/StorageSection';

export type AutoOrganizeTabId = OrganizeTabId;

export interface AutoOrganizePageProps {
  activeTab: OrganizeTabId;
  initialInboxMode?: 'browse' | 'manual';
  onTabChange: (tab: OrganizeTabId) => void;
  status: SystemStatus | null;
  liveLogs: LogEntry[];
  sseConnected: boolean;
  onTriggerRun: (dryRun: boolean) => Promise<void>;
  onCancelRun: () => Promise<void>;
  onNavigate: (page: NavPage, subTab?: string) => void;
  onRefreshAll: () => Promise<void>;
  counts?: { pendingCount?: number; learnCount?: number };
  onPendingCountChange?: (count: number) => void;
  onLearnCountChange?: (count: number) => void;
  refreshNonce?: number;
  registerDirtyGuard?: RegisterDirtyGuard;
}

const RUN_STATUS_META: Record<string, [string, string]> = {
  completed: ['已完成', 'b-ok'],
  success: ['已完成', 'b-ok'],
  running: ['运行中', 'b-accent'],
  cancelled: ['已中止', 'b-warn'],
  failed: ['异常终止', 'b-danger'],
  error: ['异常终止', 'b-danger'],
};

const PIPELINE_STAGES = [
  { id: 'inbox', label: '收件箱', sub: '浏览待整理文件', Icon: Inbox, page: 'organize', tab: 'inbox' },
  { id: 'clean', label: '文件识别', sub: '识别词与命名规则', Icon: Sparkles, page: 'rules', tab: 'words' },
  { id: 'fuse', label: '信息刮削', sub: '刮削源与优先级', Icon: Layers, page: 'settings', tab: 'scraper' },
  { id: 'archive', label: '分类归档', sub: '收件箱与分类目录', Icon: FolderCheck, page: 'settings', tab: 'storage&sub=routes' },
  { id: 'strm', label: '播放同步', sub: '查看 STRM 同步状态', Icon: Tv, page: 'strm', tab: 'sync' },
] as const;

function resolvePipelineStageIndex(status: SystemStatus | null): number {
  if (!status?.running) return -1;
  switch ((status.phase || '').trim().toLowerCase()) {
    case 'scanning':
      return 0;
    case 'cleaning':
      return 1;
    case 'scraping':
    case 'cover':
      return 2;
    case 'organizing':
    case 'rollback':
    case 'purge':
    case 'cancelling':
      return 3;
    case 'strm':
    case 'strm_sync':
    case 'maintenance':
      return 4;
    default:
      return 0;
  }
}

function SegmentedRoutePath({ path, className = 'ow-route-path' }: { path: string; className?: string }) {
  const trimmed = path.replace(/[\\/]+$/, '');
  const slashIdx = Math.max(trimmed.lastIndexOf('/'), trimmed.lastIndexOf('\\'));
  if (slashIdx < 0) {
    return <span className={className} title={path}>{path}</span>;
  }
  const parent = trimmed.slice(0, slashIdx + 1);
  const leaf = trimmed.slice(slashIdx + 1);
  return (
    <span className={`${className} prism-path-seg`} title={path}>
      <span className="prism-path-parent">{parent}</span>
      <span className="prism-path-leaf">{leaf}</span>
    </span>
  );
}

function errMsg(err: unknown): string | undefined {
  return err instanceof Error ? err.message : undefined;
}

function triggerLabel(trigger: string): string {
  switch ((trigger || '').trim().toLowerCase()) {
    case 'scheduler':
    case 'schedule':
      return '定时整理';
    case 'auto':
      return '自动整理';
    case 'offline_auto':
      return '离线下载完成';
    case 'telegram':
      return 'Telegram';
    case 'inbox_organize':
      return '手动整理';
    case 'review_approve':
      return '待确认批准';
    case 'review_batch':
      return '批量批准';
    case 'manual':
      return '手动';
    default:
      return trigger || '手动';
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
      deadlink: {
        enabled: Boolean(rawCfg.deadlink?.enabled),
        interval_days: rawCfg.deadlink?.interval_days ?? 7,
        batch_limit: rawCfg.deadlink?.batch_limit ?? 50,
      },
    },
    normalizedCategories,
  );
}

function editableRoutes(cfg: PublicAppConfig) {
  const cats = resolveFallbackCategories(cfg);
  const synced = applyCategoriesSync(cfg, cats);
  return {
    mixed_inbox: synced.mixed_inbox,
    article: synced.article,
    jav_inbox: synced.jav_inbox,
    cn_inbox: synced.cn_inbox,
    jav_library: synced.jav_library,
    cn_library: synced.cn_library,
    categories: cats,
  };
}

export function AutoOrganizePage({
  activeTab,
  initialInboxMode,
  onTabChange,
  status,
  liveLogs,
  sseConnected,
  onTriggerRun,
  onCancelRun,
  onNavigate,
  onRefreshAll,
  counts,
  onPendingCountChange,
  onLearnCountChange,
  refreshNonce = 0,
  registerDirtyGuard,
}: AutoOrganizePageProps) {
  const toast = useToast();
  const { setCategories: syncGlobalCategories } = useCategories();

  const currentTab: OrganizeTabId =
    activeTab === 'inbox' ||
    activeTab === 'routes' ||
    activeTab === 'schedule' ||
    activeTab === 'article' ||
    activeTab === 'runs'
      ? activeTab
      : 'run';

  const [inboxMode, setInboxMode] = useState<'browse' | 'manual'>(
    initialInboxMode ?? 'browse',
  );
  useEffect(() => {
    if (currentTab === 'inbox') {
      setInboxMode(initialInboxMode ?? 'browse');
    }
  }, [currentTab, initialInboxMode]);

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
  const [initialRunLogs, setInitialRunLogs] = useState<LogEntry[]>([]);
  const logListRef = useRef<HTMLOListElement>(null);
  const prevRunningRef = useRef<boolean | null>(null);
  const prevLastRunAtRef = useRef<string | number | null | undefined>(undefined);
  const configReqSeqRef = useRef(0);
  const runsReqSeqRef = useRef(0);
  const runLogsReqSeqRef = useRef(0);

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
    if (currentTab !== 'run') return;
    const seq = ++runLogsReqSeqRef.current;
    void api
      .getLogs({ limit: 100 })
      .then((res) => {
        if (seq !== runLogsReqSeqRef.current) return;
        setInitialRunLogs(Array.isArray(res.items) ? res.items : []);
      })
      .catch(() => {
        // Ignore initial log preload failure; SSE liveLogs will still render
      });
  }, [currentTab]);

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

  const recentLiveLogs = useMemo(
    () => mergeAndSortLogs(initialRunLogs, liveLogs, 100),
    [initialRunLogs, liveLogs],
  );
  const lastLogId = recentLiveLogs.at(-1)?.id;

  useEffect(() => {
    if (currentTab === 'run' && autoFollowLogs && logListRef.current) {
      logListRef.current.scrollTop = logListRef.current.scrollHeight;
    }
  }, [currentTab, autoFollowLogs, lastLogId, recentLiveLogs.length]);

  const routeChanges = config && baselineConfig
    ? changedFields(editableRoutes(baselineConfig), editableRoutes(config))
    : {};
  const routesDirty = Object.keys(routeChanges).length > 0;

  const engineChanges = config && baselineConfig ? changedFields(baselineConfig.engine, config.engine) : {};
  const deadlinkChanges =
    config && baselineConfig
      ? changedFields(
          baselineConfig.deadlink ?? { enabled: false, interval_days: 7, batch_limit: 50 },
          config.deadlink ?? { enabled: false, interval_days: 7, batch_limit: 50 },
        )
      : {};
  const scheduleDirty =
    Object.keys(engineChanges).length > 0 || Object.keys(deadlinkChanges).length > 0;
  const startsSchedule = Boolean(engineChanges.scheduler_enabled ||
    (config?.engine.scheduler_enabled && engineChanges.dry_run === false));

  const anyDirty = routesDirty || scheduleDirty;
  const savingAny = savingRoutes || savingSchedule;

  const routesDirtyRef = useRef(routesDirty);
  routesDirtyRef.current = routesDirty;
  const scheduleDirtyRef = useRef(scheduleDirty);
  scheduleDirtyRef.current = scheduleDirty;
  const savingRoutesRef = useRef(savingRoutes);
  savingRoutesRef.current = savingRoutes;
  const savingScheduleRef = useRef(savingSchedule);
  savingScheduleRef.current = savingSchedule;

  useEffect(() => {
    if (!registerDirtyGuard) return;
    return registerDirtyGuard(
      'organize',
      () => routesDirtyRef.current || scheduleDirtyRef.current,
    );
  }, [registerDirtyGuard]);

  useEffect(() => {
    return onConfigUpdated((source) => {
      if (
        source === 'auto-organize' ||
        routesDirtyRef.current ||
        scheduleDirtyRef.current ||
        savingRoutesRef.current ||
        savingScheduleRef.current
      ) {
        return;
      }
      void loadConfig();
    });
  }, [loadConfig]);

  const isRunning = Boolean(status?.running);
  const hasError = Boolean(status?.last_error);
  const isCancelling = isRunning && (status?.phase || '').trim().toLowerCase() === 'cancelling';
  const activePipelineIdx = resolvePipelineStageIndex(status);

  const stepCurrent = status?.step_current ?? 0;
  const stepTotal = status?.step_total ?? 0;
  const processed = status?.processed ?? 0;
  const totalItems = status?.total ?? 0;
  const hasStepProgress = stepTotal > 0;
  const progressCurrent = hasStepProgress ? stepCurrent : processed;
  const progressTotal = hasStepProgress ? stepTotal : totalItems;
  const progressPct =
    progressTotal > 0
      ? Math.min(100, Math.round((progressCurrent / progressTotal) * 100))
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
    if (schedulerSaving || (next && (routesDirty || scheduleDirty))) return;
    const wasScheduleDirty = scheduleDirty;
    setSchedulerSaving(true);
    setSchedulerOverride(next);
    try {
      const updated = await api.updateConfig({
        engine: { scheduler_enabled: next },
      });
      const nextBase = normalizeAppConfig(updated);
      const nextDraftEngine = nextBase.engine;
      setBaselineConfig(nextBase);
      setConfig((prevCfg) => {
        if (!prevCfg) return nextBase;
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
      toast.success(next ? '已开启定时整理' : '已关闭定时整理');
      notifyConfigUpdated('auto-organize');
      await onRefreshAll();
    } catch (err) {
      toast.error('切换定时整理失败', errMsg(err));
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
      toast.error('预览失败', errMsg(err));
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
      toast.error('开始整理失败', errMsg(err));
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
              article: baselineConfig.article,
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
      const updated = await api.updateConfig({
        ...routeChanges,
        mixed_inbox: routeChanges.mixed_inbox?.trim(),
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
              engine: { ...savedDraft.engine, ...engineChanges },
              deadlink: savedDraft.deadlink
                ? { ...savedDraft.deadlink, ...deadlinkChanges }
                : prev.deadlink,
            }
          : savedDraft,
      );
      syncGlobalCategories(savedCategories);
      notifyConfigUpdated('auto-organize');
      await onRefreshAll();
      toast.success('分类路由已保存');
    } catch (err) {
      toast.error('保存分类路由失败', errMsg(err));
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
            deadlink: baselineConfig.deadlink ? { ...baselineConfig.deadlink } : prev.deadlink,
          }
        : normalizeAppConfig(baselineConfig),
    );
  };

  const handleSaveSchedule = async () => {
    if (!config || savingSchedule) return;
    if (routesDirty && startsSchedule) {
      toast.warning('请先保存分类路由');
      onTabChange('routes');
      return;
    }
    setSavingSchedule(true);
    try {
      const updated = await api.updateConfig({
        ...(Object.keys(engineChanges).length > 0 ? { engine: engineChanges } : {}),
        ...(Object.keys(deadlinkChanges).length > 0 ? { deadlink: deadlinkChanges } : {}),
      });
      const savedNormalized = normalizeAppConfig(updated);
      const savedDraft = normalizeAppConfig(updated);
      setBaselineConfig(savedNormalized);
      setConfig((prev) =>
        prev
          ? {
              ...prev,
              engine: savedDraft.engine,
              deadlink: savedDraft.deadlink,
            }
          : savedDraft,
      );
      notifyConfigUpdated('auto-organize');
      await onRefreshAll();
      toast.success('定时计划已保存');
    } catch (err) {
      toast.error('保存定时计划失败', errMsg(err));
    } finally {
      setSavingSchedule(false);
    }
  };

  const handleDiscardAll = () => {
    if (!baselineConfig) return;
    const baseNormalized = normalizeAppConfig(baselineConfig);
    setConfig(baseNormalized);
  };

  const handleSaveAll = async () => {
    if (!config || savingAny) return;
    if (routesDirty && !scheduleDirty) {
      await handleSaveRoutes();
      return;
    }
    if (scheduleDirty && !routesDirty) {
      await handleSaveSchedule();
      return;
    }
    if (!routesDirty && !scheduleDirty) return;
    setSavingRoutes(true);
    setSavingSchedule(true);
    try {
      const updated = await api.updateConfig({
        ...routeChanges,
        mixed_inbox: routeChanges.mixed_inbox?.trim(),
        ...(Object.keys(engineChanges).length > 0 ? { engine: engineChanges } : {}),
        ...(Object.keys(deadlinkChanges).length > 0 ? { deadlink: deadlinkChanges } : {}),
      });
      const savedNormalized = normalizeAppConfig(updated);
      const savedCategories = cloneCategories(
        resolveFallbackCategories(savedNormalized),
      );
      setBaselineConfig(savedNormalized);
      setConfig(normalizeAppConfig(updated));
      syncGlobalCategories(savedCategories);
      notifyConfigUpdated('auto-organize');
      await onRefreshAll();
      toast.success('分类路由与定时计划已保存');
    } catch (err) {
      toast.error('保存配置失败', errMsg(err));
    } finally {
      setSavingRoutes(false);
      setSavingSchedule(false);
    }
  };

  const handlePickDir: PickDirHandler = useCallback(
    (fieldPath, label, options) => {
      if (!config) return;
      if (!hasDriveAccess(config)) {
        toast.warning('请先在系统设置中连接云盘或选择本地目录');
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
    [config, toast],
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
  const needsDrive = savedConfig && !hasDriveAccess(savedConfig);
  const needsFolders = savedConfig && !hasOrganizingFolders(savedConfig);
  const canStart = Boolean(savedConfig && !needsDrive && !needsFolders && status && !isRunning);
  const needsSave = routesDirty || scheduleDirty;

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

  if (currentTab === 'inbox') {
    return (
      <div className="ow-page" data-testid="organize-inbox-tab">
        <InboxPage
          activeSubTab={inboxMode}
          onTabChange={(tab) => {
            if (tab === 'browse' || tab === 'manual') {
              setInboxMode(tab);
              onNavigate('organize', tab === 'manual' ? 'manual' : 'inbox');
            }
          }}
          counts={counts}
          onNavigate={onNavigate}
          onPendingCountChange={onPendingCountChange}
          onLearnCountChange={onLearnCountChange}
          status={status}
          liveLogs={liveLogs}
          sseConnected={sseConnected}
          onCancelRun={onCancelRun}
          refreshNonce={refreshNonce}
        />
      </div>
    );
  }

  return (
    <div
      className={`ow-page${anyDirty ? ' is-dirty' : ''}`}
      data-testid="auto-organize-page"
    >
      <PageHeader
        title="自动整理"
        actions={
          <>
            <Button
              size="sm"
              variant="secondary"
              onClick={() => onNavigate('settings', 'storage&sub=routes')}
            >
              <SlidersHorizontal size={13} aria-hidden="true" />
              收件箱与分类目录
            </Button>
            <Button
              size="sm"
              variant="secondary"
              onClick={() => onNavigate('settings', 'organize')}
            >
              <Clock3 size={13} aria-hidden="true" />
              自动整理策略
            </Button>
          </>
        }
        views={
          <SectionTabs<OrganizeTabId>
            id="organize"
            label="自动整理"
            active={currentTab === 'runs' ? 'runs' : 'run'}
            onChange={onTabChange}
            tabs={[
              {
                id: 'run',
                label: '执行概览',
                dot: isRunning || hasError,
                dotTone: isRunning ? 'ok' : 'danger',
              },
              {
                id: 'runs',
                label: '整理记录',
              },
            ]}
          />
        }
      />

      {currentTab === 'run' ? (
        <div className="stack ow-run-view" data-testid="auto-organize-run-tab">
          <Panel flush className="ow-lens-panel" data-testid="auto-organize-control-panel">
            <div className="ow-control-head">
              <div className="ow-control-badges">
                <StatusDot tone={isRunning ? 'ok' : hasError ? 'danger' : 'neutral'} live={isRunning} />
                {isRunning
                  ? status?.phase === 'cancelling'
                    ? '正在停止…'
                    : status?.current_run_id === 0 && status?.active_task
                      ? `正在执行 ${status.active_task}`
                      : phaseLabel(status?.phase ?? '')
                  : needsDrive ? '请先连接存储'
                  : needsFolders ? '请选择收件箱和存放目录'
                  : !status || !savedConfig ? '正在读取设置…'
                  : needsSave ? '请先保存更改'
                  : '整理收件箱'}
                {isRunning && status?.detail ? (
                  <span className="t-meta" title={status.detail}>
                    · {status.detail}
                  </span>
                ) : null}
                {!sseConnected && isRunning && <Badge variant="warn">正在重新连接</Badge>}
              </div>

              <div className="ow-control-actions">
                {isRunning ? (
                  status?.cancellable !== false ? (
                    <Button
                      size="sm"
                      variant="danger"
                      loading={runBusy === 'cancel'}
                      disabled={runBusy !== null || status?.phase === 'cancelling'}
                      data-testid="auto-organize-cancel-btn"
                      onClick={() => void handleCancelRun()}
                    >
                      <Square size={13} aria-hidden="true" />
                      {status?.phase === 'cancelling'
                        ? '正在停止…'
                        : status?.current_run_id === 0 && status?.active_task
                          ? `停止${status.active_task}`
                          : '停止整理'}
                    </Button>
                  ) : (
                    <Badge variant="warn">
                      正在执行{status?.active_task ? ` ${status.active_task}` : '后台维护'}…
                    </Badge>
                  )
                ) : needsDrive ? (
                  <Button variant="primary" onClick={() => onNavigate('settings', 'storage')}>连接存储</Button>
                ) : needsFolders && !needsSave ? (
                  <Button variant="primary" onClick={() => onNavigate('settings', 'storage&sub=routes')}>
                    收件箱与分类目录
                  </Button>
                ) : needsSave ? (
                  <Button variant="primary" onClick={() => onTabChange(routesDirty ? 'routes' : 'schedule')}>
                    {routesDirty ? '分类路由' : '定时计划'}
                  </Button>
                ) : (
                  <>
                    <Button
                      size="sm"
                      variant="primary"
                      loading={runBusy === 'dry'}
                      disabled={!canStart || runBusy !== null}
                      data-testid="auto-organize-dry-btn"
                      onClick={() => void handleDryRun()}
                    >
                      <ScanEye size={13} aria-hidden="true" />
                      预览整理
                    </Button>
                    <Button
                      size="sm"
                      loading={runBusy === 'live'}
                      disabled={!canStart || runBusy !== null}
                      data-testid="auto-organize-live-btn"
                      onClick={() => setConfirmLiveOpen(true)}
                    >
                      <Play size={13} aria-hidden="true" />
                      开始整理
                    </Button>
                  </>
                )}
              </div>
            </div>

            {hasError && (
              <div className="ow-control-alert">
                <Callout tone="danger" title="上次整理失败" role="alert">{status?.last_error}</Callout>
              </div>
            )}

            <div className="ow-control-metrics">
              <div className="ow-metric">
                <span className="ow-metric-label">下次整理</span>
                <span className="ow-metric-value mono">
                  {schedulerEnabled
                    ? status?.next_run_at
                      ? formatShortTime(status.next_run_at)
                      : '等待安排'
                    : '未开启'}
                </span>
              </div>

              <div className="ow-metric">
                <span className="ow-metric-label">上次整理</span>
                <span className="ow-metric-value mono">
                  {formatShortTime(status?.last_run_at)}
                </span>
              </div>

              <div className="ow-metric">
                <div className="ow-metric-head">
                  <span className="ow-metric-label">本次云盘操作</span>
                  <span className="t-meta mono tnum">
                    {opsUsed} / {maxOps > 0 ? maxOps : '∞'}
                  </span>
                </div>
                <div className="ow-quota-row">
                  <div
                    className="prism-prog-track"
                    role="progressbar"
                    aria-label="本次云盘操作"
                    aria-valuemin={0}
                    aria-valuemax={100}
                    aria-valuenow={opsPct}
                  >
                    <i
                      className={`prism-prog-fill${opsTone === 'danger' ? ' is-danger' : opsTone === 'warn' ? ' is-warn' : ''}`}
                      style={{ width: `${opsPct}%` }}
                    />
                  </div>
                </div>
              </div>

              <div className="ow-metric">
                <div className="ow-scheduler-wrap">
                  <Toggle
                    checked={schedulerEnabled}
                    disabled={schedulerSaving || (!schedulerEnabled && (!canStart || needsSave))}
                    ariaLabel="定时整理"
                    label="定时整理"
                    description={schedulerSaving ? '正在保存…' : !savedConfig ? undefined : savedConfig.engine.dry_run ? '仅预览' : '会移动和清理文件'}
                    onChange={(next) => void handleToggleScheduler(next)}
                  />
                </div>
              </div>
            </div>
          </Panel>

          <section
            className="crystal-lens ow-optical-shell"
            aria-label="整理流程"
            data-testid="auto-organize-optical-rail"
          >
            <div className="ow-optical-head">
              <span className="ow-optical-title">
                <StatusDot
                  tone={isCancelling ? 'warn' : isRunning ? 'ok' : hasError ? 'danger' : 'neutral'}
                  live={isRunning}
                />
                整理流程
              </span>
              <span className="ow-pill mono tnum">
                {isRunning
                  ? `${phaseLabel(status?.phase ?? '')}${progressTotal > 0 ? ` · ${progressPct}%` : ''}`
                  : hasError
                    ? '上次运行异常'
                    : status?.last_run_at
                      ? `就绪 · 上次 ${formatShortTime(status.last_run_at)}`
                      : '点击步骤查看或配置'}
              </span>
            </div>

            <div
              className={`ow-optical-rail${isRunning ? ' is-running' : ''}`}
              role="list"
              aria-label="整理流程阶段"
            >
              {PIPELINE_STAGES.map((stage, idx) => {
                const StageIcon = stage.Icon;
                const isStageActive = isRunning && activePipelineIdx === idx;
                const isStageDone = isRunning && activePipelineIdx > idx;
                return (
                  <div key={stage.id} style={{ display: 'contents' }}>
                    <div
                      role="listitem"
                      aria-current={isStageActive ? 'step' : undefined}
                      className={[
                        'ow-e-node',
                        isStageActive
                          ? isCancelling
                            ? 'is-cancelling'
                            : 'is-active'
                          : isStageDone
                            ? 'is-done'
                            : '',
                      ]
                        .filter(Boolean)
                        .join(' ')}
                    >
                      <button
                        type="button"
                        className="ow-step-link"
                        title={stage.sub}
                        onClick={() => onNavigate(stage.page, stage.tab)}
                      >
                        <span className="ow-e-icon" aria-hidden="true">
                          {isStageDone ? <Check size={17} /> : <StageIcon size={17} />}
                        </span>
                        <span className="ow-step-copy">
                          <span className="ow-e-label">{stage.label}</span>
                          <span className="ow-e-sub">
                            {isStageActive && status?.detail ? status.detail : stage.sub}
                          </span>
                        </span>
                      </button>
                    </div>
                    {idx < PIPELINE_STAGES.length - 1 ? (
                      <div
                        className={`ow-e-beam${isRunning && activePipelineIdx > idx ? ' is-passed' : ''}`}
                        aria-hidden="true"
                      />
                    ) : null}
                  </div>
                );
              })}
            </div>
          </section>

          <div className="ow-monitor-grid">
            <Panel
              className="ow-lens-panel"
              title="整理进度"
              icon={<Terminal size={15} aria-hidden="true" />}
              actions={
                <Button
                  size="sm"
                  variant="ghost"
                  onClick={() => onNavigate('ops', 'logs')}
                >
                  运行日志
                  <ArrowRight size={13} aria-hidden="true" />
                </Button>
              }
              flush
            >
              {isRunning && (
                <div className="ow-progress-section">
                  <div className="ow-progress-head">
                    <span className="ow-progress-stage">
                      <StatusDot
                        tone={isRunning ? 'ok' : hasError ? 'danger' : 'neutral'}
                        live={isRunning}
                      />
                      {isRunning && status?.current_run_id
                        ? `批次 #${status.current_run_id} · ${phaseLabel(status.phase)}`
                        : `${phaseLabel(status?.phase ?? '')}`}
                    </span>
                    <span className="ow-progress-counts mono">
                      {progressTotal > 0
                        ? `${progressCurrent} / ${progressTotal} (${progressPct}%)`
                        : '进行中…'}
                    </span>
                  </div>
                  {status?.detail ? (
                    <div className="t-meta trunc" title={status.detail}>
                      {status.detail}
                    </div>
                  ) : null}
                  <div
                    className="prism-prog-track"
                    role="progressbar"
                    aria-label="自动整理进度"
                    aria-valuemin={0}
                    aria-valuemax={100}
                    aria-valuenow={progressPct}
                  >
                    <i
                      className={`prism-prog-fill${hasError && !isRunning ? ' is-danger' : isCancelling ? ' is-warn' : ''}`}
                      style={{ width: `${Math.max(isRunning ? 4 : 0, progressPct)}%` }}
                    />
                  </div>
                </div>
              )}

              {recentLiveLogs.length > 0 && (
                <div className="ow-log-head" aria-hidden="true">
                  <span>时间</span>
                  <span>级别</span>
                  <span>模块</span>
                  <span>内容</span>
                </div>
              )}

              <ol
                ref={logListRef}
                className="ow-log-list"
                role="log"
                aria-label="最近 100 条实时日志"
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
                    <span className="t-meta">{isRunning ? '等待最新进度…' : '开始整理后，这里会显示文件处理进度。'}</span>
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

              {!autoFollowLogs && recentLiveLogs.length > 0 && (
                <div className="ow-log-foot">
                  <Button
                    size="xs"
                    variant="ghost"
                    onClick={() => setAutoFollowLogs(true)}
                  >
                    <ArrowDown size={13} aria-hidden="true" />
                    跳到最新
                  </Button>
                </div>
              )}
            </Panel>

            <Panel
              className="ow-lens-panel"
              title="整理目录"
              icon={<FolderGit2 size={15} aria-hidden="true" />}
              actions={
                <Button size="sm" variant="secondary" onClick={() => onNavigate('settings', 'storage&sub=routes')}>修改目录</Button>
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
                    title="读取目录失败"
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
                    {savedConfig.article?.inbox && (
                      <div className="ow-route-row">
                        <span className="ow-route-name">Article 联动</span>
                        <div className="ow-route-flow">
                          <SegmentedRoutePath path={savedConfig.article.inbox} />
                          <span className="ow-route-arrow" aria-hidden="true">→</span>
                          <span>按板块和分类整理</span>
                        </div>
                      </div>
                    )}
                    {savedEnabledCategories.length === 0 ? (
                      <div className="panel-body">
                        <EmptyState
                          compact
                          icon={<FolderGit2 size={18} />}
                          title="暂无已启用分类"
                        />
                      </div>
                    ) : (
                      savedEnabledCategories.map((cat) => {
                        const colorMeta = getCategoryColorMeta(cat.color);
                        const sourceInbox = cat.inbox_dir || savedConfig.mixed_inbox ||
                          (savedConfig.article?.inbox ? 'Article' : '未选收件箱');
                        return (
                          <div key={cat.id} className="ow-route-row">
                            <div className="ow-route-head">
                              <span className="ow-route-title">
                                <span
                                  className="ow-route-dot"
                                  style={{ backgroundColor: colorMeta.dot, color: colorMeta.dot }}
                                  aria-hidden="true"
                                />
                                <span className="ow-route-name">{cat.name}</span>
                              </span>
                            </div>
                            <div className="ow-route-flow">
                              <SegmentedRoutePath path={sourceInbox} />
                              <span className="ow-route-arrow" aria-hidden="true">
                                →
                              </span>
                              {cat.library_dir ? (
                                <SegmentedRoutePath path={cat.library_dir} />
                              ) : (
                                <span className="ow-route-path is-missing">
                                  未选存放目录
                                </span>
                              )}
                            </div>
                          </div>
                        );
                      })
                    )}
                  </div>
                </>
              ) : null}
            </Panel>
          </div>

          <Panel
            className="ow-lens-panel"
            title="最近整理"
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
                  查看全部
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
              <p className="ow-log-empty t-meta">暂无整理记录</p>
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
                      <th>结果</th>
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
                                {isDry ? '预览' : '正式'}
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
          {config ? (
            <Panel className="ow-lens-panel">
              {!hasDriveAccess(config) && (
                <div className="setup-drive">
                  <span>连接存储后即可浏览目录。</span>
                  <Button size="sm" onClick={() => onNavigate('settings', 'storage')}>连接存储</Button>
                </div>
              )}
              <OrganizingFolders config={config} onChange={setConfig} onPickDir={handlePickDir}
                onArticle={() => {
                  if (needsSave) toast.warning('请先保存或撤销整理更改');
                  else onTabChange('article');
                }} />
              {!routesDirty && hasDriveAccess(config) && hasOrganizingFolders(config) && (
                <div className="setup-next">
                  <Button onClick={() => onTabChange('run')}>返回整理</Button>
                </div>
              )}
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
          {config ? (
            <>
              <div className="settings-grid-2 ow-schedule-grid">
                <Panel className="ow-lens-panel">
                  <EngineCoreSection config={config} onChange={setConfig} />
                </Panel>
                <Panel className="ow-lens-panel">
                  <EnginePolicySection config={config} onChange={setConfig} />
                </Panel>
              </div>
              <Panel className="ow-lens-panel">
                <EngineDeadlinkSection config={config} onChange={setConfig} />
              </Panel>
            </>
          ) : (
            renderConfigStateFallback()
          )}
        </div>
      ) : null}

      {currentTab === 'article' ? (
        <div className="stack" data-testid="organize-article-tab">
          <ArticlePage
            embedded
            onNavigate={onNavigate}
            onRefreshAll={onRefreshAll}
            onPreview={() => onTriggerRun(true)}
            running={isRunning}
            registerDirtyGuard={registerDirtyGuard}
          />
        </div>
      ) : null}

      {currentTab === 'runs' ? (
        <RunsRollbackTab
          status={status}
          isRunning={isRunning}
          onCancelRun={onCancelRun}
          onTriggerRun={onTriggerRun}
          onOpenRunLogs={(runId) => onNavigate('ops', `logs&run=${runId}`)}
          onRefreshAll={onRefreshAll}
        />
      ) : null}

      {currentTab === 'routes' && routesDirty && !scheduleDirty ? (
        <div className="kk-dirty-bar" role="region" aria-label="未保存的分类路由更改">
          <span className="kk-dirty-bar-text">分类路由有未保存更改</span>
          <div className="kk-dirty-bar-actions">
            <Button
              size="sm"
              variant="secondary"
              disabled={savingRoutes}
              onClick={handleDiscardRoutes}
            >
              <RotateCcw size={14} aria-hidden="true" />
              撤销更改
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={savingRoutes}
              data-testid="auto-organize-save-routes"
              onClick={() => void handleSaveRoutes()}
            >
              <Save size={14} aria-hidden="true" />
              保存分类路由
            </Button>
          </div>
        </div>
      ) : null}

      {currentTab === 'schedule' && scheduleDirty && !routesDirty ? (
        <div className="kk-dirty-bar" role="region" aria-label="未保存的定时计划更改">
          <span className="kk-dirty-bar-text">定时计划有未保存更改</span>
          <div className="kk-dirty-bar-actions">
            <Button
              size="sm"
              variant="secondary"
              disabled={savingSchedule}
              onClick={handleDiscardSchedule}
            >
              <RotateCcw size={14} aria-hidden="true" />
              撤销更改
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={savingSchedule}
              data-testid="auto-organize-save-schedule"
              onClick={() => void handleSaveSchedule()}
            >
              <Save size={14} aria-hidden="true" />
              保存定时计划
            </Button>
          </div>
        </div>
      ) : null}

      {anyDirty &&
      !(currentTab === 'routes' && routesDirty && !scheduleDirty) &&
      !(currentTab === 'schedule' && scheduleDirty && !routesDirty) ? (
        <div
          className="kk-dirty-bar"
          role="region"
          aria-label="未保存的自动整理更改"
          data-testid="auto-organize-cross-tab-dirty-bar"
        >
          <span className="kk-dirty-bar-text">
            {[routesDirty ? '分类路由' : '', scheduleDirty ? '定时计划' : '']
              .filter(Boolean)
              .join(' / ')}
            有未保存更改，未保存前整理任务将按旧配置执行
          </span>
          <div className="kk-dirty-bar-actions">
            {(currentTab !== 'routes' && routesDirty) ||
            (currentTab !== 'schedule' && scheduleDirty) ? (
              <Button
                size="sm"
                variant="ghost"
                disabled={savingAny}
                onClick={() =>
                  onTabChange(
                    currentTab !== 'routes' && routesDirty ? 'routes' : 'schedule',
                  )
                }
              >
                查看更改项
              </Button>
            ) : null}
            <Button
              size="sm"
              variant="secondary"
              disabled={savingAny}
              onClick={handleDiscardAll}
            >
              <RotateCcw size={14} aria-hidden="true" />
              撤销更改
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={savingAny}
              data-testid="auto-organize-save-all"
              onClick={() => void handleSaveAll()}
            >
              <Save size={14} aria-hidden="true" />
              保存更改
            </Button>
          </div>
        </div>
      ) : null}

      <ConfirmDialog
        open={confirmLiveOpen}
        title="确认开始整理"
        tone="warning"
        confirmLabel="开始整理"
        busyLabel="正在启动…"
        busy={runBusy === 'live'}
        description="将整理所有已启用的收件箱，重命名并移动文件，冗余文件会移到云盘回收站。"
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
