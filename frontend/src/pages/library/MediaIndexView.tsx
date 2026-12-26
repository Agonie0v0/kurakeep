import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import {
  ArrowLeft,
  Check,
  ChevronRight,
  Clapperboard,
  Cpu,
  Eraser,
  Folder,
  FolderOpen,
  GalleryVerticalEnd,
  Image,
  Layers,
  List,
  MoreVertical,
  RefreshCw,
  ShieldAlert,
  SlidersHorizontal,
  Sparkles,
  Star,
  Trash2,
  X,
} from 'lucide-react';
import { ArtCoverSources, MediaTile } from '../../components/HistoryDetailDrawer';
import { InlineTaskProgress, useBgTask } from '../../components/InlineTaskProgress';
import { OpticVeil } from '../../components/OpticVeil';
import { useToast } from '../../components/Toast';
import {
  Badge,
  Button,
  Callout,
  Chip,
  ConfirmDialog,
  EmptyState,
  InlineRow,
  Modal,
  SearchInput,
  Skeleton,
  Stack,
  TableWrap,
  artIndexFor,
} from '../../components/ui';
import {
  ApiError,
  api,
  buildCnCoverUrl,
  buildEmbyImageUrl,
  buildMediaArtworkUrl,
} from '../../lib/api';
import { useCategories } from '../../lib/categories';
import { formatBytes } from '../../lib/format';
import type {
  CategoryConfig,
  MediaFolderBreadcrumb,
  MediaFolderNode,
  MediaFolderPreviewItem,
  MediaItem,
  MediaRoot,
} from '../../types/api';
import { LibraryPager } from './LibraryPager';
import { MediaDetailDrawer, mediaItemCoverSources } from './MediaDetailDrawer';
import { useLibraryRequest } from './useLibraryRequest';

type MediaViewMode = 'posters' | 'backdrops' | 'folders' | 'list';

const VIEW_MODES: ReadonlyArray<{ value: MediaViewMode; label: string; icon: typeof List }> = [
  { value: 'posters', label: '海报墙', icon: GalleryVerticalEnd },
  { value: 'backdrops', label: '横版封面墙', icon: Image },
  { value: 'folders', label: '文件夹', icon: Folder },
  { value: 'list', label: '列表模式', icon: List },
];

const MISSING_KIND_OPTIONS = [
  ['', '全部资产状态'],
  ['any', '缺任意核心资产'],
  ['nfo', '缺 NFO'],
  ['poster', '缺 Poster'],
  ['thumb', '缺 Thumb'],
  ['fanart', '缺 Fanart'],
  ['extrafanart', '缺 ExtraFanart'],
  ['trailer', '缺 Trailer'],
  ['subtitle', '缺字幕'],
] as const;

const MISSING_KIND_LABEL: Record<string, string> = Object.fromEntries(
  MISSING_KIND_OPTIONS.filter(([k]) => Boolean(k)),
);

const QUALITY_OPTIONS = [
  ['', '全部画质 / LTX'],
  ['8K', '8K'],
  ['4K', '4K'],
  ['2K', '2K'],
  ['1080p', '1080p'],
  ['720p', '720p'],
  ['SD', 'SD'],
  ['unknown', '未知画质'],
] as const;

const SUBTITLE_OPTIONS = [
  ['', '全部字幕状态'],
  ['true', '含中文字幕'],
  ['false', '无中文字幕'],
] as const;

function MediaSearchBox({
  query,
  onSearch,
}: {
  query: string;
  onSearch: (next: string) => void;
}) {
  const [input, setInput] = useState(query);
  const [composing, setComposing] = useState(false);

  useEffect(() => setInput(query), [query]);
  useEffect(() => {
    if (composing || input.trim() === query) return;
    const t = window.setTimeout(() => onSearch(input.trim()), 250);
    return () => window.clearTimeout(t);
  }, [input, query, composing, onSearch]);

  return (
    <SearchInput
      placeholder="搜索番号、译名、原名、路径"
      aria-label="搜索媒体库"
      data-testid="media-search"
      value={input}
      onChange={setInput}
      onCompositionStart={() => setComposing(true)}
      onCompositionEnd={() => setComposing(false)}
      onClear={() => {
        setInput('');
        onSearch('');
      }}
      onKeyDown={(e) => {
        if (e.key === 'Enter' && !e.nativeEvent.isComposing) onSearch(input.trim());
      }}
    />
  );
}

function buildFolderPreviewSources(item: MediaFolderPreviewItem): string[] {
  const out: string[] = [];
  if (item.id > 0) {
    out.push(buildMediaArtworkUrl(item.id, 'poster'));
  }
  if (item.history_id && item.history_id > 0) {
    out.push(buildCnCoverUrl(item.history_id));
  }
  if (item.emby_item_id) {
    const embyUrl = buildEmbyImageUrl(item.emby_item_id, 'Primary', 240);
    if (embyUrl) out.push(embyUrl);
  }
  return Array.from(new Set(out.filter(Boolean)));
}

function FolderPreviewTile({
  item,
  slotIndex,
}: {
  item: MediaFolderPreviewItem;
  slotIndex: number;
}) {
  const sources = useMemo(() => buildFolderPreviewSources(item), [item]);
  const sourceKey = sources.join('|');
  const prevKeyRef = useRef(sourceKey);
  const imgRef = useRef<HTMLImageElement | null>(null);
  const [idx, setIdx] = useState(0);
  const [loaded, setLoaded] = useState(false);

  useLayoutEffect(() => {
    if (prevKeyRef.current !== sourceKey) {
      prevKeyRef.current = sourceKey;
      setIdx(0);
      setLoaded(false);
    }
  }, [sourceKey]);

  const src = sources[idx];

  useLayoutEffect(() => {
    const img = imgRef.current;
    if (!src || !img) {
      setLoaded(false);
      return;
    }
    if (img.complete && img.naturalWidth > 0) {
      setLoaded(true);
    }
  }, [src]);

  if (!src) return null;

  return (
    <div
      className={`media-folder-collage-tile tile-${slotIndex + 1}${loaded ? ' is-loaded' : ''}`}
    >
      <OpticVeil mini className="prism-cover-veil">
        <img
          ref={imgRef}
          key={src}
          src={src}
          alt=""
          loading="lazy"
          decoding="async"
          referrerPolicy="no-referrer"
          className={loaded ? 'is-loaded' : undefined}
          onLoad={() => setLoaded(true)}
          onError={() => {
            setLoaded(false);
            setIdx((n) => n + 1);
          }}
        />
      </OpticVeil>
    </div>
  );
}

function normalizeMediaFolderPath(raw?: string): string {
  const cleaned = (raw || '').trim().replace(/\\/g, '/').replace(/\/{2,}/g, '/');
  if (!cleaned) return '';
  if (cleaned === '/') return '/';
  return cleaned.replace(/\/+$/, '').toLowerCase();
}

function isSameOrAncestorFolderPath(ancestorRaw?: string, targetRaw?: string): boolean {
  const ancestor = normalizeMediaFolderPath(ancestorRaw);
  const target = normalizeMediaFolderPath(targetRaw);
  if (!ancestor || !target) return false;
  if (ancestor === target) return true;
  if (ancestor === '/') return target.startsWith('/');
  return target.startsWith(`${ancestor}/`);
}

function isProtectedMediaFolder(
  nodePath: string,
  roots: readonly MediaRoot[],
  categories: readonly CategoryConfig[],
  options?: {
    isTopLevelRootCandidate?: boolean;
    nodeName?: string;
  },
): boolean {
  const normPath = normalizeMediaFolderPath(nodePath);
  if (!normPath || normPath === '/') return true;

  for (const root of roots) {
    const normRoot = normalizeMediaFolderPath(root.root_path);
    if (normRoot && isSameOrAncestorFolderPath(normPath, normRoot)) {
      return true;
    }
  }

  for (const cat of categories) {
    const normLib = normalizeMediaFolderPath(cat.library_dir);
    if (normLib && isSameOrAncestorFolderPath(normPath, normLib)) {
      return true;
    }
    const normInbox = normalizeMediaFolderPath(cat.inbox_dir);
    if (normInbox && isSameOrAncestorFolderPath(normPath, normInbox)) {
      return true;
    }
  }

  if (options?.isTopLevelRootCandidate) {
    const candidateName = (
      options.nodeName ||
      nodePath.replace(/[\\/]+$/, '').split(/[\\/]/).pop() ||
      ''
    )
      .trim()
      .toLowerCase();
    if (candidateName) {
      for (const cat of categories) {
        if (
          cat.id.trim().toLowerCase() === candidateName ||
          cat.name.trim().toLowerCase() === candidateName
        ) {
          return true;
        }
      }
    }
  }

  return false;
}

type FolderPurgeMode = 'purge' | 'index_only';

interface FolderActionTarget {
  path: string;
  name: string;
  count: number;
  category_id?: string;
  isProtected: boolean;
  source: 'card' | 'breadcrumb';
}

interface FolderActionMenuState {
  target: FolderActionTarget;
  anchorRect: DOMRect;
  triggerEl: HTMLElement | null;
}

function MediaFolderCard({
  node,
  menuOpen = false,
  onOpen,
  onOpenMenu,
}: {
  node: MediaFolderNode;
  menuOpen?: boolean;
  onOpen: (node: MediaFolderNode) => void;
  onOpenMenu: (node: MediaFolderNode, triggerEl: HTMLElement) => void;
}) {
  const toneIdx = artIndexFor(node.path || node.name);
  const previewItems = useMemo(
    () => (Array.isArray(node.preview_items) ? node.preview_items.slice(0, 4) : []),
    [node.preview_items],
  );
  const childLabel =
    node.child_folder_count > 0
      ? `${node.child_folder_count} 个子目录`
      : node.has_children
        ? '含子目录'
        : '';
  const ariaLabel = `打开文件夹 ${node.name}（${node.count} 部${childLabel ? `，${childLabel}` : ''}）`;

  return (
    <div
      className={`media-folder-card-host${menuOpen ? ' is-menu-open' : ''}`}
      data-folder-path={node.path}
    >
      <button
        type="button"
        className="media-folder-card poster-card"
        data-testid="media-folder-card"
        data-folder-path={node.path}
        aria-label={ariaLabel}
        onClick={() => onOpen(node)}
      >
        <div className={`media-folder-frame media-folder-tone-${toneIdx}`}>
          <div className="media-folder-glyph" aria-hidden="true">
            <Folder size={48} strokeWidth={1.35} />
          </div>

          {previewItems.length > 0 ? (
            <div className="media-folder-collage" aria-hidden="true">
              {previewItems.map((preview, idx) => (
                <FolderPreviewTile
                  key={`${preview.id}-${idx}`}
                  item={preview}
                  slotIndex={idx}
                />
              ))}
            </div>
          ) : null}

          <div className="media-folder-scrim" aria-hidden="true" />

          <div className="media-folder-copy">
            <span className="media-folder-icon-badge" aria-hidden="true">
              <Folder size={14} strokeWidth={2} />
            </span>
            <div className="media-folder-heading">{node.name}</div>
            <div className="media-folder-badges">
              <span className="media-folder-pill tnum">{node.count} 部</span>
              {childLabel ? (
                <span className="media-folder-pill is-sub tnum">{childLabel}</span>
              ) : null}
            </div>
          </div>
        </div>

        <div className="media-folder-footer">
          <span className="media-folder-name" title={node.path}>
            {node.name}
          </span>
          <span className="media-folder-sub tnum">{node.count} 部</span>
        </div>
      </button>

      <button
        type="button"
        className="media-folder-menu-trigger"
        aria-label={`更多操作：${node.name}`}
        aria-haspopup="menu"
        aria-expanded={menuOpen}
        data-testid="media-folder-menu-trigger"
        data-folder-path={node.path}
        onClick={(e) => {
          e.stopPropagation();
          onOpenMenu(node, e.currentTarget);
        }}
      >
        <MoreVertical size={15} aria-hidden="true" />
      </button>
    </div>
  );
}

/** 渲染至 document.body 的媒体库文件夹快捷管理玻璃菜单，自动定位防溢出。 */
function MediaFolderActionMenuPortal({
  menu,
  busy,
  rescrapeRunning,
  probeRunning,
  onClose,
  onOpenFolder,
  onExpandAll,
  onRescrape,
  onProbe,
  onBackfill,
  onOpenCleanIndex,
  onOpenPurge,
}: {
  menu: FolderActionMenuState;
  busy: boolean;
  rescrapeRunning: boolean;
  probeRunning: boolean;
  onClose: () => void;
  onOpenFolder: (target: FolderActionTarget) => void;
  onExpandAll: (target: FolderActionTarget) => void;
  onRescrape: (target: FolderActionTarget) => void;
  onProbe: (target: FolderActionTarget) => void;
  onBackfill: (target: FolderActionTarget) => void;
  onOpenCleanIndex: (target: FolderActionTarget) => void;
  onOpenPurge: (target: FolderActionTarget) => void;
}) {
  const menuRef = useRef<HTMLDivElement | null>(null);
  const [coords, setCoords] = useState<{ top: number; left: number; ready: boolean }>({
    top: menu.anchorRect.bottom + 6,
    left: menu.anchorRect.right - 220,
    ready: false,
  });

  useLayoutEffect(() => {
    const el = menuRef.current;
    if (!el) return;
    const rect = el.getBoundingClientRect();
    const margin = 8;
    const vw = window.innerWidth;
    const vh = window.innerHeight;

    let left = menu.anchorRect.right - rect.width;
    if (left + rect.width > vw - margin) {
      left = vw - rect.width - margin;
    }
    if (left < margin) left = margin;

    let top = menu.anchorRect.bottom + 6;
    if (top + rect.height > vh - margin) {
      const above = menu.anchorRect.top - 6 - rect.height;
      top = above >= margin ? above : Math.max(margin, vh - rect.height - margin);
    }
    setCoords({ top, left, ready: true });
  }, [menu]);

  useEffect(() => {
    const handlePointerDown = (e: PointerEvent) => {
      const target = e.target as Node | null;
      if (!target) return;
      if (menuRef.current?.contains(target)) return;
      if (menu.triggerEl?.contains(target)) return;
      onClose();
    };
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        onClose();
        if (menu.triggerEl && menu.triggerEl.isConnected) {
          menu.triggerEl.focus();
        }
      }
    };
    const handleViewportChange = () => {
      onClose();
    };

    document.addEventListener('pointerdown', handlePointerDown);
    window.addEventListener('keydown', handleKeyDown);
    window.addEventListener('resize', handleViewportChange);
    window.addEventListener('scroll', handleViewportChange, true);
    return () => {
      document.removeEventListener('pointerdown', handlePointerDown);
      window.removeEventListener('keydown', handleKeyDown);
      window.removeEventListener('resize', handleViewportChange);
      window.removeEventListener('scroll', handleViewportChange, true);
    };
  }, [menu.triggerEl, onClose]);

  if (typeof document === 'undefined' || !document.body) return null;

  const { target } = menu;

  return createPortal(
    <div
      ref={menuRef}
      role="menu"
      aria-label={`${target.name} 文件夹快捷操作`}
      data-testid="media-folder-action-menu"
      className="emby-action-menu media-folder-menu"
      style={{
        top: `${coords.top}px`,
        left: `${coords.left}px`,
        visibility: coords.ready ? 'visible' : 'hidden',
      }}
      onClick={(e) => e.stopPropagation()}
    >
      <div className="emby-action-menu-header media-folder-menu-header">
        <span className="emby-action-menu-kind">文件夹</span>
        <span className="emby-action-menu-title" title={target.path}>
          {target.name}
        </span>
        <span className="media-folder-menu-count tnum">{target.count} 部</span>
      </div>

      {target.source === 'card' ? (
        <button
          type="button"
          role="menuitem"
          className="emby-action-menu-item"
          data-testid="media-folder-menu-open"
          onClick={() => {
            onClose();
            onOpenFolder(target);
          }}
        >
          <FolderOpen size={15} aria-hidden="true" />
          <span>打开文件夹</span>
        </button>
      ) : null}

      <button
        type="button"
        role="menuitem"
        className="emby-action-menu-item"
        data-testid="media-folder-menu-expand"
        onClick={() => {
          onClose();
          onExpandAll(target);
        }}
      >
        <Layers size={15} aria-hidden="true" />
        <span>展开全部影片（含子目录）</span>
      </button>

      <div className="emby-action-menu-sep" role="separator" />

      <button
        type="button"
        role="menuitem"
        className="emby-action-menu-item"
        disabled={busy || rescrapeRunning}
        data-testid="media-folder-menu-rescrape"
        onClick={() => {
          onClose();
          onRescrape(target);
        }}
      >
        <RefreshCw size={15} aria-hidden="true" />
        <span>整目录原地重刮</span>
      </button>

      <button
        type="button"
        role="menuitem"
        className="emby-action-menu-item"
        disabled={busy || probeRunning}
        data-testid="media-folder-menu-probe"
        onClick={() => {
          onClose();
          onProbe(target);
        }}
      >
        <Cpu size={15} aria-hidden="true" />
        <span>整目录探测画质</span>
      </button>

      <button
        type="button"
        role="menuitem"
        className="emby-action-menu-item"
        disabled={busy}
        data-testid="media-folder-menu-backfill"
        onClick={() => {
          onClose();
          onBackfill(target);
        }}
      >
        <Sparkles size={15} aria-hidden="true" />
        <span>整目录一键补齐</span>
      </button>

      <div className="emby-action-menu-sep" role="separator" />

      {target.isProtected ? (
        <div
          className="media-folder-menu-protected"
          role="note"
          data-testid="media-folder-menu-protected-note"
        >
          <ShieldAlert size={14} aria-hidden="true" />
          <span>分类根目录不支持整目录删除，请进入下级文件夹操作</span>
        </div>
      ) : (
        <>
          <button
            type="button"
            role="menuitem"
            className="emby-action-menu-item"
            disabled={busy}
            data-testid="media-folder-menu-clean-index"
            onClick={() => {
              onClose();
              onOpenCleanIndex(target);
            }}
          >
            <Eraser size={15} aria-hidden="true" />
            <span>仅清理媒体库索引</span>
          </button>

          <button
            type="button"
            role="menuitem"
            className="emby-action-menu-item is-danger"
            disabled={busy}
            data-testid="media-folder-menu-purge"
            onClick={() => {
              onClose();
              onOpenPurge(target);
            }}
          >
            <Trash2 size={15} aria-hidden="true" />
            <span>彻底删除此文件夹</span>
          </button>
        </>
      )}
    </div>,
    document.body,
  );
}

export interface MediaIndexViewProps {
  initialActor?: string;
  initialQuery?: string;
  initialMissingKind?: string;
  initialRootId?: number;
  initialCategoryId?: string;
  legacyHistoryCount?: number;
  refreshNonce?: number;
  onGoRoots?: () => void;
  onGoBackfill?: () => void;
  onGoHistory?: () => void;
  onCountTextChange?: (text: string) => void;
  onEmptyStateChange?: (isEmptyNoFilter: boolean) => void;
}

export function MediaIndexView({
  initialActor = '',
  initialQuery = '',
  initialMissingKind = '',
  initialRootId,
  initialCategoryId,
  legacyHistoryCount = 0,
  refreshNonce = 0,
  onGoRoots,
  onGoBackfill,
  onGoHistory,
  onCountTextChange,
  onEmptyStateChange,
}: MediaIndexViewProps) {
  const toast = useToast();
  const { categories, getMeta } = useCategories();

  const [view, setView] = useState<MediaViewMode>('posters');
  const [showFilters, setShowFilters] = useState(false);
  const [roots, setRoots] = useState<MediaRoot[]>([]);

  // 筛选条件
  const [rootId, setRootId] = useState<number>(initialRootId && initialRootId > 0 ? initialRootId : 0);
  const [categoryId, setCategoryId] = useState<string>(initialCategoryId ?? '');
  const [folder, setFolder] = useState<string>('');
  const [folderRecursive, setFolderRecursive] = useState<boolean>(true);
  const [missingKind, setMissingKind] = useState<string>(initialMissingKind);
  const [quality, setQuality] = useState<string>('');
  const [subtitleFlag, setSubtitleFlag] = useState<'' | 'true' | 'false'>('');
  const [actor, setActor] = useState<string>(initialActor);
  const [tagInput, setTagInput] = useState<string>('');
  const [appliedTag, setAppliedTag] = useState<string>('');
  const [minRating, setMinRating] = useState<number>(0);
  const [appliedQuery, setAppliedQuery] = useState<string>(initialQuery.trim());
  const [page, setPage] = useState<number>(1);

  // 当前可见列表多选与批量操作（切筛选/分页时自动清理隐藏项）
  const [selectedIds, setSelectedIds] = useState<Set<number>>(() => new Set());
  const [batchBusy, setBatchBusy] = useState<'rescrape' | 'probe' | 'backfill' | 'purge' | null>(null);
  const [batchPurgeOpen, setBatchPurgeOpen] = useState(false);
  const [batchPurgeLocalStrm, setBatchPurgeLocalStrm] = useState(true);
  const [batchPurgeNotifyEmby, setBatchPurgeNotifyEmby] = useState(true);

  // 文件夹快捷操作菜单与整文件夹清理/彻底删除弹窗
  const [folderMenu, setFolderMenu] = useState<FolderActionMenuState | null>(null);
  const [folderActionBusy, setFolderActionBusy] = useState<'rescrape' | 'probe' | 'backfill' | null>(null);
  const [folderPurgeTarget, setFolderPurgeTarget] = useState<FolderActionTarget | null>(null);
  const [folderPurgeMode, setFolderPurgeMode] = useState<FolderPurgeMode>('purge');
  const [folderPurgeDeleteSource, setFolderPurgeDeleteSource] = useState(true);
  const [folderPurgeLocalStrm, setFolderPurgeLocalStrm] = useState(true);
  const [folderPurgeNotifyEmby, setFolderPurgeNotifyEmby] = useState(true);
  const [folderPurgeBusy, setFolderPurgeBusy] = useState(false);

  // 详情抽屉与封面刷新
  const [activeItemId, setActiveItemId] = useState<number | null>(null);
  const [coverBusts, setCoverBusts] = useState<Record<number, number>>({});

  useEffect(() => {
    if (initialActor !== undefined) {
      setActor(initialActor);
      setPage(1);
    }
  }, [initialActor]);

  useEffect(() => {
    if (initialQuery !== undefined) {
      setAppliedQuery(initialQuery.trim());
      setPage(1);
    }
  }, [initialQuery]);

  useEffect(() => {
    if (initialMissingKind !== undefined && initialMissingKind !== '') {
      setMissingKind(initialMissingKind);
      setShowFilters(true);
      setPage(1);
    }
  }, [initialMissingKind]);

  useEffect(() => {
    if (initialRootId !== undefined) {
      setRootId(initialRootId > 0 ? initialRootId : 0);
      setFolder('');
      setFolderRecursive(true);
      setPage(1);
    }
  }, [initialRootId]);

  useEffect(() => {
    if (initialCategoryId !== undefined) {
      setCategoryId(initialCategoryId);
      setFolder('');
      setFolderRecursive(true);
      setPage(1);
    }
  }, [initialCategoryId]);

  useEffect(() => {
    let cancelled = false;
    void api
      .listMediaRoots()
      .then((res) => {
        if (!cancelled) setRoots(res.items ?? []);
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [refreshNonce]);

  const shouldLoadTree = view === 'folders' || folder !== '';
  const loadFolderTree = useCallback(
    (signal: AbortSignal) =>
      api.listMediaFolderTree(
        {
          parent: folder || undefined,
          category_id: categoryId || undefined,
          root_id: rootId > 0 ? rootId : undefined,
        },
        signal,
      ),
    [folder, categoryId, rootId, refreshNonce],
  );
  const treeReq = useLibraryRequest(loadFolderTree, shouldLoadTree);
  const folderNodes = treeReq.data?.items ?? [];
  const folderBreadcrumbs = treeReq.data?.breadcrumbs ?? [];
  const directItemCount = treeReq.data?.direct_item_count ?? 0;
  const { reload: reloadTree } = treeReq;

  const shouldLoadItems =
    view !== 'folders' ||
    (folder !== ''
      ? !(treeReq.data && treeReq.data.items.length > 0 && treeReq.data.direct_item_count === 0)
      : Boolean(treeReq.data && treeReq.data.direct_item_count > 0));

  const effectiveFolderRecursive = view === 'folders' ? false : folderRecursive;

  const loadItems = useCallback(
    (signal: AbortSignal) =>
      api.listMediaItems(
        {
          page,
          page_size: 24,
          root_id: rootId > 0 ? rootId : undefined,
          category_id: categoryId || undefined,
          folder: folder || undefined,
          folder_recursive: folder && effectiveFolderRecursive ? true : undefined,
          q: appliedQuery || undefined,
          actor: actor || undefined,
          tag: appliedTag || undefined,
          quality: quality || undefined,
          missing_asset_kind: missingKind || undefined,
          has_subtitle:
            subtitleFlag === '' ? undefined : subtitleFlag === 'true',
          min_rating: minRating > 0 ? minRating : undefined,
        },
        signal,
      ),
    [
      page,
      rootId,
      categoryId,
      folder,
      effectiveFolderRecursive,
      appliedQuery,
      actor,
      appliedTag,
      quality,
      missingKind,
      subtitleFlag,
      minRating,
      refreshNonce,
    ],
  );

  const req = useLibraryRequest(loadItems, shouldLoadItems);
  const items = shouldLoadItems ? (req.data?.items ?? []) : [];
  const total = shouldLoadItems ? (req.data?.total ?? 0) : 0;
  const { reload, update } = req;

  const handleReload = useCallback(() => {
    if (shouldLoadItems) reload();
    if (shouldLoadTree) reloadTree();
  }, [shouldLoadItems, shouldLoadTree, reload, reloadTree]);

  const foldersCountSum = useMemo(
    () => folderNodes.reduce((sum, node) => sum + (node.count || 0), 0),
    [folderNodes],
  );

  const currentFolderTotalCount = useMemo(
    () => foldersCountSum + (shouldLoadItems ? total : directItemCount),
    [foldersCountSum, shouldLoadItems, total, directItemCount],
  );

  useEffect(() => {
    if (!shouldLoadItems || !req.data || page <= 1) return;
    const last = Math.max(1, Math.ceil(total / 24));
    if (page > last) setPage(last);
  }, [shouldLoadItems, req.data, page, total]);

  useEffect(() => {
    if (!onCountTextChange) return;
    if (view === 'folders') {
      if (treeReq.loading || (shouldLoadItems && req.loading)) {
        onCountTextChange('读取中…');
      } else if ((treeReq.error && folderNodes.length === 0) || (shouldLoadItems && req.error)) {
        onCountTextChange('读取失败');
      } else {
        onCountTextChange(`${currentFolderTotalCount} 部`);
      }
      return;
    }
    if (req.loading) onCountTextChange('读取中…');
    else if (req.error) onCountTextChange('读取失败');
    else onCountTextChange(`${total} 部`);
  }, [
    view,
    treeReq.loading,
    treeReq.error,
    folderNodes.length,
    shouldLoadItems,
    req.loading,
    req.error,
    total,
    currentFolderTotalCount,
    onCountTextChange,
  ]);

  const categoryIds = useMemo(() => {
    const set = new Set(categories.filter((c) => c.enabled).map((c) => c.id));
    if (categoryId) set.add(categoryId);
    for (const it of items) {
      if (it.category_id) set.add(it.category_id.toLowerCase());
    }
    for (const node of folderNodes) {
      if (node.category_id) set.add(node.category_id.toLowerCase());
    }
    return Array.from(set);
  }, [categories, categoryId, items, folderNodes]);

  const hasNonFolderFilters = Boolean(
    rootId > 0 ||
      categoryId ||
      missingKind ||
      quality ||
      subtitleFlag ||
      actor ||
      appliedTag ||
      minRating > 0 ||
      appliedQuery,
  );

  const hasFilters = Boolean(hasNonFolderFilters || folder);

  const isEmptyNoFilter =
    view === 'folders'
      ? !treeReq.loading &&
        !treeReq.error &&
        !(shouldLoadItems && req.loading) &&
        !(shouldLoadItems && req.error) &&
        folderNodes.length === 0 &&
        total === 0 &&
        !hasFilters
      : !req.loading && !req.error && total === 0 && !hasFilters;
  useEffect(() => {
    onEmptyStateChange?.(isEmptyNoFilter);
  }, [isEmptyNoFilter, onEmptyStateChange]);

  const resetFilters = () => {
    setRootId(0);
    setCategoryId('');
    setFolder('');
    setFolderRecursive(true);
    setMissingKind('');
    setQuality('');
    setSubtitleFlag('');
    setActor('');
    setTagInput('');
    setAppliedTag('');
    setMinRating(0);
    setAppliedQuery('');
    setPage(1);
  };

  const displayBreadcrumbs = useMemo<MediaFolderBreadcrumb[]>(() => {
    if (!folder) return [];
    if (folderBreadcrumbs.length > 0) return folderBreadcrumbs;
    const fallbackName = folder.replace(/[\\/]+$/, '').split(/[\\/]/).pop() || folder;
    return [{ path: folder, name: fallbackName }];
  }, [folder, folderBreadcrumbs]);

  const rootCrumbLabel = useMemo(() => {
    if (!categoryId) return '全部文件夹';
    const catName = getMeta(categoryId).name;
    if (displayBreadcrumbs.length > 0 && displayBreadcrumbs[0]?.name === catName) {
      return '全部文件夹';
    }
    return catName;
  }, [categoryId, getMeta, displayBreadcrumbs]);

  const handleNavigateUp = useCallback(() => {
    if (displayBreadcrumbs.length >= 2) {
      setFolder(displayBreadcrumbs[displayBreadcrumbs.length - 2]!.path);
    } else {
      setFolder('');
      setFolderRecursive(true);
    }
    setPage(1);
  }, [displayBreadcrumbs]);

  const handleOpenFolderCard = useCallback((node: MediaFolderNode) => {
    setFolderMenu(null);
    setFolder(node.path);
    setPage(1);
  }, []);

  const currentFolderName = useMemo(() => {
    if (!folder) return '';
    return (
      displayBreadcrumbs[displayBreadcrumbs.length - 1]?.name ||
      folder.replace(/[\\/]+$/, '').split(/[\\/]/).pop() ||
      folder
    );
  }, [folder, displayBreadcrumbs]);

  const currentFolderProtected = useMemo(() => {
    if (!folder) return true;
    return isProtectedMediaFolder(folder, roots, categories, {
      isTopLevelRootCandidate: !categoryId && rootId === 0 && displayBreadcrumbs.length <= 1,
      nodeName: currentFolderName,
    });
  }, [folder, roots, categories, categoryId, rootId, displayBreadcrumbs.length, currentFolderName]);

  const currentFolderActionTarget = useMemo<FolderActionTarget | null>(() => {
    if (!folder) return null;
    const treeCount = treeReq.data ? foldersCountSum + directItemCount : currentFolderTotalCount;
    return {
      path: folder,
      name: currentFolderName,
      count: treeCount,
      category_id: categoryId || undefined,
      isProtected: currentFolderProtected,
      source: 'breadcrumb',
    };
  }, [
    folder,
    treeReq.data,
    foldersCountSum,
    directItemCount,
    currentFolderTotalCount,
    currentFolderName,
    categoryId,
    currentFolderProtected,
  ]);

  useEffect(() => {
    setFolderMenu(null);
  }, [folder, view, categoryId, rootId]);

  const closeFolderMenu = useCallback(() => {
    setFolderMenu(null);
  }, []);

  const openFolderCardMenu = useCallback(
    (node: MediaFolderNode, triggerEl: HTMLElement) => {
      const target: FolderActionTarget = {
        path: node.path,
        name: node.name,
        count: node.count,
        category_id: node.category_id,
        isProtected: isProtectedMediaFolder(node.path, roots, categories, {
          isTopLevelRootCandidate: folder === '' && !categoryId && rootId === 0,
          nodeName: node.name,
        }),
        source: 'card',
      };
      setFolderMenu((prev) => {
        if (
          prev &&
          prev.target.source === 'card' &&
          prev.target.path === target.path &&
          prev.triggerEl === triggerEl
        ) {
          return null;
        }
        return {
          target,
          anchorRect: triggerEl.getBoundingClientRect(),
          triggerEl,
        };
      });
    },
    [roots, categories, folder, categoryId, rootId],
  );

  const openBreadcrumbFolderMenu = useCallback(
    (triggerEl: HTMLElement) => {
      if (!currentFolderActionTarget) return;
      setFolderMenu((prev) => {
        if (
          prev &&
          prev.target.source === 'breadcrumb' &&
          prev.target.path === currentFolderActionTarget.path &&
          prev.triggerEl === triggerEl
        ) {
          return null;
        }
        return {
          target: currentFolderActionTarget,
          anchorRect: triggerEl.getBoundingClientRect(),
          triggerEl,
        };
      });
    },
    [currentFolderActionTarget],
  );

  const handleExpandFolderMovies = useCallback((target: FolderActionTarget) => {
    setFolder(target.path);
    setFolderRecursive(true);
    setView('posters');
    setPage(1);
  }, []);

  const openFolderPurgeModal = useCallback(
    (target: FolderActionTarget, mode: FolderPurgeMode) => {
      if (target.isProtected) {
        toast.warning('分类根目录不支持整目录删除，请进入下级文件夹操作');
        return;
      }
      const isFullPurge = mode === 'purge';
      setFolderPurgeTarget(target);
      setFolderPurgeMode(mode);
      setFolderPurgeDeleteSource(isFullPurge);
      setFolderPurgeLocalStrm(isFullPurge);
      setFolderPurgeNotifyEmby(isFullPurge);
      setFolderPurgeBusy(false);
    },
    [toast],
  );

  const handleChangeView = useCallback(
    (nextView: MediaViewMode) => {
      if (nextView === view) return;
      if (view === 'folders' && nextView !== 'folders' && folder !== '') {
        setFolderRecursive(true);
        setPage(1);
      } else if (nextView === 'folders') {
        setPage(1);
      }
      setView(nextView);
    },
    [view, folder],
  );

  const toggleSelectId = (id: number) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const pageIds = useMemo(() => items.map((it) => it.id), [items]);
  const pageIdsRef = useRef<number[]>(pageIds);
  pageIdsRef.current = pageIds;
  const rescrapeIdsRef = useRef<number[]>([]);

  const purgeTask = useBgTask('media_purge', {
    onFinished: (snap) => {
      const errDetail = snap.errors?.slice(0, 3).join('；') || undefined;
      const summary =
        snap.message ||
        `批量彻底删除${snap.status === 'cancelled' ? '已停止' : '完成'}：成功 ${snap.succeeded} / ${snap.total}`;
      if (snap.status === 'cancelled') {
        toast.warning(summary, errDetail);
      } else if (snap.status === 'failed') {
        toast.error(summary, errDetail);
      } else if (snap.failed > 0) {
        toast.warning(summary, `失败 ${snap.failed} 项${errDetail ? `：${errDetail}` : ''}`);
      } else {
        toast.success(summary);
      }
      handleReload();
    },
  });

  const rescrapeTask = useBgTask('media_rescrape', {
    onFinished: (snap) => {
      const bustNow = Date.now();
      const metaIds = Array.isArray(snap.meta?.item_ids)
        ? (snap.meta.item_ids as unknown[])
            .map(Number)
            .filter((n) => Number.isFinite(n) && n > 0)
        : [];
      const idsToBust =
        metaIds.length > 0
          ? metaIds
          : rescrapeIdsRef.current.length > 0
            ? rescrapeIdsRef.current
            : pageIdsRef.current;
      rescrapeIdsRef.current = [];
      if (idsToBust.length > 0) {
        setCoverBusts((prev) => {
          const next = { ...prev };
          for (const id of idsToBust) next[id] = bustNow;
          return next;
        });
      }
      const errDetail = snap.errors?.slice(0, 3).join('；') || undefined;
      if (snap.status === 'cancelled') {
        toast.warning(
          `批量重刮已停止：成功 ${snap.succeeded} / ${snap.total}`,
          snap.message || errDetail,
        );
      } else if (snap.status === 'failed') {
        toast.error('批量重刮失败', snap.message || errDetail);
      } else if (snap.failed > 0) {
        toast.warning(
          `批量重刮完成：成功 ${snap.succeeded} / ${snap.total}`,
          `失败 ${snap.failed} 项${errDetail ? `：${errDetail}` : ''}`,
        );
      } else {
        toast.success(
          `批量重刮完成：成功 ${snap.succeeded} / ${snap.total}`,
          snap.message || undefined,
        );
      }
      handleReload();
    },
  });

  const probeTask = useBgTask('media_probe', {
    onFinished: (snap) => {
      const errDetail = snap.errors?.slice(0, 3).join('；') || undefined;
      if (snap.status === 'cancelled') {
        toast.warning(
          `批量画质探测已停止：成功 ${snap.succeeded} / ${snap.total}`,
          snap.message || errDetail,
        );
      } else if (snap.status === 'failed') {
        toast.error('批量画质探测失败', snap.message || errDetail);
      } else if (snap.failed > 0) {
        toast.warning(
          `批量画质探测完成：成功 ${snap.succeeded} / ${snap.total}`,
          `失败 ${snap.failed} 项${errDetail ? `：${errDetail}` : ''}`,
        );
      } else {
        toast.success(
          `批量画质探测完成：成功 ${snap.succeeded} / ${snap.total}`,
          snap.message || undefined,
        );
      }
      handleReload();
    },
  });
  const visibleSelectedIds = useMemo(
    () => pageIds.filter((id) => selectedIds.has(id)),
    [pageIds, selectedIds],
  );
  const allPageSelected =
    pageIds.length > 0 && pageIds.every((id) => selectedIds.has(id));

  useEffect(() => {
    setSelectedIds((prev) => (prev.size === 0 ? prev : new Set()));
  }, [
    rootId,
    categoryId,
    folder,
    folderRecursive,
    missingKind,
    quality,
    subtitleFlag,
    actor,
    appliedTag,
    minRating,
    appliedQuery,
    page,
  ]);

  useEffect(() => {
    if (req.loading) return;
    const visibleSet = new Set(pageIds);
    setSelectedIds((prev) => {
      if (prev.size === 0) return prev;
      let changed = false;
      const next = new Set<number>();
      for (const id of prev) {
        if (visibleSet.has(id)) next.add(id);
        else changed = true;
      }
      return changed ? next : prev;
    });
  }, [pageIds, req.loading]);

  const toggleSelectPage = () => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (allPageSelected) {
        for (const id of pageIds) next.delete(id);
      } else {
        for (const id of pageIds) next.add(id);
      }
      return next;
    });
  };

  const handleBatchRescrape = async () => {
    const ids = visibleSelectedIds;
    if (ids.length === 0 || rescrapeTask.running) return;
    setBatchBusy('rescrape');
    try {
      rescrapeIdsRef.current = ids;
      const snap = await api.startBatchRescrapeMedia(ids, {
        overwrite_policy: 'fill_missing',
      });
      rescrapeTask.adopt(snap);
      setSelectedIds(new Set());
      toast.info(
        `已在后台启动批量重刮（${ids.length} 部）`,
        '可随时切换页面或在进度条点击停止',
      );
    } catch (err) {
      rescrapeIdsRef.current = [];
      toast.error('启动批量重刮失败', err instanceof Error ? err.message : undefined);
    } finally {
      setBatchBusy(null);
    }
  };

  const handleBatchProbe = async () => {
    const ids = visibleSelectedIds;
    if (ids.length === 0 || probeTask.running) return;
    setBatchBusy('probe');
    try {
      const snap = await api.startBatchProbeMedia(ids);
      probeTask.adopt(snap);
      setSelectedIds(new Set());
      toast.info(
        `已在后台启动批量画质探测（${ids.length} 部）`,
        '可随时切换页面或在进度条点击停止',
      );
    } catch (err) {
      toast.error('启动批量探测画质失败', err instanceof Error ? err.message : undefined);
    } finally {
      setBatchBusy(null);
    }
  };

  const handleBatchBackfill = async () => {
    const ids = visibleSelectedIds;
    if (ids.length === 0) return;
    setBatchBusy('backfill');
    try {
      await api.startBackfillRun({
        item_ids: ids,
        kinds: ['nfo', 'poster', 'thumb', 'fanart', 'extrafanart', 'trailer', 'subtitle'],
        overwrite_policy: 'fill_missing',
      });
      toast.success(
        `已为 ${ids.length} 部选中影片启动补齐任务`,
        '可在「媒体维护 → 缺失补齐」查看实时进度与作业详情',
      );
      onGoBackfill?.();
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) {
        toast.info('补齐任务正在运行', '请在「媒体维护 → 缺失补齐」查看当前任务进度');
        onGoBackfill?.();
      } else {
        toast.error('启动一键补齐失败', err instanceof Error ? err.message : undefined);
      }
    } finally {
      setBatchBusy(null);
    }
  };

  const handleOpenBatchPurge = () => {
    if (visibleSelectedIds.length === 0) return;
    if (visibleSelectedIds.length > 20) {
      toast.warning('单次批量彻底删除上限为 20 部，请分批操作');
      return;
    }
    setBatchPurgeLocalStrm(true);
    setBatchPurgeNotifyEmby(true);
    setBatchPurgeOpen(true);
  };

  const handleBatchPurge = async () => {
    const ids = visibleSelectedIds;
    if (ids.length === 0) {
      setBatchPurgeOpen(false);
      return;
    }
    if (ids.length > 20) {
      toast.warning('单次批量彻底删除上限为 20 部，请分批操作');
      setBatchPurgeOpen(false);
      return;
    }
    setBatchBusy('purge');
    try {
      const snap = await api.startBatchPurgeMedia({
        item_ids: ids,
        confirm: true,
        delete_local_strm: batchPurgeLocalStrm,
        notify_emby: batchPurgeNotifyEmby,
      });
      setBatchPurgeOpen(false);
      setSelectedIds(new Set());
      if (activeItemId !== null && ids.includes(activeItemId)) {
        setActiveItemId(null);
      }
      purgeTask.adopt(snap);
      toast.info(
        `已在后台启动批量彻底删除（${ids.length} 部）`,
        '可随时切换页面或在进度条点击停止',
      );
    } catch (err) {
      toast.error('启动批量彻底删除失败', err instanceof Error ? err.message : undefined);
    } finally {
      setBatchBusy(null);
    }
  };

  const handleFolderBatchAction = useCallback(
    async (target: FolderActionTarget, action: 'rescrape' | 'probe' | 'backfill') => {
      if (folderActionBusy !== null) return;
      if (action === 'rescrape' && rescrapeTask.running) {
        toast.info('已有重刮任务正在运行', '请等待当前任务完成或在进度条点击停止');
        return;
      }
      if (action === 'probe' && probeTask.running) {
        toast.info('已有画质探测任务正在运行', '请等待当前任务完成或在进度条点击停止');
        return;
      }

      setFolderActionBusy(action);
      try {
        const res = await api.getMediaFolderItemIds({
          folder: target.path,
          category_id: categoryId || undefined,
          root_id: rootId > 0 ? rootId : undefined,
        });
        const ids = Array.isArray(res.item_ids)
          ? res.item_ids.filter((n) => Number.isFinite(n) && n > 0)
          : [];
        if (ids.length === 0) {
          toast.warning(`文件夹「${target.name}」下暂无可操作的媒体条目`);
          return;
        }

        if (action === 'rescrape') {
          rescrapeIdsRef.current = ids;
          const snap = await api.startBatchRescrapeMedia(ids, {
            overwrite_policy: 'fill_missing',
          });
          rescrapeTask.adopt(snap);
          toast.info(
            `已在后台启动整目录原地重刮（${target.name} · ${ids.length} 部）`,
            '可随时切换页面或在进度条点击停止',
          );
        } else if (action === 'probe') {
          const snap = await api.startBatchProbeMedia(ids);
          probeTask.adopt(snap);
          toast.info(
            `已在后台启动整目录画质探测（${target.name} · ${ids.length} 部）`,
            '可随时切换页面或在进度条点击停止',
          );
        } else {
          await api.startBackfillRun({
            item_ids: ids,
            kinds: ['nfo', 'poster', 'thumb', 'fanart', 'extrafanart', 'trailer', 'subtitle'],
            overwrite_policy: 'fill_missing',
          });
          toast.success(
            `已为文件夹「${target.name}」的 ${ids.length} 部影片启动补齐任务`,
            '可在「媒体维护 → 缺失补齐」查看实时进度与作业详情',
          );
          onGoBackfill?.();
        }
      } catch (err) {
        if (action === 'rescrape') {
          rescrapeIdsRef.current = [];
        }
        if (action === 'backfill' && err instanceof ApiError && err.status === 409) {
          toast.info('补齐任务正在运行', '请在「媒体维护 → 缺失补齐」查看当前任务进度');
          onGoBackfill?.();
        } else {
          const title =
            action === 'rescrape'
              ? '启动整目录原地重刮失败'
              : action === 'probe'
                ? '启动整目录探测画质失败'
                : '启动整目录一键补齐失败';
          toast.error(title, err instanceof Error ? err.message : undefined);
        }
      } finally {
        setFolderActionBusy(null);
      }
    },
    [
      folderActionBusy,
      rescrapeTask,
      probeTask,
      categoryId,
      rootId,
      toast,
      onGoBackfill,
    ],
  );

  const handleConfirmFolderPurge = async () => {
    if (!folderPurgeTarget || folderPurgeBusy) return;
    const target = folderPurgeTarget;
    setFolderPurgeBusy(true);
    try {
      const res = await api.purgeMediaFolder({
        folder: target.path,
        confirm: true,
        delete_source_files: folderPurgeDeleteSource,
        delete_local_strm: folderPurgeLocalStrm,
        notify_emby: folderPurgeNotifyEmby,
      });

      const parts: string[] = [];
      if (res.removed_items > 0) {
        parts.push(`清理索引 ${res.removed_items} 条`);
      }
      if (res.removed_histories > 0) {
        parts.push(`清理入库记录 ${res.removed_histories} 条`);
      }
      if (res.source_deleted) {
        parts.push('源文件夹已删除');
      }
      if (res.strm_deleted > 0) {
        parts.push(`已删除本地 STRM / 资产 ${res.strm_deleted} 项`);
      }
      if (res.emby_notified) {
        parts.push('已通知 Emby 刷新移除');
      }
      const warnings = Array.isArray(res.warnings) ? res.warnings.filter(Boolean) : [];
      if (warnings.length > 0) {
        parts.push(`提示：${warnings.join('；')}`);
      }
      const detail = parts.join(' · ') || undefined;
      const summaryTitle = folderPurgeDeleteSource
        ? `已删除文件夹「${target.name}」`
        : `已清理文件夹索引「${target.name}」`;
      if (warnings.length > 0) {
        toast.warning(`${summaryTitle}（含部分提示）`, detail);
      } else {
        toast.success(summaryTitle, detail);
      }

      setFolderPurgeTarget(null);
      setFolderMenu(null);
      setSelectedIds(new Set());
      if (activeItemId !== null) {
        const activeItem = items.find((it) => it.id === activeItemId);
        if (!activeItem || isSameOrAncestorFolderPath(target.path, activeItem.target_dir)) {
          setActiveItemId(null);
        }
      }

      if (folder !== '' && isSameOrAncestorFolderPath(target.path, folder)) {
        const matchIdx = displayBreadcrumbs.findIndex((crumb) =>
          isSameOrAncestorFolderPath(target.path, crumb.path),
        );
        const nextFolder =
          matchIdx > 0 ? displayBreadcrumbs[matchIdx - 1]!.path : '';
        setFolder(nextFolder);
        if (nextFolder === '') {
          setFolderRecursive(true);
        }
        setPage(1);
      } else {
        handleReload();
      }
    } catch (err) {
      toast.error(
        folderPurgeDeleteSource ? '删除文件夹失败' : '清理文件夹索引失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setFolderPurgeBusy(false);
    }
  };

  const handleItemUpdated = useCallback(
    (updatedItem: MediaItem) => {
      setCoverBusts((prev) => ({ ...prev, [updatedItem.id]: Date.now() }));
      update((prev) => ({
        ...prev,
        items: prev.items.map((it) => (it.id === updatedItem.id ? updatedItem : it)),
      }));
    },
    [update],
  );

  const handleItemDeleted = useCallback(
    (deletedId: number) => {
      setSelectedIds((prev) => {
        if (!prev.has(deletedId)) return prev;
        const next = new Set(prev);
        next.delete(deletedId);
        return next;
      });
      handleReload();
    },
    [handleReload],
  );

  const handleCloseDetail = useCallback(() => {
    setActiveItemId(null);
  }, []);

  const handleCancelSwitchDetail = useCallback((currentId: number) => {
    setActiveItemId(currentId);
  }, []);

  const handleSelectActorFromDetail = useCallback((name: string) => {
    setActor(name);
    setFolder('');
    setFolderRecursive(true);
    setView((prev) => (prev === 'folders' ? 'posters' : prev));
    setPage(1);
  }, []);

  const renderTile = (item: MediaItem, variant: 'poster' | 'backdrop') => {
    const isChecked = selectedIds.has(item.id);
    const title = item.translated_title || item.title || item.original_title || item.number;
    const code = item.number ? `${item.number}${item.suffix || ''}` : '';
    const catMeta = getMeta(item.category_id);
    const subLine =
      variant === 'poster'
        ? [code || catMeta.name, item.year > 0 ? String(item.year) : '', item.quality_tier]
            .filter(Boolean)
            .join(' · ') || '—'
        : [
            (item.actors ?? []).slice(0, 2).join('、'),
            code,
            item.file_size ? formatBytes(item.file_size) : '',
          ]
            .filter(Boolean)
            .join(' · ') || '—';

    return (
      <div
        key={item.id}
        className={`media-tile-wrap${isChecked ? ' is-checked' : ''}`}
      >
        <button
          type="button"
          className={`media-select-toggle${isChecked ? ' is-checked' : ''}`}
          aria-pressed={isChecked}
          aria-label={isChecked ? `取消选择 ${title}` : `选择 ${title}`}
          data-testid={`media-select-${item.id}`}
          onClick={(e) => {
            e.stopPropagation();
            toggleSelectId(item.id);
          }}
        >
          {isChecked ? <Check size={13} aria-hidden="true" /> : null}
        </button>

        <MediaTile
          variant={variant}
          selected={activeItemId === item.id}
          testId={`media-${variant}-card-${item.id}`}
          ariaLabel={`查看《${title}》详情`}
          glowSeed={item.number || String(item.id)}
          onOpen={() => setActiveItemId(item.id)}
          cover={
            <ArtCoverSources
              sources={mediaItemCoverSources(item, variant, coverBusts[item.id])}
              alt={title}
              seed={item.number || String(item.id)}
              code={item.number || catMeta.name}
              variant={variant}
              codeSize={variant === 'poster' ? 'sm' : 'md'}
            />
          }
          cornerMarks={
            item.quality_tier ||
            item.has_subtitle ||
            item.is_uncensored ||
            item.link_status === 'missing' ? (
              <div className="emby-corner-marks prism-card-badges">
                {item.quality_tier ? (
                  <span className="prism-badge-dark mono">{item.quality_tier}</span>
                ) : null}
                {item.has_subtitle || item.is_uncensored ? (
                  <span className="prism-badge-prism mono">
                    {item.is_uncensored && item.has_subtitle
                      ? '-UC'
                      : item.has_subtitle
                        ? '-C'
                        : '-U'}
                  </span>
                ) : null}
                {item.link_status === 'missing' ? (
                  <span className="emby-corner-dot is-danger" title="文件失效" />
                ) : null}
              </div>
            ) : null
          }
          rating={item.user_rating ?? 0}
          title={title}
          subLine={subLine}
        />
      </div>
    );
  };

  return (
    <div data-testid="media-index">
      {/* 工具栏 */}
      <div className="emby-toolbar">
        <InlineRow gap="2" wrap>
          {roots.length > 0 || rootId > 0 ? (
            <select
              className="input emby-filter-select media-root-select"
              aria-label="按索引目录筛选"
              data-testid="media-filter-root"
              value={rootId}
              onChange={(e) => {
                setRootId(Number(e.target.value) || 0);
                setFolder('');
                setFolderRecursive(true);
                setPage(1);
              }}
            >
              <option value={0}>全部索引目录 ({roots.length})</option>
              {roots.map((r) => (
                <option key={r.id} value={r.id}>
                  {r.name} [{r.backend}]
                </option>
              ))}
            </select>
          ) : null}

          <Button size="sm" onClick={toggleSelectPage} disabled={items.length === 0}>
            {allPageSelected ? '取消全选本页' : '全选本页'}
          </Button>
          <Button
            size="sm"
            onClick={handleReload}
            disabled={(shouldLoadItems && req.loading) || (shouldLoadTree && treeReq.loading)}
            aria-label="刷新媒体索引"
          >
            <RefreshCw
              className={
                (shouldLoadItems && req.loading) || (shouldLoadTree && treeReq.loading)
                  ? 'kk-spin'
                  : undefined
              }
              size={13}
              aria-hidden="true"
            />
            刷新
          </Button>
        </InlineRow>

        <MediaSearchBox
          query={appliedQuery}
          onSearch={(q) => {
            setAppliedQuery(q);
            if (q && view === 'folders' && folder === '' && directItemCount === 0) {
              setView('posters');
            }
            setPage(1);
          }}
        />

        <div className="prism-toolbar-controls">
          <div className="seg library-modes prism-seg-glass" role="group" aria-label="视图模式">
            {VIEW_MODES.map(({ value, label, icon: Icon }) => (
              <button
                key={value}
                type="button"
                className={`prism-seg-btn${view === value ? ' on is-active' : ''}`}
                aria-pressed={view === value}
                data-testid={`media-view-${value}`}
                onClick={() => handleChangeView(value)}
              >
                <Icon aria-hidden="true" />
                <span>{label}</span>
              </button>
            ))}
          </div>
        </div>
      </div>

      {/* 筛选条 */}
      <div className="library-filters">
        <div className="library-quick-filters">
          <div className="library-category-line" role="group" aria-label="分类筛选">
            <Chip
              active={!categoryId}
              onClick={() => {
                setCategoryId('');
                setFolder('');
                setFolderRecursive(true);
                setPage(1);
              }}
            >
              全部
            </Chip>
            {categoryIds.map((id) => {
              const cat = getMeta(id);
              return (
                <Chip
                  key={id}
                  active={categoryId === id}
                  onClick={() => {
                    setCategoryId((prev) => (prev === id ? '' : id));
                    setFolder('');
                    setFolderRecursive(true);
                    setPage(1);
                  }}
                >
                  <span
                    className="library-category-dot"
                    style={{ background: cat.colorMeta.dot }}
                    aria-hidden="true"
                  />
                  {cat.name}
                </Chip>
              );
            })}
          </div>

          <span className="emby-subbar-divider" aria-hidden="true" />

          <div className="library-quick-group">
            <Chip
              active={quality === '4K'}
              onClick={() => {
                setQuality((v) => (v === '4K' ? '' : '4K'));
                setPage(1);
              }}
            >
              4K
            </Chip>
            <Chip
              active={subtitleFlag === 'true'}
              onClick={() => {
                setSubtitleFlag((v) => (v === 'true' ? '' : 'true'));
                setPage(1);
              }}
            >
              中字
            </Chip>
            <Chip
              active={minRating === 4}
              data-testid="media-filter-4star"
              onClick={() => {
                setMinRating((v) => (v === 4 ? 0 : 4));
                setPage(1);
              }}
            >
              <Star size={13} aria-hidden="true" />
              4+ 星
            </Chip>
            <Chip
              active={missingKind === 'any'}
              onClick={() => {
                setMissingKind((v) => (v === 'any' ? '' : 'any'));
                setPage(1);
              }}
            >
              缺核心资产
            </Chip>
          </div>

          <div className="library-filter-actions">
            {hasFilters ? (
              <Button variant="ghost" onClick={resetFilters}>
                重置
              </Button>
            ) : null}
            <Button
              className="library-more"
              aria-expanded={showFilters}
              onClick={() => setShowFilters((v) => !v)}
            >
              <SlidersHorizontal aria-hidden="true" />
              {showFilters ? '收起' : '高级筛选'}
            </Button>
          </div>
        </div>

        {(() => {
          const activeChips: Array<{ key: string; label: string; onClear: () => void }> = [];
          if (rootId > 0) {
            const matchedRoot = roots.find((r) => r.id === rootId);
            activeChips.push({
              key: 'rootId',
              label: `索引目录 · ${matchedRoot?.name || `#${rootId}`}`,
              onClear: () => {
                setRootId(0);
                setFolder('');
                setFolderRecursive(true);
                setPage(1);
              },
            });
          }
          if (folder && view !== 'folders') {
            const currentCrumbName =
              displayBreadcrumbs[displayBreadcrumbs.length - 1]?.name ||
              folder.replace(/[\\/]+$/, '').split(/[\\/]/).pop() ||
              folder;
            activeChips.push({
              key: 'folder',
              label: `文件夹 · ${currentCrumbName}`,
              onClear: () => {
                setFolder('');
                setFolderRecursive(true);
                setPage(1);
              },
            });
          }
          if (missingKind) {
            activeChips.push({
              key: 'missingKind',
              label: `缺失 · ${MISSING_KIND_LABEL[missingKind] || missingKind}`,
              onClear: () => {
                setMissingKind('');
                setPage(1);
              },
            });
          }
          if (minRating > 0) {
            activeChips.push({
              key: 'minRating',
              label: `评分 · ${minRating}+ 星`,
              onClear: () => {
                setMinRating(0);
                setPage(1);
              },
            });
          }
          if (categoryId) {
            activeChips.push({
              key: 'categoryId',
              label: `分类 · ${getMeta(categoryId).name}`,
              onClear: () => {
                setCategoryId('');
                setFolder('');
                setFolderRecursive(true);
                setPage(1);
              },
            });
          }
          if (quality) {
            activeChips.push({
              key: 'quality',
              label: `画质 · ${quality}`,
              onClear: () => {
                setQuality('');
                setPage(1);
              },
            });
          }
          if (subtitleFlag) {
            activeChips.push({
              key: 'subtitle',
              label: `字幕 · ${subtitleFlag === 'true' ? '含中字' : '无中字'}`,
              onClear: () => {
                setSubtitleFlag('');
                setPage(1);
              },
            });
          }
          if (actor) {
            activeChips.push({
              key: 'actor',
              label: `演员 · ${actor}`,
              onClear: () => {
                setActor('');
                setPage(1);
              },
            });
          }
          if (appliedTag) {
            activeChips.push({
              key: 'tag',
              label: `标签 · #${appliedTag}`,
              onClear: () => {
                setTagInput('');
                setAppliedTag('');
                setPage(1);
              },
            });
          }
          if (appliedQuery) {
            activeChips.push({
              key: 'query',
              label: `搜索 · ${appliedQuery}`,
              onClear: () => {
                setAppliedQuery('');
                setPage(1);
              },
            });
          }
          if (activeChips.length === 0) return null;
          return (
            <div
              className="u-flex u-wrap u-items-center u-gap-2"
              data-testid="media-active-filters"
            >
              <span className="t-meta">当前筛选：</span>
              {activeChips.map((chip) => (
                <button
                  key={chip.key}
                  type="button"
                  className="emby-actor-active-chip"
                  aria-label={`清除${chip.label}`}
                  data-testid={`media-active-chip-${chip.key}`}
                  onClick={chip.onClear}
                >
                  <span className="trunc">{chip.label}</span>
                  <X size={12} aria-hidden="true" />
                </button>
              ))}
              <Button
                size="xs"
                variant="ghost"
                onClick={resetFilters}
                data-testid="media-clear-all-filters"
              >
                清除全部筛选
              </Button>
            </div>
          );
        })()}

        {showFilters ? (
          <div className="library-advanced-line">
            <select
              className="input emby-filter-select"
              aria-label="按缺失资产筛选"
              data-testid="media-filter-missing"
              value={missingKind}
              onChange={(e) => {
                setMissingKind(e.target.value);
                setPage(1);
              }}
            >
              {MISSING_KIND_OPTIONS.map(([val, lbl]) => (
                <option key={val || 'all'} value={val}>
                  {lbl}
                </option>
              ))}
            </select>

            <select
              className="input emby-filter-select"
              aria-label="按画质分层筛选"
              data-testid="media-filter-quality"
              value={quality}
              onChange={(e) => {
                setQuality(e.target.value);
                setPage(1);
              }}
            >
              {QUALITY_OPTIONS.map(([val, lbl]) => (
                <option key={val || 'all'} value={val}>
                  {lbl}
                </option>
              ))}
            </select>

            <select
              className="input emby-filter-select"
              aria-label="按字幕标记筛选"
              data-testid="media-filter-subtitle"
              value={subtitleFlag}
              onChange={(e) => {
                setSubtitleFlag(e.target.value as '' | 'true' | 'false');
                setPage(1);
              }}
            >
              {SUBTITLE_OPTIONS.map(([val, lbl]) => (
                <option key={val || 'all'} value={val}>
                  {lbl}
                </option>
              ))}
            </select>

            <InlineRow gap="1">
              <input
                type="text"
                className="input is-sm"
                style={{ width: '9.5rem' }}
                placeholder="按标签过滤..."
                aria-label="按标签过滤"
                value={tagInput}
                onChange={(e) => setTagInput(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') {
                    setAppliedTag(tagInput.trim());
                    setPage(1);
                  }
                }}
              />
              <Button
                size="sm"
                onClick={() => {
                  setAppliedTag(tagInput.trim());
                  setPage(1);
                }}
              >
                应用标签
              </Button>
            </InlineRow>
          </div>
        ) : null}
      </div>

      {/* Emby 同款层级文件夹面包屑导航条 */}
      {view === 'folders' || folder !== '' ? (
        <nav
          className="emby-breadcrumbs media-folder-breadcrumbs"
          aria-label="媒体库文件夹路径"
          data-testid="media-folder-breadcrumbs"
        >
          <div className="media-folder-crumbs-left">
            {folder !== '' ? (
              <Button
                size="sm"
                variant="ghost"
                data-testid="media-folder-up"
                onClick={handleNavigateUp}
              >
                <ArrowLeft size={14} aria-hidden="true" />
                返回上级
              </Button>
            ) : null}

            <button
              type="button"
              className={`emby-crumb-btn${folder === '' ? ' is-current' : ''}`}
              aria-current={folder === '' ? 'location' : undefined}
              data-testid="media-folder-root-crumb"
              onClick={() => {
                if (folder !== '') {
                  setFolder('');
                  setFolderRecursive(true);
                  setPage(1);
                }
              }}
            >
              <Folder size={13} aria-hidden="true" />
              <span>{rootCrumbLabel}</span>
            </button>

            {displayBreadcrumbs.map((crumb, idx) => {
              const isCurrent = idx === displayBreadcrumbs.length - 1;
              return (
                <span key={crumb.path} className="media-folder-crumb-item">
                  <ChevronRight size={13} className="emby-crumb-sep" aria-hidden="true" />
                  <button
                    type="button"
                    className={`emby-crumb-btn${isCurrent ? ' is-current' : ''}`}
                    title={crumb.path}
                    aria-current={isCurrent ? 'location' : undefined}
                    data-testid={`media-folder-crumb-${idx}`}
                    onClick={() => {
                      if (crumb.path !== folder) {
                        setFolder(crumb.path);
                        setPage(1);
                      }
                    }}
                  >
                    <span className="media-folder-crumb-text">{crumb.name}</span>
                  </button>
                </span>
              );
            })}
          </div>

          {folder !== '' ? (
            <div
              className="media-folder-crumbs-right media-folder-breadcrumbs-tools"
              data-testid="media-folder-breadcrumbs-tools"
            >
              {view === 'folders' ? (
                folderNodes.length > 0 && currentFolderTotalCount > 0 ? (
                  <Button
                    size="sm"
                    variant="ghost"
                    className="media-folder-expand-btn"
                    data-testid="media-folder-expand-all"
                    onClick={() => {
                      setFolderRecursive(true);
                      setView('posters');
                      setPage(1);
                    }}
                  >
                    <Layers size={13} aria-hidden="true" />
                    展开全部影片（含子目录）
                  </Button>
                ) : null
              ) : (
                <>
                  <button
                    type="button"
                    className={`media-folder-scope-btn${folderRecursive ? ' is-recursive' : ''}`}
                    aria-pressed={folderRecursive}
                    data-testid="media-folder-recursive-toggle"
                    title={
                      folderRecursive
                        ? '当前包含子目录全部影片，点击切换为仅显示当前目录直属影片'
                        : '当前仅显示当前目录直属影片，点击切换为包含子目录全部影片'
                    }
                    onClick={() => {
                      setFolderRecursive((v) => !v);
                      setPage(1);
                    }}
                  >
                    {folderRecursive ? '包含子目录' : '仅当前目录'}
                  </button>
                  <button
                    type="button"
                    className="emby-actor-active-chip"
                    aria-label="退出当前目录"
                    data-testid="media-folder-exit"
                    onClick={() => {
                      setFolder('');
                      setFolderRecursive(true);
                      setPage(1);
                    }}
                  >
                    <span>退出目录</span>
                    <X size={12} aria-hidden="true" />
                  </button>
                </>
              )}

              {currentFolderActionTarget ? (
                <>
                  <Button
                    size="sm"
                    className="media-folder-crumb-manage-btn"
                    disabled={folderPurgeBusy || folderActionBusy !== null}
                    aria-haspopup="menu"
                    aria-expanded={Boolean(
                      folderMenu &&
                        folderMenu.target.source === 'breadcrumb' &&
                        folderMenu.target.path === folder,
                    )}
                    data-testid="media-folder-crumb-manage-btn"
                    onClick={(e) => {
                      e.stopPropagation();
                      openBreadcrumbFolderMenu(e.currentTarget);
                    }}
                  >
                    <span>管理此文件夹</span>
                    <MoreVertical size={13} aria-hidden="true" />
                  </Button>

                  {!currentFolderProtected ? (
                    <Button
                      size="sm"
                      className="btn-danger media-folder-crumb-delete-btn"
                      disabled={folderPurgeBusy || folderActionBusy !== null}
                      data-testid="media-folder-crumb-delete-btn"
                      onClick={() => openFolderPurgeModal(currentFolderActionTarget, 'purge')}
                    >
                      <Trash2 size={13} aria-hidden="true" />
                      删除此文件夹
                    </Button>
                  ) : null}
                </>
              ) : null}
            </div>
          ) : null}
        </nav>
      ) : null}

      {/* 后台批量任务非阻塞进度条 */}
      {purgeTask.task || rescrapeTask.task || probeTask.task ? (
        <Stack gap="2" style={{ marginBottom: '0.75rem' }}>
          <InlineTaskProgress
            task={purgeTask.task}
            cancelling={purgeTask.cancelling}
            onCancel={() => void purgeTask.cancel()}
            onDismiss={() => void purgeTask.dismiss()}
            unitLabel="部"
          />
          <InlineTaskProgress
            task={rescrapeTask.task}
            cancelling={rescrapeTask.cancelling}
            onCancel={() => void rescrapeTask.cancel()}
            onDismiss={() => void rescrapeTask.dismiss()}
            unitLabel="部"
          />
          <InlineTaskProgress
            task={probeTask.task}
            cancelling={probeTask.cancelling}
            onCancel={() => void probeTask.cancel()}
            onDismiss={() => void probeTask.dismiss()}
            unitLabel="部"
          />
        </Stack>
      ) : null}

      {/* 当前可见多选批量操作条 */}
      {visibleSelectedIds.length > 0 ? (
        <div className="media-batch-bar" data-testid="media-batch-bar">
          <div className="media-batch-info">
            <span>已选中 {visibleSelectedIds.length} 部影片</span>
            <Button
              size="sm"
              variant="ghost"
              onClick={() => setSelectedIds(new Set())}
              disabled={batchBusy !== null}
            >
              清空已选
            </Button>
          </div>
          <div className="media-batch-actions">
            <Button
              size="sm"
              loading={batchBusy === 'rescrape'}
              disabled={batchBusy !== null || rescrapeTask.running}
              onClick={() => void handleBatchRescrape()}
              data-testid="media-batch-rescrape"
            >
              <RefreshCw size={13} aria-hidden="true" />
              批量原地重刮
            </Button>
            <Button
              size="sm"
              loading={batchBusy === 'probe'}
              disabled={batchBusy !== null || probeTask.running}
              onClick={() => void handleBatchProbe()}
              data-testid="media-batch-probe"
            >
              <Cpu size={13} aria-hidden="true" />
              批量探测画质
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={batchBusy === 'backfill'}
              disabled={batchBusy !== null}
              onClick={() => void handleBatchBackfill()}
              data-testid="media-batch-backfill"
            >
              <Sparkles size={13} aria-hidden="true" />
              一键补齐选中项
            </Button>
            <Button
              size="sm"
              variant="danger"
              loading={batchBusy === 'purge'}
              disabled={batchBusy !== null || purgeTask.running}
              onClick={handleOpenBatchPurge}
              data-testid="media-batch-purge-btn"
            >
              <Trash2 size={13} aria-hidden="true" />
              批量彻底删除
            </Button>
          </div>
        </div>
      ) : null}

      {/* 列表内容 */}
      {view === 'folders' ? (
        treeReq.loading ? (
          <div className="media-folder-grid" data-testid="media-folder-loading">
            {Array.from({ length: 6 }, (_, i) => (
              <div key={i} className="emby-skeleton-card">
                <Skeleton className="emby-skeleton-backdrop" />
                <Skeleton size="sm" width="70" />
                <Skeleton size="xs" width="55" />
              </div>
            ))}
          </div>
        ) : treeReq.error && folderNodes.length === 0 ? (
          <EmptyState
            icon={<Folder />}
            title="读取媒体文件夹失败"
            description={treeReq.error}
            actions={<Button onClick={handleReload}>重试</Button>}
          />
        ) : folderNodes.length > 0 ? (
          <>
            {shouldLoadItems && (req.loading || items.length > 0 || Boolean(req.error)) ? (
              <div className="media-folder-section-head">
                <Folder size={14} aria-hidden="true" />
                <span>子文件夹（{folderNodes.length}）</span>
              </div>
            ) : null}

            <div className="media-folder-grid" data-testid="media-folder-grid">
              {folderNodes.map((node) => (
                <MediaFolderCard
                  key={node.path}
                  node={node}
                  menuOpen={Boolean(
                    folderMenu &&
                      folderMenu.target.source === 'card' &&
                      folderMenu.target.path === node.path,
                  )}
                  onOpen={handleOpenFolderCard}
                  onOpenMenu={openFolderCardMenu}
                />
              ))}
            </div>

            {shouldLoadItems && (req.loading || items.length > 0 || Boolean(req.error)) ? (
              <>
                <div className="media-folder-section-head is-movies">
                  <Clapperboard size={14} aria-hidden="true" />
                  <span>
                    当前目录影片
                    {!req.loading && !req.error ? `（${total}）` : ''}
                  </span>
                </div>

                {req.loading ? (
                  <div className="emby-poster-grid">
                    {Array.from({ length: 8 }, (_, i) => (
                      <div key={i} className="emby-skeleton-card">
                        <Skeleton className="emby-skeleton-poster" />
                        <Skeleton size="sm" width="88" />
                        <Skeleton size="xs" width="55" />
                      </div>
                    ))}
                  </div>
                ) : req.error ? (
                  <EmptyState
                    icon={<Clapperboard />}
                    title="读取当前目录影片失败"
                    description={req.error}
                    actions={<Button onClick={reload}>重试</Button>}
                  />
                ) : (
                  <div className="emby-poster-grid" data-testid="media-poster-grid">
                    {items.map((it) => renderTile(it, 'poster'))}
                  </div>
                )}
              </>
            ) : null}
          </>
        ) : shouldLoadItems && req.loading ? (
          <div className="emby-poster-grid">
            {Array.from({ length: 8 }, (_, i) => (
              <div key={i} className="emby-skeleton-card">
                <Skeleton className="emby-skeleton-poster" />
                <Skeleton size="sm" width="88" />
                <Skeleton size="xs" width="55" />
              </div>
            ))}
          </div>
        ) : shouldLoadItems && req.error ? (
          <EmptyState
            icon={<Clapperboard />}
            title="读取当前目录影片失败"
            description={req.error}
            actions={<Button onClick={reload}>重试</Button>}
          />
        ) : items.length > 0 ? (
          <div className="emby-poster-grid" data-testid="media-poster-grid">
            {items.map((it) => renderTile(it, 'poster'))}
          </div>
        ) : (
          <div className="panel-body">
            <EmptyState
              icon={<Folder size={20} />}
              title={
                folder !== ''
                  ? hasNonFolderFilters
                    ? '当前目录下没有符合筛选条件的影片'
                    : '当前文件夹暂无直属影片'
                  : hasFilters
                    ? '没有符合筛选条件的媒体文件夹'
                    : '媒体库索引暂无文件夹'
              }
              description={
                folder !== ''
                  ? hasNonFolderFilters
                    ? '可调整或清除上方筛选条件，或返回上级目录继续浏览。'
                    : '该目录下未索引到影片或子文件夹，可返回上级目录查看其他内容。'
                  : hasFilters
                    ? '当前筛选条件未匹配到目录，可调整或清除上方筛选条件。'
                    : legacyHistoryCount > 0
                      ? `检测到已有 ${legacyHistoryCount} 条历史入库记录，尚未扫描建入 Pro 媒体库索引。`
                      : '请先前往「索引目录」添加本地或云盘目录并执行增量扫描。'
              }
              actions={
                folder !== '' ? (
                  <InlineRow gap="2" wrap justify="center">
                    <Button size="sm" variant="primary" onClick={handleNavigateUp}>
                      <ArrowLeft size={14} aria-hidden="true" />
                      返回上级
                    </Button>
                    {hasNonFolderFilters ? (
                      <Button size="sm" onClick={resetFilters}>
                        重置筛选
                      </Button>
                    ) : null}
                  </InlineRow>
                ) : hasFilters ? (
                  <Button size="sm" onClick={resetFilters}>
                    重置筛选
                  </Button>
                ) : (
                  <InlineRow gap="2" wrap justify="center">
                    {onGoRoots ? (
                      <Button
                        size="sm"
                        variant="primary"
                        onClick={onGoRoots}
                        data-testid={
                          legacyHistoryCount > 0
                            ? 'media-empty-legacy-guide'
                            : 'media-empty-goto-roots'
                        }
                      >
                        {legacyHistoryCount > 0
                          ? `已有 ${legacyHistoryCount} 条入库记录，前往索引目录扫描建库`
                          : '前往索引目录'}
                      </Button>
                    ) : null}
                    {legacyHistoryCount > 0 && onGoHistory ? (
                      <Button size="sm" onClick={onGoHistory}>
                        查看入库记录
                      </Button>
                    ) : null}
                  </InlineRow>
                )
              }
            />
          </div>
        )
      ) : req.loading ? (
        view === 'list' ? (
          <div className="panel-body">
            {[0, 1, 2, 3, 4].map((i) => (
              <Skeleton key={i} size="row" width="full" />
            ))}
          </div>
        ) : (
          <div className={view === 'posters' ? 'emby-poster-grid' : 'emby-backdrop-grid'}>
            {Array.from({ length: view === 'posters' ? 8 : 6 }, (_, i) => (
              <div key={i} className="emby-skeleton-card">
                <Skeleton
                  className={
                    view === 'posters' ? 'emby-skeleton-poster' : 'emby-skeleton-backdrop'
                  }
                />
                <Skeleton size="sm" width="88" />
                <Skeleton size="xs" width="55" />
              </div>
            ))}
          </div>
        )
      ) : req.error ? (
        <EmptyState
          icon={<Clapperboard />}
          title="读取媒体库失败"
          description={req.error}
          actions={<Button onClick={reload}>重试</Button>}
        />
      ) : items.length === 0 ? (
        <div className="panel-body">
          <EmptyState
            icon={<Clapperboard size={20} />}
            title={hasFilters ? '没有符合筛选条件的媒体条目' : '媒体库索引暂无内容'}
            description={
              hasFilters
                ? '当前筛选条件未匹配到影片，可调整或清除上方筛选条件。'
                : legacyHistoryCount > 0
                  ? `检测到已有 ${legacyHistoryCount} 条历史入库记录，尚未扫描建入 Pro 媒体库索引。`
                  : '请先前往「索引目录」添加本地或云盘目录并执行增量扫描。'
            }
            actions={
              hasFilters ? (
                <Button size="sm" onClick={resetFilters}>
                  重置筛选
                </Button>
              ) : (
                <InlineRow gap="2" wrap justify="center">
                  {onGoRoots ? (
                    <Button
                      size="sm"
                      variant="primary"
                      onClick={onGoRoots}
                      data-testid={
                        legacyHistoryCount > 0
                          ? 'media-empty-legacy-guide'
                          : 'media-empty-goto-roots'
                      }
                    >
                      {legacyHistoryCount > 0
                        ? `已有 ${legacyHistoryCount} 条入库记录，前往索引目录扫描建库`
                        : '前往索引目录'}
                    </Button>
                  ) : null}
                  {legacyHistoryCount > 0 && onGoHistory ? (
                    <Button size="sm" onClick={onGoHistory}>
                      查看入库记录
                    </Button>
                  ) : null}
                </InlineRow>
              )
            }
          />
        </div>
      ) : view === 'posters' ? (
        <div className="emby-poster-grid" data-testid="media-poster-grid">
          {items.map((it) => renderTile(it, 'poster'))}
        </div>
      ) : view === 'backdrops' ? (
        <div className="emby-backdrop-grid" data-testid="media-backdrop-grid">
          {items.map((it) => renderTile(it, 'backdrop'))}
        </div>
      ) : (
        <TableWrap data-testid="media-table-view">
          <table className="tbl emby-table">
            <thead>
              <tr>
                <th style={{ width: '2.5rem' }}>
                  <input
                    type="checkbox"
                    aria-label="全选本页"
                    checked={allPageSelected}
                    onChange={toggleSelectPage}
                  />
                </th>
                <th>番号 / 片名</th>
                <th>演员</th>
                <th>画质 / 体积</th>
                <th>属性 / 状态</th>
                <th>评分</th>
                <th>目录</th>
              </tr>
            </thead>
            <tbody>
              {items.map((it) => {
                const displayTitle =
                  it.translated_title || it.title || it.original_title || it.number;
                const checked = selectedIds.has(it.id);
                return (
                  <tr
                    key={it.id}
                    role="button"
                    tabIndex={0}
                    className={activeItemId === it.id ? 'is-selected' : undefined}
                    onClick={() => setActiveItemId(it.id)}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter' || e.key === ' ') {
                        e.preventDefault();
                        setActiveItemId(it.id);
                      }
                    }}
                  >
                    <td onClick={(e) => e.stopPropagation()}>
                      <input
                        type="checkbox"
                        checked={checked}
                        aria-label={`选择 ${displayTitle}`}
                        onChange={() => toggleSelectId(it.id)}
                      />
                    </td>
                    <td>
                      <InlineRow gap="2" className="u-min-w-0">
                        {it.number ? (
                          <span className="badge mono">
                            {it.number}
                            {it.suffix}
                          </span>
                        ) : null}
                        <span className="t-item trunc u-max-w-cell-md">{displayTitle}</span>
                      </InlineRow>
                    </td>
                    <td className="t-meta">{(it.actors ?? []).join('、') || '—'}</td>
                    <td className="mono tnum u-nowrap">
                      <InlineRow gap="1">
                        {it.quality_tier ? <Badge variant="brand">{it.quality_tier}</Badge> : null}
                        <span className="t-meta">
                          {it.file_size ? formatBytes(it.file_size) : '—'}
                        </span>
                      </InlineRow>
                    </td>
                    <td>
                      <InlineRow gap="1" wrap>
                        {it.has_subtitle ? <Badge variant="ok">中字</Badge> : null}
                        {it.is_uncensored ? <Badge variant="coral">无码</Badge> : null}
                        {it.locked_fields && it.locked_fields.length > 0 ? (
                          <Badge variant="warn">锁 {it.locked_fields.length}</Badge>
                        ) : null}
                        {it.link_status === 'missing' ? (
                          <Badge variant="danger">失效</Badge>
                        ) : null}
                      </InlineRow>
                    </td>
                    <td className="tnum">
                      {(it.user_rating ?? 0) > 0 ? (
                        <span className="emby-table-rating">
                          <Star size={12} fill="currentColor" aria-hidden="true" />
                          {it.user_rating}
                        </span>
                      ) : (
                        <span className="t-meta">—</span>
                      )}
                    </td>
                    <td className="mono t-meta trunc u-max-w-cell-sm" title={it.target_dir}>
                      {it.target_dir || '—'}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </TableWrap>
      )}

      {view !== 'folders' || (shouldLoadItems && !req.loading && !req.error && items.length > 0) ? (
        <LibraryPager page={page} total={total} onChange={setPage} />
      ) : null}

      <MediaDetailDrawer
        itemId={activeItemId}
        onClose={handleCloseDetail}
        onCancelSwitch={handleCancelSwitchDetail}
        onItemUpdated={handleItemUpdated}
        onItemDeleted={handleItemDeleted}
        onSelectActor={handleSelectActorFromDetail}
      />

      <ConfirmDialog
        open={batchPurgeOpen}
        title="批量彻底删除选中作品？"
        tone="danger"
        description={`即将彻底删除选中的 ${visibleSelectedIds.length} 部作品，同时移除网盘/源存储原文件与媒体库索引。`}
        detail={
          <Stack gap="2" data-testid="media-batch-purge-dialog">
            <Callout tone="danger">
              115 / CloudDrive2 网盘原文件将移入回收站，本地存储原文件删除后不可恢复，请谨慎确认。
            </Callout>
            <label className="media-check-label">
              <input
                type="checkbox"
                checked={batchPurgeLocalStrm}
                disabled={batchBusy === 'purge'}
                data-testid="media-batch-purge-local-strm"
                onChange={(e) => setBatchPurgeLocalStrm(e.target.checked)}
              />
              同时删除本地 STRM、封面与 NFO 文件
            </label>
            <label className="media-check-label">
              <input
                type="checkbox"
                checked={batchPurgeNotifyEmby}
                disabled={batchBusy === 'purge'}
                data-testid="media-batch-purge-notify-emby"
                onChange={(e) => setBatchPurgeNotifyEmby(e.target.checked)}
              />
              通知 Emby 刷新移除该条目
            </label>
          </Stack>
        }
        confirmLabel="确认批量彻底删除"
        busyLabel="正在批量彻底删除…"
        busy={batchBusy === 'purge'}
        onCancel={() => {
          if (batchBusy !== 'purge') setBatchPurgeOpen(false);
        }}
        onConfirm={() => void handleBatchPurge()}
      />

      {folderMenu ? (
        <MediaFolderActionMenuPortal
          menu={folderMenu}
          busy={folderActionBusy !== null || folderPurgeBusy}
          rescrapeRunning={rescrapeTask.running}
          probeRunning={probeTask.running}
          onClose={closeFolderMenu}
          onOpenFolder={(target) => {
            setFolder(target.path);
            setPage(1);
          }}
          onExpandAll={handleExpandFolderMovies}
          onRescrape={(target) => void handleFolderBatchAction(target, 'rescrape')}
          onProbe={(target) => void handleFolderBatchAction(target, 'probe')}
          onBackfill={(target) => void handleFolderBatchAction(target, 'backfill')}
          onOpenCleanIndex={(target) => openFolderPurgeModal(target, 'index_only')}
          onOpenPurge={(target) => openFolderPurgeModal(target, 'purge')}
        />
      ) : null}

      <Modal
        open={folderPurgeTarget !== null}
        title={
          folderPurgeMode === 'index_only' && !folderPurgeDeleteSource
            ? '仅清理此文件夹索引？'
            : '彻底删除此文件夹？'
        }
        className="emby-action-modal media-folder-purge-modal"
        close={folderPurgeBusy ? undefined : () => setFolderPurgeTarget(null)}
        footer={
          <>
            <Button
              size="sm"
              disabled={folderPurgeBusy}
              onClick={() => setFolderPurgeTarget(null)}
            >
              取消
            </Button>
            <Button
              size="sm"
              variant={folderPurgeDeleteSource || folderPurgeLocalStrm ? 'danger' : 'primary'}
              loading={folderPurgeBusy}
              disabled={folderPurgeBusy}
              data-testid="media-folder-purge-confirm-btn"
              onClick={() => void handleConfirmFolderPurge()}
            >
              {folderPurgeBusy
                ? folderPurgeDeleteSource
                  ? '正在删除文件夹…'
                  : '正在清理索引…'
                : folderPurgeDeleteSource
                  ? '确认彻底删除文件夹'
                  : '确认清理索引'}
            </Button>
          </>
        }
      >
        {folderPurgeTarget ? (
          <div className="emby-action-modal-body" data-testid="media-folder-purge-dialog">
            <div className="emby-modal-target">
              <div className="emby-modal-target-head">
                <span
                  className={`badge ${folderPurgeDeleteSource ? 'b-danger' : 'b-accent'}`}
                >
                  文件夹
                </span>
                <span className="emby-modal-target-title">{folderPurgeTarget.name}</span>
                <span className="badge b-warn tnum">
                  包含 {folderPurgeTarget.count} 部影片
                </span>
              </div>
              <div className="emby-modal-target-path mono">{folderPurgeTarget.path}</div>
            </div>

            {folderPurgeDeleteSource ? (
              <Callout tone="danger" data-testid="media-folder-purge-callout">
                将直接删除网盘/源存储中的整个文件夹（115 / CD2 移入回收站，本地存储不可恢复），请谨慎确认。
              </Callout>
            ) : folderPurgeLocalStrm ? (
              <Callout tone="warn" data-testid="media-folder-purge-callout">
                将移除 KuraKeep 媒体库索引与入库记录，并删除本地 STRM、封面与 NFO 目录，不会删除网盘或源存储原文件夹。
              </Callout>
            ) : (
              <Callout tone="info" data-testid="media-folder-purge-callout">
                仅从 KuraKeep 媒体库索引与入库记录中移除，不会删除网盘或本地文件。
              </Callout>
            )}

            <div className="emby-modal-options">
              <label className="emby-modal-option is-danger">
                <input
                  type="checkbox"
                  checked={folderPurgeDeleteSource}
                  disabled={folderPurgeBusy}
                  data-testid="media-folder-purge-delete-source"
                  onChange={(e) => setFolderPurgeDeleteSource(e.target.checked)}
                />
                <span className="emby-modal-option-copy">
                  <strong>同时删除网盘 / 源存储原文件夹</strong>
                  <span>115 / CloudDrive2 将移入回收站，本地存储删除后不可恢复</span>
                </span>
              </label>

              <label className="emby-modal-option">
                <input
                  type="checkbox"
                  checked={folderPurgeLocalStrm}
                  disabled={folderPurgeBusy}
                  data-testid="media-folder-purge-local-strm"
                  onChange={(e) => setFolderPurgeLocalStrm(e.target.checked)}
                />
                <span className="emby-modal-option-copy">
                  <strong>同时删除本地 STRM、封面与 NFO 目录</strong>
                  <span>同步清理本地映射目录中的 .strm、海报、背景图与 NFO 文件</span>
                </span>
              </label>

              <label className="emby-modal-option">
                <input
                  type="checkbox"
                  checked={folderPurgeNotifyEmby}
                  disabled={folderPurgeBusy}
                  data-testid="media-folder-purge-notify-emby"
                  onChange={(e) => setFolderPurgeNotifyEmby(e.target.checked)}
                />
                <span className="emby-modal-option-copy">
                  <strong>通知 Emby 刷新移除</strong>
                  <span>清理完成后触发 Emby 扫描刷新，同步移除该目录条目</span>
                </span>
              </label>
            </div>
          </div>
        ) : null}
      </Modal>
    </div>
  );
}
