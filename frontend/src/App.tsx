import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { AppShell } from './components/AppShell';
import type { CommandItem } from './components/CommandPalette';
import { ToastProvider, useToast } from './components/Toast';
import { Skeleton } from './components/ui';
import { useEventStream } from './hooks/useEventStream';
import { api, setUnauthorizedHandler } from './lib/api';
import { normalizeReviewItem } from './lib/format';
import { useAppearance } from './lib/theme';
import { ExplorerPage } from './pages/ExplorerPage';
import { InboxPage } from './pages/InboxPage';
import { LibraryPage } from './pages/LibraryPage';
import { LoginPage } from './pages/LoginPage';
import { LogsPage, type LogsTab } from './pages/LogsPage';
import { OverviewPage } from './pages/OverviewPage';
import { ScraperLabPage, type ScraperLabTab } from './pages/ScraperLabPage';
import { SettingsPage, type SettingsTab } from './pages/SettingsPage';
import type {
  HistoryItem,
  LogEntry,
  NavPage,
  ReviewItem,
  SystemStatus,
  SystemVersionInfo,
  UpdateCheckResponse,
  UpdateState,
} from './types/api';

/** 路由表中的规范页面（旧值 history/sandbox/logs 仅作 hash 兼容，进入后立即归一） */
const VALID_PAGES: readonly NavPage[] = [
  'overview',
  'inbox',
  'library',
  'explorer',
  'lab',
  'activity',
  'settings',
];

const VALID_SETTINGS_TABS = new Set<SettingsTab>([
  'storage',
  'metatube',
  'media',
  'engine',
  'security',
  'appearance',
  'update',
]);

interface ParsedHashRoute {
  page: NavPage;
  subTab?: string;
}

/**
 * hash 兼容对照：
 *  #/history → library；#/sandbox → lab(sandbox)；#/rules → lab(rules)；
 *  #/logs、#/tasks → activity（保留 ?tab=live|runs）；#/workbench → inbox；其余未知 → overview
 */
function parseHashRoute(): ParsedHashRoute {
  const rawHash = window.location.hash.replace(/^#\/?/, '').trim();
  const [rawPath = '', rawQuery = ''] = rawHash.split('?');
  const pathPart = rawPath.split('/')[0]?.trim().toLowerCase() || '';
  const queryTab = new URLSearchParams(rawQuery).get('tab')?.trim() || undefined;

  switch (pathPart) {
    case 'workbench':
      return { page: 'inbox' };
    case 'history':
      return { page: 'library' };
    case 'sandbox':
      return { page: 'lab', subTab: queryTab ?? 'sandbox' };
    case 'rules':
      return { page: 'lab', subTab: queryTab ?? 'rules' };
    case 'logs':
    case 'tasks':
      return { page: 'activity', subTab: queryTab };
    default:
      break;
  }
  if (VALID_PAGES.includes(pathPart as NavPage)) {
    return { page: pathPart as NavPage, subTab: queryTab };
  }
  return { page: 'overview' };
}

/** 把调用方可能传入的旧 NavPage 值归一为新页面 */
function normalizeNav(
  page: NavPage,
  subTab?: string,
): { page: NavPage; subTab?: string } {
  if (page === 'history') return { page: 'library', subTab };
  if (page === 'sandbox') return { page: 'lab', subTab: subTab ?? 'sandbox' };
  if (page === 'logs') return { page: 'activity', subTab };
  return { page, subTab };
}

function isSettingsTab(val: string | undefined): val is SettingsTab {
  return Boolean(val && VALID_SETTINGS_TABS.has(val as SettingsTab));
}

function isLabTab(val: string | undefined): val is ScraperLabTab {
  return val === 'search' || val === 'sandbox' || val === 'rules';
}

function isLogsTab(val: string | undefined): val is LogsTab {
  return val === 'live' || val === 'runs';
}

interface LibraryContext {
  actor?: string;
  focusId?: number;
  nonce: number;
}

interface InboxContext {
  reviewId?: number;
  nonce: number;
}

function AppContent() {
  const toast = useToast();
  const appearance = useAppearance();

  const initialRoute = parseHashRoute();
  const [checkingAuth, setCheckingAuth] = useState(true);
  const [authenticated, setAuthenticated] = useState(false);
  const [defaultPassword, setDefaultPassword] = useState(false);

  const [page, setPage] = useState<NavPage>(initialRoute.page);
  const [settingsTab, setSettingsTab] = useState<SettingsTab>(() =>
    initialRoute.page === 'settings' && isSettingsTab(initialRoute.subTab)
      ? initialRoute.subTab
      : 'storage',
  );
  const [labTab, setLabTab] = useState<ScraperLabTab>(() =>
    initialRoute.page === 'lab' && isLabTab(initialRoute.subTab)
      ? initialRoute.subTab
      : 'search',
  );
  const [labNonce, setLabNonce] = useState(0);
  const [logsTab, setLogsTab] = useState<LogsTab>(() =>
    initialRoute.page === 'activity' && initialRoute.subTab === 'runs'
      ? 'runs'
      : 'live',
  );
  const [libraryCtx, setLibraryCtx] = useState<LibraryContext | null>(null);
  const [inboxCtx, setInboxCtx] = useState<InboxContext | null>(null);
  const [autoDiagnose, setAutoDiagnose] = useState(false);

  const [status, setStatus] = useState<SystemStatus | null>(null);
  const [pendingCount, setPendingCount] = useState(0);
  const [liveLogs, setLiveLogs] = useState<LogEntry[]>([]);
  const [versionInfo, setVersionInfo] = useState<SystemVersionInfo | null>(
    null,
  );
  const [updateCheck, setUpdateCheck] = useState<UpdateCheckResponse | null>(
    null,
  );
  const [checkingUpdate, setCheckingUpdate] = useState(false);
  const [liveUpdateState, setLiveUpdateState] = useState<UpdateState | null>(
    null,
  );

  const [paletteMovies, setPaletteMovies] = useState<HistoryItem[]>([]);
  const [paletteReviews, setPaletteReviews] = useState<ReviewItem[]>([]);
  const paletteLoadedAtRef = useRef(0);
  const ctxNonceRef = useRef(0);

  const applySubTab = useCallback((nextPage: NavPage, subTab?: string) => {
    if (nextPage === 'settings' && isSettingsTab(subTab)) {
      setSettingsTab(subTab);
    } else if (nextPage === 'lab' && isLabTab(subTab)) {
      setLabTab(subTab);
      setLabNonce((n) => n + 1);
    } else if (nextPage === 'activity' && isLogsTab(subTab)) {
      setLogsTab(subTab);
    }
  }, []);

  const navigate = useCallback(
    (rawPage: NavPage, rawSubTab?: string) => {
      const { page: nextPage, subTab } = normalizeNav(rawPage, rawSubTab);
      setPage(nextPage);
      applySubTab(nextPage, subTab);
      // 普通导航不携带跨页参数；openLibrary / openInbox 会在其后重新写入
      if (nextPage === 'library') setLibraryCtx(null);
      if (nextPage === 'inbox') setInboxCtx(null);
      const targetHash = subTab
        ? `#/${nextPage}?tab=${encodeURIComponent(subTab)}`
        : `#/${nextPage}`;
      if (window.location.hash !== targetHash) {
        window.location.hash = targetHash;
      }
    },
    [applySubTab],
  );

  const openLibrary = useCallback(
    (opts: { actor?: string; focusId?: number }) => {
      navigate('library');
      ctxNonceRef.current += 1;
      setLibraryCtx({ ...opts, nonce: ctxNonceRef.current });
    },
    [navigate],
  );

  const openInbox = useCallback(
    (reviewId?: number) => {
      navigate('inbox');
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
      setPage(next.page);
      applySubTab(next.page, next.subTab);
    };
    window.addEventListener('hashchange', onHashChange);
    return () => window.removeEventListener('hashchange', onHashChange);
  }, [applySubTab]);

  useEffect(() => {
    setUnauthorizedHandler(() => {
      setAuthenticated(false);
    });
    return () => setUnauthorizedHandler(null);
  }, []);

  const refreshRuntimeData = useCallback(async () => {
    const [me, st, rev, ver] = await Promise.all([
      api.authMe().catch(() => null),
      api.getStatus().catch(() => null),
      api.listReview('pending').catch(() => ({ items: [] })),
      api.getVersion().catch(() => null),
    ]);
    if (me) {
      setDefaultPassword(me.default_password);
    }
    if (st) setStatus(st);
    setPendingCount(Array.isArray(rev.items) ? rev.items.length : 0);
    if (ver) setVersionInfo(ver);
  }, []);

  const handleCheckUpdate = useCallback(async (force: boolean) => {
    setCheckingUpdate(true);
    try {
      const [ver, chk] = await Promise.all([
        api.getVersion().catch(() => null),
        api.checkUpdate(force),
      ]);
      if (ver) setVersionInfo(ver);
      setUpdateCheck(chk);
    } catch {
      // ignore background update check network errors
    } finally {
      setCheckingUpdate(false);
    }
  }, []);

  const refreshAuthAndBootstrap = useCallback(async () => {
    setCheckingAuth(true);
    try {
      const me = await api.authMe();
      setAuthenticated(me.authenticated);
      setDefaultPassword(me.default_password);
      if (me.authenticated) {
        await refreshRuntimeData();
        void handleCheckUpdate(false);
      }
    } catch {
      setAuthenticated(false);
    } finally {
      setCheckingAuth(false);
    }
  }, [handleCheckUpdate, refreshRuntimeData]);

  useEffect(() => {
    void refreshAuthAndBootstrap();
  }, [refreshAuthAndBootstrap]);

  const handleStatusEvent = useCallback((nextStatus: SystemStatus) => {
    setStatus(nextStatus);
  }, []);

  const handleLogEvent = useCallback((entry: LogEntry) => {
    setLiveLogs((prev) => [...prev.slice(-499), entry]);
  }, []);

  const handleUpdateEvent = useCallback((state: UpdateState) => {
    setLiveUpdateState(state);
  }, []);

  const { connected: sseConnected } = useEventStream({
    enabled: authenticated,
    onStatus: handleStatusEvent,
    onLog: handleLogEvent,
    onUpdate: handleUpdateEvent,
  });

  const handleTriggerRun = useCallback(
    async (dryRun: boolean) => {
      try {
        const res = await api.triggerRun(dryRun);
        toast.success(
          dryRun
            ? `已启动干跑任务 #${res.run_id}`
            : `已启动正式整理任务 #${res.run_id}`,
          '可在「运行日志」中观察进度',
        );
        const st = await api.getStatus().catch(() => null);
        if (st) setStatus(st);
      } catch (err) {
        toast.error(
          '触发运行失败',
          err instanceof Error ? err.message : undefined,
        );
      }
    },
    [toast],
  );

  const handleCancelRun = useCallback(async () => {
    try {
      await api.cancelRun();
      toast.info('已发送安全中止信号', '当前操作完成后将停机');
      const st = await api.getStatus().catch(() => null);
      if (st) setStatus(st);
    } catch (err) {
      toast.error(
        '中止任务失败',
        err instanceof Error ? err.message : undefined,
      );
    }
  }, [toast]);

  const handleLogout = useCallback(async () => {
    try {
      await api.logout();
    } catch {
      // clear client session anyway
    }
    setAuthenticated(false);
    setLiveLogs([]);
  }, []);

  /** 命令面板被打开时懒加载：最近 50 条已入库影片 + 待确认条目（30 秒内不重复请求） */
  const handleOpenCommandPalette = useCallback(() => {
    const now = Date.now();
    if (now - paletteLoadedAtRef.current < 30_000) return;
    paletteLoadedAtRef.current = now;
    void api
      .queryHistory({ page: 1, page_size: 50, only_live: true })
      .then((res) => setPaletteMovies(Array.isArray(res.items) ? res.items : []))
      .catch(() => {
        paletteLoadedAtRef.current = 0;
      });
    void api
      .listReview('pending')
      .then((res) => setPaletteReviews(Array.isArray(res.items) ? res.items : []))
      .catch(() => {});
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
        id: 'action:dry-run',
        group: '操作',
        title: '干跑预览',
        subtitle: '仅模拟，不移动文件',
        run: () => void handleTriggerRun(true),
      },
      {
        id: 'action:live-run',
        group: '操作',
        title: '正式整理',
        subtitle: '立即执行一次整理',
        run: () => void handleTriggerRun(false),
      },
      {
        id: 'action:diagnose',
        group: '操作',
        title: '全链路体检',
        subtitle: '在概览页检测存储 / MetaTube / FFmpeg / AI',
        run: () => {
          navigate('overview');
          setAutoDiagnose(true);
        },
      },
    ];
    return [...actions, ...reviews, ...movies];
  }, [
    handleTriggerRun,
    navigate,
    openInbox,
    openLibrary,
    paletteMovies,
    paletteReviews,
  ]);

  if (checkingAuth) {
    return (
      <>
        <div className="ambient-backdrop" aria-hidden="true" />
        <div className="login-page">
          <div
            className="kk-card kk-stack"
            style={{ width: 'min(416px, 100%)', padding: 28, gap: 14 }}
          >
            <Skeleton style={{ height: 30, width: 176 }} />
            <Skeleton style={{ height: 42 }} />
            <Skeleton style={{ height: 42 }} />
          </div>
        </div>
      </>
    );
  }

  if (!authenticated) {
    return (
      <LoginPage
        defaultPassword={defaultPassword}
        appearance={appearance}
        onLoginSuccess={(goToSettings) => {
          if (goToSettings) {
            navigate('settings', 'security');
          }
          void refreshAuthAndBootstrap();
        }}
      />
    );
  }

  return (
    <AppShell
      currentPage={page}
      onNavigate={(next) => navigate(next)}
      status={status}
      pendingCount={pendingCount}
      sseConnected={sseConnected}
      defaultPassword={defaultPassword}
      appearance={appearance}
      onOpenAppearance={() => navigate('settings', 'appearance')}
      onLogout={handleLogout}
      versionInfo={versionInfo}
      updateCheck={updateCheck}
      onOpenUpdate={() => navigate('settings', 'update')}
      onOpenCommandPalette={handleOpenCommandPalette}
      commandItems={commandItems}
    >
      {page === 'overview' ? (
        <OverviewPage
          status={status}
          liveLogs={liveLogs}
          sseConnected={sseConnected}
          onNavigate={navigate}
          onTriggerRun={handleTriggerRun}
          onCancelRun={handleCancelRun}
          onOpenLibrary={openLibrary}
          onOpenReview={openInbox}
          onPendingCountChange={setPendingCount}
          autoDiagnose={autoDiagnose}
          onAutoDiagnoseHandled={() => setAutoDiagnose(false)}
        />
      ) : null}

      {page === 'inbox' ? (
        <InboxPage
          key={`inbox-${inboxCtx?.nonce ?? 0}`}
          onNavigate={navigate}
          onPendingCountChange={setPendingCount}
          status={status}
          liveLogs={liveLogs}
          sseConnected={sseConnected}
          focusReviewId={inboxCtx?.reviewId}
        />
      ) : null}

      {page === 'library' ? (
        <LibraryPage
          key={`library-${libraryCtx?.nonce ?? 0}`}
          initialActor={libraryCtx?.actor}
          focusHistoryId={libraryCtx?.focusId}
          onNavigate={navigate}
        />
      ) : null}

      {page === 'explorer' ? <ExplorerPage onNavigate={navigate} /> : null}

      {page === 'lab' ? (
        <ScraperLabPage key={`lab-${labNonce}`} initialTab={labTab} />
      ) : null}

      {page === 'activity' ? (
        <LogsPage
          liveLogs={liveLogs}
          status={status}
          sseConnected={sseConnected}
          onCancelRun={handleCancelRun}
          onTriggerRun={handleTriggerRun}
          initialTab={logsTab}
        />
      ) : null}

      {page === 'settings' ? (
        <SettingsPage
          initialTab={settingsTab}
          appearance={appearance}
          status={status}
          versionInfo={versionInfo}
          updateCheck={updateCheck}
          liveUpdateState={liveUpdateState}
          checkingUpdate={checkingUpdate}
          onCheckUpdate={handleCheckUpdate}
          onRefreshAll={refreshRuntimeData}
          onNavigate={navigate}
          defaultPassword={defaultPassword}
        />
      ) : null}
    </AppShell>
  );
}

export default function App() {
  return (
    <ToastProvider>
      <AppContent />
    </ToastProvider>
  );
}
