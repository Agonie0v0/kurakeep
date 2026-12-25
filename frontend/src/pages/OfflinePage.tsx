import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  CheckCircle2,
  Clock,
  Download,
  FolderInput,
  FolderOpen,
  Play,
  RefreshCw,
  RotateCw,
  Trash2,
  Workflow,
  XCircle,
} from 'lucide-react';
import {
  OfflineComposer,
  extractInboxTargetsFromRoots,
  hasConfiguredOfflineTarget,
  isOfflineTaskActive,
  normalizeOfflineStatus,
  readOfflineAutoOrganize,
  resolveOfflineFallback,
  taskProgressPct,
  writeOfflineAutoOrganize,
  type OfflineFallbackContext,
  type OfflineTaskStatus,
} from '../components/OfflineAddModal';
import { useToast } from '../components/Toast';
import {
  Badge,
  Button,
  Callout,
  ConfirmDialog,
  EmptyState,
  PageHeader,
  type BadgeVariant,
} from '../components/ui';
import { ApiError, api } from '../lib/api';
import { onConfigUpdated } from '../lib/configSync';
import { formatBytes, formatShortTime } from '../lib/format';
import '../styles/organize-progress.css';
import '../styles/stitch-ingest.css';
import type {
  NavPage,
  OfflineListResponse,
  OfflineTargetOption,
  OfflineTask,
} from '../types/api';

export interface OfflinePageProps {
  onNavigate: (page: NavPage, subTab?: string) => void;
  onConfirmRun: () => void;
  onOfflineCountChange?: (count: number) => void;
  refreshNonce?: number;
}

type StatusFilter = 'all' | OfflineTaskStatus;
type ProtocolFilter = 'all' | 'Magnet' | 'ED2K' | 'HTTP' | 'Torrent';

const PROTOCOL_FILTERS: readonly { id: ProtocolFilter; label: string }[] = [
  { id: 'all', label: '全部协议' },
  { id: 'Magnet', label: 'Magnet' },
  { id: 'ED2K', label: 'ED2K' },
  { id: 'HTTP', label: 'HTTP' },
  { id: 'Torrent', label: 'Torrent' },
];

function SegmentedTargetPath({ path }: { path: string }) {
  const trimmed = path.replace(/[\\/]+$/, '');
  const slashIdx = Math.max(trimmed.lastIndexOf('/'), trimmed.lastIndexOf('\\'));
  if (slashIdx < 0) {
    return <span className="mono t-meta trunc" title={path}>{path}</span>;
  }
  const parent = trimmed.slice(0, slashIdx + 1);
  const leaf = trimmed.slice(slashIdx + 1);
  return (
    <span className="prism-path-seg t-meta trunc" title={path}>
      <span className="prism-path-parent">{parent}</span>
      <span className="prism-path-leaf">{leaf}</span>
    </span>
  );
}

const STATUS_META: Record<
  OfflineTaskStatus,
  { label: string; variant: BadgeVariant; tone: 'accent' | 'ok' | 'danger' }
> = {
  running: { label: '进行中', variant: 'brand', tone: 'accent' },
  done: { label: '已完成', variant: 'ok', tone: 'ok' },
  failed: { label: '失败', variant: 'danger', tone: 'danger' },
};

function inferSourceTag(task: OfflineTask): string | null {
  const url = (task.url || '').trim().toLowerCase();
  if (url.startsWith('magnet:')) return 'Magnet';
  if (url.startsWith('ed2k:')) return 'ED2K';
  if (url.startsWith('http://') || url.startsWith('https://')) return 'HTTP';
  if (task.name?.toLowerCase().endsWith('.torrent')) return 'Torrent';
  return null;
}

function isNumericCid(ref: string): boolean {
  return /^\d+$/.test(ref);
}

function isWindowsPathRef(ref: string): boolean {
  return /^[a-zA-Z]:(?:[\\/]|$)/.test(ref);
}

function isPathLikeRef(ref: string): boolean {
  return ref.startsWith('/') || isWindowsPathRef(ref);
}

function normalizeCompareRef(raw: string | undefined | null): string {
  const s = (raw ?? '').trim();
  if (!s) return '';
  if (isWindowsPathRef(s)) {
    const slashed = s.replace(/\\/g, '/').replace(/\/+/g, '/');
    const withRoot = slashed.length === 2 ? `${slashed}/` : slashed;
    const trimmed =
      withRoot.length > 3 ? withRoot.replace(/\/+$/, '') : withRoot;
    return trimmed.toLowerCase();
  }
  if (s.startsWith('/')) {
    const collapsed = s.replace(/\\/g, '/').replace(/\/+/g, '/');
    return collapsed.length > 1 ? collapsed.replace(/\/+$/, '') : '/';
  }
  return s;
}

function matchesInboxRef(cand: string, inboxRef: string): boolean {
  if (cand === inboxRef) return true;
  if (inboxRef === '/') {
    return cand.startsWith('/');
  }
  if (/^[a-z]:\/$/.test(inboxRef)) {
    return cand.startsWith(inboxRef);
  }
  if (isPathLikeRef(inboxRef) && isPathLikeRef(cand)) {
    return cand.startsWith(`${inboxRef}/`);
  }
  return false;
}

function isTaskInConfiguredInbox(
  task: OfflineTask,
  configuredInboxRefs: readonly string[],
  backend?: string,
  hasUnresolvedPathInbox = false,
): boolean {
  if (configuredInboxRefs.length === 0 && !hasUnresolvedPathInbox) return false;
  const normalizedSavePath = normalizeCompareRef(task.save_path);
  const normalizedDirId = normalizeCompareRef(task.dir_id);
  const candidates = [normalizedSavePath, normalizedDirId].filter(Boolean);
  if (candidates.length === 0) return false;

  if (
    candidates.some((cand) =>
      configuredInboxRefs.some((inboxRef) => matchesInboxRef(cand, inboxRef)),
    )
  ) {
    return true;
  }

  // 115 后端：任务仅有纯数字 dir_id（无 save_path）且未直接命中已知 CID 时，
  // 若存在未解析出数字 CID 的路径型收件箱，或收件箱集合与任务引用不可比，
  // 不误判为「非收件箱」而隐藏「整理收件箱」按钮。
  const is115 = (backend ?? '').trim().toLowerCase() === '115';
  if (is115) {
    const taskOnlyNumericDirId =
      !normalizedSavePath && isNumericCid(normalizedDirId);
    if (taskOnlyNumericDirId && hasUnresolvedPathInbox) {
      return true;
    }
    const taskHasNumeric = candidates.some(isNumericCid);
    const taskHasPath = candidates.some(isPathLikeRef);
    const inboxHasNumeric = configuredInboxRefs.some(isNumericCid);
    const inboxHasPath = configuredInboxRefs.some(isPathLikeRef);
    const hasComparableSet =
      (taskHasNumeric && inboxHasNumeric) || (taskHasPath && inboxHasPath);
    if (!hasComparableSet) {
      return true;
    }
  }

  return false;
}

export function OfflinePage({
  onNavigate,
  onConfirmRun,
  onOfflineCountChange,
  refreshNonce = 0,
}: OfflinePageProps) {
  const toast = useToast();
  const [data, setData] = useState<OfflineListResponse | null>(null);
  const [fallbackTargets, setFallbackTargets] = useState<OfflineTargetOption[]>([]);
  const [fallbackCtx, setFallbackCtx] = useState<OfflineFallbackContext | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [syncError, setSyncError] = useState('');
  const [filter, setFilter] = useState<StatusFilter>('all');
  const [protocolFilter, setProtocolFilter] = useState<ProtocolFilter>('all');
  const [autoOrganize, setAutoOrganize] = useState(readOfflineAutoOrganize);
  const [retryingKey, setRetryingKey] = useState<string | null>(null);

  const [deleteTarget, setDeleteTarget] = useState<OfflineTask | null>(null);
  const [deleteFilesChecked, setDeleteFilesChecked] = useState(false);
  const [deleteBusy, setDeleteBusy] = useState(false);

  const [clearScope, setClearScope] = useState<'done' | 'failed' | null>(null);
  const [clearBusy, setClearBusy] = useState(false);

  const onCountRef = useRef(onOfflineCountChange);
  onCountRef.current = onOfflineCountChange;
  const mounted = useRef(false);
  const taskRequest = useRef(0);
  const syncRequest = useRef(0);
  const syncInFlightRef = useRef(false);
  const hasDataRef = useRef(false);
  const lastSyncedAtRef = useRef(0);
  const lastSyncAttemptMsRef = useRef(0);
  const autoSyncedNonceRef = useRef<number | null>(null);
  const refreshNonceRef = useRef(refreshNonce);
  refreshNonceRef.current = refreshNonce;
  const submitSyncTimerRef = useRef<number | null>(null);
  const configRequest = useRef(0);

  const syncAutoOrganizeConfig = useCallback(async () => {
    const request = ++configRequest.current;
    try {
      const cfg = await api.getConfig();
      if (request !== configRequest.current) return;
      const val = Boolean(cfg.engine?.auto_organize_offline);
      setAutoOrganize(val);
      writeOfflineAutoOrganize(val);
    } catch {
      // keep cached preference on network failure
    }
  }, []);

  const loadTasksRef = useRef<
    (silent?: boolean, sync?: boolean, quiet?: boolean) => Promise<void>
  >(async () => {});

  const loadTasks = useCallback(
    async (silent = false, sync = false, quiet = false) => {
      if (!mounted.current) return;
      if (sync && quiet && syncInFlightRef.current) return;
      const request = ++taskRequest.current;
      let syncReq = 0;
      if (sync) {
        syncReq = ++syncRequest.current;
        syncInFlightRef.current = true;
        lastSyncAttemptMsRef.current = Date.now();
      }
      if (silent) setRefreshing(true);
      else setLoading(true);
      if (!quiet) {
        setLoadError('');
        setSyncError('');
      }
      try {
        const res = await api.listOfflineTasks(sync);
        if (request !== taskRequest.current) return;
        setData(res);
        hasDataRef.current = true;
        setLoadError('');
        setSyncError('');
        setFallbackCtx(null);
        lastSyncedAtRef.current = typeof res.synced_at === 'number' ? res.synced_at : 0;
        const tasks = Array.isArray(res.tasks) ? res.tasks : [];
        const activeCount = tasks.filter(isOfflineTaskActive).length;
        onCountRef.current?.(activeCount);

        let nextFallbackTargets: OfflineTargetOption[] = [];
        if (
          res.configured &&
          res.supported &&
          !hasConfiguredOfflineTarget(res.targets)
        ) {
          try {
            const roots = await api.getExplorerRoots();
            nextFallbackTargets = extractInboxTargetsFromRoots(roots);
          } catch {
            // ignore
          }
        }
        if (request === taskRequest.current) setFallbackTargets(nextFallbackTargets);

        if (
          !sync &&
          res.configured &&
          res.supported &&
          autoSyncedNonceRef.current !== refreshNonceRef.current
        ) {
          const syncedAt = typeof res.synced_at === 'number' ? res.synced_at : 0;
          const stale = !syncedAt || Date.now() / 1000 - syncedAt >= 30;
          if (stale || activeCount > 0) {
            autoSyncedNonceRef.current = refreshNonceRef.current;
            if (!syncInFlightRef.current) {
              void loadTasksRef.current(true, true, true);
            }
          }
        }
      } catch (err) {
        if (request !== taskRequest.current) return;
        const msg = err instanceof Error ? err.message : '读取离线任务失败';
        if (sync && hasDataRef.current) {
          setSyncError(msg);
          if (!quiet) toast.error('同步失败', msg);
        } else {
          setLoadError(msg);
          if (silent && !quiet) {
            toast.error(sync ? '同步失败' : '读取离线任务失败', msg);
          }
          const fb = await resolveOfflineFallback(err);
          if (request !== taskRequest.current) return;
          setFallbackCtx(fb);
          setFallbackTargets(fb.targets);
        }
      } finally {
        if (sync && syncReq === syncRequest.current) {
          syncInFlightRef.current = false;
        }
        if (request === taskRequest.current) {
          setLoading(false);
          setRefreshing(false);
        }
      }
    },
    [toast],
  );
  loadTasksRef.current = loadTasks;

  useEffect(() => {
    mounted.current = true;
    void loadTasks(data !== null, false, false);
    void syncAutoOrganizeConfig();
    return () => {
      mounted.current = false;
      taskRequest.current++;
      syncRequest.current++;
      syncInFlightRef.current = false;
      configRequest.current++;
      if (submitSyncTimerRef.current !== null) {
        window.clearTimeout(submitSyncTimerRef.current);
        submitSyncTimerRef.current = null;
      }
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [refreshNonce]);

  useEffect(() => {
    return onConfigUpdated((source) => {
      if (source === 'offline-page') return;
      void syncAutoOrganizeConfig();
    });
  }, [syncAutoOrganizeConfig]);

  const tasks = useMemo(
    () => (Array.isArray(data?.tasks) ? data.tasks : []),
    [data],
  );
  const targets = useMemo(() => {
    const primary = Array.isArray(data?.targets) ? data.targets : [];
    if (hasConfiguredOfflineTarget(primary)) return primary;
    if (fallbackTargets.length > 0) return fallbackTargets;
    return primary;
  }, [data?.targets, fallbackTargets]);

  const effectiveConfigured = data?.configured ?? fallbackCtx?.configured ?? true;
  const effectiveSupported = data?.supported ?? fallbackCtx?.supported ?? true;
  const effectiveBackend = data?.backend || fallbackCtx?.backend || '';

  const targetLabelMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const t of targets) {
      for (const raw of [t.ref, t.resolved_ref]) {
        const norm = normalizeCompareRef(raw);
        if (norm) map.set(norm, t.label);
        if (raw) map.set(raw, t.label);
      }
    }
    return map;
  }, [targets]);

  const configuredInboxRefs = useMemo(() => {
    const refs = new Set<string>();
    for (const raw of data?.inbox_refs ?? []) {
      const norm = normalizeCompareRef(raw);
      if (norm) refs.add(norm);
    }
    for (const t of targets) {
      if (t.configured === false) continue;
      for (const raw of [t.ref, t.resolved_ref]) {
        const norm = normalizeCompareRef(raw);
        if (norm) refs.add(norm);
      }
    }
    return Array.from(refs);
  }, [data?.inbox_refs, targets]);

  const hasUnresolvedPathInbox = useMemo(() => {
    if (Boolean(data?.has_unresolved_inbox)) return true;
    return targets.some(
      (t) =>
        t.configured !== false &&
        isPathLikeRef((t.ref ?? '').trim()) &&
        !isNumericCid((t.resolved_ref ?? '').trim()),
    );
  }, [data?.has_unresolved_inbox, targets]);

  const counts = useMemo(() => {
    let running = 0;
    let done = 0;
    let failed = 0;
    for (const t of tasks) {
      const st = normalizeOfflineStatus(t);
      if (st === 'done') done += 1;
      else if (st === 'failed') failed += 1;
      else running += 1;
    }
    return { all: tasks.length, running, done, failed };
  }, [tasks]);

  useEffect(() => {
    if (!effectiveConfigured || !effectiveSupported || counts.running <= 0) {
      return;
    }
    const timer = window.setInterval(() => {
      if (document.visibilityState !== 'visible') return;
      if (syncInFlightRef.current) return;
      void loadTasksRef.current(true, true, true);
    }, 20_000);

    const onVisibilityChange = () => {
      if (document.visibilityState !== 'visible') return;
      if (syncInFlightRef.current) return;
      const nowMs = Date.now();
      const syncedAt = lastSyncedAtRef.current;
      const syncedStale = !syncedAt || nowMs / 1000 - syncedAt > 15;
      if (syncedStale && nowMs - lastSyncAttemptMsRef.current > 15_000) {
        void loadTasksRef.current(true, true, true);
      }
    };
    document.addEventListener('visibilitychange', onVisibilityChange);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', onVisibilityChange);
    };
  }, [effectiveConfigured, effectiveSupported, counts.running]);

  const handleSubmittedTasks = useCallback(async () => {
    await loadTasksRef.current(true, false, true);
    if (!mounted.current) return;
    if (submitSyncTimerRef.current !== null) {
      window.clearTimeout(submitSyncTimerRef.current);
    }
    submitSyncTimerRef.current = window.setTimeout(() => {
      submitSyncTimerRef.current = null;
      if (!mounted.current || syncInFlightRef.current) return;
      void loadTasksRef.current(true, true, true);
    }, 3_000);
  }, []);

  const protocolCounts = useMemo(() => {
    const map: Record<ProtocolFilter, number> = {
      all: tasks.length,
      Magnet: 0,
      ED2K: 0,
      HTTP: 0,
      Torrent: 0,
    };
    for (const t of tasks) {
      const tag = inferSourceTag(t);
      if (tag === 'Magnet' || tag === 'ED2K' || tag === 'HTTP' || tag === 'Torrent') {
        map[tag] += 1;
      }
    }
    return map;
  }, [tasks]);

  const visibleProtocols = useMemo(
    () =>
      PROTOCOL_FILTERS.filter(
        (p) => p.id === 'all' || protocolCounts[p.id] > 0 || protocolFilter === p.id,
      ),
    [protocolCounts, protocolFilter],
  );

  const filteredTasks = useMemo(() => {
    return tasks.filter((t) => {
      if (filter !== 'all' && normalizeOfflineStatus(t) !== filter) return false;
      if (protocolFilter !== 'all' && inferSourceTag(t) !== protocolFilter) return false;
      return true;
    });
  }, [filter, protocolFilter, tasks]);

  const handleRetryTask = async (task: OfflineTask) => {
    const key = task.info_hash || task.url || task.save_path || task.name;
    setRetryingKey(key);
    try {
      try {
        await api.retryOfflineTask({
          info_hash: task.info_hash || '',
          url: task.url || '',
          save_path: task.save_path || task.dir_id || '',
          cloud_name: task.cloud_name || '',
          cloud_account_id: task.cloud_account_id || '',
          parent_id: task.parent_id || '',
        });
      } catch (err) {
        const isUnsupported115 =
          effectiveBackend === '115' &&
          Boolean(task.url?.trim()) &&
          err instanceof ApiError &&
          (err.status === 400 || err.status === 404 || err.status === 501);
        if (!isUnsupported115) throw err;
        await api.addOfflineTasks({
          urls: [task.url.trim()],
          target_dir: task.dir_id || undefined,
        });
      }
      toast.success('已重试离线任务', task.name || task.url || task.info_hash);
      await loadTasks(true);
    } catch (err) {
      toast.error('重试失败', err instanceof Error ? err.message : undefined);
    } finally {
      setRetryingKey(null);
    }
  };

  const handleDeleteConfirm = async () => {
    if (!deleteTarget?.info_hash) return;
    setDeleteBusy(true);
    try {
      await api.deleteOfflineTasks({
        hashes: [deleteTarget.info_hash],
        delete_files: deleteFilesChecked,
      });
      toast.success('已删除离线任务');
      setDeleteTarget(null);
      await loadTasks(true);
    } catch (err) {
      toast.error('删除任务失败', err instanceof Error ? err.message : undefined);
    } finally {
      setDeleteBusy(false);
    }
  };

  const handleClearScopeConfirm = async () => {
    if (!clearScope) return;
    setClearBusy(true);
    try {
      await api.deleteOfflineTasks({ scope: clearScope });
      toast.success(clearScope === 'done' ? '已清理已完成任务' : '已清理异常任务');
      setClearScope(null);
      await loadTasks(true);
    } catch (err) {
      toast.error('清理失败', err instanceof Error ? err.message : undefined);
    } finally {
      setClearBusy(false);
    }
  };

  const quotaTotal =
    typeof data?.quota?.total === 'number' && data.quota.total > 0
      ? data.quota.total
      : typeof data?.quota_total === 'number' && data.quota_total > 0
        ? data.quota_total
        : 0;
  const quotaRemain =
    typeof data?.quota?.left === 'number'
      ? data.quota.left
      : typeof data?.quota_remain === 'number'
        ? data.quota_remain
        : typeof data?.quota?.used === 'number' && quotaTotal > 0
          ? Math.max(0, quotaTotal - data.quota.used)
          : undefined;
  const quotaUsed =
    typeof data?.quota?.used === 'number'
      ? data.quota.used
      : quotaTotal > 0 && quotaRemain !== undefined
        ? Math.max(0, quotaTotal - quotaRemain)
        : undefined;
  const quotaKnown = quotaTotal > 0;

  return (
    <div className="stitch-view prism-reading-shell">
      <PageHeader title="离线下载" />

      <section className="stitch-card crystal-lens stitch-card-pad" aria-label="新建离线任务">
        <div className="stitch-card-head">
          <h2 className="stitch-card-title">新建离线任务</h2>
          <Button size="sm" variant="ghost" onClick={() => onNavigate('organize', 'article')}><Workflow />Article 联动设置</Button>
        </div>
        <OfflineComposer
          targets={targets}
          configured={effectiveConfigured}
          supported={effectiveSupported}
          loadingTargets={loading && !data && !fallbackCtx}
          backend={effectiveBackend}
          autoOrganize={autoOrganize}
          configUpdateSource="offline-page"
          onAutoOrganizeChange={(next) => {
            configRequest.current++;
            setAutoOrganize(next);
            writeOfflineAutoOrganize(next);
          }}
          onNavigate={onNavigate}
          onSubmitted={handleSubmittedTasks}
        />
      </section>

      {(effectiveConfigured && effectiveSupported) || tasks.length > 0 || Boolean(loadError) ? (
      <section className="stitch-card crystal-lens" aria-label="离线任务队列">
        <div className="stitch-card-head-lined" data-testid="offline-queue-toolbar">
          <div className="u-flex u-items-center u-gap-3 u-wrap">
            <div className="u-flex u-items-center u-gap-2">
              <h2 className="stitch-card-title">任务队列</h2>
              <span className="stitch-pill mono tnum" aria-live="polite">
                {tasks.length}
              </span>
            </div>
            {data ? (
              <span
                className={`stitch-pill${data.synced_at ? ' mono tnum' : ''}`}
                data-testid="offline-sync-status"
              >
                {data.synced_at
                  ? `上次同步 ${formatShortTime(data.synced_at)}`
                  : '尚未同步'}
              </span>
            ) : null}
            {quotaKnown ? (
              <span
                className="stitch-pill is-brand mono tnum"
                data-testid="offline-quota"
              >
                {quotaRemain !== undefined
                  ? `剩余 ${quotaRemain} / ${quotaTotal}`
                  : `已用 ${quotaUsed ?? 0} / ${quotaTotal}`}
              </span>
            ) : null}
          </div>

          <div className="prism-offline-toolbar-filters">
            <div className="prism-seg-glass" role="group" aria-label="任务状态筛选">
              {(
                [
                  ['all', '全部', counts.all],
                  ['running', '进行中', counts.running],
                  ['done', '已完成', counts.done],
                  ['failed', '失败', counts.failed],
                ] as const
              ).map(([key, label, cnt]) => {
                const active = filter === key;
                return (
                  <button
                    key={key}
                    type="button"
                    className={`prism-seg-btn${active ? ' is-active' : ''}`}
                    aria-pressed={active}
                    data-testid={`offline-filter-${key}`}
                    onClick={() => setFilter(key)}
                  >
                    {label}
                    <span className="prism-seg-badge">{cnt}</span>
                  </button>
                );
              })}
            </div>

            {visibleProtocols.length > 1 ? (
              <div className="prism-seg-glass" role="group" aria-label="下载协议筛选">
                {visibleProtocols.map((p) => {
                  const active = protocolFilter === p.id;
                  return (
                    <button
                      key={p.id}
                      type="button"
                      className={`prism-seg-btn${active ? ' is-active' : ''}`}
                      aria-pressed={active}
                      onClick={() => setProtocolFilter(p.id)}
                    >
                      {p.label}
                      {p.id !== 'all' ? (
                        <span className="prism-seg-badge">{protocolCounts[p.id]}</span>
                      ) : null}
                    </button>
                  );
                })}
              </div>
            ) : null}

            <Button
              size="sm"
              loading={refreshing}
              disabled={loading || refreshing || !effectiveConfigured || !effectiveSupported}
              data-testid="offline-refresh"
              onClick={() => void loadTasks(true, true)}
            >
              <RefreshCw size={13} aria-hidden="true" />
              同步云端
            </Button>
            <Button
              size="sm"
              disabled={counts.done === 0 || clearBusy || loading}
              data-testid="offline-clear-done"
              onClick={() => setClearScope('done')}
            >
              清理已完成
            </Button>
            {counts.failed > 0 ? (
              <Button
                size="sm"
                disabled={clearBusy || loading}
                data-testid="offline-clear-failed"
                onClick={() => setClearScope('failed')}
              >
                清理失败
              </Button>
            ) : null}
          </div>
        </div>

        <div data-testid="offline-queue-panel" aria-live="polite">
          {syncError && !loadError ? (
            <div className="u-p-4" style={{ paddingBottom: 0 }}>
              <Callout
                tone="warn"
                role="status"
                actions={
                  <Button
                    size="sm"
                    disabled={refreshing}
                    onClick={() => void loadTasks(true, true, false)}
                  >
                    重试同步
                  </Button>
                }
              >
                云端同步暂不可用：{syncError}
              </Callout>
            </div>
          ) : null}
          {loadError ? (
            <div className="u-p-4">
              <Callout
                tone="danger"
                role="alert"
                actions={
                  <Button size="sm" onClick={() => void loadTasks(false)}>
                    重试
                  </Button>
                }
              >
                {loadError}
              </Callout>
            </div>
          ) : (loading && !data) || !effectiveConfigured || !effectiveSupported ? null : tasks.length === 0 ? (
            <div className="u-p-4">
              <EmptyState
                compact
                icon={<Download size={20} />}
                title="暂无离线任务"
              />
            </div>
          ) : filteredTasks.length === 0 ? (
            <div className="t-meta u-p-4">当前筛选下无任务</div>
          ) : (
            <div className="prism-offline-list" role="list" aria-label="离线任务列表">
              {filteredTasks.map((task) => {
                const st = normalizeOfflineStatus(task);
                const meta = STATUS_META[st];
                const pct = taskProgressPct(task);
                const displayName = task.name || task.url || task.info_hash;
                const sourceTag = inferSourceTag(task);
                const rawTargetRef = task.save_path || task.dir_id || '';
                const normalizedSavePath = normalizeCompareRef(task.save_path);
                const normalizedDirId = normalizeCompareRef(task.dir_id);
                const dirLabel =
                  (normalizedSavePath && targetLabelMap.get(normalizedSavePath)) ||
                  (task.save_path && targetLabelMap.get(task.save_path)) ||
                  (normalizedDirId && targetLabelMap.get(normalizedDirId)) ||
                  (task.dir_id && targetLabelMap.get(task.dir_id)) ||
                  rawTargetRef ||
                  '默认目录';
                const inInbox = isTaskInConfiguredInbox(
                  task,
                  configuredInboxRefs,
                  effectiveBackend,
                  hasUnresolvedPathInbox,
                );
                const updated = formatShortTime(task.update_time || task.add_time);
                const retryId =
                  task.info_hash || task.url || task.save_path || task.name;
                const isRetrying = retryingKey !== null && retryingKey === retryId;
                const canRetry =
                  st === 'failed' &&
                  Boolean(task.info_hash || task.url || task.save_path);

                return (
                  <article
                    key={task.info_hash || `${displayName}-${task.add_time}`}
                    role="listitem"
                    className="prism-offline-row"
                    data-testid="offline-task-row"
                  >
                    <div className="prism-offline-main">
                      <div className="u-flex u-items-center u-gap-2 u-min-w-0">
                        <span className="t-item trunc" title={displayName}>
                          {displayName}
                        </span>
                        {sourceTag ? (
                          <span className="stitch-pill is-brand mono">{sourceTag}</span>
                        ) : null}
                      </div>
                      <div className="prism-offline-meta">
                        {task.info_hash || task.url ? (
                          <span
                            className="mono trunc"
                            style={{ maxWidth: '18rem' }}
                            title={task.url || task.info_hash}
                          >
                            {task.info_hash || task.url}
                          </span>
                        ) : null}
                        <span className="mono tnum u-nowrap">{formatBytes(task.size)}</span>
                        <span className="u-inline-flex u-items-center u-gap-1 u-min-w-0">
                          <SegmentedTargetPath path={dirLabel} />
                          {st === 'done' && !inInbox ? (
                            <span
                              className="badge"
                              title="此任务保存路径不在已配置的收件箱目录中，全局「整理收件箱」不会处理它"
                            >
                              非收件箱
                            </span>
                          ) : null}
                        </span>
                        <span className="mono tnum u-nowrap">{updated}</span>
                      </div>
                    </div>

                    <div>
                      <Badge variant={meta.variant}>
                        {st === 'done' ? (
                          <CheckCircle2 size={12} aria-hidden="true" />
                        ) : st === 'failed' ? (
                          <XCircle size={12} aria-hidden="true" />
                        ) : (
                          <Clock size={12} aria-hidden="true" />
                        )}
                        {meta.label}
                      </Badge>
                    </div>

                    <div className="prism-offline-progress">
                      <div className="prism-offline-progress-head">
                        <span className="t-meta">进度</span>
                        <span className="mono tnum u-ink">{pct}%</span>
                      </div>
                      <div
                        className="prism-offline-bar-track"
                        role="progressbar"
                        aria-label={`${displayName} 进度 ${pct}%`}
                        aria-valuemin={0}
                        aria-valuemax={100}
                        aria-valuenow={pct}
                      >
                        <i
                          className={`prism-offline-bar-fill${st === 'done' ? ' is-done' : st === 'failed' ? ' is-failed' : ''}`}
                          style={{ width: `${Math.max(0, Math.min(100, pct))}%` }}
                        />
                      </div>
                    </div>

                    <div className="prism-offline-actions">
                      {st === 'done' ? (
                        inInbox ? (
                          <>
                            <Button
                              size="sm"
                              variant="primary"
                              data-testid="offline-organize-btn"
                              onClick={onConfirmRun}
                            >
                              <Play size={12} aria-hidden="true" />
                              整理收件箱
                            </Button>
                            <Button
                              size="sm"
                              variant="ghost"
                              data-testid="offline-inbox-btn"
                              onClick={() => onNavigate('organize', 'inbox')}
                            >
                              <FolderInput size={13} aria-hidden="true" />
                              收件箱
                            </Button>
                          </>
                        ) : (
                          <>
                            <Button
                              size="sm"
                              variant="ghost"
                              data-testid="offline-manual-btn"
                              title="该任务未下载至收件箱，可前往手动整理选择目录处理"
                              onClick={() => onNavigate('organize', 'manual')}
                            >
                              <FolderInput size={13} aria-hidden="true" />
                              手动整理
                            </Button>
                            <Button
                              size="sm"
                              variant="ghost"
                              data-testid="offline-explorer-btn"
                              title="前往云盘文件查看下载结果"
                              onClick={() => onNavigate('explorer')}
                            >
                              <FolderOpen size={13} aria-hidden="true" />
                              云盘文件
                            </Button>
                          </>
                        )
                      ) : canRetry ? (
                        <Button
                          size="sm"
                          loading={isRetrying}
                          data-testid="offline-retry-btn"
                          onClick={() => void handleRetryTask(task)}
                        >
                          <RotateCw size={12} aria-hidden="true" />
                          重试
                        </Button>
                      ) : null}
                      <Button
                        size="sm"
                        variant="ghost"
                        disabled={!task.info_hash}
                        aria-label={`删除任务 ${displayName}`}
                        data-testid="offline-delete-btn"
                        onClick={() => {
                          setDeleteFilesChecked(false);
                          setDeleteTarget(task);
                        }}
                      >
                        <Trash2 size={14} aria-hidden="true" />
                      </Button>
                    </div>
                  </article>
                );
              })}
            </div>
          )}
        </div>
      </section>
      ) : null}

      <ConfirmDialog
        open={deleteTarget !== null}
        title="删除离线任务"
        tone="danger"
        confirmLabel="删除"
        busyLabel="删除中…"
        busy={deleteBusy}
        description={`确定移除离线任务「${deleteTarget?.name || deleteTarget?.info_hash || ''}」吗？`}
        detail={
          <label className="kk-check-label u-mt-2">
            <input
              type="checkbox"
              checked={deleteFilesChecked}
              onChange={(e) => setDeleteFilesChecked(e.target.checked)}
            />
            同时删除云盘中已下载的文件
          </label>
        }
        onCancel={() => {
          if (!deleteBusy) setDeleteTarget(null);
        }}
        onConfirm={() => void handleDeleteConfirm()}
      />

      <ConfirmDialog
        open={clearScope !== null}
        title={clearScope === 'done' ? '清理已完成任务' : '清理异常任务'}
        tone={clearScope === 'failed' ? 'danger' : 'warning'}
        confirmLabel="确认清理"
        busyLabel="清理中…"
        busy={clearBusy}
        description={
          clearScope === 'done'
            ? `移除全部 ${counts.done} 条已完成记录？（不删除云盘文件）`
            : `移除全部 ${counts.failed} 条失败记录？`
        }
        onCancel={() => {
          if (!clearBusy) setClearScope(null);
        }}
        onConfirm={() => void handleClearScopeConfirm()}
      />
    </div>
  );
}
