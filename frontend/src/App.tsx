import { useCallback, useEffect, useState } from 'react';
import { AppShell } from './components/AppShell';
import { ToastProvider, useToast } from './components/Toast';
import { Skeleton } from './components/ui';
import { useEventStream } from './hooks/useEventStream';
import { api, setUnauthorizedHandler } from './lib/api';
import { useAppearance } from './lib/theme';
import { HistoryPage } from './pages/HistoryPage';
import { InboxPage } from './pages/InboxPage';
import { LoginPage } from './pages/LoginPage';
import { LogsPage, type LogsTab } from './pages/LogsPage';
import { OverviewPage } from './pages/OverviewPage';
import {
  SandboxRulesPage,
  type SandboxRulesTab,
} from './pages/SandboxRulesPage';
import { SettingsPage, type SettingsTab } from './pages/SettingsPage';
import type {
  LogEntry,
  NavPage,
  SystemStatus,
  SystemVersionInfo,
  UpdateCheckResponse,
  UpdateState,
} from './types/api';

const VALID_PAGES: readonly NavPage[] = [
  'inbox',
  'overview',
  'history',
  'sandbox',
  'logs',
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

function parseHashRoute(): ParsedHashRoute {
  const rawHash = window.location.hash.replace(/^#\/?/, '').trim();
  const [rawPath = '', rawQuery = ''] = rawHash.split('?');
  const pathPart = rawPath.split('/')[0]?.trim().toLowerCase() || '';
  const queryTab = new URLSearchParams(rawQuery).get('tab')?.trim() || undefined;

  if (pathPart === 'workbench') {
    return { page: 'inbox', subTab: queryTab };
  }
  if (pathPart === 'tasks') {
    return { page: 'logs', subTab: queryTab };
  }
  if (pathPart === 'rules') {
    return { page: 'sandbox', subTab: queryTab ?? 'rules' };
  }
  if (VALID_PAGES.includes(pathPart as NavPage)) {
    return { page: pathPart as NavPage, subTab: queryTab };
  }
  return { page: 'inbox' };
}

function isSettingsTab(val: string | undefined): val is SettingsTab {
  return Boolean(val && VALID_SETTINGS_TABS.has(val as SettingsTab));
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
  const [sandboxTab, setSandboxTab] = useState<SandboxRulesTab>(() =>
    initialRoute.page === 'sandbox' && initialRoute.subTab === 'rules'
      ? 'rules'
      : 'sandbox',
  );
  const [logsTab, setLogsTab] = useState<LogsTab>(() =>
    initialRoute.page === 'logs' && initialRoute.subTab === 'runs'
      ? 'runs'
      : 'live',
  );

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

  const applySubTab = useCallback((nextPage: NavPage, subTab?: string) => {
    if (nextPage === 'settings' && isSettingsTab(subTab)) {
      setSettingsTab(subTab);
    } else if (
      nextPage === 'sandbox' &&
      (subTab === 'sandbox' || subTab === 'rules')
    ) {
      setSandboxTab(subTab);
    } else if (
      nextPage === 'logs' &&
      (subTab === 'live' || subTab === 'runs')
    ) {
      setLogsTab(subTab);
    }
  }, []);

  const navigate = useCallback(
    (nextPage: NavPage, subTab?: string) => {
      setPage(nextPage);
      applySubTab(nextPage, subTab);
      const targetHash = subTab
        ? `#/${nextPage}?tab=${encodeURIComponent(subTab)}`
        : `#/${nextPage}`;
      if (window.location.hash !== targetHash) {
        window.location.hash = targetHash;
      }
    },
    [applySubTab],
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
    >
      {page === 'inbox' ? (
        <InboxPage
          onNavigate={navigate}
          onPendingCountChange={setPendingCount}
          status={status}
          liveLogs={liveLogs}
          sseConnected={sseConnected}
        />
      ) : null}

      {page === 'overview' ? (
        <OverviewPage
          status={status}
          liveLogs={liveLogs}
          sseConnected={sseConnected}
          onNavigate={navigate}
          onTriggerRun={handleTriggerRun}
          onCancelRun={handleCancelRun}
        />
      ) : null}

      {page === 'history' ? <HistoryPage onNavigate={navigate} /> : null}

      {page === 'sandbox' ? (
        <SandboxRulesPage initialTab={sandboxTab} />
      ) : null}

      {page === 'logs' ? (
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
