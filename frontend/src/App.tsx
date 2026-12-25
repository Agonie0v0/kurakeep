import { Component, lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { PreviewDialog } from './components/PreviewResults';
import { AppShell } from './components/AppShell';
import type { CommandItem } from './components/CommandPalette';
import {
  formatNavHash,
  resolveNavRoute,
  type ResolvedNavRoute,
} from './components/Navigation';
import { isOfflineTaskActive } from './lib/offline';
import { ToastProvider, useToast } from './components/Toast';
import { Button, Callout, ConfirmDialog, Skeleton } from './components/ui';
import { useEventStream } from './hooks/useEventStream';
import { api, setUnauthorizedHandler } from './lib/api';
import { CategoryProvider } from './lib/categories';
import { DiagnosticsProvider } from './lib/diagnostics';
import { normalizeReviewItem } from './lib/format';
import { useAppearance } from './lib/theme';
import { LoginPage } from './pages/LoginPage';
import type {
  AuthMeResponse,
  CategoryConfig,
  DirtyGuardChecker,
  HistoryItem,
  LibraryTabId,
  LogEntry,
  MaintenanceTabId,
  NavPage,
  OfflineTask,
  OpsTabId,
  OrganizeTabId,
  PanelResponse,
  RegisterDirtyGuard,
  ReviewItem,
  RulesTabId,
  ScraperTabId,
  SettingsTabId,
  StrmSyncProgress,
  StrmTabId,
  SubtitleTabId,
  SystemStatus,
  SystemVersionInfo,
  UpdateCheckResponse,
  UpdateState,
  WordsConfig,
} from './types/api';

const ActorsPage = lazy(() => import('./pages/ActorsPage'));
const AutoOrganizePage = lazy(() => import('./pages/AutoOrganizePage').then(m => ({ default: m.AutoOrganizePage })));
const ExplorerPage = lazy(() => import('./pages/ExplorerPage').then(m => ({ default: m.ExplorerPage })));
const GovernancePage = lazy(() => import('./pages/GovernancePage').then(m => ({ default: m.GovernancePage })));
const InboxPage = lazy(() => import('./pages/InboxPage').then(m => ({ default: m.InboxPage })));
const LibraryPage = lazy(() => import('./pages/LibraryPage').then(m => ({ default: m.LibraryPage })));
const LogsPage = lazy(() => import('./pages/LogsPage').then(m => ({ default: m.LogsPage })));
const OfflinePage = lazy(() => import('./pages/OfflinePage').then(m => ({ default: m.OfflinePage })));
const OverviewPage = lazy(() => import('./pages/OverviewPage').then(m => ({ default: m.OverviewPage })));
const RulesHubPage = lazy(() => import('./pages/RulesHubPage').then(m => ({ default: m.RulesHubPage })));
const ScraperCenterPage = lazy(() => import('./pages/ScraperCenterPage'));
const SettingsPage = lazy(() => import('./pages/SettingsPage').then(m => ({ default: m.SettingsPage })));
const StrmPage = lazy(() => import('./pages/StrmPage').then(m => ({ default: m.StrmPage })));
const SubtitlesPage = lazy(() => import('./pages/SubtitlesPage'));

const OfflineAddModal = lazy(() => import('./components/OfflineAddModal').then(m => ({ default: m.OfflineAddModal })));
const SetupWizardModal = lazy(() => import('./components/SetupWizardModal').then(m => ({ default: m.SetupWizardModal })));

// An open tab can outlive a deployment and reference a previous chunk hash.
class PageBoundary extends Component<{ children: ReactNode }> {
  state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  render() {
    if (!this.state.failed) return this.props.children;
    return <Callout tone="danger" role="alert">
      页面加载失败，请检查连接后 <Button size="sm" onClick={() => location.reload()}>重新加载</Button>
    </Callout>;
  }
}

function parseHashRoute(): ResolvedNavRoute {
  const rawHash = window.location.hash.replace(/^#\/?/, '').trim();
  const [rawPath = '', rawQuery = ''] = rawHash.split('?');
  const pathPart = rawPath.split('/')[0]?.trim().toLowerCase() || '';
  const params = new URLSearchParams(rawQuery);
  const queryTab = params.get('tab')?.trim() || undefined;
  const querySub = params.get('sub')?.trim() || undefined;
  const base = resolveNavRoute(
    pathPart,
    queryTab && querySub ? `${queryTab}&sub=${querySub}` : queryTab,
  );
  const queryCleanup = params.get('cleanup')?.trim().toLowerCase();
  if (
    base.page === 'maintenance' &&
    base.tab === 'cleanup' &&
    queryCleanup === 'deadlinks'
  ) {
    base.cleanupTab = 'deadlinks';
  }
  const queryMode = params.get('mode')?.trim().toLowerCase();
  if (
    base.page === 'organize' &&
    base.tab === 'inbox' &&
    (queryMode === 'manual' || queryMode === 'browse')
  ) {
    base.inboxSubView = queryMode;
  }
  const rawRun = Number.parseInt(params.get('run')?.trim() || '', 10);
  if (
    base.page === 'ops' &&
    base.tab === 'logs' &&
    Number.isInteger(rawRun) &&
    rawRun > 0
  ) {
    base.runId = rawRun;
  }
  return base;
}

const GUARD_LABELS: Record<string, string> = {
  settings: '系统设置',
  'settings:storage': '存储与目录设置',
  'settings:organize': '整理与自动化设置',
  'settings:scraper': '刮削与元数据设置',
  'settings:streaming': 'Emby、STRM 与字幕设置',
  'settings:notify': '消息通知设置',
  'settings:security': '对外 API 与安全设置',
  scraper: '刮削配置',
  subtitles: '字幕设置',
  strm: 'STRM 与 302 配置',
  organize: '整理配置',
  'organize:article': 'Article 联动',
  'rules:jav': '日区命名模板',
  'rules:words': '识别词与命名规则',
  'rules:replay': '识别词与命名规则',
  'maintenance:replacement': '智能洗版策略',
  'ops:backup': '数据库备份设置',
};

function guardBlocksTransition(key: string, next: ResolvedNavRoute): boolean {
  const [guardPage, guardTab] = key.split(':');
  if (!guardPage) return true;
  if (key === 'rules:jav') {
    return !(next.page === 'rules' && next.tab === 'words');
  }
  if (key === 'rules:words' || key === 'rules:replay') {
    return !(next.page === 'rules' && (next.tab === 'words' || next.tab === 'replay'));
  }
  if (key === 'scraper') {
    return !(next.page === 'settings' && next.tab === 'scraper');
  }
  if (key === 'strm' || key === 'subtitles') {
    return !(next.page === 'settings' && next.tab === 'streaming' && next.settingsSub === key);
  }
  if (key === 'organize:article') {
    return !(next.page === 'settings' && next.tab === 'organize' && next.settingsSub === 'article');
  }
  if (guardTab) {
    return !(next.page === guardPage && next.tab === guardTab);
  }
  return next.page !== guardPage;
}

interface LibraryContext {
  actor?: string;
  query?: string;
  missingKind?: string;
  rootId?: number;
  categoryId?: string;
  focusId?: number;
  nonce: number;
}

interface InboxContext {
  reviewId?: number;
  nonce: number;
}

function AppContent() {
  const toast = useToast();
  const [checkingAuth, setCheckingAuth] = useState(true);
  const [authenticated, setAuthenticated] = useState(false);
  const appearance = useAppearance(authenticated);
  const [defaultPassword, setDefaultPassword] = useState(false);
  const [defaultCredentials, setDefaultCredentials] = useState(false);
  const [username, setUsername] = useState('');

  const [route, setRoute] = useState<ResolvedNavRoute>(() => parseHashRoute());
  const [routeNonce, setRouteNonce] = useState(0);
  const [settingsScrollNonce, setSettingsScrollNonce] = useState(0);
  const [libraryCtx, setLibraryCtx] = useState<LibraryContext | null>(null);
  const [inboxCtx, setInboxCtx] = useState<InboxContext | null>(null);

  const [status, setStatus] = useState<SystemStatus | null>(null);
  const [panel, setPanel] = useState<PanelResponse | null>(null);
  const [panelError, setPanelError] = useState('');
  const [offlineTasks, setOfflineTasks] = useState<OfflineTask[] | null>();
  const [confirmRun, setConfirmRun] = useState(false);
  const [previewRunId, setPreviewRunId] = useState<number | null>(null);
  const [starting, setStarting] = useState(false);
  const [offlineActiveCount, setOfflineActiveCount] = useState(0);
  const [addOfflineOpen, setAddOfflineOpen] = useState(false);
  const [setupWizardOpen, setSetupWizardOpen] = useState(false);
  const [offlineRefreshNonce, setOfflineRefreshNonce] = useState(0);
  const [inboxRefreshNonce, setInboxRefreshNonce] = useState(0);
  const [draftWords, setDraftWords] = useState<WordsConfig | null>(null);
  const [pendingCount, setPendingCount] = useState(0);
  const [libraryTotal, setLibraryTotal] = useState(0);
  const [dupCount, setDupCount] = useState(0);
  const [deadlinkCount, setDeadlinkCount] = useState(0);
  const [embyPendingCount, setEmbyPendingCount] = useState(0);
  const [learnCount, setLearnCount] = useState(0);

  const [liveLogs, setLiveLogs] = useState<LogEntry[]>([]);
  const [versionInfo, setVersionInfo] = useState<SystemVersionInfo | null>(null);
  const [categories, setCategories] = useState<CategoryConfig[] | null>(null);
  const [updateCheck, setUpdateCheck] = useState<UpdateCheckResponse | null>(null);
  const [checkingUpdate, setCheckingUpdate] = useState(false);
  const [liveUpdateState, setLiveUpdateState] = useState<UpdateState | null>(null);
  const [liveStrmProgress, setLiveStrmProgress] = useState<StrmSyncProgress | null>(null);

  const [paletteMovies, setPaletteMovies] = useState<HistoryItem[]>([]);
  const [paletteReviews, setPaletteReviews] = useState<ReviewItem[]>([]);
  const paletteLoadedAtRef = useRef(0);
  const setupAutoPromptedRef = useRef(false);
  const ctxNonceRef = useRef(0);
  const lastStatus = useRef<SystemStatus | null>(null);
  const activePage = useRef(route.page);
  const currentRouteRef = useRef(route);
  currentRouteRef.current = route;
  const dirtyGuardsRef = useRef(new Map<string, DirtyGuardChecker>());
  const registerDirtyGuard = useCallback<RegisterDirtyGuard>((key, checker) => {
    dirtyGuardsRef.current.set(key, checker);
    return () => {
      dirtyGuardsRef.current.delete(key);
    };
  }, []);

  const confirmLeaveDirty = useCallback((next: ResolvedNavRoute): boolean => {
    const dirtyLabels: string[] = [];
    let leavingRulesDraft = false;
    for (const [key, checker] of dirtyGuardsRef.current.entries()) {
      if (guardBlocksTransition(key, next) && checker()) {
        dirtyLabels.push(GUARD_LABELS[key] ?? '当前页面');
        if (key === 'rules:words' || key === 'rules:replay') {
          leavingRulesDraft = true;
        }
      }
    }
    if (dirtyLabels.length === 0) return true;
    const confirmed = window.confirm(
      `${Array.from(new Set(dirtyLabels)).join('、')}有未保存的更改。放弃更改并离开？`,
    );
    if (confirmed && leavingRulesDraft) {
      setDraftWords(null);
    }
    return confirmed;
  }, []);

  useEffect(() => {
    const onBeforeUnload = (event: BeforeUnloadEvent) => {
      for (const checker of dirtyGuardsRef.current.values()) {
        if (checker()) {
          event.preventDefault();
          event.returnValue = true;
          return;
        }
      }
    };
    window.addEventListener('beforeunload', onBeforeUnload);
    return () => window.removeEventListener('beforeunload', onBeforeUnload);
  }, []);
  const sessionRevision = useRef(0);
  const updateRequest = useRef(0);
  const panelRequest = useRef<AbortController | null>(null);
  const offlineRequest = useRef(0);
  const offlineLastSyncMsRef = useRef(0);
  const offlineSyncInFlightRef = useRef(false);
  const statusRevision = useRef(0);

  const navigate = useCallback((rawPage: NavPage, rawSubTab?: string): boolean => {
    const next = resolveNavRoute(rawPage, rawSubTab);
    if (!confirmLeaveDirty(next)) return false;
    setRoute(next);
    setRouteNonce((n) => n + 1);
    if (next.page === 'settings' && next.tab) {
      setSettingsScrollNonce((n) => n + 1);
    }
    if (next.page === 'library') setLibraryCtx(null);
    if ((next.page === 'organize' && next.tab === 'inbox') || next.page === 'review') {
      setInboxCtx(null);
    }
    const targetHash = formatNavHash(next.page, next.tab, next);
    if (window.location.hash !== targetHash) {
      window.location.hash = targetHash;
    }
    return true;
  }, [confirmLeaveDirty]);

  const openLibrary = useCallback(
    (opts: {
      actor?: string;
      focusId?: number;
      query?: string;
      missingKind?: string;
      rootId?: number;
      categoryId?: string;
      tab?: LibraryTabId;
    }) => {
      const targetTab: LibraryTabId =
        opts.tab ??
        (opts.focusId &&
        !opts.actor &&
        !opts.query &&
        !opts.missingKind &&
        opts.rootId === undefined &&
        !opts.categoryId
          ? 'history'
          : 'posters');
      if (!navigate('library', targetTab)) return;
      ctxNonceRef.current += 1;
      setLibraryCtx({
        actor: opts.actor,
        focusId: opts.focusId,
        query: opts.query,
        missingKind: opts.missingKind,
        rootId: opts.rootId,
        categoryId: opts.categoryId,
        nonce: ctxNonceRef.current,
      });
    },
    [navigate],
  );

  const openInbox = useCallback(
    (reviewId?: number) => {
      if (!navigate('review')) return;
      if (reviewId !== undefined) {
        ctxNonceRef.current += 1;
        setInboxCtx({ reviewId, nonce: ctxNonceRef.current });
      }
    },
    [navigate],
  );

  useEffect(() => {
    const onHashChange = () => {
      const next = parseHashRoute();
      const cur = currentRouteRef.current;
      if (confirmLeaveDirty(next)) {
        setRoute(next);
        setRouteNonce((n) => n + 1);
        setLibraryCtx(null);
        setInboxCtx(null);
      } else {
        window.history.replaceState(
          null,
          '',
          formatNavHash(cur.page, cur.tab, cur),
        );
      }
    };
    window.addEventListener('hashchange', onHashChange);
    return () => window.removeEventListener('hashchange', onHashChange);
  }, [confirmLeaveDirty]);

  useEffect(() => {
    setUnauthorizedHandler(() => {
      setAuthenticated(false);
      setUsername('');
    });
    return () => setUnauthorizedHandler(null);
  }, []);

  const applyAuthMe = useCallback((me: AuthMeResponse) => {
    const isDefPwd = Boolean(me.default_password);
    setDefaultPassword(isDefPwd);
    setDefaultCredentials(me.default_credentials ?? isDefPwd);
    setUsername(me.authenticated ? me.username?.trim() || 'admin' : '');
  }, []);

  const refreshOfflineCount = useCallback(async (sync = false) => {
    const onOfflinePage = () => activePage.current === 'offline';
    // 离线页在挂载和 refreshNonce 变化时自行读取同一个本地列表，并回传角标。
    if (onOfflinePage()) return;
    if (sync && offlineSyncInFlightRef.current) return;
    const request = ++offlineRequest.current;
    if (sync) {
      offlineSyncInFlightRef.current = true;
      offlineLastSyncMsRef.current = Date.now();
    } else {
      setOfflineTasks((prior) => prior ?? undefined);
    }
    try {
      const res = await api.listOfflineTasks(sync);
      if (request !== offlineRequest.current || onOfflinePage()) return;
      const tasks = Array.isArray(res.tasks) ? res.tasks : [];
      setOfflineTasks(tasks);
      setOfflineActiveCount(tasks.filter(isOfflineTaskActive).length);
      if (sync) offlineLastSyncMsRef.current = Date.now();
    } catch {
      if (request === offlineRequest.current && !sync) setOfflineTasks(null);
    } finally {
      if (sync) offlineSyncInFlightRef.current = false;
    }
  }, []);

  // SSE 在重连时仅发送快照。两次快照间可能已经完整执行了一次短任务。
  const acceptStatus = useCallback((next: SystemStatus) => {
    const prev = lastStatus.current;
    lastStatus.current = next;
    statusRevision.current++;
    setStatus(next);
    if (!prev) return false;
    const runEnded = prev.running && (!next.running || prev.current_run_id !== next.current_run_id);
    const completionChanged = next.last_run_at != null && prev.last_run_at !== next.last_run_at;
    if (!runEnded && !completionChanged) return false;
    setOfflineRefreshNonce((n) => n + 1);
    setInboxRefreshNonce((n) => n + 1);
    return true;
  }, []);

  const refreshPanel = useCallback(async () => {
    panelRequest.current?.abort();
    const req = new AbortController();
    panelRequest.current = req;
    const revision = statusRevision.current;
    try {
      const next = await api.getPanel(req.signal);
      if (req.signal.aborted) return;
      if (revision === statusRevision.current) acceptStatus(next.status);
      setLibraryTotal(next.total_videos ?? next.totals.total_ingested);
      setPendingCount(next.counts.pending);
      setDupCount(next.counts.duplicates);
      setDeadlinkCount(next.counts.deadlinks);
      setEmbyPendingCount(next.emby_enabled ? next.counts.emby : 0);
      setLearnCount(next.counts.learn);
      setCategories(next.categories);
      setPanel(next);
      setPanelError('');
      paletteLoadedAtRef.current = 0;
    } catch (error) {
      if (!req.signal.aborted) setPanelError(error instanceof Error ? error.message : '面板读取失败');
    }
  }, [acceptStatus]);

  const refreshOverview = useCallback(async () => {
    await Promise.all([refreshPanel(), refreshOfflineCount()]);
  }, [refreshPanel, refreshOfflineCount]);

  const refreshRuntimeData = useCallback(async () => {
    const session = sessionRevision.current;
    await Promise.allSettled([
      refreshOverview(),
      api.authMe().then((me) => {
        if (session !== sessionRevision.current) return;
        applyAuthMe(me);
        setAuthenticated(me.authenticated);
      }),
      api.getVersion().then(setVersionInfo),
    ]);
  }, [applyAuthMe, refreshOverview]);

  const handleCheckUpdate = useCallback(async (force: boolean) => {
    const request = ++updateRequest.current;
    setCheckingUpdate(true);
    const [, check] = await Promise.allSettled([
      api.getVersion().then((info) => {
        if (request === updateRequest.current) setVersionInfo(info);
      }),
      api.checkUpdate(force),
    ]);
    if (request !== updateRequest.current) return;
    setCheckingUpdate(false);
    if (check.status === 'fulfilled') {
      setUpdateCheck(check.value);
    } else {
      setUpdateCheck(null);
      if (force) {
        toast.error('检查更新失败', check.reason instanceof Error ? check.reason.message : '请稍后重试');
      }
    }
  }, [toast]);

  const refreshAuthAndBootstrap = useCallback(async () => {
    setCheckingAuth(true);
    try {
      const me = await api.authMe();
      setAuthenticated(me.authenticated);
      applyAuthMe(me);
      if (me.authenticated) {
        void refreshOverview();
        void handleCheckUpdate(false);
      }
    } catch {
      setAuthenticated(false);
      setUsername('');
    } finally {
      setCheckingAuth(false);
    }
  }, [applyAuthMe, handleCheckUpdate, refreshOverview]);

  useEffect(() => {
    let active = true;
    queueMicrotask(() => {
      if (active) void refreshAuthAndBootstrap();
    });
    return () => { active = false; };
  }, [refreshAuthAndBootstrap]);

  useEffect(() => {
    if (activePage.current === route.page) return;
    activePage.current = route.page;
    if (route.page === 'offline') offlineRequest.current++;
    window.scrollTo(0, 0);
    if (authenticated && route.page === 'overview') void refreshOverview();
  }, [authenticated, route.page, refreshOverview]);

  useEffect(() => {
    if (!authenticated || offlineActiveCount <= 0 || route.page === 'offline') {
      return;
    }
    const timer = window.setInterval(() => {
      if (document.visibilityState !== 'visible') return;
      void refreshOfflineCount(true);
    }, 60_000);

    const onVisibilityChange = () => {
      if (document.visibilityState !== 'visible') return;
      if (Date.now() - offlineLastSyncMsRef.current > 30_000) {
        void refreshOfflineCount(true);
      }
    };
    document.addEventListener('visibilitychange', onVisibilityChange);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', onVisibilityChange);
    };
  }, [authenticated, offlineActiveCount, route.page, refreshOfflineCount]);

  useEffect(() => {
    if (authenticated) return;
    sessionRevision.current++;
    updateRequest.current++;
    setCheckingUpdate(false);
    setUpdateCheck(null);
    setVersionInfo(null);
    setLiveUpdateState(null);
    setLiveStrmProgress(null);
    panelRequest.current?.abort();
    offlineRequest.current++;
    offlineLastSyncMsRef.current = 0;
    offlineSyncInFlightRef.current = false;
    statusRevision.current++;
    lastStatus.current = null;
    setPreviewRunId(null);
    setPanel(null);
    setPanelError('');
    setOfflineTasks(undefined);
    setOfflineActiveCount(0);
    setPendingCount(0);
    setLibraryTotal(0);
    setDupCount(0);
    setDeadlinkCount(0);
    setEmbyPendingCount(0);
    setLearnCount(0);
    setCategories(null);
    setDraftWords(null);
    setLibraryCtx(null);
    setInboxCtx(null);
    setStatus(null);
    setConfirmRun(false);
    setAddOfflineOpen(false);
    setSetupWizardOpen(false);
    setupAutoPromptedRef.current = false;
    paletteLoadedAtRef.current = 0;
    setPaletteMovies([]);
    setPaletteReviews([]);
    setLiveLogs([]);
  }, [authenticated]);

  useEffect(() => {
    if (!authenticated || !panel || setupAutoPromptedRef.current) return;
    setupAutoPromptedRef.current = true;
    if (!panel.storage_configured && !panel.status.configured && !panel.setup_dismissed) {
      setSetupWizardOpen(true);
    }
  }, [authenticated, panel]);

  const handleDismissSetupWizard = useCallback(async () => {
    setSetupWizardOpen(false);
    setPanel((prev) => (prev ? { ...prev, setup_dismissed: true } : prev));
    try {
      await api.setSetupWizardState(true);
    } catch {
      // 静默降级，不阻塞弹窗关闭
    }
  }, []);

  const handleCompletedSetupWizard = useCallback(async () => {
    setSetupWizardOpen(false);
    setPanel((prev) => (prev ? { ...prev, setup_dismissed: true } : prev));
    await api.setSetupWizardState(true).catch(() => {});
    await refreshRuntimeData();
  }, [refreshRuntimeData]);

  const handleStatusEvent = useCallback((next: SystemStatus) => {
    if (acceptStatus(next)) void refreshOverview();
  }, [acceptStatus, refreshOverview]);

  // 首次状态、轮询、触发和取消后的快照都服从相同的版本约束，避免迟到的响应覆盖 SSE。
  const syncStatus = useCallback(async (signal?: AbortSignal) => {
    const revision = statusRevision.current;
    const next = await api.getStatus(signal).catch(() => null);
    if (!next || signal?.aborted || revision !== statusRevision.current) return false;
    handleStatusEvent(next);
    return true;
  }, [handleStatusEvent]);

  const handleLogEvent = useCallback((entries: LogEntry[]) => {
    setLiveLogs((prev) => [...prev, ...entries].slice(-1500));
  }, []);

  const handleUpdateEvent = useCallback((state: UpdateState) => {
    setLiveUpdateState(state);
    // A pull can finish without restarting the server or reloading this tab.
    if (state.status === 'succeeded') void handleCheckUpdate(false);
  }, [handleCheckUpdate]);

  const { connected: sseConnected } = useEventStream({
    enabled: authenticated,
    onStatus: handleStatusEvent,
    syncStatus,
    onLog: handleLogEvent,
    onUpdate: handleUpdateEvent,
    onAppearance: appearance.receiveProfile,
    onStrmSync: setLiveStrmProgress,
  });

  const handleTriggerRun = useCallback(
    async (dryRun: boolean) => {
      const session = sessionRevision.current;
      try {
        const result = await api.triggerRun(dryRun);
        if (session !== sessionRevision.current) return;
        if (!dryRun) toast.success('已开始整理');
        statusRevision.current++;
        await syncStatus();
        if (dryRun && session === sessionRevision.current) setPreviewRunId(result.run_id);
      } catch (err) {
        toast.error(
          '启动失败',
          err instanceof Error ? err.message : undefined,
        );
      }
    },
    [syncStatus, toast],
  );

  const handleCancelRun = useCallback(async () => {
    const session = sessionRevision.current;
    try {
      await api.cancelRun();
      if (session !== sessionRevision.current) return;
      toast.info('当前操作完成后将停止整理');
      statusRevision.current++;
      await syncStatus();
    } catch (err) {
      toast.error(
        '停止整理失败',
        err instanceof Error ? err.message : undefined,
      );
    }
  }, [syncStatus, toast]);

  const handleLogout = useCallback(async () => {
    try {
      await api.logout();
    } catch {
      toast.error('退出失败，请检查连接后重试');
      return;
    }
    setAuthenticated(false);
    setUsername('');
  }, [toast]);

  useEffect(() => {
    paletteLoadedAtRef.current = 0;
    setPaletteReviews([]);
  }, [pendingCount]);

  /** 命令面板被打开时懒加载：最近 50 条已入库影片 + 待确认条目（30 秒内不重复请求） */
  const handleOpenCommandPalette = useCallback(() => {
    const now = Date.now();
    if (now - paletteLoadedAtRef.current < 30_000) return;
    const session = sessionRevision.current;
    paletteLoadedAtRef.current = now;
    void api
      .queryHistory({ page: 1, page_size: 50, only_live: true, action: 'ingested' })
      .then((res) => {
        if (session === sessionRevision.current && now === paletteLoadedAtRef.current) {
          setPaletteMovies(res.items ?? []);
        }
      })
      .catch(() => {
        if (now === paletteLoadedAtRef.current) paletteLoadedAtRef.current = 0;
      });
    void api
      .listReview('pending', 30)
      .then((res) => {
        if (session === sessionRevision.current && now === paletteLoadedAtRef.current) {
          setPaletteReviews(res.items ?? []);
        }
      })
      .catch(() => {
        if (now === paletteLoadedAtRef.current) paletteLoadedAtRef.current = 0;
      });
  }, []);

  const commandItems = useMemo<CommandItem[]>(() => {
    const movies: CommandItem[] = paletteMovies.map((item) => {
      const title = item.jav_title || item.original_name;
      const actors = Array.isArray(item.jav_actors)
        ? item.jav_actors.filter(Boolean).slice(0, 3).join('、')
        : '';
      return {
        id: `movie:${item.id}`,
        group: '影片',
        title: item.jav_number ? `${item.jav_number} ${title}` : title,
        subtitle: actors || item.original_name,
        run: () => openLibrary({ focusId: item.id }),
      };
    });
    const reviews: CommandItem[] = paletteReviews.slice(0, 30).map((item) => {
      const norm = normalizeReviewItem(item);
      return {
        id: `review:${item.id}`,
        group: '待确认',
        title: norm.effectiveNumber
          ? `${norm.effectiveNumber} ${item.source_name}`
          : item.source_name,
        subtitle: item.reason || undefined,
        run: () => openInbox(item.id),
      };
    });
    const actions: CommandItem[] = [
      {
        id: 'action:add-offline',
        group: '操作',
        title: '新建离线任务',
        keywords: 'magnet ed2k http https torrent 种子 下载',
        run: () => setAddOfflineOpen(true),
      },
      {
        id: 'action:setup-wizard',
        group: '操作',
        title: '打开首次配置引导',
        keywords: '向导 初始化 配置 onboarding setup',
        run: () => setSetupWizardOpen(true),
      },
    ];
    if (status?.configured && !status.running) {
      actions.push({
        id: 'action:dry-run',
        group: '操作',
        title: '预览整理',
        keywords: '试运行 模拟',
        run: () => void handleTriggerRun(true),
      }, {
        id: 'action:live-run',
        group: '操作',
        title: '开始整理',
        keywords: '正式整理 立即执行',
        run: () => setConfirmRun(true),
      });
    }
    return [...actions, ...reviews, ...movies];
  }, [
    handleTriggerRun,
    status?.configured,
    status?.running,
    openInbox,
    openLibrary,
    paletteMovies,
    paletteReviews,
  ]);

  if (checkingAuth) {
    return (
      <div className="app-loading" role="status">正在连接 KuraKeep…</div>
    );
  }

  if (!authenticated) {
    return (
      <LoginPage appearance={appearance} onLoginSuccess={refreshAuthAndBootstrap} />
    );
  }

  return (
    <DiagnosticsProvider>
      <CategoryProvider
        externalCategories={categories}
        onCategoriesChange={setCategories}
      >
        <AppShell
        currentPage={route.page}
        currentSubTab={route.tab}
        onNavigate={navigate}
        status={status}
        offlineActiveCount={offlineActiveCount}
        pendingCount={pendingCount}
        libraryTotalCount={libraryTotal}
        dupCount={dupCount}
        deadlinkCount={deadlinkCount}
        embyPendingCount={embyPendingCount}
        learnCount={learnCount}
        sseConnected={sseConnected}
        username={username}
        defaultPassword={defaultPassword}
        defaultCredentials={defaultCredentials}
        appearance={appearance}
        onOpenAddOffline={() => setAddOfflineOpen(true)}
        onLogout={handleLogout}
        versionInfo={versionInfo}
        updateCheck={updateCheck}
        onOpenUpdate={() => navigate('settings', 'appearance&sub=update')}
        onOpenCommandPalette={handleOpenCommandPalette}
        onLibrarySearch={(query) => openLibrary({ query })}
        commandItems={commandItems}
      >
      <PageBoundary key={route.page}>
      <Suspense fallback={<div role="status" aria-label="正在加载页面"><Skeleton size="heading" /></div>}>
      {route.page === 'overview' ? (
        <OverviewPage
          status={status}
          panel={panel}
          error={panelError}
          onRefresh={refreshOverview}
          onConfirmRun={() => setConfirmRun(true)}
          offlineTasks={offlineTasks}
          onNewOffline={() => setAddOfflineOpen(true)}
          onNavigate={navigate}
          onPreview={() => handleTriggerRun(true)}
          onCancelRun={handleCancelRun}
          onOpenLibrary={openLibrary}
          onOpenReview={openInbox}
          onOpenSetupWizard={() => setSetupWizardOpen(true)}
        />
      ) : null}

      {route.page === 'scraper' ? (
        <ScraperCenterPage
          activeTab={(route.tab as ScraperTabId) ?? 'search'}
          onTabChange={(tab) => navigate('scraper', tab)}
          versionInfo={versionInfo}
          onNavigate={navigate}
          onRefreshAll={refreshRuntimeData}
          registerDirtyGuard={registerDirtyGuard}
        />
      ) : null}

      {route.page === 'organize' ? (
        <AutoOrganizePage
          activeTab={(route.tab as OrganizeTabId) ?? 'run'}
          initialInboxMode={route.inboxSubView}
          onTabChange={(tab) => navigate('organize', tab)}
          status={status}
          liveLogs={liveLogs}
          sseConnected={sseConnected}
          onTriggerRun={handleTriggerRun}
          onCancelRun={handleCancelRun}
          onNavigate={navigate}
          onRefreshAll={refreshRuntimeData}
          counts={{ pendingCount, learnCount }}
          onPendingCountChange={setPendingCount}
          onLearnCountChange={setLearnCount}
          refreshNonce={inboxRefreshNonce}
          registerDirtyGuard={registerDirtyGuard}
        />
      ) : null}

      {route.page === 'offline' ? (
        <OfflinePage
          onNavigate={navigate}
          onConfirmRun={() => setConfirmRun(true)}
          onOfflineCountChange={setOfflineActiveCount}
          refreshNonce={offlineRefreshNonce}
        />
      ) : null}

      {route.page === 'review' ? (
        <InboxPage
          key={`review-${inboxCtx?.nonce ?? 0}`}
          activeTab="queue"
          onTabChange={(tab) => navigate('inbox', tab)}
          counts={{ pendingCount, learnCount }}
          onNavigate={navigate}
          onPendingCountChange={setPendingCount}
          onLearnCountChange={setLearnCount}
          status={status}
          liveLogs={liveLogs}
          sseConnected={sseConnected}
          onCancelRun={handleCancelRun}
          focusReviewId={inboxCtx?.reviewId}
          refreshNonce={inboxRefreshNonce}
        />
      ) : null}

      {route.page === 'library' ? (
        <LibraryPage
          key={`library-${libraryCtx?.nonce ?? 0}`}
          activeTab={(route.tab as LibraryTabId) ?? 'posters'}
          onTabChange={(tab) => navigate('library', tab)}
          initialActor={libraryCtx?.actor}
          initialQuery={libraryCtx?.query}
          initialMissingKind={libraryCtx?.missingKind}
          initialRootId={libraryCtx?.rootId}
          initialCategoryId={libraryCtx?.categoryId}
          refreshNonce={inboxRefreshNonce}
          focusHistoryId={libraryCtx?.focusId}
          onNavigate={navigate}
        />
      ) : null}

      {route.page === 'subtitles' ? (
        <SubtitlesPage
          activeTab={(route.tab as SubtitleTabId) ?? 'search'}
          onTabChange={(tab) => navigate('subtitles', tab)}
          onNavigate={navigate}
          onRefreshAll={refreshRuntimeData}
          registerDirtyGuard={registerDirtyGuard}
        />
      ) : null}

      {route.page === 'actors' ? (
        <ActorsPage
          onSelectActorForLibrary={(actorName) =>
            openLibrary({ tab: 'posters', actor: actorName })
          }
          onNavigate={navigate}
        />
      ) : null}

      {route.page === 'strm' ? (
        <StrmPage
          activeTab={(route.tab as StrmTabId) ?? 'sync'}
          onTabChange={(tab) => navigate('strm', tab)}
          status={status}
          liveStrmProgress={liveStrmProgress}
          onCancelRun={handleCancelRun}
          onNavigate={navigate}
          onRefreshAll={refreshRuntimeData}
          registerDirtyGuard={registerDirtyGuard}
        />
      ) : null}

      {route.page === 'maintenance' ? (
        <GovernancePage
          activeTab={(route.tab as MaintenanceTabId) ?? 'backfill'}
          initialCleanupTab={route.cleanupTab}
          onTabChange={(tab) => navigate('maintenance', tab)}
          counts={{ dupCount, deadlinkCount, embyPendingCount }}
          onNavigate={navigate}
          onOpenLibraryMissing={(kind, scope) =>
            openLibrary({
              tab: 'posters',
              missingKind: kind,
              rootId: scope?.rootId,
              categoryId: scope?.categoryId,
            })
          }
          registerDirtyGuard={registerDirtyGuard}
          onCountsChange={(counts) => {
            if (counts.dupCount !== undefined) setDupCount(counts.dupCount);
            if (counts.deadlinkCount !== undefined) setDeadlinkCount(counts.deadlinkCount);
            if (counts.embyPendingCount !== undefined) {
              setEmbyPendingCount(counts.embyPendingCount);
            }
          }}
          onRefreshAll={refreshRuntimeData}
        />
      ) : null}

      {route.page === 'explorer' ? (
        <ExplorerPage
          onNavigate={navigate}
          onOfflineSubmitted={() => {
            setOfflineRefreshNonce((n) => n + 1);
            void refreshOfflineCount();
          }}
        />
      ) : null}

      {route.page === 'rules' ? (
        <RulesHubPage
          activeTab={(route.tab as RulesTabId) ?? 'sandbox'}
          initialLearningView={route.rulesSubView}
          onTabChange={(tab) => navigate('rules', tab)}
          draftWords={draftWords}
          onWordsDraftChange={setDraftWords}
          counts={{ learnCount }}
          onLearnCountChange={setLearnCount}
          onNavigate={navigate}
          registerDirtyGuard={registerDirtyGuard}
        />
      ) : null}

      {route.page === 'ops' ? (
        <LogsPage
          activeTab={(route.tab as OpsTabId) ?? 'logs'}
          initialRunId={route.runId}
          runIdNonce={routeNonce}
          onTabChange={(tab) => navigate('ops', tab)}
          counts={{
            hasError: Boolean(status?.last_error),
            isRunning: Boolean(status?.running),
          }}
          liveLogs={liveLogs}
          status={status}
          sseConnected={sseConnected}
          onCancelRun={handleCancelRun}
          onTriggerRun={handleTriggerRun}
          onNavigate={navigate}
          onRefreshAll={refreshRuntimeData}
          registerDirtyGuard={registerDirtyGuard}
        />
      ) : null}

      {route.page === 'settings' ? (
        <SettingsPage
          activeTab={(route.tab as SettingsTabId) ?? 'storage'}
          activeSubSection={route.settingsSub}
          anchorScrollNonce={settingsScrollNonce}
          onTabChange={(tab, sub) =>
            navigate('settings', sub ? `${tab}&sub=${sub}` : tab)
          }
          counts={{
            hasUpdate: Boolean(updateCheck?.update_available),
            hasCredentialAlert: Boolean(defaultCredentials || defaultPassword),
          }}
          appearance={appearance}
          status={status}
          liveStrmProgress={liveStrmProgress}
          onCancelRun={handleCancelRun}
          versionInfo={versionInfo}
          updateCheck={updateCheck}
          liveUpdateState={liveUpdateState}
          checkingUpdate={checkingUpdate}
          onCheckUpdate={handleCheckUpdate}
          onRefreshAll={refreshRuntimeData}
          onNavigate={navigate}
          onOpenSetupWizard={() => setSetupWizardOpen(true)}
          registerDirtyGuard={registerDirtyGuard}
          username={username}
          defaultPassword={defaultPassword}
          defaultCredentials={defaultCredentials}
        />
      ) : null}

      </Suspense>
      </PageBoundary>
      {previewRunId !== null && (
        <PreviewDialog runId={previewRunId} status={status} onClose={() => setPreviewRunId(null)} />
      )}
      <ConfirmDialog
        open={confirmRun}
        title="开始整理收件箱？"
        tone="warning"
        description="将重新扫描所有已启用的收件箱，移动并重命名文件，符合清理规则的文件会移入回收站。"
        confirmLabel="开始整理"
        busy={starting}
        onCancel={() => setConfirmRun(false)}
        onConfirm={async () => {
          setStarting(true);
          try { await handleTriggerRun(false); }
          finally { setStarting(false); setConfirmRun(false); }
        }}
      />
      {addOfflineOpen && <PageBoundary><Suspense fallback={<div role="status" className="overlay">正在打开离线任务…</div>}>
      <OfflineAddModal
        open={addOfflineOpen}
        onClose={() => setAddOfflineOpen(false)}
        onNavigate={navigate}
        onSubmitted={() => {
          setOfflineRefreshNonce((n) => n + 1);
          void refreshOfflineCount();
        }}
      />
      </Suspense></PageBoundary>}
      {setupWizardOpen && (
        <PageBoundary>
          <Suspense fallback={<div role="status" className="overlay">正在打开首次配置引导…</div>}>
            <SetupWizardModal
              open={setupWizardOpen}
              defaultPassword={defaultPassword}
              defaultCredentials={defaultCredentials}
              onClose={() => setSetupWizardOpen(false)}
              onDismiss={handleDismissSetupWizard}
              onCompleted={handleCompletedSetupWizard}
              onNavigate={navigate}
            />
          </Suspense>
        </PageBoundary>
      )}
        </AppShell>
      </CategoryProvider>
    </DiagnosticsProvider>
  );
}

export default function App() {
  return (
    <ToastProvider>
      <AppContent />
    </ToastProvider>
  );
}
