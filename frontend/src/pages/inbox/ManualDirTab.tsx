import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  ArrowRight,
  ArrowUp,
  CheckCheck,
  FileText,
  Film,
  Folder,
  FolderInput,
  FolderOpen,
  FolderSearch,
  Play,
  RefreshCw,
  SlidersHorizontal,
  TestTube2,
  X,
} from 'lucide-react';
import { DirPickerDialog } from '../../components/DirPickerDialog';
import { InlineTaskProgress, useBgTask } from '../../components/InlineTaskProgress';
import { OrganizeProgressCard } from '../../components/OrganizeProgressCard';
import { useToast } from '../../components/Toast';
import {
  Badge,
  Button,
  Callout,
  ConfirmDialog,
  EmptyState,
  SearchInput,
  Segmented,
  Skeleton,
  Toggle,
} from '../../components/ui';
import { api } from '../../lib/api';
import { useCategories } from '../../lib/categories';
import { formatBytes, formatShortTime, normalizeReviewItem } from '../../lib/format';
import type {
  ExplorerEntry,
  ExplorerListResponse,
  ExplorerRootItem,
  ExplorerRootsResponse,
  InboxOrganizeResponse,
  InboxPrepareResponse,
  InboxTargetItem,
  LogEntry,
  NavPage,
  SystemStatus,
  TargetDirMode,
} from '../../types/api';
import { SegmentedPath, TypeBadge } from './shared';

export interface ManualDirTabProps {
  backend?: string;
  engineRunning?: boolean;
  status?: SystemStatus | null;
  liveLogs?: LogEntry[];
  sseConnected?: boolean;
  onCancelRun?: () => Promise<void> | void;
  onNavigate?: (page: NavPage, subTab?: string) => void;
  onPendingSync?: () => Promise<void> | void;
  onRefreshComplete?: () => Promise<void> | void;
}

type KindFilter = 'all' | 'dir' | 'video';

type ManualExecResult =
  | { mode: 'prepare'; data: InboxPrepareResponse }
  | { mode: 'dry' | 'live'; data: InboxOrganizeResponse };

interface DirCrumb {
  ref: string;
  label: string;
}

const TARGET_DIR_MODE_OPTIONS: readonly { value: TargetDirMode; label: string }[] = [
  { value: 'direct', label: '直接放入此目录' },
  { value: 'nested', label: '按规则建子目录' },
];

function getLastPathSegment(raw: string): string {
  const trimmed = raw.trim().replace(/[\\/]+$/, '');
  if (!trimmed) return raw.trim();
  const parts = trimmed.split(/[\\/]/).filter(Boolean);
  return parts.length > 0 ? parts[parts.length - 1]! : trimmed;
}

function entryKindBadge(entry: ExplorerEntry) {
  if (entry.is_junk || entry.kind === 'junk') {
    return <Badge variant="danger">疑似垃圾</Badge>;
  }
  if (entry.is_dir || entry.kind === 'dir') {
    return <Badge variant="neutral">目录</Badge>;
  }
  switch (entry.kind) {
    case 'video':
      return <Badge variant="brand">视频</Badge>;
    case 'subtitle':
      return <Badge variant="ok">字幕</Badge>;
    case 'image':
      return <Badge variant="neutral">图片</Badge>;
    default:
      return <Badge variant="neutral">其他</Badge>;
  }
}

export function ManualDirTab({
  backend: backendProp,
  engineRunning = false,
  status,
  liveLogs,
  sseConnected,
  onCancelRun,
  onNavigate,
  onPendingSync,
  onRefreshComplete,
}: ManualDirTabProps) {
  const toast = useToast();
  const { categories, getMeta } = useCategories();

  const [rootsData, setRootsData] = useState<ExplorerRootsResponse | null>(null);
  const [rootsLoading, setRootsLoading] = useState(true);
  const [rootsError, setRootsError] = useState('');

  const [currentRef, setCurrentRef] = useState('');
  const [pathInput, setPathInput] = useState('');
  const [dirStack, setDirStack] = useState<DirCrumb[]>([]);
  const [listData, setListData] = useState<ExplorerListResponse | null>(null);
  const [listLoading, setListLoading] = useState(false);
  const [listError, setListError] = useState('');

  const [pickerOpen, setPickerOpen] = useState(false);
  const [customTargetDir, setCustomTargetDir] = useState('');
  const [customTargetDirMode, setCustomTargetDirMode] = useState<TargetDirMode>('direct');
  const [targetPickerOpen, setTargetPickerOpen] = useState(false);
  const [routeStrategy, setRouteStrategy] = useState<string>('auto');
  const [scrapeEnabled, setScrapeEnabled] = useState(true);
  const [kindFilter, setKindFilter] = useState<KindFilter>('all');
  const [query, setQuery] = useState('');
  const [selectedIds, setSelectedIds] = useState<Set<string>>(new Set());

  const [busyAction, setBusyAction] = useState<'prepare' | 'dry' | 'live' | null>(null);
  const [confirmLiveOpen, setConfirmLiveOpen] = useState(false);
  const [confirmLiveError, setConfirmLiveError] = useState('');
  const [execResult, setExecResult] = useState<ManualExecResult | null>(null);

  const dirReqSeqRef = useRef(0);
  const pendingDirRef = useRef('');
  const actionPending = useRef(false);
  const dryPlanIdsRef = useRef<Record<string, number>>({});
  const selectAllRef = useRef<HTMLInputElement | null>(null);

  const organizeTask = useBgTask('inbox_organize', {
    onFinished: (snap) => {
      const meta = snap.meta ?? {};
      const isDryRun = Boolean(meta.dry_run);
      const rawPlanIds = meta.plan_ids;
      if (rawPlanIds && typeof rawPlanIds === 'object' && !Array.isArray(rawPlanIds)) {
        const nextPlanIds: Record<string, number> = { ...dryPlanIdsRef.current };
        for (const [source, id] of Object.entries(rawPlanIds as Record<string, unknown>)) {
          const numId = Number(id);
          if (Number.isFinite(numId) && numId > 0) {
            nextPlanIds[source] = numId;
          }
        }
        dryPlanIdsRef.current = nextPlanIds;
      }

      const actionLabel = isDryRun ? '试运行' : '正式入库';
      const errDetail = snap.errors?.slice(0, 3).join('；') || undefined;
      if (snap.status === 'cancelled') {
        toast.warning(
          `${actionLabel}已停止：成功 ${snap.succeeded}，失败 ${snap.failed}`,
          snap.message || errDetail,
        );
      } else if (snap.status === 'failed') {
        toast.error(`${actionLabel}失败`, snap.message || errDetail);
      } else if (snap.failed > 0) {
        toast.warning(
          `${actionLabel}完成：成功 ${snap.succeeded}，失败 ${snap.failed}`,
          errDetail,
        );
      } else {
        toast.success(
          isDryRun
            ? `试运行通过 ${snap.succeeded} 项`
            : `正式入库完成 ${snap.succeeded} 项`,
          snap.message || undefined,
        );
      }

      if (!isDryRun) {
        if (snap.succeeded > 0) {
          setSelectedIds(new Set());
          const rawApproved = meta.approved_source_ids;
          const approvedIds = Array.isArray(rawApproved)
            ? rawApproved.map((v) => String(v)).filter(Boolean)
            : [];
          if (approvedIds.length > 0) {
            const removed = new Set(approvedIds);
            for (const sid of approvedIds) delete dryPlanIdsRef.current[sid];
            setListData((prev) =>
              prev
                ? { ...prev, items: prev.items.filter((item) => !removed.has(item.id)) }
                : prev,
            );
          } else {
            dryPlanIdsRef.current = {};
            setListData(null);
            setListError('已整理完成，请刷新目录查看剩余文件。');
          }
          void onRefreshComplete?.();
        }
        void onPendingSync?.();
      }
    },
  });

  const effectiveBackend = listData?.backend || rootsData?.backend || backendProp || 'cd2';
  const resolvedCurrent = listData?.current || listData?.ref || currentRef;
  const resolvedParent = listData?.parent ?? listData?.parent_ref ?? '';

  const loadDirectory = useCallback(
    async (targetRef: string, force = false) => {
      const cleanRef = targetRef.trim();
      if (!cleanRef || pendingDirRef.current === cleanRef) return;
      pendingDirRef.current = cleanRef;
      const seq = ++dirReqSeqRef.current;
      setListData(null);
      setSelectedIds(new Set());
      setExecResult(null);
      dryPlanIdsRef.current = {};
      setCurrentRef(cleanRef);
      setPathInput(cleanRef);
      setListLoading(true);
      setListError('');
      try {
        const res = await api.listExplorer(cleanRef, force);
        if (seq !== dirReqSeqRef.current) return;
        const resolved = res.current || res.ref || cleanRef;
        setListData({
          ...res,
          items: Array.isArray(res.items) ? res.items : [],
        });
        setCurrentRef(resolved);
        setPathInput(resolved);
      } catch (err) {
        if (seq !== dirReqSeqRef.current) return;
        const msg = err instanceof Error ? err.message : '读取云盘目录失败';
        setListError(msg);
      } finally {
        if (seq === dirReqSeqRef.current) {
          pendingDirRef.current = '';
          setListLoading(false);
        }
      }
    },
    [],
  );

  useEffect(() => {
    let cancelled = false;
    setRootsLoading(true);
    setRootsError('');
    void (async () => {
      try {
        const res = await api.getExplorerRoots();
        if (cancelled) return;
        setRootsData(res);
      } catch (err) {
        if (cancelled) return;
        setRootsError(err instanceof Error ? err.message : '加载快捷目录失败');
      } finally {
        if (!cancelled) setRootsLoading(false);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, []);

  const configuredRoots = useMemo(
    () => (rootsData?.items ?? []).filter((r) => r.configured && Boolean(r.ref)),
    [rootsData],
  );

  const items = listData?.items ?? [];

  const counts = useMemo(() => {
    let dirs = 0;
    let videos = 0;
    for (const item of items) {
      if (item.is_dir || item.kind === 'dir') dirs += 1;
      if (item.kind === 'video') videos += 1;
    }
    return { all: items.length, dirs, videos };
  }, [items]);

  const visibleItems = useMemo(() => {
    const q = query.trim().toLowerCase();
    return items.filter((item) => {
      if (kindFilter === 'dir' && !item.is_dir && item.kind !== 'dir') return false;
      if (kindFilter === 'video' && item.kind !== 'video') return false;
      if (!q) return true;
      return (
        item.name.toLowerCase().includes(q) ||
        (item.full_path ?? '').toLowerCase().includes(q)
      );
    });
  }, [items, kindFilter, query]);

  useEffect(() => {
    setSelectedIds((prev) => {
      if (prev.size === 0) return prev;
      const visibleSet = new Set(visibleItems.map((it) => it.id));
      let changed = false;
      const next = new Set<string>();
      for (const id of prev) {
        if (visibleSet.has(id)) next.add(id);
        else changed = true;
      }
      return changed ? next : prev;
    });
  }, [visibleItems]);

  const selectedEntries = useMemo(
    () => visibleItems.filter((item) => selectedIds.has(item.id)),
    [visibleItems, selectedIds],
  );

  const allVisibleSelected =
    visibleItems.length > 0 && visibleItems.every((item) => selectedIds.has(item.id));
  const someVisibleSelected =
    visibleItems.some((item) => selectedIds.has(item.id)) && !allVisibleSelected;

  useEffect(() => {
    if (selectAllRef.current) {
      selectAllRef.current.indeterminate = someVisibleSelected;
    }
  }, [someVisibleSelected]);

  const toggleSelectAll = () => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      for (const item of visibleItems) {
        if (allVisibleSelected) next.delete(item.id);
        else next.add(item.id);
      }
      return next;
    });
  };

  const toggleSelect = (id: string) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const selectRoot = (root: ExplorerRootItem) => {
    if (!root.configured || !root.ref || root.ref === resolvedCurrent) return;
    setDirStack([{ ref: root.ref, label: root.label }]);
    void loadDirectory(root.ref, false);
  };

  const enterSubDir = (entry: ExplorerEntry) => {
    if (!entry.is_dir) return;
    setDirStack((prev) => [...prev, { ref: entry.id, label: entry.name }]);
    void loadDirectory(entry.id, false);
  };

  const canGoUp = Boolean(resolvedParent) || dirStack.length > 1;
  const goUp = () => {
    if (dirStack.length > 1) {
      const nextStack = dirStack.slice(0, -1);
      const prev = nextStack[nextStack.length - 1];
      if (prev) {
        setDirStack(nextStack);
        void loadDirectory(prev.ref, false);
        return;
      }
    }
    if (resolvedParent) {
      setDirStack([{ ref: resolvedParent, label: resolvedParent }]);
      void loadDirectory(resolvedParent, false);
    }
  };

  const trimmedTargetDir = customTargetDir.trim();
  const targetDirModeLabel =
    customTargetDirMode === 'nested' ? '按规则建子目录' : '直接放入此目录';
  const targetDirLeaf = trimmedTargetDir ? getLastPathSegment(trimmedTargetDir) : '';
  const targetPickerInitialRef = useMemo(() => {
    if (trimmedTargetDir) return trimmedTargetDir;
    if (routeStrategy !== 'auto') {
      const catLib = getMeta(routeStrategy).config?.library_dir?.trim();
      if (catLib) return catLib;
    }
    const firstLib = categories.find((c) => c.enabled && c.library_dir?.trim())?.library_dir?.trim();
    return firstLib || '';
  }, [trimmedTargetDir, routeStrategy, getMeta, categories]);

  const updateCustomTargetDir = (nextDir: string) => {
    setCustomTargetDir(nextDir);
    setExecResult(null);
    dryPlanIdsRef.current = {};
  };

  const updateCustomTargetDirMode = (nextMode: TargetDirMode) => {
    setCustomTargetDirMode(nextMode);
    setExecResult(null);
    dryPlanIdsRef.current = {};
  };

  const buildTargets = (): InboxTargetItem[] => {
    const isAuto = routeStrategy === 'auto';
    const inboxRef = resolvedCurrent || currentRef;
    const planIds = execResult?.mode === 'prepare'
      ? Object.fromEntries(execResult.data.items.map((item) => [item.source_id, item.plan_id]))
      : execResult?.mode === 'dry'
        ? execResult.data.plan_ids
        : dryPlanIdsRef.current;
    return selectedEntries.map((entry) => ({
      source_id: entry.id,
      plan_id: planIds?.[entry.id],
      source_name: entry.name,
      inbox_ref: inboxRef,
      route_hint: isAuto ? 'mixed' : routeStrategy,
      force_route: !isAuto,
      ...(trimmedTargetDir
        ? {
            target_dir: trimmedTargetDir,
            target_dir_mode: customTargetDirMode,
          }
        : {}),
      is_dir: entry.is_dir,
      size: entry.size,
      mtime: entry.mtime,
    }));
  };

  const selectedStrategyLabel =
    routeStrategy === 'auto'
      ? '按规则自动识别'
      : `强制归入「${getMeta(routeStrategy).name}」`;

  const handlePrepare = async () => {
    const targets = buildTargets();
    if (targets.length === 0 || actionPending.current || listLoading) return;
    actionPending.current = true;
    setBusyAction('prepare');
    try {
      const res = await api.prepareInbox(targets, scrapeEnabled);
      setExecResult({ mode: 'prepare', data: { ...res, items: res.items ?? [], errors: res.errors ?? [] } });
      if (res.failed > 0) {
        toast.warning(
          `待确认预览完成：成功 ${res.prepared}，失败 ${res.failed}`,
          res.errors?.slice(0, 3).join('；'),
        );
      } else {
        toast.success(
          `已送入待确认 ${res.prepared} 项`,
          res.items?.[0]?.preview_target_dir || undefined,
        );
      }
      if (res.prepared > 0) {
        await onPendingSync?.();
      }
    } catch (err) {
      toast.error('送入待确认失败', err instanceof Error ? err.message : undefined);
    } finally {
      actionPending.current = false;
      setBusyAction(null);
    }
  };

  const handleOrganize = async (dryRun: boolean) => {
    const targets = buildTargets();
    if (
      targets.length === 0 ||
      actionPending.current ||
      listLoading ||
      engineRunning ||
      organizeTask.running
    ) {
      return;
    }
    actionPending.current = true;
    setBusyAction(dryRun ? 'dry' : 'live');
    if (!dryRun) {
      setConfirmLiveOpen(false);
      setConfirmLiveError('');
    }
    try {
      const snap = await api.startOrganizeInbox(targets, dryRun, scrapeEnabled);
      organizeTask.adopt(snap);
      setExecResult(null);
      if (!dryRun) {
        setSelectedIds(new Set());
      }
      toast.info(
        dryRun ? '已在后台启动试运行' : '已在后台启动正式入库',
        `共 ${targets.length} 项，可随时切换页面或在进度条点击停止`,
      );
    } catch (err) {
      const msg = err instanceof Error ? err.message : dryRun ? '启动试运行失败' : '启动正式入库失败';
      toast.error(dryRun ? '启动试运行失败' : '启动正式入库失败', msg);
    } finally {
      actionPending.current = false;
      setBusyAction(null);
    }
  };

  const handleManualPathSubmit = () => {
    if (listLoading || busyAction) return;
    const target = pathInput.trim() || currentRef;
    if (!target) {
      setPickerOpen(true);
      return;
    }
    const refresh = target === resolvedCurrent;
    if (!refresh) setDirStack([{ ref: target, label: target }]);
    void loadDirectory(target, refresh);
  };

  const noStorageConfigured =
    !rootsLoading && rootsData !== null && configuredRoots.length === 0 && !currentRef;

  return (
    <div className="stitch-view" data-testid="manual-dir-tab">
      <InlineTaskProgress
        task={organizeTask.task}
        cancelling={organizeTask.cancelling}
        onCancel={() => void organizeTask.cancel()}
        onDismiss={() => void organizeTask.dismiss()}
        unitLabel="项"
      />
      <OrganizeProgressCard
        status={status}
        liveLogs={liveLogs}
        sseConnected={sseConnected}
        onCancelRun={onCancelRun}
      />

      {/* 目录选择工具栏 */}
      <section className="stitch-card crystal-lens stitch-card-pad" aria-label="选择云盘目录" inert={Boolean(busyAction)}>
        <div className="stitch-card-head">
          <div className="u-flex u-items-center u-gap-2 u-wrap">
            <h2 className="stitch-card-title">
              <FolderOpen size={16} aria-hidden="true" className="u-accent" />
              云盘目录
            </h2>
            <span className="stitch-pill mono">{effectiveBackend.toUpperCase()}</span>
          </div>
          {onNavigate ? (
            <Button
              size="sm"
              variant="ghost"
              data-testid="manual-goto-routes"
              onClick={() => onNavigate('auto-organize', 'routes')}
            >
              <SlidersHorizontal size={13} aria-hidden="true" />
              分类设置
            </Button>
          ) : null}
        </div>

        <div className="u-grid u-gap-3">
          {rootsLoading ? (
            <div className="u-flex u-gap-2">
              <Skeleton size="chip" width="sm" />
              <Skeleton size="chip" width="sm" />
              <Skeleton size="chip" width="sm" />
            </div>
          ) : rootsError ? (
            <Callout tone="danger" role="alert">
              {rootsError}
            </Callout>
          ) : configuredRoots.length > 0 ? (
            <div
              className="u-flex u-items-center u-gap-1 u-wrap"
              role="group"
              aria-label="快捷目录"
              data-testid="manual-dir-roots"
            >
              {configuredRoots.map((root) => {
                const isActive =
                  Boolean(root.ref) &&
                  (resolvedCurrent === root.ref || currentRef === root.ref);
                return (
                  <button
                    key={root.key}
                    type="button"
                    className={`chip${isActive ? ' on' : ''}`}
                    aria-pressed={isActive}
                    disabled={isActive || listLoading}
                    title={root.ref}
                    data-testid={`manual-root-${root.key}`}
                    onClick={() => selectRoot(root)}
                  >
                    {root.label}
                  </button>
                );
              })}
            </div>
          ) : null}

          <div className="u-flex u-items-center u-gap-2 u-wrap">
            <Button
              size="sm"
              disabled={!canGoUp || listLoading}
              data-testid="manual-dir-up"
              onClick={goUp}
            >
              <ArrowUp size={13} aria-hidden="true" />
              上级
            </Button>
            <input
              type="text"
              className="input is-sm mono u-flex-1"
              style={{ flexBasis: '13rem' }}
              value={pathInput}
              disabled={listLoading}
              placeholder={
                effectiveBackend === '115'
                  ? '输入目录 ID 或路径'
                  : effectiveBackend === 'local'
                    ? '输入本地挂载路径，如 /media/inbox'
                    : '输入云盘目录路径，如 /downloads'
              }
              aria-label="当前目录路径"
              data-testid="manual-dir-path-input"
              onChange={(e) => setPathInput(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' && !e.nativeEvent.isComposing) handleManualPathSubmit();
              }}
            />
            <Button
              size="sm"
              data-testid="manual-dir-pick"
              disabled={listLoading}
              onClick={() => setPickerOpen(true)}
            >
              <FolderSearch size={13} aria-hidden="true" />
              选择目录
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={listLoading}
              disabled={!pathInput.trim() && !currentRef}
              data-testid="manual-dir-load"
              onClick={handleManualPathSubmit}
            >
              <RefreshCw size={13} aria-hidden="true" />
              {currentRef && pathInput.trim() === currentRef ? '刷新目录' : '打开目录'}
            </Button>
          </div>

          {dirStack.length > 1 ? (
            <div className="u-flex u-items-center u-gap-1 u-wrap t-meta">
              {dirStack.map((crumb, idx) => (
                <span key={`${crumb.ref}-${idx}`} className="u-inline-flex u-items-center u-gap-1">
                  {idx > 0 ? <span aria-hidden="true">/</span> : null}
                  <button
                    type="button"
                    className="stitch-link-btn"
                    disabled={listLoading || idx === dirStack.length - 1}
                    onClick={() => {
                      setDirStack((s) => s.slice(0, idx + 1));
                      void loadDirectory(crumb.ref, false);
                    }}
                  >
                    {crumb.label}
                  </button>
                </span>
              ))}
            </div>
          ) : null}
        </div>
      </section>

      {/* 本次手动整理参数栏（选择存储后始终展示，方便直接指定目标分类与目标文件夹） */}
      {!noStorageConfigured ? (
      <section className="stitch-card crystal-lens stitch-card-pad" aria-label="整理选项" inert={Boolean(busyAction)}>
        <div className="u-grid u-gap-3">
          <div className="u-flex u-items-center u-between u-gap-3 u-wrap">
            <div className="u-flex u-items-center u-gap-3 u-wrap">
              <label className="u-inline-flex u-items-center u-gap-2">
                <span className="t-label u-nowrap">目标分类</span>
                <select
                  className="input is-sm u-ctl-md"
                  value={routeStrategy}
                  aria-label="目标分类"
                  data-testid="manual-route-select"
                  onChange={(e) => {
                    setRouteStrategy(e.target.value);
                    setExecResult(null);
                    dryPlanIdsRef.current = {};
                  }}
                >
                  <option value="auto">自动识别</option>
                  {categories.map((cat) => (
                    <option key={cat.id} value={cat.id}>
                      {cat.name}
                      {cat.enabled ? '' : ' (已停用)'}
                    </option>
                  ))}
                </select>
              </label>

              <Toggle
                checked={scrapeEnabled}
                onChange={(next) => {
                  setScrapeEnabled(next);
                  setExecResult(null);
                  dryPlanIdsRef.current = {};
                }}
                disabled={busyAction !== null}
                ariaLabel="在线刮削"
                label="在线刮削"
              />
            </div>

            {listData && items.length > 0 ? (
              <div className="u-flex u-items-center u-gap-2 u-wrap">
                <Segmented<KindFilter>
                  ariaLabel="按条目类型筛选"
                  value={kindFilter}
                  onChange={setKindFilter}
                  options={[
                    { value: 'all', label: `全部 ${counts.all}` },
                    { value: 'dir', label: `目录 ${counts.dirs}` },
                    { value: 'video', label: `视频 ${counts.videos}` },
                  ]}
                />
                <SearchInput
                  size="sm"
                  className="u-ctl-md"
                  inputClassName="u-w-full"
                  value={query}
                  onChange={setQuery}
                  placeholder="搜索文件名…"
                  aria-label="搜索当前目录文件"
                />
              </div>
            ) : null}
          </div>

          <div className="stitch-target-dir-bar" data-testid="manual-target-dir-bar">
            <div className="stitch-target-dir-main">
              <span className="t-label u-nowrap">目标文件夹</span>
              {trimmedTargetDir ? (
                <span
                  className="stitch-target-dir-path is-custom"
                  title={`${trimmedTargetDir}（${targetDirModeLabel}）`}
                  data-testid="manual-target-dir-value"
                >
                  <FolderInput size={13} aria-hidden="true" className="u-accent u-shrink-0" />
                  <span className="trunc">{trimmedTargetDir}</span>
                </span>
              ) : (
                <span className="t-meta">按分类默认目标库</span>
              )}
            </div>

            <div className="stitch-target-dir-actions">
              {trimmedTargetDir ? (
                <>
                  <Segmented<TargetDirMode>
                    ariaLabel="目标文件夹整理方式"
                    value={customTargetDirMode}
                    onChange={updateCustomTargetDirMode}
                    options={TARGET_DIR_MODE_OPTIONS}
                  />
                  <Button
                    size="sm"
                    disabled={busyAction !== null}
                    data-testid="manual-target-dir-change"
                    onClick={() => setTargetPickerOpen(true)}
                  >
                    <FolderInput size={13} aria-hidden="true" />
                    更换
                  </Button>
                  <Button
                    size="sm"
                    variant="ghost"
                    disabled={busyAction !== null}
                    aria-label="恢复按分类默认目标库"
                    title="恢复按分类默认目标库"
                    data-testid="manual-target-dir-clear"
                    onClick={() => updateCustomTargetDir('')}
                  >
                    <X size={13} aria-hidden="true" />
                    恢复默认
                  </Button>
                </>
              ) : (
                <Button
                  size="sm"
                  disabled={busyAction !== null}
                  data-testid="manual-target-dir-pick"
                  onClick={() => setTargetPickerOpen(true)}
                >
                  <FolderInput size={13} aria-hidden="true" />
                  选择目标文件夹
                </Button>
              )}
            </div>
          </div>
        </div>
      </section>
      ) : null}

      {/* 文件/目录多选列表 + 批量执行栏 */}
      {currentRef || noStorageConfigured ? (
      <section className="stitch-card crystal-lens" aria-label="目录内容与批量整理">
        {listData && items.length > 0 ? (
        <div className="stitch-card-head-lined">
          <div className="u-flex u-items-center u-gap-2 u-wrap">
            <h3 className="stitch-card-title">目录内容</h3>
            <span className="stitch-pill mono tnum">
              {visibleItems.length} / {items.length}
            </span>
            {selectedEntries.length > 0 ? (
              <span className="stitch-pill is-brand mono tnum">
                已选 {selectedEntries.length} 项
              </span>
            ) : null}
            {routeStrategy !== 'auto' ? (
              <span className="stitch-pill is-warn">{selectedStrategyLabel}</span>
            ) : null}
            {trimmedTargetDir ? (
              <span
                className="stitch-pill is-brand"
                title={`${trimmedTargetDir}（${targetDirModeLabel}）`}
                data-testid="manual-target-dir-pill"
              >
                目标: {targetDirLeaf}
              </span>
            ) : null}
          </div>

          <div className="u-flex u-items-center u-gap-2 u-wrap" data-testid="manual-batch-bar">
            {selectedEntries.length > 0 ? (
              <Button
                size="sm"
                variant="ghost"
                disabled={busyAction !== null}
                onClick={() => setSelectedIds(new Set())}
              >
                清空选择
              </Button>
            ) : null}
            <Button
              size="sm"
              loading={busyAction === 'prepare'}
              disabled={selectedEntries.length === 0 || busyAction !== null}
              data-testid="manual-prepare-btn"
              onClick={() => void handlePrepare()}
            >
              <FolderSearch size={13} aria-hidden="true" />
              预览
            </Button>
            <Button
              size="sm"
              loading={busyAction === 'dry'}
              disabled={selectedEntries.length === 0 || busyAction !== null || engineRunning || organizeTask.running}
              data-testid="manual-dry-btn"
              onClick={() => void handleOrganize(true)}
            >
              <TestTube2 size={13} aria-hidden="true" />
              试运行
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={busyAction === 'live'}
              disabled={selectedEntries.length === 0 || busyAction !== null || engineRunning || organizeTask.running}
              data-testid="manual-live-btn"
              onClick={() => {
                setConfirmLiveError('');
                setConfirmLiveOpen(true);
              }}
            >
              <Play size={13} aria-hidden="true" />
              开始整理
            </Button>
          </div>
        </div>
        ) : null}

        {noStorageConfigured ? (
          <div className="u-p-4">
            <EmptyState
              compact
              icon={<FolderOpen size={20} />}
              title="尚未配置云盘存储"
              actions={
                onNavigate ? (
                  <Button
                    size="sm"
                    variant="primary"
                    onClick={() => onNavigate('settings', 'storage')}
                  >
                    配置存储
                  </Button>
                ) : undefined
              }
            />
          </div>
        ) : listError ? (
          <div className="u-p-4">
            <Callout
              tone="danger"
              role="alert"
              actions={
                <Button
                  size="sm"
                  onClick={() => void loadDirectory(currentRef || pathInput, true)}
                >
                  重试
                </Button>
              }
            >
              {listError}
            </Callout>
          </div>
        ) : listLoading && !listData ? (
          <div className="u-p-4 u-grid u-gap-2">
            {[0, 1, 2, 3].map((i) => (
              <Skeleton key={i} size="row" width="full" />
            ))}
          </div>
        ) : visibleItems.length === 0 ? (
          <div className="u-p-4">
            <EmptyState
              compact
              icon={<FolderOpen size={20} />}
              title={items.length === 0 ? '当前目录为空' : '当前筛选下无匹配条目'}
              actions={
                items.length > 0 ? (
                  <Button
                    size="sm"
                    onClick={() => {
                      setKindFilter('all');
                      setQuery('');
                    }}
                  >
                    重置筛选
                  </Button>
                ) : (
                  <Button
                    size="sm"
                    onClick={() => void loadDirectory(currentRef, true)}
                  >
                    刷新目录
                  </Button>
                )
              }
            />
          </div>
        ) : (
          <div className="stitch-table-wrap" inert={Boolean(busyAction)}>
            <table className="stitch-table" data-testid="manual-dir-table">
              <thead>
                <tr>
                  <th className="u-col-check">
                    <input
                      ref={selectAllRef}
                      type="checkbox"
                      checked={allVisibleSelected}
                      onChange={toggleSelectAll}
                      aria-label="全选当前目录条目"
                    />
                  </th>
                  <th>名称</th>
                  <th>类型</th>
                  <th>体积</th>
                  <th>修改时间</th>
                  <th className="u-right">目录导航</th>
                </tr>
              </thead>
              <tbody>
                {visibleItems.map((entry) => {
                  const isSelected = selectedIds.has(entry.id);
                  return (
                    <tr
                      key={entry.id || entry.name}
                      className={isSelected ? 'sel' : undefined}
                      data-testid="manual-dir-row"
                      onClick={() => toggleSelect(entry.id)}
                    >
                      <td onClick={(e) => e.stopPropagation()}>
                        <input
                          type="checkbox"
                          checked={isSelected}
                          onChange={() => toggleSelect(entry.id)}
                          aria-label={`选择 ${entry.name}`}
                        />
                      </td>
                      <td className="u-max-w-cell-lg">
                        <div className="u-flex u-items-center u-gap-2 u-min-w-0">
                          {entry.is_dir ? (
                            <Folder
                              size={15}
                              aria-hidden="true"
                              className="u-accent u-shrink-0"
                            />
                          ) : entry.kind === 'video' ? (
                            <Film
                              size={15}
                              aria-hidden="true"
                              className="u-accent u-shrink-0"
                            />
                          ) : (
                            <FileText
                              size={15}
                              aria-hidden="true"
                              className="u-muted u-shrink-0"
                            />
                          )}
                          <span
                            className="t-item trunc"
                            title={entry.full_path || entry.name}
                          >
                            {entry.name}
                          </span>
                        </div>
                      </td>
                      <td>{entryKindBadge(entry)}</td>
                      <td className="mono t-meta tnum u-nowrap">
                        {entry.is_dir ? '—' : formatBytes(entry.size)}
                      </td>
                      <td className="mono t-meta tnum u-nowrap">
                        {entry.mtime > 0 ? formatShortTime(entry.mtime) : '—'}
                      </td>
                      <td
                        className="u-right u-nowrap"
                        onClick={(e) => e.stopPropagation()}
                      >
                        {entry.is_dir ? (
                          <Button
                            size="sm"
                            variant="ghost"
                            onClick={() => enterSubDir(entry)}
                          >
                            进入
                            <ArrowRight size={12} aria-hidden="true" />
                          </Button>
                        ) : (
                          <span className="t-meta">—</span>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>
      ) : null}

      {/* 执行结果面板 */}
      {execResult ? (
        <section
          className="stitch-card stitch-card-pad"
          aria-label="本次执行结果"
          data-testid="manual-dir-result"
        >
          <div className="stitch-card-head">
            <div className="u-flex u-items-center u-gap-2 u-wrap">
              <h3 className="stitch-card-title">
                {execResult.mode === 'prepare'
                  ? '预览结果'
                  : execResult.mode === 'dry'
                    ? '试运行结果'
                    : '整理结果'}
              </h3>
              {execResult.mode === 'prepare' ? (
                <>
                  <span className="stitch-pill is-brand mono tnum">
                    已生成 {execResult.data.prepared}
                  </span>
                  {execResult.data.failed > 0 ? (
                    <span className="stitch-pill is-danger mono tnum">
                      失败 {execResult.data.failed}
                    </span>
                  ) : null}
                </>
              ) : (
                <>
                  <span
                    className={`stitch-pill ${execResult.mode === 'live' ? 'is-ok' : 'is-brand'} mono tnum`}
                  >
                    {execResult.mode === 'live' ? '入库' : '通过'} {execResult.data.approved}
                  </span>
                  {execResult.data.failed > 0 ? (
                    <span className="stitch-pill is-danger mono tnum">
                      未通过/转待确认 {execResult.data.failed}
                    </span>
                  ) : null}
                </>
              )}
            </div>

            <div className="u-flex u-items-center u-gap-2 u-wrap">
              {onNavigate &&
              (execResult.mode === 'prepare' || execResult.data.failed > 0) ? (
                <Button
                  size="sm"
                  variant="primary"
                  data-testid="manual-result-goto-review"
                  onClick={() => onNavigate('review')}
                >
                  <CheckCheck size={13} aria-hidden="true" />
                  查看待确认
                </Button>
              ) : null}
              {onNavigate &&
              execResult.mode === 'live' &&
              execResult.data.approved > 0 ? (
                <Button
                  size="sm"
                  data-testid="manual-result-goto-library"
                  onClick={() => onNavigate('library')}
                >
                  查看媒体库
                </Button>
              ) : null}
              <Button
                size="sm"
                variant="ghost"
                onClick={() => setExecResult(null)}
              >
                收起
              </Button>
            </div>
          </div>

          <div className="u-grid u-gap-3">
            {execResult.mode === 'prepare' && execResult.data.items.length > 0 ? (
              <div className="u-grid u-gap-2">
                {execResult.data.items.map((item) => {
                  const norm = normalizeReviewItem(item);
                  return (
                    <div key={item.id} className="stitch-review-quick-row">
                      <div className="stitch-review-quick-main">
                        <div className="u-flex u-items-center u-gap-2 u-min-w-0">
                          <TypeBadge type={norm.effectiveType} />
                          {norm.effectiveNumber ? (
                            <span className="badge mono">{norm.effectiveNumber}</span>
                          ) : null}
                          <span className="t-item trunc" title={item.source_name}>
                            {item.source_name}
                          </span>
                        </div>
                        <div className="t-meta mono trunc" title={item.preview_target_dir}>
                          {item.preview_target_dir ? (
                            <SegmentedPath path={item.preview_target_dir} />
                          ) : (
                            item.reason || '已加入待确认队列'
                          )}
                        </div>
                      </div>
                      {onNavigate ? (
                        <Button size="sm" onClick={() => onNavigate('review')}>
                          去确认
                        </Button>
                      ) : null}
                    </div>
                  );
                })}
              </div>
            ) : null}

            {execResult.mode !== 'prepare' && execResult.data.records.length > 0 ? (
              <div className="u-grid u-gap-2">
                {execResult.data.records.map((rec, idx) => (
                  <div
                    key={rec.id || `${rec.original_name}-${idx}`}
                    className="stitch-review-quick-row"
                  >
                    <div className="stitch-review-quick-main">
                      <div className="u-flex u-items-center u-gap-2 u-min-w-0">
                        <TypeBadge type={rec.media_type} />
                        {rec.jav_number ? (
                          <span className="badge mono">{rec.jav_number}</span>
                        ) : null}
                        <span className="t-item trunc" title={rec.original_name}>
                          {rec.jav_title || rec.original_name}
                        </span>
                      </div>
                      <div
                        className="t-meta mono trunc"
                        title={rec.target_dir || rec.message}
                      >
                        {rec.target_dir ? (
                          <SegmentedPath path={rec.target_dir} />
                        ) : (
                          rec.message || '已完成'
                        )}
                      </div>
                    </div>
                  </div>
                ))}
              </div>
            ) : null}

            {execResult.data.errors.length > 0 ? (
              <Callout
                tone="danger"
                title={`异常与待确认明细 (${execResult.data.errors.length})`}
                actions={
                  onNavigate ? (
                    <Button size="sm" onClick={() => onNavigate('review')}>
                      前往待确认处理
                    </Button>
                  ) : undefined
                }
              >
                <ul className="u-m-0 u-grid u-gap-1" style={{ paddingLeft: '1.125rem' }}>
                  {execResult.data.errors.map((errMsg, idx) => (
                    <li key={`${idx}-${errMsg}`} className="u-break-word">
                      {errMsg}
                    </li>
                  ))}
                </ul>
              </Callout>
            ) : null}
          </div>
        </section>
      ) : null}

      <DirPickerDialog
        open={pickerOpen}
        title="选择云盘目录"
        initialRef={pathInput.trim() || resolvedCurrent}
        backend={effectiveBackend}
        onClose={() => setPickerOpen(false)}
        onSelect={(picked) => {
          const clean = picked.trim();
          if (!clean) return;
          setDirStack([{ ref: clean, label: clean }]);
          void loadDirectory(clean, false);
        }}
      />

      <DirPickerDialog
        open={targetPickerOpen}
        title="选择目标文件夹"
        initialRef={targetPickerInitialRef}
        backend={effectiveBackend}
        onClose={() => setTargetPickerOpen(false)}
        onSelect={(picked) => {
          const clean = picked.trim();
          if (!clean) return;
          updateCustomTargetDir(clean);
        }}
      />

      <ConfirmDialog
        open={confirmLiveOpen}
        title="确认整理"
        tone="warning"
        confirmLabel="开始整理"
        busyLabel="正在入库…"
        busy={busyAction === 'live'}
        error={confirmLiveError}
        description={
          trimmedTargetDir
            ? `确定将选中的 ${selectedEntries.length} 项按「${selectedStrategyLabel}」（${scrapeEnabled ? '开启在线刮削' : '关闭在线刮削'}）整理至目标文件夹「${trimmedTargetDir}」（${targetDirModeLabel}）吗？`
            : `确定将选中的 ${selectedEntries.length} 项按「${selectedStrategyLabel}」（${scrapeEnabled ? '开启在线刮削' : '关闭在线刮削'}）正式整理入库吗？`
        }
        onCancel={() => {
          if (busyAction !== 'live') {
            setConfirmLiveOpen(false);
            setConfirmLiveError('');
          }
        }}
        onConfirm={() => void handleOrganize(false)}
      />
    </div>
  );
}
