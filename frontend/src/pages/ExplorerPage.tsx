import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type FormEvent,
} from 'react';
import { createPortal } from 'react-dom';
import {
  AlertCircle,
  AlertTriangle,
  ArrowUp,
  ChevronDown,
  CloudDownload,
  CloudOff,
  Copy,
  Download,
  Film,
  Folder,
  FolderInput,
  FolderOpen,
  FolderPlus,
  HardDrive,
  Inbox,
  Info,
  Link2,
  Pencil,
  RefreshCw,
  RotateCw,
  Search,
  Settings as SettingsIcon,
  Share2,
  Trash2,
  Upload,
} from 'lucide-react';
import { DirPickerDialog } from '../components/DirPickerDialog';
import { OfflineAddModal } from '../components/OfflineAddModal';
import { useToast } from '../components/Toast';
import { useCategories, getCategoryMeta } from '../lib/categories';
import {
  Badge,
  Button,
  Callout,
  Cluster,
  ConfirmDialog,
  EmptyState,
  Modal,
  PageHeader,
  ProgressBar,
  SearchInput,
  Skeleton,
  Stack,
  TableWrap,
} from '../components/ui';
import { ApiError, api } from '../lib/api';
import { formatBytes, formatTimestamp } from '../lib/format';
import '../styles/stitch-media-sandbox.css';
import '../styles/explorer-actions.css';
import type {
  CategoryConfig,
  ExplorerConflictPolicy,
  ExplorerDetailResponse,
  ExplorerEntry,
  ExplorerListResponse,
  ExplorerRootItem,
  ExplorerRootsResponse,
  InboxTargetItem,
  NavPage,
  RouteMode,
} from '../types/api';

export interface ExplorerPageProps {
  onNavigate: (page: NavPage, subTab?: string) => void;
  onOfflineSubmitted?: () => void;
}

interface Crumb {
  ref: string;
  label: string;
}

interface SearchState {
  query: string;
  ref: string;
  items: ExplorerEntry[];
}

interface TransferDraft {
  mode: 'move' | 'copy';
  entries: ExplorerEntry[];
  destRef: string;
  policy: ExplorerConflictPolicy;
  moveAcrossClouds: boolean;
}

interface RowMenuState {
  entry: ExplorerEntry;
  top: number;
  right: number;
  openUp: boolean;
}

function deriveRootCategoryId(r: ExplorerRootItem): string {
  const explicit = (r.category_id ?? '').trim().toLowerCase();
  if (explicit) return explicit;
  if (r.key === 'mixed_inbox') return 'mixed';
  if (r.key.endsWith('_inbox')) return r.key.slice(0, -'_inbox'.length).toLowerCase();
  if (r.key.endsWith('_library')) return r.key.slice(0, -'_library'.length).toLowerCase();
  return '';
}

function isInboxRootItem(r: ExplorerRootItem): boolean {
  return r.tag === 'inbox' || r.key.endsWith('_inbox');
}

function deriveInboxRouteHint(r: ExplorerRootItem): RouteMode {
  return deriveRootCategoryId(r) || 'mixed';
}

const CONFLICT_POLICY_OPTIONS: ReadonlyArray<{
  value: ExplorerConflictPolicy;
  label: string;
}> = [
  { value: 'rename', label: '重命名' },
  { value: 'overwrite', label: '覆盖' },
  { value: 'skip', label: '跳过' },
];

interface ExplorerRootDisplayMeta {
  label: string;
  group: 'top' | 'inbox' | 'library';
  icon: 'drive' | 'inbox' | 'film';
  dotColor?: string;
}

function getRootDisplayMeta(
  r: ExplorerRootItem,
  categories: readonly CategoryConfig[],
): ExplorerRootDisplayMeta {
  const group: ExplorerRootDisplayMeta['group'] =
    r.tag === 'inbox' || r.key.endsWith('_inbox')
      ? 'inbox'
      : r.tag === 'library' || r.key.endsWith('_library')
        ? 'library'
        : 'top';
  const icon: ExplorerRootDisplayMeta['icon'] =
    group === 'inbox' ? 'inbox' : group === 'library' ? 'film' : 'drive';

  if (r.key === 'root' || group === 'top') {
    return { label: r.key === 'root' ? '全部文件' : r.label || r.key, group, icon };
  }

  const catId = deriveRootCategoryId(r);
  if (catId === 'mixed') {
    return { label: r.label || '混合', group, icon };
  }
  if (catId) {
    const catMeta = getCategoryMeta(categories, catId);
    const hasConfiguredMeta = categories.some((c) => c.id === catId);
    return {
      label: hasConfiguredMeta ? catMeta.name : r.label || catMeta.name,
      group,
      icon,
      dotColor: catMeta.colorMeta.dot,
    };
  }
  return { label: r.label || r.key, group, icon };
}

function renderRootIcon(kind: ExplorerRootDisplayMeta['icon']) {
  switch (kind) {
    case 'inbox':
      return <Inbox size={15} aria-hidden="true" />;
    case 'film':
      return <Film size={15} aria-hidden="true" />;
    default:
      return <HardDrive size={15} aria-hidden="true" />;
  }
}

const isJunk = (e: ExplorerEntry) => e.is_junk || e.kind === 'junk';

function kindBadge(e: ExplorerEntry) {
  if (isJunk(e)) return <span className="badge b-danger">疑似垃圾</span>;
  switch (e.kind) {
    case 'dir':
      return <span className="badge">目录</span>;
    case 'video':
      return <span className="badge b-accent">视频</span>;
    case 'subtitle':
      return <span className="badge b-ok">字幕</span>;
    case 'image':
      return <span className="badge">图片</span>;
    default:
      return <span className="badge">其他</span>;
  }
}

function validName(name: string): string | null {
  const n = name.trim();
  if (!n) return '名称不能为空';
  if (/[\\/]/.test(n)) return '名称不能包含 / 或 \\';
  return null;
}

function normalizeMatchRef(raw: string | undefined | null): string {
  const s = (raw ?? '').trim();
  if (!s) return '';
  if (s.startsWith('/')) {
    const collapsed = s.replace(/\/+/g, '/');
    return collapsed.length > 1 ? collapsed.replace(/\/+$/, '') : '/';
  }
  return s;
}

function matchesInboxRoot(candidate: string, rootRef: string): boolean {
  const c = normalizeMatchRef(candidate);
  const r = normalizeMatchRef(rootRef);
  if (!c || !r || r === '/' || r === '0') return false;
  if (c === r) return true;
  if (r.startsWith('/')) {
    return c.startsWith(`${r}/`);
  }
  return false;
}

/** 根据目标路径/ID 匹配已配置收件箱前缀，修复混合目录进入子目录后误传 route_hint 的问题 */
function resolveRouteMatch(
  entry: ExplorerEntry,
  currentDir: string,
  rootItems: ExplorerRootItem[],
  activeKey: string,
): { routeHint: RouteMode; matchedInboxRef?: string } {
  const inboxRoots = rootItems.filter(
    (r) => r.configured && Boolean(r.ref) && isInboxRootItem(r),
  );
  const candidates = [entry.full_path, entry.id, currentDir].filter(
    (v): v is string => Boolean(v && v.trim()),
  );

  let bestRoot: ExplorerRootItem | null = null;
  let bestScore = -1;

  for (const cand of candidates) {
    for (const root of inboxRoots) {
      if (!matchesInboxRoot(cand, root.ref)) continue;
      const normLen = normalizeMatchRef(root.ref).length;
      const route = deriveInboxRouteHint(root);
      const prio = route === 'mixed' ? 1 : 3;
      const score = normLen * 10 + prio;
      if (score > bestScore) {
        bestScore = score;
        bestRoot = root;
      }
    }
  }

  if (bestRoot) {
    return {
      routeHint: deriveInboxRouteHint(bestRoot),
      matchedInboxRef: bestRoot.ref,
    };
  }
  const activeRoot = rootItems.find((r) => r.key === activeKey);
  return {
    routeHint:
      activeRoot && isInboxRootItem(activeRoot) ? deriveInboxRouteHint(activeRoot) : 'mixed',
  };
}

async function copyText(text: string): Promise<boolean> {
  if (!text) return false;
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // fallback below for non-HTTPS LAN environments
  }
  try {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.setAttribute('readonly', '');
    ta.style.position = 'fixed';
    ta.style.left = '-9999px';
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand('copy');
    document.body.removeChild(ta);
    return ok;
  } catch {
    return false;
  }
}

export function ExplorerPage({ onNavigate, onOfflineSubmitted }: ExplorerPageProps) {
  const toast = useToast();
  const { categories } = useCategories();
  const uploadInputRef = useRef<HTMLInputElement | null>(null);
  const nextForceRef = useRef(false);
  const detailReqIdRef = useRef(0);
  const searchReqIdRef = useRef(0);

  const [roots, setRoots] = useState<ExplorerRootsResponse | null>(null);
  const [rootsLoading, setRootsLoading] = useState(true);
  const [rootsError, setRootsError] = useState('');
  const [activeKey, setActiveKey] = useState('');
  const [stack, setStack] = useState<Crumb[]>([]);
  const [data, setData] = useState<ExplorerListResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<{ message: string; status: number } | null>(null);
  const [nonce, setNonce] = useState(0);
  const [selected, setSelected] = useState<Set<string>>(new Set());

  const [renamingId, setRenamingId] = useState<string | null>(null);
  const [renameValue, setRenameValue] = useState('');
  const [renameBusy, setRenameBusy] = useState(false);

  const [mkdirOpen, setMkdirOpen] = useState(false);
  const [mkdirName, setMkdirName] = useState('');
  const [mkdirBusy, setMkdirBusy] = useState(false);

  const [deleteConfirm, setDeleteConfirm] = useState<{
    refs: string[];
    permanent: boolean;
  } | null>(null);
  const [deleteBusy, setDeleteBusy] = useState(false);
  const [prepareBusy, setPrepareBusy] = useState(false);

  // 搜索状态
  const [searchInput, setSearchInput] = useState('');
  const [searchState, setSearchState] = useState<SearchState | null>(null);
  const [searchBusy, setSearchBusy] = useState(false);

  // 上传、同步、转存分享、离线下载
  const [uploadBusy, setUploadBusy] = useState(false);
  const [uploadingName, setUploadingName] = useState('');
  const [syncBusy, setSyncBusy] = useState(false);

  const [shareOpen, setShareOpen] = useState(false);
  const [shareUrl, setShareUrl] = useState('');
  const [sharePassword, setSharePassword] = useState('');
  const [shareBusy, setShareBusy] = useState(false);

  const [offlineOpen, setOfflineOpen] = useState(false);

  // 移动 / 复制流程
  const [pickerState, setPickerState] = useState<{
    mode: 'move' | 'copy';
    entries: ExplorerEntry[];
  } | null>(null);
  const [transferDraft, setTransferDraft] = useState<TransferDraft | null>(null);
  const [transferBusy, setTransferBusy] = useState(false);

  // 单行「更多 ▾」菜单 & 属性详情弹窗
  const [rowMenu, setRowMenu] = useState<RowMenuState | null>(null);
  const [detailTarget, setDetailTarget] = useState<ExplorerEntry | null>(null);
  const [detailData, setDetailData] = useState<ExplorerDetailResponse | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [detailError, setDetailError] = useState('');

  const currentRef = stack.length > 0 ? stack[stack.length - 1]!.ref : null;
  const activeRoot: ExplorerRootItem | undefined = roots?.items.find((r) => r.key === activeKey);
  const backendName = data?.backend ?? roots?.backend ?? 'cd2';
  const isPathBackend = backendName === 'cd2';
  const resolvedCurrent = data?.current || data?.ref || currentRef || '';
  const resolvedParent = data?.parent ?? data?.parent_ref ?? '';

  const caps = data?.capabilities ?? {};
  const readOnly = caps.read_only === true;
  const canSearch = caps.can_search === true;
  const canUpload = caps.can_upload === true && !readOnly;
  const canAddShareLink = caps.can_add_share_link === true && !readOnly;
  const canOfflineDownload = caps.can_offline_download === true && !readOnly;
  const canSyncFromCloud = caps.can_sync_from_cloud === true;
  const canMove =
    caps.can_move !== undefined ? caps.can_move === true && !readOnly : !readOnly;
  const canCopy = caps.can_copy === true && !readOnly;
  const canDownload = caps.can_download !== undefined ? caps.can_download === true : true;
  const canDeletePermanently = caps.can_delete_permanently === true;

  const reload = useCallback((force = false) => {
    nextForceRef.current = force;
    setNonce((n) => n + 1);
  }, []);

  // 书签加载
  useEffect(() => {
    let cancelled = false;
    void (async () => {
      try {
        const res = await api.getExplorerRoots();
        if (cancelled) return;
        setRoots(res);
        const first =
          res.items.find((r) => r.key === 'mixed_inbox' && r.configured) ??
          res.items.find((r) => r.configured);
        if (first) {
          setActiveKey(first.key);
          setStack([{ ref: first.ref, label: first.label }]);
        }
      } catch (err) {
        if (!cancelled) setRootsError(err instanceof Error ? err.message : '加载书签失败');
      } finally {
        if (!cancelled) setRootsLoading(false);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, []);

  // 目录列表加载
  useEffect(() => {
    if (currentRef === null) return;
    let cancelled = false;
    const force = nextForceRef.current;
    nextForceRef.current = false;
    setLoading(true);
    setError(null);
    void (async () => {
      try {
        const res = await api.listExplorer(currentRef, force);
        if (cancelled) return;
        setData({ ...res, items: Array.isArray(res.items) ? res.items : [] });
      } catch (err) {
        if (cancelled) return;
        setData(null);
        setError({
          message: err instanceof Error ? err.message : '读取目录失败',
          status: err instanceof ApiError ? err.status : 0,
        });
      } finally {
        if (!cancelled) setLoading(false);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [currentRef, nonce]);

  // 关闭行菜单的全局监听
  useEffect(() => {
    if (!rowMenu) return;
    const close = () => setRowMenu(null);
    const onKeyDown = (ev: KeyboardEvent) => {
      if (ev.key === 'Escape') close();
    };
    const onMouseDown = (ev: MouseEvent) => {
      const target = ev.target as HTMLElement | null;
      if (target?.closest('.explorer-menu-popover, .explorer-more-btn')) return;
      close();
    };
    window.addEventListener('keydown', onKeyDown);
    window.addEventListener('mousedown', onMouseDown);
    window.addEventListener('scroll', close, true);
    window.addEventListener('resize', close);
    return () => {
      window.removeEventListener('keydown', onKeyDown);
      window.removeEventListener('mousedown', onMouseDown);
      window.removeEventListener('scroll', close, true);
      window.removeEventListener('resize', close);
    };
  }, [rowMenu]);

  const items = useMemo(
    () => (searchState ? searchState.items : data?.items ?? []),
    [searchState, data?.items],
  );
  const junkItems = useMemo(() => items.filter(isJunk), [items]);
  const selectedEntries = useMemo(
    () => items.filter((e) => selected.has(e.id)),
    [items, selected],
  );

  const resetTransient = () => {
    searchReqIdRef.current += 1;
    setSearchBusy(false);
    setSelected(new Set());
    setRenamingId(null);
    setRowMenu(null);
    setSearchState(null);
    setSearchInput('');
  };

  const openRoot = (r: ExplorerRootItem) => {
    if (!r.configured) return;
    resetTransient();
    setActiveKey(r.key);
    setStack([{ ref: r.ref, label: r.label }]);
  };

  const enterDir = (e: ExplorerEntry) => {
    resetTransient();
    setStack((s) => [...s, { ref: e.id, label: e.name }]);
  };

  // 面包屑：CD2 由 current/ref 路径推导；115 使用前端栈
  const crumbs: Crumb[] = useMemo(() => {
    const pathRef = data?.current || data?.ref || '';
    if (isPathBackend && pathRef) {
      const segs = pathRef.split('/').filter(Boolean);
      const out: Crumb[] = [{ ref: '/', label: '/' }];
      segs.forEach((seg, i) =>
        out.push({ ref: `/${segs.slice(0, i + 1).join('/')}`, label: seg }),
      );
      return out;
    }
    return stack;
  }, [isPathBackend, data?.current, data?.ref, stack]);

  const goCrumb = (index: number) => {
    resetTransient();
    if (isPathBackend) {
      const c = crumbs[index]!;
      setStack([{ ref: c.ref, label: c.label }]);
    } else {
      setStack((s) => s.slice(0, index + 1));
    }
  };

  const canGoUp = isPathBackend ? Boolean(resolvedParent) : stack.length > 1;
  const goUp = () => {
    resetTransient();
    if (isPathBackend) {
      if (resolvedParent) setStack([{ ref: resolvedParent, label: resolvedParent }]);
    } else {
      setStack((s) => (s.length > 1 ? s.slice(0, -1) : s));
    }
  };

  const toggle = (id: string) =>
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  const allSelected = items.length > 0 && selected.size === items.length;
  const toggleAll = () =>
    setSelected(allSelected ? new Set() : new Set(items.map((e) => e.id)));
  const selectJunk = () => setSelected(new Set(junkItems.map((e) => e.id)));

  const executeSearch = async (queryText: string, force = false) => {
    const q = queryText.trim();
    if (!q) {
      searchReqIdRef.current += 1;
      setSearchBusy(false);
      setSearchState(null);
      setSelected(new Set());
      return;
    }
    const targetRef = resolvedCurrent || currentRef || '';
    if (!targetRef) return;
    const reqId = ++searchReqIdRef.current;
    setSearchBusy(true);
    setRowMenu(null);
    try {
      const res = await api.searchExplorer({
        ref: targetRef,
        q,
        fuzzy: true,
        force,
      });
      if (searchReqIdRef.current !== reqId) return;
      setSelected(new Set());
      setSearchState({
        query: res.query || q,
        ref: res.ref || targetRef,
        items: Array.isArray(res.items) ? res.items : [],
      });
    } catch (err) {
      if (searchReqIdRef.current !== reqId) return;
      toast.error('搜索失败', err instanceof Error ? err.message : undefined);
    } finally {
      if (searchReqIdRef.current === reqId) setSearchBusy(false);
    }
  };

  const handleSearchSubmit = (ev: FormEvent) => {
    ev.preventDefault();
    void executeSearch(searchInput, false);
  };

  const exitSearch = () => {
    searchReqIdRef.current += 1;
    setSearchBusy(false);
    setSearchState(null);
    setSearchInput('');
    setSelected(new Set());
  };

  const handleRefresh = (force: boolean) => {
    setRowMenu(null);
    if (searchState) {
      void executeSearch(searchState.query, force);
    } else {
      reload(force);
    }
  };

  const handleSyncCloud = async () => {
    const targetRef = resolvedCurrent || currentRef || '';
    if (!targetRef) return;
    setSyncBusy(true);
    try {
      await api.syncExplorer(targetRef);
      toast.success('已同步云端变化');
      if (searchState) {
        await executeSearch(searchState.query, false);
      } else {
        reload(false);
      }
    } catch (err) {
      toast.error('同步失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSyncBusy(false);
    }
  };

  const handleUploadFile = async (file: File) => {
    const targetRef = resolvedCurrent || currentRef || '';
    if (!targetRef) return;
    setUploadBusy(true);
    setUploadingName(file.name);
    try {
      const res = await api.uploadExplorerFile(targetRef, file);
      toast.success(
        '上传成功',
        `${res.name || file.name}${res.size ? ` (${formatBytes(res.size)})` : ''}`,
      );
      setSearchState(null);
      reload(false);
    } catch (err) {
      toast.error('上传失败', err instanceof Error ? err.message : undefined);
    } finally {
      setUploadBusy(false);
      setUploadingName('');
    }
  };

  const submitShareLink = async () => {
    const url = shareUrl.trim();
    if (!url) {
      toast.warning('请输入分享链接');
      return;
    }
    const parentRef = resolvedCurrent || currentRef || '';
    if (!parentRef) return;
    setShareBusy(true);
    try {
      await api.addExplorerShareLink({
        parent_ref: parentRef,
        url,
        ...(sharePassword.trim() ? { password: sharePassword.trim() } : {}),
      });
      toast.success('已转存分享链接');
      setShareOpen(false);
      setShareUrl('');
      setSharePassword('');
      reload(false);
    } catch (err) {
      toast.error('转存失败', err instanceof Error ? err.message : undefined);
    } finally {
      setShareBusy(false);
    }
  };

  const startRename = (e: ExplorerEntry) => {
    setRowMenu(null);
    setRenamingId(e.id);
    setRenameValue(e.name);
  };

  const submitRename = async (e: ExplorerEntry) => {
    const msg = validName(renameValue);
    if (msg) {
      toast.warning(msg);
      return;
    }
    if (renameValue.trim() === e.name) {
      setRenamingId(null);
      return;
    }
    setRenameBusy(true);
    try {
      await api.renameExplorer(e.id, renameValue.trim());
      toast.success('已重命名', `${e.name} → ${renameValue.trim()}`);
      setRenamingId(null);
      setSelected(new Set());
      handleRefresh(false);
    } catch (err) {
      toast.error('重命名失败', err instanceof Error ? err.message : undefined);
    } finally {
      setRenameBusy(false);
    }
  };

  const submitMkdir = async () => {
    const msg = validName(mkdirName);
    if (msg) {
      toast.warning(msg);
      return;
    }
    setMkdirBusy(true);
    try {
      await api.mkdirExplorer(resolvedCurrent, mkdirName.trim());
      toast.success('目录已创建', mkdirName.trim());
      setMkdirOpen(false);
      setMkdirName('');
      reload(false);
    } catch (err) {
      toast.error('新建目录失败', err instanceof Error ? err.message : undefined);
    } finally {
      setMkdirBusy(false);
    }
  };

  const toTargets = (entries: ExplorerEntry[]): InboxTargetItem[] => {
    const rootItems = roots?.items ?? [];
    return entries.map((e) => {
      const { routeHint, matchedInboxRef } = resolveRouteMatch(
        e,
        resolvedCurrent,
        rootItems,
        activeKey,
      );
      return {
        source_id: e.id,
        source_name: e.name,
        inbox_ref: matchedInboxRef || resolvedCurrent,
        route_hint: routeHint,
        is_dir: e.is_dir,
        size: e.size,
        mtime: e.mtime,
      };
    });
  };

  const sendToPreview = async (entries: ExplorerEntry[]) => {
    if (entries.length === 0) return;
    setRowMenu(null);
    setPrepareBusy(true);
    try {
      const res = await api.prepareInbox(toTargets(entries));
      if (res.prepared > 0) {
        toast.success(
          '已送入待确认',
          `${res.prepared} 项${res.failed ? `，${res.failed} 项失败` : ''}`,
        );
        onNavigate('review');
      } else {
        toast.error('送入待确认失败', res.errors?.[0] ?? '没有可整理的条目');
      }
    } catch (err) {
      toast.error('送入待确认失败', err instanceof Error ? err.message : undefined);
    } finally {
      setPrepareBusy(false);
    }
  };

  const openDeleteConfirm = (refs: string[], permanent: boolean) => {
    setRowMenu(null);
    setDeleteConfirm({ refs, permanent });
  };

  const confirmDelete = async () => {
    if (!deleteConfirm) return;
    setDeleteBusy(true);
    try {
      const res = await api.deleteExplorer(deleteConfirm.refs, deleteConfirm.permanent);
      const n =
        typeof res.deleted === 'number' ? res.deleted : deleteConfirm.refs.length;
      toast.success(
        deleteConfirm.permanent ? '已永久删除' : '已删除',
        `${n} 项${deleteConfirm.permanent ? '已彻底清除' : '已移出目录'}`,
      );
      setDeleteConfirm(null);
      setSelected(new Set());
      handleRefresh(false);
    } catch (err) {
      toast.error(
        deleteConfirm.permanent ? '永久删除失败' : '删除失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setDeleteBusy(false);
    }
  };

  const openTransferFlow = (mode: 'move' | 'copy', entries: ExplorerEntry[]) => {
    if (entries.length === 0) return;
    setRowMenu(null);
    setPickerState({ mode, entries });
  };

  const submitTransfer = async () => {
    if (!transferDraft) return;
    const destRef = transferDraft.destRef.trim();
    if (!destRef) {
      toast.warning('请选择目标目录');
      return;
    }
    setTransferBusy(true);
    try {
      const refs = transferDraft.entries.map((e) => e.id);
      if (transferDraft.mode === 'move') {
        const res = await api.moveExplorer({
          refs,
          dest_ref: destRef,
          conflict_policy: transferDraft.policy,
          ...(isPathBackend
            ? { move_across_clouds: transferDraft.moveAcrossClouds }
            : {}),
        });
        toast.success('移动完成', `已移动 ${res.moved ?? refs.length} 项`);
      } else {
        const res = await api.copyExplorer({
          refs,
          dest_ref: destRef,
          conflict_policy: transferDraft.policy,
        });
        toast.success('复制完成', `已复制 ${res.copied ?? refs.length} 项`);
      }
      setTransferDraft(null);
      setSelected(new Set());
      handleRefresh(false);
    } catch (err) {
      toast.error(
        transferDraft.mode === 'move' ? '移动失败' : '复制失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setTransferBusy(false);
    }
  };

  const handleDownload = (entry: ExplorerEntry) => {
    setRowMenu(null);
    const url = api.buildExplorerDownloadStreamUrl(entry.id, entry.name);
    const link = document.createElement('a');
    link.href = url;
    link.download = entry.name;
    link.rel = 'noopener';
    document.body.appendChild(link);
    link.click();
    document.body.removeChild(link);
  };

  const handleCopyDownloadLink = async (entry: ExplorerEntry) => {
    setRowMenu(null);
    try {
      const res = await api.getExplorerDownloadUrl(entry.id, entry.name);
      const rawUrl = (res.url || '').trim();
      const fullUrl = rawUrl.startsWith('/')
        ? new URL(rawUrl, window.location.origin).toString()
        : rawUrl;
      const ok = await copyText(fullUrl);
      if (ok) {
        toast.success('已复制下载链接', res.name || entry.name);
      } else {
        toast.warning('复制失败，请手动复制', fullUrl);
      }
    } catch (err) {
      toast.error('获取下载链接失败', err instanceof Error ? err.message : undefined);
    }
  };

  const loadDetail = useCallback(async (entry: ExplorerEntry, force = false) => {
    const reqId = ++detailReqIdRef.current;
    setDetailTarget(entry);
    setDetailLoading(true);
    setDetailError('');
    try {
      const res = await api.getExplorerDetail(entry.id, force);
      if (detailReqIdRef.current !== reqId) return;
      setDetailData(res);
    } catch (err) {
      if (detailReqIdRef.current !== reqId) return;
      setDetailError(err instanceof Error ? err.message : '读取属性失败');
    } finally {
      if (detailReqIdRef.current === reqId) setDetailLoading(false);
    }
  }, []);

  const closeDetailModal = () => {
    detailReqIdRef.current += 1;
    setDetailTarget(null);
    setDetailData(null);
    setDetailError('');
  };

  const openRowMenu = (entry: ExplorerEntry, trigger: HTMLButtonElement) => {
    if (rowMenu?.entry.id === entry.id) {
      setRowMenu(null);
      return;
    }
    const rect = trigger.getBoundingClientRect();
    const openUp = rect.bottom + 280 > window.innerHeight && rect.top > 220;
    const right = Math.max(12, window.innerWidth - rect.right);
    const top = openUp ? rect.top - 4 : rect.bottom + 4;
    setRowMenu({ entry, top, right, openUp });
  };

  const deleteNames = (deleteConfirm?.refs ?? []).map(
    (id) => items.find((e) => e.id === id)?.name ?? id,
  );
  const noStorage =
    (rootsLoading ? false : roots !== null && roots.items.every((r) => !r.configured)) ||
    (error !== null && error.status === 400 && /尚未配置|未配置/.test(error.message));
  const goSettings = () => onNavigate('settings', 'storage');
  const ready = currentRef !== null;

  const space = data?.space;
  const spaceKnown = Boolean(space && space.total_space > 0);
  const spacePct =
    spaceKnown && space
      ? Math.min(100, Math.round((space.used_space / space.total_space) * 100))
      : 0;
  const spaceTone: 'accent' | 'warn' | 'danger' =
    spacePct >= 90 ? 'danger' : spacePct >= 75 ? 'warn' : 'accent';

  const settingsGuide = (
    <EmptyState
      icon={<CloudOff size={20} />}
      title="云盘存储尚未配置"
      description="请先在「设置 → 存储」完成 CD2 或 115 连接配置。"
      actions={
        <Button size="sm" variant="primary" onClick={goSettings}>
          <SettingsIcon size={14} aria-hidden="true" />
          前往设置
        </Button>
      }
    />
  );

  let tableBody;
  if (!ready) {
    tableBody = rootsLoading ? (
      <div className="panel-body">
        {[0, 1, 2, 3].map((i) => (
          <Skeleton key={i} size="row" width="full" />
        ))}
      </div>
    ) : rootsError ? (
      <EmptyState
        icon={<AlertCircle size={20} />}
        title="加载书签失败"
        description={rootsError}
        actions={
          <Button size="sm" onClick={() => window.location.reload()}>
            重试
          </Button>
        }
      />
    ) : (
      settingsGuide
    );
  } else if (loading && !data) {
    tableBody = (
      <div className="panel-body" data-testid="explorer-loading">
        {[0, 1, 2, 3, 4].map((i) => (
          <Skeleton key={i} size="row" width="full" />
        ))}
      </div>
    );
  } else if (error) {
    tableBody = noStorage ? (
      settingsGuide
    ) : (
      <EmptyState
        icon={<AlertCircle size={20} />}
        title="读取目录失败"
        description={error.message}
        actions={
          <Button size="sm" onClick={() => reload(false)}>
            <RefreshCw size={14} aria-hidden="true" />
            重试
          </Button>
        }
      />
    );
  } else if (items.length === 0) {
    tableBody = searchState ? (
      <EmptyState
        compact
        icon={<Search size={20} />}
        title="未找到匹配条目"
        description={`关键词「${searchState.query}」下无结果`}
        actions={
          <Button size="sm" onClick={exitSearch}>
            退出搜索
          </Button>
        }
      />
    ) : (
      <EmptyState
        icon={<FolderOpen size={20} />}
        title="当前目录为空"
        description="可新建目录或上传文件到此位置。"
        actions={
          <>
            {!readOnly ? (
              <Button size="sm" variant="primary" onClick={() => setMkdirOpen(true)}>
                <FolderPlus size={14} aria-hidden="true" />
                新建目录
              </Button>
            ) : null}
            <Button size="sm" onClick={() => reload(false)}>
              <RefreshCw size={14} aria-hidden="true" />
              刷新
            </Button>
          </>
        }
      />
    );
  } else {
    tableBody = (
      <TableWrap dimmed={loading || searchBusy} data-testid="explorer-table">
        <table className="tbl">
          <thead>
            <tr>
              <th className="u-col-check">
                <input
                  type="checkbox"
                  checked={allSelected}
                  onChange={toggleAll}
                  aria-label="全选当前目录"
                />
              </th>
              <th>名称</th>
              <th>类型</th>
              <th>大小</th>
              <th>修改时间</th>
              <th className="u-right">操作</th>
            </tr>
          </thead>
          <tbody>
            {items.map((e) => {
              const junk = isJunk(e);
              const renaming = renamingId === e.id;
              return (
                <tr key={e.id}>
                  <td>
                    <input
                      type="checkbox"
                      checked={selected.has(e.id)}
                      onChange={() => toggle(e.id)}
                      aria-label={`选择 ${e.name}`}
                    />
                  </td>
                  <td className="u-max-w-cell-lg">
                    {renaming ? (
                      <input
                        className="input u-w-full"
                        autoFocus
                        value={renameValue}
                        disabled={renameBusy}
                        aria-label="新名称"
                        onChange={(ev) => setRenameValue(ev.target.value)}
                        onKeyDown={(ev) => {
                          if (ev.key === 'Enter') void submitRename(e);
                          if (ev.key === 'Escape') setRenamingId(null);
                        }}
                      />
                    ) : e.is_dir ? (
                      <button
                        type="button"
                        className="t-item trunc u-flex u-items-center u-gap-2 u-max-w-full u-left"
                        onClick={() => enterDir(e)}
                        title={e.full_path || e.name}
                      >
                        <Folder size={15} aria-hidden="true" className="u-shrink-0 u-accent" />
                        <span className="trunc">{e.name}</span>
                        {e.read_only ? <span className="badge">只读</span> : null}
                      </button>
                    ) : (
                      <div className="u-flex u-items-center u-gap-2 u-min-w-0">
                        <span className="t-item trunc" title={e.full_path || e.name}>
                          {e.name}
                        </span>
                        {e.read_only ? <span className="badge">只读</span> : null}
                      </div>
                    )}
                  </td>
                  <td>{kindBadge(e)}</td>
                  <td className="mono t-meta tnum">{e.is_dir ? '—' : formatBytes(e.size)}</td>
                  <td className="mono t-meta tnum u-nowrap">{formatTimestamp(e.mtime)}</td>
                  <td className="u-right">
                    <div className="row-act u-justify-end">
                      {renaming ? (
                        <>
                          <Button
                            size="sm"
                            variant="primary"
                            loading={renameBusy}
                            onClick={() => void submitRename(e)}
                          >
                            保存
                          </Button>
                          <Button
                            size="sm"
                            variant="ghost"
                            disabled={renameBusy}
                            onClick={() => setRenamingId(null)}
                          >
                            取消
                          </Button>
                        </>
                      ) : (
                        <>
                          {junk && !readOnly && !e.read_only ? (
                            <button
                              type="button"
                              className="btn btn-sm btn-danger"
                              onClick={() => openDeleteConfirm([e.id], false)}
                            >
                              删除
                            </button>
                          ) : (
                            <Button
                              size="sm"
                              disabled={prepareBusy}
                              onClick={() => void sendToPreview([e])}
                            >
                              整理
                            </Button>
                          )}
                          <button
                            type="button"
                            className="btn btn-sm btn-ghost explorer-more-btn"
                            aria-haspopup="menu"
                            aria-expanded={rowMenu?.entry.id === e.id}
                            aria-label={`${e.name} 更多操作`}
                            onClick={(ev) => openRowMenu(e, ev.currentTarget)}
                          >
                            更多
                            <ChevronDown size={13} aria-hidden="true" />
                          </button>
                        </>
                      )}
                    </div>
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </TableWrap>
    );
  }

  const menuEntry = rowMenu?.entry ?? null;
  const menuEntryReadOnly = Boolean(readOnly || menuEntry?.read_only);
  const menuCanPermDelete = Boolean(
    menuEntry && (canDeletePermanently || menuEntry.can_delete_permanently === true),
  );

  const hashEntries = useMemo(() => {
    if (!detailData?.hashes) return [];
    return Object.entries(detailData.hashes).filter(([, val]) => Boolean(val));
  }, [detailData?.hashes]);

  const groupedRoots = useMemo(() => {
    const top: ExplorerRootItem[] = [];
    const inbox: ExplorerRootItem[] = [];
    const library: ExplorerRootItem[] = [];
    for (const r of roots?.items ?? []) {
      const group = getRootDisplayMeta(r, categories).group;
      if (group === 'inbox') inbox.push(r);
      else if (group === 'library') library.push(r);
      else top.push(r);
    }
    return { top, inbox, library };
  }, [roots?.items, categories]);

  const renderRootNavItem = (r: ExplorerRootItem) => {
    const meta = getRootDisplayMeta(r, categories);
    return (
      <button
        key={r.key}
        type="button"
        className={`nav-item explorer-nav-item${activeKey === r.key ? ' active' : ''}${!r.configured ? ' is-unconfigured' : ''}`}
        disabled={!r.configured}
        title={r.configured ? r.ref : '未配置，请到设置 → 存储中填写'}
        onClick={() => openRoot(r)}
      >
        <span className="nav-main">
          {renderRootIcon(meta.icon)}
          <span className="trunc">{meta.label}</span>
          {meta.dotColor ? (
            <span
              className="explorer-nav-dot"
              style={{ background: meta.dotColor }}
              aria-hidden="true"
            />
          ) : null}
        </span>
        {!r.configured ? <span className="badge">未配置</span> : null}
      </button>
    );
  };

  return (
    <div className="stack" data-testid="explorer-page">
      <PageHeader
        title="云盘浏览"
        actions={
          <>
            <input
              ref={uploadInputRef}
              type="file"
              hidden
              data-testid="explorer-upload-input"
              onChange={(ev) => {
                const file = ev.target.files?.[0];
                ev.target.value = '';
                if (file) void handleUploadFile(file);
              }}
            />
            {canUpload ? (
              <Button
                disabled={!ready || Boolean(error) || uploadBusy}
                loading={uploadBusy}
                data-testid="explorer-upload-btn"
                onClick={() => uploadInputRef.current?.click()}
              >
                <Upload size={14} aria-hidden="true" />
                上传文件
              </Button>
            ) : null}
            {canAddShareLink ? (
              <Button
                disabled={!ready || Boolean(error)}
                data-testid="explorer-share-btn"
                onClick={() => setShareOpen(true)}
              >
                <Share2 size={14} aria-hidden="true" />
                转存分享
              </Button>
            ) : null}
            {canOfflineDownload ? (
              <Button
                disabled={!ready || Boolean(error)}
                data-testid="explorer-offline-btn"
                onClick={() => setOfflineOpen(true)}
              >
                <CloudDownload size={14} aria-hidden="true" />
                离线下载到此目录
              </Button>
            ) : null}
            <Button
              disabled={!ready || Boolean(error) || readOnly}
              onClick={() => setMkdirOpen(true)}
            >
              <FolderPlus size={14} aria-hidden="true" />
              新建目录
            </Button>
          </>
        }
      />

      <div className="split-exp">
        <section className="panel" aria-label="快捷目录">
          <div className="panel-body explorer-nav">
            {rootsLoading ? (
              <div className="explorer-nav-group">
                {[0, 1, 2, 3].map((i) => (
                  <Skeleton key={i} size="md" width="full" />
                ))}
              </div>
            ) : (
              <>
                {groupedRoots.top.length > 0 ? (
                  <div className="explorer-nav-group">
                    {groupedRoots.top.map(renderRootNavItem)}
                  </div>
                ) : null}

                {groupedRoots.inbox.length > 0 ? (
                  <div className="explorer-nav-group" role="group" aria-label="收件箱">
                    <div className="explorer-nav-group-label">收件箱</div>
                    {groupedRoots.inbox.map(renderRootNavItem)}
                  </div>
                ) : null}

                {groupedRoots.library.length > 0 ? (
                  <div className="explorer-nav-group" role="group" aria-label="媒体库">
                    <div className="explorer-nav-group-label">媒体库</div>
                    {groupedRoots.library.map(renderRootNavItem)}
                  </div>
                ) : null}
              </>
            )}
            {!rootsLoading && roots && roots.items.some((r) => !r.configured) ? (
              <div className="explorer-nav-foot">
                <button
                  type="button"
                  className="btn btn-sm btn-ghost u-self-start"
                  onClick={goSettings}
                >
                  <SettingsIcon size={13} aria-hidden="true" />
                  补全目录设置
                </button>
              </div>
            ) : null}
          </div>
        </section>

        <section className="panel">
          <div className="panel-head u-wrap">
            <div className="panel-title u-min-w-0 u-wrap">
              <Button
                size="sm"
                variant="ghost"
                disabled={!canGoUp}
                onClick={goUp}
                aria-label="返回上级"
              >
                <ArrowUp size={14} aria-hidden="true" />
                上级
              </Button>
              <nav
                aria-label="路径"
                className="mono stitch-explorer-crumb u-flex u-wrap u-items-center u-gap-1 u-min-w-0"
              >
                {crumbs.length === 0 ? (
                  <span className="t-meta">未选择目录</span>
                ) : (
                  crumbs.map((c, i) => {
                    const last = i === crumbs.length - 1;
                    return (
                      <span
                        key={`${c.ref}-${i}`}
                        className="u-inline-flex u-items-center u-gap-1"
                      >
                        {i > 0 && !(isPathBackend && i === 1 && crumbs[0]!.label === '/') ? (
                          <span className="u-muted">/</span>
                        ) : null}
                        {last ? (
                          <strong>{c.label}</strong>
                        ) : (
                          <button
                            type="button"
                            className="u-accent"
                            onClick={() => goCrumb(i)}
                          >
                            {c.label}
                          </button>
                        )}
                      </span>
                    );
                  })
                )}
              </nav>
              {junkItems.length > 0 ? (
                <span className="badge b-danger">{junkItems.length} 个疑似垃圾</span>
              ) : null}
              {readOnly ? <span className="badge">只读</span> : null}
            </div>

            <div className="explorer-toolbar-controls">
              {canSearch ? (
                <form className="explorer-search-form" onSubmit={handleSearchSubmit}>
                  <SearchInput
                    size="sm"
                    className="explorer-search-input"
                    value={searchInput}
                    placeholder="搜索当前目录…"
                    aria-label="搜索当前目录"
                    data-testid="explorer-search-input"
                    onChange={setSearchInput}
                    onClear={() => {
                      setSearchInput('');
                      if (searchState) exitSearch();
                    }}
                  />
                  <Button
                    size="sm"
                    type="submit"
                    loading={searchBusy}
                    disabled={!ready || loading || !searchInput.trim()}
                    data-testid="explorer-search-btn"
                  >
                    搜索
                  </Button>
                </form>
              ) : null}

              {junkItems.length > 0 ? (
                <Button size="sm" onClick={selectJunk}>
                  选中垃圾
                </Button>
              ) : null}
              <Button
                size="sm"
                variant="ghost"
                disabled={!ready || loading || searchBusy}
                onClick={() => handleRefresh(false)}
                aria-label="刷新"
              >
                <RefreshCw size={14} aria-hidden="true" />
                刷新
              </Button>
              <Button
                size="sm"
                variant="ghost"
                disabled={!ready || loading || searchBusy}
                data-testid="explorer-force-refresh"
                onClick={() => handleRefresh(true)}
                aria-label="强制刷新"
              >
                <RotateCw size={14} aria-hidden="true" />
                强刷
              </Button>
              {canSyncFromCloud ? (
                <Button
                  size="sm"
                  variant="ghost"
                  loading={syncBusy}
                  disabled={!ready || loading}
                  data-testid="explorer-sync-btn"
                  onClick={() => void handleSyncCloud()}
                >
                  <RefreshCw size={14} aria-hidden="true" />
                  同步云端变化
                </Button>
              ) : null}
            </div>
          </div>

          {spaceKnown && space ? (
            <div className="explorer-space-bar" data-testid="explorer-space-bar">
              <span className="explorer-space-label">存储容量</span>
              <div className="explorer-space-track">
                <ProgressBar
                  value={spacePct}
                  tone={spaceTone}
                  ariaLabel={`存储容量已用 ${spacePct}%`}
                />
              </div>
              <div className="explorer-space-stats">
                <span className="mono">
                  {formatBytes(space.used_space)} / {formatBytes(space.total_space)}
                </span>
                <span className="t-meta">可用 {formatBytes(space.free_space)}</span>
                <span className="t-meta mono">{spacePct}%</span>
              </div>
            </div>
          ) : null}

          {uploadBusy ? (
            <div className="explorer-upload-banner" role="status" aria-live="polite">
              <div className="explorer-banner-copy">
                <Upload size={14} aria-hidden="true" />
                <span>正在上传：</span>
                <span className="mono">{uploadingName}</span>
              </div>
            </div>
          ) : null}

          {searchState ? (
            <div
              className="explorer-search-banner"
              role="status"
              data-testid="explorer-search-banner"
            >
              <div className="explorer-banner-copy">
                <Search size={14} aria-hidden="true" />
                <span>
                  正在显示搜索结果：<strong>「{searchState.query}」</strong>（共{' '}
                  {searchState.items.length} 项）
                </span>
              </div>
              <Button size="sm" variant="secondary" onClick={exitSearch}>
                退出搜索，返回原目录
              </Button>
            </div>
          ) : null}

          {selectedEntries.length >= 1 ? (
            <div
              className="explorer-batch-bar"
              role="region"
              aria-label="批量操作"
              data-testid="explorer-batch-bar"
            >
              <div className="explorer-batch-meta">
                <span>
                  已选 <strong>{selectedEntries.length}</strong> 项
                </span>
                <Button size="sm" variant="ghost" onClick={() => setSelected(new Set())}>
                  取消选择
                </Button>
              </div>
              <div className="explorer-batch-actions">
                <Button
                  size="sm"
                  variant="primary"
                  loading={prepareBusy}
                  onClick={() => void sendToPreview(selectedEntries)}
                >
                  送入待确认
                </Button>
                {canMove ? (
                  <Button
                    size="sm"
                    onClick={() => openTransferFlow('move', selectedEntries)}
                  >
                    <FolderInput size={13} aria-hidden="true" />
                    移动到…
                  </Button>
                ) : null}
                {canCopy ? (
                  <Button
                    size="sm"
                    onClick={() => openTransferFlow('copy', selectedEntries)}
                  >
                    <Copy size={13} aria-hidden="true" />
                    复制到…
                  </Button>
                ) : null}
                {!readOnly ? (
                  <button
                    type="button"
                    className="btn btn-sm btn-danger"
                    onClick={() =>
                      openDeleteConfirm(
                        selectedEntries.map((e) => e.id),
                        false,
                      )
                    }
                  >
                    <Trash2 size={13} aria-hidden="true" />
                    删除所选
                  </button>
                ) : null}
                {canDeletePermanently ? (
                  <Button
                    size="sm"
                    variant="danger"
                    data-testid="explorer-batch-perm-delete"
                    onClick={() =>
                      openDeleteConfirm(
                        selectedEntries.map((e) => e.id),
                        true,
                      )
                    }
                  >
                    <AlertTriangle size={13} aria-hidden="true" />
                    永久删除
                  </Button>
                ) : null}
              </div>
            </div>
          ) : null}

          {tableBody}

          {activeRoot && !error && items.length > 0 ? (
            <div className="toolbar is-bordered-top">
              <span className="t-meta">
                已选 {selectedEntries.length} / {items.length} 项
                {junkItems.length > 0 ? ` · 疑似垃圾 ${junkItems.length}` : ''}
              </span>
            </div>
          ) : null}
        </section>
      </div>

      {/* Portal 行内「更多 ▾」菜单 */}
      {rowMenu && menuEntry && typeof document !== 'undefined'
        ? createPortal(
            <div
              className="explorer-menu-popover"
              role="menu"
              aria-label={`${menuEntry.name} 操作菜单`}
              style={
                rowMenu.openUp
                  ? {
                      bottom: window.innerHeight - rowMenu.top,
                      right: rowMenu.right,
                    }
                  : {
                      top: rowMenu.top,
                      right: rowMenu.right,
                    }
              }
            >
              {!menuEntry.is_dir && canDownload ? (
                <>
                  <button
                    type="button"
                    role="menuitem"
                    className="explorer-menu-item"
                    onClick={() => handleDownload(menuEntry)}
                  >
                    <Download size={14} aria-hidden="true" />
                    下载文件
                  </button>
                  <button
                    type="button"
                    role="menuitem"
                    className="explorer-menu-item"
                    onClick={() => void handleCopyDownloadLink(menuEntry)}
                  >
                    <Link2 size={14} aria-hidden="true" />
                    复制下载链接
                  </button>
                </>
              ) : null}
              <button
                type="button"
                role="menuitem"
                className="explorer-menu-item"
                onClick={() => {
                  const target = menuEntry;
                  setRowMenu(null);
                  void loadDetail(target, false);
                }}
              >
                <Info size={14} aria-hidden="true" />
                属性详情
              </button>
              {isJunk(menuEntry) ? (
                <button
                  type="button"
                  role="menuitem"
                  className="explorer-menu-item"
                  onClick={() => void sendToPreview([menuEntry])}
                >
                  <FolderInput size={14} aria-hidden="true" />
                  送入待确认
                </button>
              ) : null}

              <div className="explorer-menu-divider" />

              {!menuEntryReadOnly ? (
                <button
                  type="button"
                  role="menuitem"
                  className="explorer-menu-item"
                  onClick={() => startRename(menuEntry)}
                >
                  <Pencil size={14} aria-hidden="true" />
                  重命名
                </button>
              ) : null}
              {canMove && !menuEntryReadOnly ? (
                <button
                  type="button"
                  role="menuitem"
                  className="explorer-menu-item"
                  onClick={() => openTransferFlow('move', [menuEntry])}
                >
                  <FolderInput size={14} aria-hidden="true" />
                  移动到…
                </button>
              ) : null}
              {canCopy && !readOnly ? (
                <button
                  type="button"
                  role="menuitem"
                  className="explorer-menu-item"
                  onClick={() => openTransferFlow('copy', [menuEntry])}
                >
                  <Copy size={14} aria-hidden="true" />
                  复制到…
                </button>
              ) : null}
              {!menuEntryReadOnly ? (
                <button
                  type="button"
                  role="menuitem"
                  className="explorer-menu-item is-danger"
                  onClick={() => openDeleteConfirm([menuEntry.id], false)}
                >
                  <Trash2 size={14} aria-hidden="true" />
                  删除
                </button>
              ) : null}
              {menuCanPermDelete ? (
                <button
                  type="button"
                  role="menuitem"
                  className="explorer-menu-item is-danger"
                  onClick={() => openDeleteConfirm([menuEntry.id], true)}
                >
                  <AlertTriangle size={14} aria-hidden="true" />
                  永久删除
                </button>
              ) : null}
            </div>,
            document.body,
          )
        : null}

      {/* 新建目录弹窗 */}
      {mkdirOpen ? (
        <Modal
          title="新建目录"
          onClose={() => {
            if (!mkdirBusy) setMkdirOpen(false);
          }}
          footer={
            <>
              <Button variant="ghost" disabled={mkdirBusy} onClick={() => setMkdirOpen(false)}>
                取消
              </Button>
              <Button variant="primary" loading={mkdirBusy} onClick={() => void submitMkdir()}>
                创建
              </Button>
            </>
          }
        >
          <Stack gap="2">
            <span className="t-meta">
              目标路径：<span className="mono">{resolvedCurrent || '/'}</span>
            </span>
            <input
              className="input"
              autoFocus
              value={mkdirName}
              placeholder="目录名称"
              aria-label="目录名称"
              onChange={(e) => setMkdirName(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') void submitMkdir();
              }}
            />
          </Stack>
        </Modal>
      ) : null}

      {/* 转存分享链接弹窗 */}
      {shareOpen ? (
        <Modal
          title="转存分享链接"
          onClose={() => {
            if (!shareBusy) setShareOpen(false);
          }}
          footer={
            <>
              <Button variant="ghost" disabled={shareBusy} onClick={() => setShareOpen(false)}>
                取消
              </Button>
              <Button
                variant="primary"
                loading={shareBusy}
                disabled={!shareUrl.trim()}
                data-testid="explorer-share-submit"
                onClick={() => void submitShareLink()}
              >
                确认转存
              </Button>
            </>
          }
        >
          <Stack gap="3" data-testid="explorer-share-modal">
            <span className="t-meta">
              保存到：<span className="mono">{resolvedCurrent || '/'}</span>
            </span>
            <label className="kk-field">
              <span className="kk-field-label">分享链接</span>
              <input
                className="input"
                autoFocus
                value={shareUrl}
                disabled={shareBusy}
                placeholder="输入网盘分享链接"
                onChange={(e) => setShareUrl(e.target.value)}
              />
            </label>
            <label className="kk-field">
              <span className="kk-field-label">提取码（可选）</span>
              <input
                className="input"
                value={sharePassword}
                disabled={shareBusy}
                placeholder="无提取码可留空"
                onChange={(e) => setSharePassword(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') void submitShareLink();
                }}
              />
            </label>
          </Stack>
        </Modal>
      ) : null}

      {/* 目录选择器：移动/复制第一阶段选目标目录 */}
      <DirPickerDialog
        open={pickerState !== null}
        title={pickerState?.mode === 'copy' ? '选择复制目标目录' : '选择移动目标目录'}
        initialRef={transferDraft?.destRef || resolvedCurrent}
        backend={backendName}
        onClose={() => setPickerState(null)}
        onSelect={(destRef) => {
          if (!pickerState) return;
          setTransferDraft({
            mode: pickerState.mode,
            entries: pickerState.entries,
            destRef,
            policy: transferDraft?.policy ?? 'rename',
            moveAcrossClouds: transferDraft?.moveAcrossClouds ?? false,
          });
          setPickerState(null);
        }}
      />

      {/* 移动 / 复制确认与冲突策略弹窗 */}
      {transferDraft ? (
        <Modal
          title={
            transferDraft.mode === 'move'
              ? `批量移动 (${transferDraft.entries.length} 项)`
              : `批量复制 (${transferDraft.entries.length} 项)`
          }
          onClose={() => {
            if (!transferBusy) setTransferDraft(null);
          }}
          footer={
            <>
              <Button
                variant="ghost"
                disabled={transferBusy}
                onClick={() => setTransferDraft(null)}
              >
                取消
              </Button>
              <Button
                variant="primary"
                loading={transferBusy}
                data-testid="explorer-transfer-confirm"
                onClick={() => void submitTransfer()}
              >
                {transferDraft.mode === 'move' ? '确认移动' : '确认复制'}
              </Button>
            </>
          }
        >
          <Stack gap="3" data-testid="explorer-transfer-modal">
            <div className="kk-field">
              <span className="kk-field-label">目标目录</span>
              <div className="explorer-target-row">
                <code className="mono explorer-target-path">{transferDraft.destRef}</code>
                <Button
                  size="sm"
                  disabled={transferBusy}
                  onClick={() =>
                    setPickerState({
                      mode: transferDraft.mode,
                      entries: transferDraft.entries,
                    })
                  }
                >
                  更改目录
                </Button>
              </div>
            </div>

            <div className="kk-field">
              <span className="kk-field-label">同名冲突处理</span>
              <div className="explorer-policy-group" role="radiogroup" aria-label="同名冲突处理">
                {CONFLICT_POLICY_OPTIONS.map((opt) => {
                  const active = transferDraft.policy === opt.value;
                  return (
                    <label
                      key={opt.value}
                      className={`explorer-policy-option${active ? ' is-selected' : ''}`}
                    >
                      <input
                        type="radio"
                        name="explorer-conflict-policy"
                        value={opt.value}
                        checked={active}
                        disabled={transferBusy}
                        onChange={() =>
                          setTransferDraft((prev) =>
                            prev ? { ...prev, policy: opt.value } : prev,
                          )
                        }
                      />
                      <span>{opt.label}</span>
                    </label>
                  );
                })}
              </div>
            </div>

            {transferDraft.mode === 'move' && isPathBackend ? (
              <label className="kk-check-label">
                <input
                  type="checkbox"
                  checked={transferDraft.moveAcrossClouds}
                  disabled={transferBusy}
                  onChange={(e) =>
                    setTransferDraft((prev) =>
                      prev ? { ...prev, moveAcrossClouds: e.target.checked } : prev,
                    )
                  }
                />
                允许跨云盘移动
              </label>
            ) : null}

            <div className="kk-field">
              <span className="kk-field-label">待处理条目</span>
              <Cluster gap="1">
                {transferDraft.entries.slice(0, 10).map((e) => (
                  <span key={e.id} className="badge mono">
                    {e.name}
                  </span>
                ))}
                {transferDraft.entries.length > 10 ? (
                  <span className="t-meta">等 {transferDraft.entries.length} 项</span>
                ) : null}
              </Cluster>
            </div>
          </Stack>
        </Modal>
      ) : null}

      {/* 属性详情弹窗 */}
      {detailTarget ? (
        <Modal
          title="属性详情"
          onClose={closeDetailModal}
          footer={
            <>
              <Button
                size="sm"
                variant="ghost"
                loading={detailLoading}
                onClick={() => void loadDetail(detailTarget, true)}
              >
                <RotateCw size={13} aria-hidden="true" />
                刷新统计
              </Button>
              <Button variant="primary" onClick={closeDetailModal}>
                关闭
              </Button>
            </>
          }
        >
          <Stack gap="3" data-testid="explorer-detail-modal">
            {detailLoading && !detailData ? (
              <Stack gap="2">
                <Skeleton size="row" width="full" />
                <Skeleton size="row" width="full" />
                <Skeleton size="row" width="80" />
              </Stack>
            ) : detailError ? (
              <Callout
                tone="danger"
                actions={
                  <Button size="sm" onClick={() => void loadDetail(detailTarget, true)}>
                    重试
                  </Button>
                }
              >
                {detailError}
              </Callout>
            ) : detailData ? (
              <>
                <div className="explorer-detail-head">
                  <strong className="t-item u-break-word">{detailData.name}</strong>
                  <Cluster gap="1">
                    <Badge>{detailData.is_dir ? '目录' : '文件'}</Badge>
                    {detailData.cloud_name ? (
                      <Badge variant="brand">{detailData.cloud_name}</Badge>
                    ) : null}
                    {detailData.read_only ? <Badge variant="warn">只读</Badge> : null}
                    {detailData.detail?.is_faved ? <Badge variant="ok">已收藏</Badge> : null}
                    {detailData.detail?.is_shared ? <Badge variant="info">已分享</Badge> : null}
                  </Cluster>
                </div>

                <dl className="explorer-detail-grid u-m-0">
                  <div className="kv explorer-detail-full">
                    <dt className="t-label">完整路径</dt>
                    <dd className="kv-v explorer-detail-kv-row">
                      <span className="mono">{detailData.full_path || detailData.id}</span>
                      <Button
                        size="xs"
                        variant="ghost"
                        onClick={() =>
                          void copyText(detailData.full_path || detailData.id).then((ok) => {
                            if (ok) toast.success('已复制路径');
                          })
                        }
                      >
                        <Copy size={12} aria-hidden="true" />
                        复制
                      </Button>
                    </dd>
                  </div>

                  {detailData.detail?.original_path &&
                  detailData.detail.original_path !== detailData.full_path ? (
                    <div className="kv explorer-detail-full">
                      <dt className="t-label">原始路径</dt>
                      <dd className="kv-v mono">{detailData.detail.original_path}</dd>
                    </div>
                  ) : null}

                  <div className="kv">
                    <dt className="t-label">大小</dt>
                    <dd className="kv-v mono tnum">
                      {detailData.is_dir && detailData.detail
                        ? formatBytes(detailData.detail.total_size)
                        : formatBytes(detailData.size)}
                    </dd>
                  </div>

                  <div className="kv">
                    <dt className="t-label">修改时间</dt>
                    <dd className="kv-v mono tnum">
                      {formatTimestamp(detailData.mod_time)}
                    </dd>
                  </div>

                  <div className="kv">
                    <dt className="t-label">创建时间</dt>
                    <dd className="kv-v mono tnum">
                      {formatTimestamp(detailData.create_time)}
                    </dd>
                  </div>

                  <div className="kv">
                    <dt className="t-label">访问时间</dt>
                    <dd className="kv-v mono tnum">
                      {formatTimestamp(detailData.access_time)}
                    </dd>
                  </div>

                  {detailData.detail ? (
                    <>
                      <div className="kv">
                        <dt className="t-label">包含文件数</dt>
                        <dd className="kv-v mono tnum">
                          {detailData.detail.total_file_count}
                        </dd>
                      </div>
                      <div className="kv">
                        <dt className="t-label">子目录数</dt>
                        <dd className="kv-v mono tnum">
                          {detailData.detail.total_folder_count}
                        </dd>
                      </div>
                    </>
                  ) : null}
                </dl>

                {hashEntries.length > 0 ? (
                  <div className="kk-field">
                    <span className="kk-field-label">文件校验哈希</span>
                    <div className="explorer-hash-list">
                      {hashEntries.map(([alg, val]) => (
                        <div key={alg} className="explorer-hash-row">
                          <div className="explorer-hash-meta">
                            <span className="explorer-hash-key">{alg}</span>
                            <span className="mono explorer-hash-val">{val}</span>
                          </div>
                          <Button
                            size="xs"
                            onClick={() =>
                              void copyText(val).then((ok) => {
                                if (ok) toast.success(`已复制 ${alg.toUpperCase()}`);
                              })
                            }
                          >
                            <Copy size={12} aria-hidden="true" />
                            复制
                          </Button>
                        </div>
                      ))}
                    </div>
                  </div>
                ) : null}
              </>
            ) : null}
          </Stack>
        </Modal>
      ) : null}

      {/* 复用离线下载弹窗，传入当前目录 */}
      <OfflineAddModal
        open={offlineOpen}
        defaultTargetDir={resolvedCurrent || currentRef || undefined}
        backend={backendName}
        onClose={() => setOfflineOpen(false)}
        onNavigate={onNavigate}
        onSubmitted={() => {
          onOfflineSubmitted?.();
        }}
      />

      {/* 普通删除（移入回收站）确认弹窗 */}
      <ConfirmDialog
        open={deleteConfirm !== null && !deleteConfirm.permanent}
        title="确认删除所选条目？"
        tone="warning"
        description={`将删除 ${deleteConfirm?.refs.length ?? 0} 项（移入云盘回收站）。收件箱与媒体库根目录受保护。`}
        detail={
          <Cluster gap="2">
            {deleteNames.map((n, i) => (
              <span key={`${n}-${i}`} className="badge b-warn mono">
                {n}
              </span>
            ))}
          </Cluster>
        }
        confirmLabel="确认删除"
        busyLabel="删除中…"
        busy={deleteBusy}
        onCancel={() => {
          if (!deleteBusy) setDeleteConfirm(null);
        }}
        onConfirm={() => void confirmDelete()}
      />

      {/* 独立高危红色确认弹窗：永久删除 */}
      <ConfirmDialog
        open={deleteConfirm !== null && deleteConfirm.permanent}
        title="确认永久删除所选条目？"
        tone="danger"
        description={`即将彻底清除 ${deleteConfirm?.refs.length ?? 0} 项。永久删除后无法从回收站恢复！`}
        detail={
          <Stack gap="2" data-testid="explorer-perm-delete-dialog">
            <Callout tone="danger">
              高危操作：永久删除后无法从回收站恢复，请核对以下条目。
            </Callout>
            <Cluster gap="2">
              {deleteNames.map((n, i) => (
                <span key={`${n}-${i}`} className="badge b-danger mono">
                  {n}
                </span>
              ))}
            </Cluster>
          </Stack>
        }
        confirmLabel="确认永久删除"
        busyLabel="永久删除中…"
        busy={deleteBusy}
        onCancel={() => {
          if (!deleteBusy) setDeleteConfirm(null);
        }}
        onConfirm={() => void confirmDelete()}
      />
    </div>
  );
}
