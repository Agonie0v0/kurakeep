import { useCallback, useEffect, useState } from 'react';
import { AppShell } from './components/AppShell';
import { ToastProvider, useToast } from './components/Toast';
import { UpdateModal } from './components/UpdateModal';
import { Skeleton } from './components/ui';
import { useEventStream } from './hooks/useEventStream';
import { useTheme } from './hooks/useTheme';
import { api, setUnauthorizedHandler } from './lib/api';
import { HistoryPage } from './pages/HistoryPage';
import { LoginPage } from './pages/LoginPage';
import { OverviewPage } from './pages/OverviewPage';
import { RulesPage } from './pages/RulesPage';
import { SandboxPage } from './pages/SandboxPage';
import { SettingsPage } from './pages/SettingsPage';
import { TasksPage } from './pages/TasksPage';
import { WorkbenchPage } from './pages/WorkbenchPage';
import type {
  LogEntry,
  NavPage,
  SystemStatus,
  SystemVersionInfo,
  UpdateCheckResponse,
  UpdateState,
} from './types/api';

const VALID_PAGES: NavPage[] = [
  'overview',
  'workbench',
  'tasks',
  'sandbox',
  'history',
  'rules',
  'settings',
];

function getInitialPage(): NavPage {
  const hash = window.location.hash.replace(/^#\/?/, '').trim() as NavPage;
  return VALID_PAGES.includes(hash) ? hash : 'overview';
}

function AppContent() {
  const toast = useToast();
  const { theme, toggleTheme } = useTheme();

  const [checkingAuth, setCheckingAuth] = useState(true);
  const [authenticated, setAuthenticated] = useState(false);
  const [defaultPassword, setDefaultPassword] = useState(false);
  const [page, setPage] = useState<NavPage>(getInitialPage);

  const [status, setStatus] = useState<SystemStatus | null>(null);
  const [pendingCount, setPendingCount] = useState(0);
  const [liveLogs, setLiveLogs] = useState<LogEntry[]>([]);
  const [versionInfo, setVersionInfo] = useState<SystemVersionInfo | null>(null);
  const [updateCheck, setUpdateCheck] = useState<UpdateCheckResponse | null>(null);
  const [liveUpdateState, setLiveUpdateState] = useState<UpdateState | null>(null);
  const [updateModalOpen, setUpdateModalOpen] = useState(false);

  const navigate = useCallback((next: NavPage) => {
    setPage(next);
    const targetHash = `#/${next}`;
    if (window.location.hash !== targetHash) {
      window.location.hash = targetHash;
    }
  }, []);

  useEffect(() => {
    const onHashChange = () => {
      setPage(getInitialPage());
    };
    window.addEventListener('hashchange', onHashChange);
    return () => window.removeEventListener('hashchange', onHashChange);
  }, []);

  useEffect(() => {
    setUnauthorizedHandler(() => {
      setAuthenticated(false);
    });
    return () => setUnauthorizedHandler(null);
  }, []);

  const refreshAuthAndBootstrap = useCallback(async () => {
    setCheckingAuth(true);
    try {
      const me = await api.authMe();
      setAuthenticated(me.authenticated);
      setDefaultPassword(me.default_password);
      if (me.authenticated) {
        const [st, rev, ver] = await Promise.all([
          api.getStatus().catch(() => null),
          api.listReview('pending').catch(() => ({ items: [] })),
          api.getVersion().catch(() => null),
        ]);
        if (st) setStatus(st);
        setPendingCount(Array.isArray(rev.items) ? rev.items.length : 0);
        if (ver) setVersionInfo(ver);
        void api.checkUpdate(false).then(setUpdateCheck).catch(() => {});
      }
    } catch {
      setAuthenticated(false);
    } finally {
      setCheckingAuth(false);
    }
  }, []);

  useEffect(() => {
    void refreshAuthAndBootstrap();
  }, [refreshAuthAndBootstrap]);

  const handleStatusEvent = useCallback((nextStatus: SystemStatus) => {
    setStatus(nextStatus);
  }, []);

  const handleLogEvent = useCallback((entry: LogEntry) => {
    setLiveLogs((prev) => [...prev.slice(-299), entry]);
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
          dryRun ? `已启动干跑任务 #${res.run_id}` : `已启动正式整理任务 #${res.run_id}`,
          '可在「实时任务与日志」中观察进度',
        );
        const st = await api.getStatus().catch(() => null);
        if (st) setStatus(st);
      } catch (err) {
        toast.error('触发运行失败', err instanceof Error ? err.message : undefined);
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
      toast.error('中止任务失败', err instanceof Error ? err.message : undefined);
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
      <div className="flex min-h-screen items-center justify-center bg-[var(--bg-canvas)] p-6">
        <div className="kk-card w-full max-w-md space-y-4 p-6">
          <Skeleton className="h-8 w-44" />
          <Skeleton className="h-10 w-full" />
          <Skeleton className="h-10 w-full" />
        </div>
      </div>
    );
  }

  if (!authenticated) {
    return (
      <LoginPage
        defaultPassword={defaultPassword}
        theme={theme}
        onToggleTheme={toggleTheme}
        onLoginSuccess={(goToSettings) => {
          if (goToSettings) {
            navigate('settings');
          }
          void refreshAuthAndBootstrap();
        }}
      />
    );
  }

  return (
    <>
      <AppShell
        currentPage={page}
        onNavigate={navigate}
        status={status}
        pendingCount={pendingCount}
        sseConnected={sseConnected}
        defaultPassword={defaultPassword}
        theme={theme}
        onToggleTheme={toggleTheme}
        onTriggerRun={handleTriggerRun}
        onCancelRun={handleCancelRun}
        onLogout={handleLogout}
        versionInfo={versionInfo}
        updateCheck={updateCheck}
        onOpenUpdate={() => setUpdateModalOpen(true)}
      >
      {page === 'overview' ? (
        <OverviewPage
          liveStatus={status}
          onNavigate={navigate}
          onTriggerRun={handleTriggerRun}
        />
      ) : null}

      {page === 'workbench' ? (
        <WorkbenchPage onPendingCountChange={setPendingCount} />
      ) : null}

      {page === 'tasks' ? (
        <TasksPage
          liveStatus={status}
          liveLogs={liveLogs}
          sseConnected={sseConnected}
          onTriggerRun={handleTriggerRun}
          onCancelRun={handleCancelRun}
        />
      ) : null}

      {page === 'sandbox' ? <SandboxPage /> : null}

      {page === 'history' ? <HistoryPage /> : null}

      {page === 'rules' ? <RulesPage /> : null}

      {page === 'settings' ? (
        <SettingsPage
          versionInfo={versionInfo}
          updateCheck={updateCheck}
          onOpenUpdate={() => setUpdateModalOpen(true)}
          onConfigSaved={() => {
            void api.getStatus().then(setStatus).catch(() => {});
          }}
          onPasswordChanged={() => {
            setDefaultPassword(false);
          }}
        />
      ) : null}
    </AppShell>
      <UpdateModal
        open={updateModalOpen}
        onClose={() => setUpdateModalOpen(false)}
        versionInfo={versionInfo}
        checkResult={updateCheck}
        liveUpdateState={liveUpdateState}
        onCheckResult={setUpdateCheck}
        onVersionInfo={setVersionInfo}
      />
    </>
  );
}

export default function App() {
  return (
    <ToastProvider>
      <AppContent />
    </ToastProvider>
  );
}
