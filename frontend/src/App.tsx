import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { AppShell } from './components/AppShell';
import type { CommandItem } from './components/CommandPalette';
import { toCanonicalRoute } from './components/Navigation';
import { ToastProvider, useToast } from './components/Toast';
import { Skeleton } from './components/ui';
import { useEventStream } from './hooks/useEventStream';
import { api, setUnauthorizedHandler } from './lib/api';
import { normalizeReviewItem } from './lib/format';
import { useAppearance } from './lib/theme';
import { ExplorerPage } from './pages/ExplorerPage';
import { GovernancePage, type GovernanceSubRoute } from './pages/GovernancePage';
import { InboxPage } from './pages/InboxPage';
import type { InboxSubRoute } from './pages/inbox/types';
import { LibraryPage } from './pages/LibraryPage';
import { LoginPage } from './pages/LoginPage';
import { LogsPage, type OpsSubRoute } from './pages/LogsPage';
import { OverviewPage } from './pages/OverviewPage';
import { RulesPage, type RulesSubRoute } from './pages/RulesPage';
import { ScraperLabPage, type ScraperLabSubRoute } from './pages/ScraperLabPage';
import { SettingsPage, type SettingsSubRoute } from './pages/SettingsPage';
import type {
  AuthMeResponse,
  CanonicalNavPage,
  HistoryItem,
  LogEntry,
  NavPage,
  ReviewItem,
  SystemStatus,
  SystemVersionInfo,
  UpdateCheckResponse,
  UpdateState,
} from './types/api';

/**
 * 解析当前 URL hash 并映射到规范 v1.0.0 路由，完整兼容旧版路由：
 *  #/history -> library
 *  #/sandbox -> lab-sandbox
 *  #/rules -> rules-words
 *  #/logs -> ops-logs (?tab=runs -> ops-runs)
 *  #/workbench -> inbox-queue
 *  #/settings?tab=... -> set-*
 */
function parseHashRoute(): CanonicalNavPage {
  const rawHash = window.location.hash.replace(/^#\/?/, '').trim();
  const [rawPath = '', rawQuery = ''] = rawHash.split('?');
  const pathPart = rawPath.split('/')[0]?.trim().toLowerCase() || '';
  const queryTab = new URLSearchParams(rawQuery).get('tab')?.trim() || undefined;
  return toCanonicalRoute(pathPart, queryTab);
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

function inboxSubRouteOf(page: CanonicalNavPage): InboxSubRoute {
  if (page === 'inbox-queue') return 'queue';
  if (page === 'inbox-blacklist') return 'blacklist';
  return 'browse';
}

function govSubRouteOf(page: CanonicalNavPage): GovernanceSubRoute {
  if (page === 'gov-rewash') return 'rewash';
  if (page === 'gov-deadlinks') return 'deadlinks';
  if (page === 'gov-emby') return 'emby';
  return 'duplicates';
}

function rulesSubRouteOf(page: CanonicalNavPage): RulesSubRoute {
  if (page === 'rules-replay') return 'replay';
  if (page === 'rules-learn') return 'learn';
  if (page === 'rules-aliases') return 'aliases';
  return 'words';
}

function labSubRouteOf(page: CanonicalNavPage): ScraperLabSubRoute {
  return page === 'lab-sandbox' ? 'sandbox' : 'search';
}

function opsSubRouteOf(page: CanonicalNavPage): OpsSubRoute {
  if (page === 'ops-runs') return 'runs';
  if (page === 'ops-health') return 'health';
  if (page === 'ops-backup') return 'backup';
  return 'logs';
}

function settingsSubRouteOf(page: CanonicalNavPage): SettingsSubRoute {
  if (page === 'set-engine') return 'engine';
  if (page === 'set-media') return 'media';
  if (page === 'set-notify') return 'notify';
  if (page === 'set-emby') return 'emby';
  if (page === 'set-system') return 'system';
  return 'storage';
}

function AppContent() {
  const toast = useToast();
  const appearance = useAppearance();

  const [checkingAuth, setCheckingAuth] = useState(true);
  const [authenticated, setAuthenticated] = useState(false);
  const [defaultPassword, setDefaultPassword] = useState(false);
  const [defaultCredentials, setDefaultCredentials] = useState(false);
  const [username, setUsername] = useState('');

  const [page, setPage] = useState<CanonicalNavPage>(() => parseHashRoute());
  const [libraryCtx, setLibraryCtx] = useState<LibraryContext | null>(null);
  const [inboxCtx, setInboxCtx] = useState<InboxContext | null>(null);
  const [autoDiagnose, setAutoDiagnose] = useState(false);

  const [status, setStatus] = useState<SystemStatus | null>(null);
  const [pendingCount, setPendingCount] = useState(0);
  const [dupCount, setDupCount] = useState(0);
  const [deadlinkCount, setDeadlinkCount] = useState(0);
  const [embyPendingCount, setEmbyPendingCount] = useState(0);
  const [learnCount, setLearnCount] = useState(0);

  const [liveLogs, setLiveLogs] = useState<LogEntry[]>([]);
  const [versionInfo, setVersionInfo] = useState<SystemVersionInfo | null>(null);
  const [updateCheck, setUpdateCheck] = useState<UpdateCheckResponse | null>(null);
  const [checkingUpdate, setCheckingUpdate] = useState(false);
  const [liveUpdateState, setLiveUpdateState] = useState<UpdateState | null>(null);

  const [paletteMovies, setPaletteMovies] = useState<HistoryItem[]>([]);
  const [paletteReviews, setPaletteReviews] = useState<ReviewItem[]>([]);
  const paletteLoadedAtRef = useRef(0);
  const ctxNonceRef = useRef(0);

  const navigate = useCallback((rawPage: NavPage, rawSubTab?: string) => {
    const nextPage = toCanonicalRoute(rawPage, rawSubTab);
    setPage(nextPage);
    if (nextPage === 'library') setLibraryCtx(null);
    if (nextPage.startsWith('inbox-')) setInboxCtx(null);
    const targetHash = `#/${nextPage}`;
    if (window.location.hash !== targetHash) {
      window.location.hash = targetHash;
    }
  }, []);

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
      navigate('inbox-queue');
      if (reviewId !== undefined) {
        ctxNonceRef.current += 1;
        setInboxCtx({ reviewId, nonce: ctxNonceRef.current });
      }
    },
    [navigate],
  );

  useEffect(() => {
    const onHashChange = () => {
      setPage(parseHashRoute());
    };
    window.addEventListener('hashchange', onHashChange);
    return () => window.removeEventListener('hashchange', onHashChange);
  }, []);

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

  const refreshRuntimeData = useCallback(async () => {
    const [me, st, rev, ver, dups, dl, emby, learn] = await Promise.all([
      api.authMe().catch(() => null),
      api.getStatus().catch(() => null),
      api.listReview('pending').catch(() => ({ items: [] })),
      api.getVersion().catch(() => null),
      api.listDuplicates('pending').catch(() => null),
      api.listDeadlinks().catch(() => null),
      api.getEmbyStatus().catch(() => null),
      api.listLearnCandidates('pending').catch(() => null),
    ]);
    if (me) applyAuthMe(me);
    if (st) setStatus(st);
    setPendingCount(Array.isArray(rev.items) ? rev.items.length : 0);
    if (ver) setVersionInfo(ver);
    if (dups && Array.isArray(dups.items)) setDupCount(dups.items.length);
    if (dl && Array.isArray(dl.items)) setDeadlinkCount(dl.items.length);
    if (emby) setEmbyPendingCount((emby.pending ?? 0) + (emby.missing ?? 0));
    if (learn && Array.isArray(learn.items)) setLearnCount(learn.items.length);
  }, [applyAuthMe]);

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
      applyAuthMe(me);
      if (me.authenticated) {
        await refreshRuntimeData();
        void handleCheckUpdate(false);
      }
    } catch {
      setAuthenticated(false);
      setUsername('');
    } finally {
      setCheckingAuth(false);
    }
  }, [applyAuthMe, handleCheckUpdate, refreshRuntimeData]);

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
          '可在「实时日志流」中观察进度',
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
    setUsername('');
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
        subtitle: '检测存储 / MetaTube / FFmpeg / AI / 推送 / Emby',
        run: () => navigate('ops-health'),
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
            className="login-dialog kk-stack"
            style={{ gap: '0.875rem' }}
          >
            <Skeleton style={{ height: 32, width: 176 }} />
            <Skeleton style={{ height: 44 }} />
            <Skeleton style={{ height: 44 }} />
            <Skeleton style={{ height: 44 }} />
          </div>
        </div>
      </>
    );
  }

  if (!authenticated) {
    return (
      <LoginPage
        defaultPassword={defaultPassword}
        defaultCredentials={defaultCredentials}
        appearance={appearance}
        versionText={versionInfo?.current?.version}
        onLoginSuccess={(goToSettings) => {
          if (goToSettings) {
            navigate('set-system');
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
      dupCount={dupCount}
      deadlinkCount={deadlinkCount}
      embyPendingCount={embyPendingCount}
      learnCount={learnCount}
      sseConnected={sseConnected}
      username={username}
      defaultPassword={defaultPassword}
      defaultCredentials={defaultCredentials}
      appearance={appearance}
      onOpenAppearance={() => navigate('set-system')}
      onLogout={handleLogout}
      versionInfo={versionInfo}
      updateCheck={updateCheck}
      onOpenUpdate={() => navigate('set-system')}
      onOpenCommandPalette={handleOpenCommandPalette}
      commandItems={commandItems}
    >
      {page === 'overview' ? (
        <OverviewPage
          status={status}
          liveLogs={liveLogs}
          sseConnected={sseConnected}
          dupCount={dupCount}
          deadlinkCount={deadlinkCount}
          embyPendingCount={embyPendingCount}
          learnCount={learnCount}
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

      {page.startsWith('inbox-') ? (
        <InboxPage
          key={`inbox-${inboxCtx?.nonce ?? 0}`}
          subRoute={inboxSubRouteOf(page)}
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

      {page.startsWith('gov-') ? (
        <GovernancePage
          subRoute={govSubRouteOf(page)}
          onNavigate={navigate}
          onCountsChange={(counts) => {
            if (counts.dupCount !== undefined) setDupCount(counts.dupCount);
            if (counts.deadlinkCount !== undefined) setDeadlinkCount(counts.deadlinkCount);
            if (counts.embyPendingCount !== undefined) {
              setEmbyPendingCount(counts.embyPendingCount);
            }
          }}
        />
      ) : null}

      {page === 'explorer' ? <ExplorerPage onNavigate={navigate} /> : null}

      {page.startsWith('rules-') ? (
        <RulesPage
          subRoute={rulesSubRouteOf(page)}
          onNavigate={navigate}
          onLearnCountChange={setLearnCount}
        />
      ) : null}

      {page.startsWith('lab-') ? (
        <ScraperLabPage
          subRoute={labSubRouteOf(page)}
          onNavigate={navigate}
        />
      ) : null}

      {page.startsWith('ops-') ? (
        <LogsPage
          subRoute={opsSubRouteOf(page)}
          liveLogs={liveLogs}
          status={status}
          sseConnected={sseConnected}
          onCancelRun={handleCancelRun}
          onTriggerRun={handleTriggerRun}
          onNavigate={navigate}
          onRefreshAll={refreshRuntimeData}
        />
      ) : null}

      {page.startsWith('set-') ? (
        <SettingsPage
          subRoute={settingsSubRouteOf(page)}
          appearance={appearance}
          status={status}
          versionInfo={versionInfo}
          updateCheck={updateCheck}
          liveUpdateState={liveUpdateState}
          checkingUpdate={checkingUpdate}
          onCheckUpdate={handleCheckUpdate}
          onRefreshAll={refreshRuntimeData}
          onNavigate={navigate}
          username={username}
          defaultPassword={defaultPassword}
          defaultCredentials={defaultCredentials}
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
