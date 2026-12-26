import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { createPortal } from 'react-dom';
import {
  ArrowDownWideNarrow,
  ArrowLeft,
  ArrowUpNarrowWide,
  Check,
  ChevronLeft,
  ChevronRight,
  Clapperboard,
  Eye,
  EyeOff,
  Film,
  Folder,
  FolderOpen,
  Heart,
  Info,
  Library,
  MoreVertical,
  Play,
  RefreshCw,
  ScanLine,
  Settings as SettingsIcon,
  Star,
  Trash2,
  Tv,
  Users,
  X,
} from 'lucide-react';
import {
  ActorPortrait,
  MediaTile,
} from '../../components/HistoryDetailDrawer';
import { OpticVeil } from '../../components/OpticVeil';
import { useToast } from '../../components/Toast';
import {
  Button,
  Chip,
  EmptyState,
  InlineRow,
  Skeleton,
  TableWrap,
  artIndexFor,
} from '../../components/ui';
import { api, buildEmbyImageUrl } from '../../lib/api';
import { formatBytes } from '../../lib/format';
import {
  EmbyDeleteItemModal,
  EmbyRefreshMetadataModal,
  embyDeleteActionLabel,
  embyItemKindLabel,
  isEmbyContainerItem,
  isEmbyDeletableItem,
} from './EmbyActionModals';
import { LIBRARY_PAGE_SIZE, LibraryPager } from './LibraryPager';
import { useLibraryRequest } from './useLibraryRequest';
import { openVideoPlayer } from './videoPlayerBus';
import type {
  EmbyBrowseItem,
  EmbyBrowseMode,
  EmbyHomeSection,
  EmbyLibraryView,
  NavPage,
} from '../../types/api';

type EmbyTabMode = 'home' | 'movies' | 'folders' | 'actors' | 'table';
type EmbyAspectMode = 'posters' | 'backdrops';

const MODE_OPTIONS: ReadonlyArray<{ value: EmbyTabMode; label: string }> = [
  { value: 'home', label: '首页' },
  { value: 'movies', label: '影片' },
  { value: 'folders', label: '文件夹' },
  { value: 'actors', label: '演员' },
  { value: 'table', label: '列表' },
];

const SORT_OPTIONS: ReadonlyArray<{ value: string; label: string }> = [
  { value: 'DateCreated', label: '加入时间' },
  { value: 'SortName', label: '片名' },
  { value: 'PremiereDate', label: '发行日期' },
  { value: 'CommunityRating', label: '社区评分' },
  { value: 'Runtime', label: '时长' },
  { value: 'DatePlayed', label: '最近播放' },
  { value: 'Random', label: '随机排序' },
];

const WATCH_FILTER_OPTIONS: ReadonlyArray<{ value: string; label: string }> = [
  { value: '', label: '全部状态' },
  { value: 'unplayed', label: '未看' },
  { value: 'played', label: '已看' },
  { value: 'favorite', label: '已收藏' },
];

const ALPHA_KEYS: readonly string[] = [
  '#',
  'A',
  'B',
  'C',
  'D',
  'E',
  'F',
  'G',
  'H',
  'I',
  'J',
  'K',
  'L',
  'M',
  'N',
  'O',
  'P',
  'Q',
  'R',
  'S',
  'T',
  'U',
  'V',
  'W',
  'X',
  'Y',
  'Z',
];

const MEDIA_EXT_RE = /\.(mp4|mkv|avi|mov|wmv|flv|webm|m4v|ts|m2ts|rmvb|iso|strm)$/i;

export function embyEffectiveRating(item: EmbyBrowseItem): number {
  if ((item.user_rating ?? 0) > 0) return item.user_rating!;
  if ((item.community_rating ?? 0) > 0) return Number(item.community_rating!.toFixed(1));
  return 0;
}

function cleanDisplayTitle(raw: string | undefined, fallback: string): string {
  const trimmed = (raw || '').trim();
  if (!trimmed) return fallback;
  const stripped = trimmed.replace(MEDIA_EXT_RE, '').trim();
  return stripped || trimmed;
}

function buildItemCoverSources(
  item: EmbyBrowseItem,
  variant: 'poster' | 'backdrop',
  maxWidth: number,
): string[] {
  const out: string[] = [];
  if (variant === 'poster') {
    if (item.has_primary) out.push(buildEmbyImageUrl(item.id, 'Primary', maxWidth));
    if (item.has_backdrop) out.push(buildEmbyImageUrl(item.id, 'Backdrop', maxWidth));
  } else {
    if (item.has_backdrop) out.push(buildEmbyImageUrl(item.id, 'Backdrop', maxWidth));
    if (item.has_primary) out.push(buildEmbyImageUrl(item.id, 'Primary', maxWidth));
  }
  return Array.from(new Set(out.filter(Boolean)));
}

function buildPosterSubLine(item: EmbyBrowseItem, variant: 'poster' | 'backdrop'): string {
  const resText =
    item.quality_tier ||
    (item.width && item.height ? `${item.width}×${item.height}` : '') ||
    (item.size ? formatBytes(item.size) : '');
  const yearText = item.production_year ? String(item.production_year) : '';
  const runtimeText = item.runtime_minutes ? `${item.runtime_minutes} 分钟` : '';

  if (variant === 'backdrop') {
    const actors = (Array.isArray(item.actors) ? item.actors : []).slice(0, 2).join('、');
    const parts = [actors, yearText, runtimeText, resText].filter(Boolean);
    return parts.join(' · ') || 'Emby';
  }
  const parts = [yearText, runtimeText, resText].filter(Boolean);
  if (parts.length > 0) return parts.join(' · ');
  const actors = (Array.isArray(item.actors) ? item.actors : []).slice(0, 2).join('、');
  return actors || 'Emby';
}

function formatEpisodeCode(season?: number, episode?: number): string {
  const s = season ?? 0;
  const e = episode ?? 0;
  if (s > 0 && e > 0) {
    return `S${String(s).padStart(2, '0')}E${String(e).padStart(2, '0')}`;
  }
  if (s > 0) return `S${String(s).padStart(2, '0')}`;
  if (e > 0) return `E${String(e).padStart(2, '0')}`;
  return '';
}

function buildResumeSubLine(item: EmbyBrowseItem): string {
  const epCode = formatEpisodeCode(item.season_number, item.episode_number);
  const series = (item.series_name || '').trim();
  if (epCode || series) {
    return [epCode, series].filter(Boolean).join(' · ');
  }
  const pct =
    typeof item.playback_pct === 'number' && item.playback_pct > 0
      ? `已看 ${Math.min(100, Math.round(item.playback_pct))}%`
      : '';
  const parts = [
    item.production_year ? String(item.production_year) : '',
    item.runtime_minutes ? `${item.runtime_minutes} 分钟` : '',
    pct,
  ].filter(Boolean);
  return parts.join(' · ') || '继续观看';
}

function collectionTypeBadge(collectionType?: string): string {
  switch ((collectionType || '').toLowerCase()) {
    case 'movies':
      return 'MOVIES';
    case 'tvshows':
      return 'SERIES';
    case 'homevideos':
      return 'VIDEOS';
    case 'musicvideos':
      return 'MUSIC';
    case 'boxsets':
      return 'COLLECTIONS';
    default:
      return 'LIBRARY';
  }
}

/** 精致的 Emby 封面帧：有封面时展示高清图片并应用隐私遮罩保护，无封面时展示柔和渐变 + 轻量图标。 */
function EmbyMediaCover({
  sources,
  alt,
  seed,
  title,
  variant,
  isFolder = false,
  isSeries = false,
}: {
  sources: string[];
  alt: string;
  seed: string;
  title: string;
  variant: 'poster' | 'backdrop';
  isFolder?: boolean;
  isSeries?: boolean;
}) {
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

  const toneIndex = artIndexFor(seed);
  const PlaceholderIcon = isFolder ? Folder : isSeries ? Tv : Film;

  return (
    <div
      className={[
        'emby-clean-cover',
        `emby-tone-${toneIndex}`,
        `is-${variant}`,
        loaded ? 'is-loaded' : '',
      ]
        .filter(Boolean)
        .join(' ')}
    >
      {src ? (
        <OpticVeil mini={!loaded} className="prism-cover-veil">
          <img
            ref={imgRef}
            key={src}
            src={src}
            loading="lazy"
            alt={alt}
            decoding="async"
            referrerPolicy="no-referrer"
            className={`emby-clean-cover-img${loaded ? ' is-loaded' : ''}`}
            onLoad={() => setLoaded(true)}
            onError={() => {
              setLoaded(false);
              setIdx((n) => n + 1);
            }}
          />
        </OpticVeil>
      ) : null}

      {!loaded ? (
        <div className="emby-clean-placeholder" aria-hidden="true">
          <span className="emby-clean-placeholder-icon">
            <PlaceholderIcon size={variant === 'poster' ? 28 : 30} strokeWidth={1.5} />
          </span>
          <span className="emby-clean-placeholder-title">{title}</span>
        </div>
      ) : null}
    </div>
  );
}

/** 桌面端带平滑左右翻页箭头的横向滚动列表。 */
function HorizontalShelf({
  label,
  testId,
  className,
  children,
}: {
  label: string;
  testId?: string;
  className?: string;
  children: ReactNode;
}) {
  const trackRef = useRef<HTMLDivElement | null>(null);
  const [canLeft, setCanLeft] = useState(false);
  const [canRight, setCanRight] = useState(false);

  const syncArrows = useCallback(() => {
    const el = trackRef.current;
    if (!el) return;
    const maxScroll = el.scrollWidth - el.clientWidth;
    setCanLeft(el.scrollLeft > 4);
    setCanRight(maxScroll - el.scrollLeft > 4);
  }, []);

  useEffect(() => {
    const el = trackRef.current;
    if (!el) return;
    syncArrows();
    el.addEventListener('scroll', syncArrows, { passive: true });
    let ro: ResizeObserver | null = null;
    if (typeof ResizeObserver !== 'undefined') {
      ro = new ResizeObserver(syncArrows);
      ro.observe(el);
    }
    window.addEventListener('resize', syncArrows);
    return () => {
      el.removeEventListener('scroll', syncArrows);
      ro?.disconnect();
      window.removeEventListener('resize', syncArrows);
    };
  }, [syncArrows, children]);

  const scrollByPage = (dir: -1 | 1) => {
    const el = trackRef.current;
    if (!el) return;
    const delta = Math.max(260, Math.round(el.clientWidth * 0.78)) * dir;
    el.scrollBy({ left: delta, behavior: 'smooth' });
  };

  return (
    <div className={`emby-shelf-wrap${className ? ` ${className}` : ''}`} data-testid={testId}>
      {canLeft ? (
        <button
          type="button"
          className="emby-shelf-arrow is-left"
          aria-label={`向左滚动 ${label}`}
          onClick={() => scrollByPage(-1)}
        >
          <ChevronLeft size={18} aria-hidden="true" />
        </button>
      ) : null}

      <div className="emby-shelf-track" ref={trackRef} role="region" aria-label={label}>
        {children}
      </div>

      {canRight ? (
        <button
          type="button"
          className="emby-shelf-arrow is-right"
          aria-label={`向右滚动 ${label}`}
          onClick={() => scrollByPage(1)}
        >
          <ChevronRight size={18} aria-hidden="true" />
        </button>
      ) : null}
    </div>
  );
}

/** 首页顶部「媒体库」16:9 入口卡片：优先展示库封面，无封面时呈现渐变 + 斜向微缩海报拼贴装饰。 */
function LibraryViewCard({
  view,
  index,
  section,
  menuOpen = false,
  onSelect,
  onOpenMenu,
}: {
  view: EmbyLibraryView;
  index: number;
  section?: EmbyHomeSection;
  menuOpen?: boolean;
  onSelect: (viewId: string) => void;
  onOpenMenu?: (item: EmbyBrowseItem, triggerEl: HTMLElement) => void;
}) {
  const coverUrl = useMemo(() => {
    if (view.has_primary) return api.buildEmbyImageUrl(view.id, 'Primary', 600);
    if (view.has_backdrop) return api.buildEmbyImageUrl(view.id, 'Backdrop', 600);
    return '';
  }, [view.id, view.has_primary, view.has_backdrop]);

  const imgRef = useRef<HTMLImageElement | null>(null);
  const [imgLoaded, setImgLoaded] = useState(false);
  const [imgFailed, setImgFailed] = useState(false);

  useLayoutEffect(() => {
    setImgLoaded(false);
    setImgFailed(false);
  }, [coverUrl]);

  useLayoutEffect(() => {
    const img = imgRef.current;
    if (!coverUrl || !img) return;
    if (img.complete && img.naturalWidth > 0) {
      setImgLoaded(true);
    }
  }, [coverUrl]);

  const collageUrls = useMemo(() => {
    if (!section?.items?.length) return [];
    const urls: string[] = [];
    for (const item of section.items) {
      if (urls.length >= 4) break;
      if (item.has_primary) {
        urls.push(api.buildEmbyImageUrl(item.id, 'Primary', 240));
      } else if (item.has_backdrop) {
        urls.push(api.buildEmbyImageUrl(item.id, 'Backdrop', 240));
      }
    }
    return urls;
  }, [section]);

  const itemCount =
    typeof view.item_count === 'number' && view.item_count > 0
      ? view.item_count
      : section?.total ?? 0;
  const toneIdx = (index % 8) + 1;
  const showPhoto = Boolean(coverUrl && !imgFailed);
  const TypeIcon =
    view.collection_type === 'tvshows'
      ? Tv
      : view.collection_type === 'movies'
        ? Film
        : Library;

  const viewAsBrowseItem = useMemo<EmbyBrowseItem>(
    () => ({
      id: view.id,
      name: view.name,
      type: 'CollectionFolder',
      is_folder: true,
      child_count: itemCount,
      has_primary: view.has_primary,
      has_backdrop: view.has_backdrop,
    }),
    [view.id, view.name, view.has_primary, view.has_backdrop, itemCount],
  );

  return (
    <div className="emby-view-card-host">
      <button
        type="button"
        className="emby-view-card poster-card"
        data-testid={`emby-home-view-${view.id}`}
        aria-label={`进入媒体库 ${view.name}${itemCount > 0 ? `（${itemCount} 项）` : ''}`}
        onClick={() => onSelect(view.id)}
      >
        <div className={`emby-view-card-frame emby-view-tone-${toneIdx}${imgLoaded ? ' has-photo' : ''}`}>
          {showPhoto ? (
            <OpticVeil mini className="prism-cover-veil">
              <img
                ref={imgRef}
                src={coverUrl}
                alt={view.name}
                loading="lazy"
                decoding="async"
                referrerPolicy="no-referrer"
                className={`emby-view-card-img${imgLoaded ? ' is-loaded' : ''}`}
                onLoad={() => setImgLoaded(true)}
                onError={() => {
                  setImgLoaded(false);
                  setImgFailed(true);
                }}
              />
            </OpticVeil>
          ) : null}

          {!imgLoaded ? (
            collageUrls.length > 0 ? (
              <div className="emby-view-collage" aria-hidden="true">
                {collageUrls.map((u, i) => (
                  <div key={u} className={`emby-view-collage-tile tile-${i + 1}`}>
                    <OpticVeil mini className="prism-cover-veil">
                      <img src={u} alt="" loading="lazy" decoding="async" referrerPolicy="no-referrer" />
                    </OpticVeil>
                  </div>
                ))}
              </div>
            ) : (
              <div className="emby-view-glyph" aria-hidden="true">
                <TypeIcon size={44} strokeWidth={1.35} />
              </div>
            )
          ) : null}

          <div className="emby-view-card-scrim" aria-hidden="true" />
          <div className="emby-view-card-copy">
            <div className="emby-view-card-heading">{view.name}</div>
            <div className="emby-view-card-tag">
              <span className="emby-view-card-accent" aria-hidden="true" />
              <span>{collectionTypeBadge(view.collection_type)}</span>
            </div>
            {itemCount > 0 ? (
              <span className="emby-view-card-count tnum">{itemCount} 项</span>
            ) : null}
          </div>
        </div>

        <div className="emby-view-card-footer">
          <span className="emby-view-card-name">{view.name}</span>
          {itemCount > 0 ? <span className="emby-view-card-sub tnum">{itemCount} 项</span> : null}
        </div>
      </button>

      {onOpenMenu ? (
        <button
          type="button"
          className="emby-tile-menu-trigger"
          aria-label={`更多操作：${view.name}`}
          aria-haspopup="menu"
          aria-expanded={menuOpen}
          data-testid={`emby-view-menu-${view.id}`}
          onClick={(e) => {
            e.stopPropagation();
            onOpenMenu(viewAsBrowseItem, e.currentTarget);
          }}
        >
          <MoreVertical size={15} aria-hidden="true" />
        </button>
      ) : null}
    </div>
  );
}

/** 首页「继续观看」16:9 剧照卡片，带底部播放进度条与清晰剧集/电影副标题。 */
function ResumeCard({
  item,
  selected,
  menuOpen = false,
  onOpen,
  onOpenMenu,
}: {
  item: EmbyBrowseItem;
  selected: boolean;
  menuOpen?: boolean;
  onOpen: () => void;
  onOpenMenu?: (item: EmbyBrowseItem, triggerEl: HTMLElement) => void;
}) {
  const title = cleanDisplayTitle(item.name || item.original_title, item.id);
  const subLine = buildResumeSubLine(item);
  const pct =
    typeof item.playback_pct === 'number' && item.playback_pct > 0
      ? Math.min(100, Math.max(2, Math.round(item.playback_pct)))
      : 0;

  return (
    <div className={`emby-resume-card-host${onOpenMenu ? ' has-tile-menu' : ''}`}>
      <button
        type="button"
        className={`emby-resume-card poster-card${selected ? ' is-selected' : ''}`}
        data-testid={`emby-resume-card-${item.id}`}
        aria-label={`继续观看 ${title}`}
        onClick={onOpen}
      >
        <div className="emby-resume-frame">
          <EmbyMediaCover
            sources={buildItemCoverSources(item, 'backdrop', 540)}
            alt={title}
            seed={item.id}
            title={title}
            variant="backdrop"
            isSeries={Boolean(item.series_name || item.type === 'Episode')}
          />
          {item.quality_tier ? (
            <div className="emby-corner-marks-left">
              <span className="chip-on-art">{item.quality_tier}</span>
            </div>
          ) : null}
          <div className="emby-poster-overlay" aria-hidden="true">
            <span className="emby-poster-play">
              <Play size={18} fill="currentColor" />
            </span>
          </div>
          {pct > 0 ? (
            <div
              className="emby-resume-progress"
              role="progressbar"
              aria-valuenow={pct}
              aria-valuemin={0}
              aria-valuemax={100}
              aria-label={`播放进度 ${pct}%`}
            >
              <span className="emby-resume-progress-fill" style={{ width: `${pct}%` }} />
            </div>
          ) : null}
        </div>

        <div className="emby-poster-info">
          <div className="emby-backdrop-title" title={title}>
            {title}
          </div>
          <div className="emby-backdrop-sub tnum" title={subLine}>
            {subLine}
          </div>
        </div>
      </button>

      {onOpenMenu ? (
        <button
          type="button"
          className="emby-tile-menu-trigger"
          aria-label={`更多操作：${title}`}
          aria-haspopup="menu"
          aria-expanded={menuOpen}
          data-testid={`emby-tile-menu-${item.id}`}
          onClick={(e) => {
            e.stopPropagation();
            onOpenMenu(item, e.currentTarget);
          }}
        >
          <MoreVertical size={15} aria-hidden="true" />
        </button>
      ) : null}
    </div>
  );
}

interface ActionMenuState {
  item: EmbyBrowseItem;
  anchorRect: DOMRect;
  triggerEl: HTMLElement | null;
  isLibraryView?: boolean;
}

/** 渲染至 document.body 的 Emby 卡片/表格快捷操作玻璃菜单，避免被横向滚动架 overflow 裁切。 */
function EmbyActionMenuPortal({
  menu,
  serverUrl,
  busy,
  onClose,
  onEnter,
  onInspect,
  onScanLibrary,
  onTogglePlayed,
  onToggleFavorite,
  onOpenRefresh,
  onOpenDelete,
}: {
  menu: ActionMenuState;
  serverUrl?: string;
  busy: boolean;
  onClose: () => void;
  onEnter: (item: EmbyBrowseItem, isLibraryView?: boolean) => void;
  onInspect: (item: EmbyBrowseItem) => void;
  onScanLibrary: (libraryId: string, name: string) => void;
  onTogglePlayed: (item: EmbyBrowseItem) => void;
  onToggleFavorite: (item: EmbyBrowseItem) => void;
  onOpenRefresh: (item: EmbyBrowseItem) => void;
  onOpenDelete: (item: EmbyBrowseItem) => void;
}) {
  const menuRef = useRef<HTMLDivElement | null>(null);
  const [coords, setCoords] = useState<{ top: number; left: number; ready: boolean }>({
    top: menu.anchorRect.bottom + 6,
    left: menu.anchorRect.right - 200,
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

  const { item, isLibraryView } = menu;
  const title = cleanDisplayTitle(item.name || item.original_title, item.id);
  const kindLabel = embyItemKindLabel(item);
  const isCollection =
    Boolean(isLibraryView) ||
    item.type === 'CollectionFolder' ||
    item.type === 'UserView';
  const isContainer = isEmbyContainerItem(item);
  const canPlay = !isContainer && item.type !== 'Person';
  const deletable = isEmbyDeletableItem(item);
  const cleanServerBase = (serverUrl || '').trim().replace(/\/+$/, '');
  const externalEmbyUrl =
    item.web_url?.trim() ||
    (cleanServerBase
      ? `${cleanServerBase}/web/index.html#!/item?id=${encodeURIComponent(item.id)}`
      : '');

  return createPortal(
    <div
      ref={menuRef}
      role="menu"
      aria-label={`${title} 快捷操作`}
      data-testid="emby-action-menu"
      className="emby-action-menu"
      style={{
        top: `${coords.top}px`,
        left: `${coords.left}px`,
        visibility: coords.ready ? 'visible' : 'hidden',
      }}
      onClick={(e) => e.stopPropagation()}
    >
      <div className="emby-action-menu-header">
        <span className="emby-action-menu-kind">{kindLabel}</span>
        <span className="emby-action-menu-title" title={title}>
          {title}
        </span>
      </div>

      {isCollection ? (
        <>
          <button
            type="button"
            role="menuitem"
            className="emby-action-menu-item"
            onClick={() => {
              onClose();
              onEnter(item, isLibraryView);
            }}
          >
            <FolderOpen size={15} aria-hidden="true" />
            <span>进入此分库</span>
          </button>
          <button
            type="button"
            role="menuitem"
            className="emby-action-menu-item"
            disabled={busy}
            onClick={() => {
              onClose();
              onScanLibrary(item.id, title);
            }}
          >
            <ScanLine size={15} aria-hidden="true" />
            <span>扫描刷新此分库</span>
          </button>
        </>
      ) : (
        <>
          {canPlay ? (
            <button
              type="button"
              role="menuitem"
              className="emby-action-menu-item"
              data-testid="emby-menu-play"
              onClick={() => {
                onClose();
                openVideoPlayer({
                  embyItemId: item.id,
                  title,
                  externalEmbyUrl: externalEmbyUrl || undefined,
                });
              }}
            >
              <Play size={14} aria-hidden="true" />
              <span>在线播放</span>
            </button>
          ) : null}

          {isContainer ? (
            <button
              type="button"
              role="menuitem"
              className="emby-action-menu-item"
              data-testid="emby-menu-enter"
              onClick={() => {
                onClose();
                onEnter(item, false);
              }}
            >
              <FolderOpen size={15} aria-hidden="true" />
              <span>进入查看</span>
            </button>
          ) : null}

          <button
            type="button"
            role="menuitem"
            className="emby-action-menu-item"
            data-testid="emby-menu-detail"
            onClick={() => {
              onClose();
              onInspect(item);
            }}
          >
            <Info size={15} aria-hidden="true" />
            <span>查看详情</span>
          </button>

          <button
            type="button"
            role="menuitem"
            className="emby-action-menu-item"
            disabled={busy}
            data-testid="emby-menu-toggle-played"
            onClick={() => {
              onClose();
              onTogglePlayed(item);
            }}
          >
            {item.watched ? (
              <EyeOff size={15} aria-hidden="true" />
            ) : (
              <Eye size={15} aria-hidden="true" />
            )}
            <span>{item.watched ? '取消已看' : '标为已看'}</span>
          </button>

          <button
            type="button"
            role="menuitem"
            className="emby-action-menu-item"
            disabled={busy}
            data-testid="emby-menu-toggle-favorite"
            onClick={() => {
              onClose();
              onToggleFavorite(item);
            }}
          >
            <Heart
              size={15}
              fill={item.is_favorite ? 'currentColor' : 'none'}
              aria-hidden="true"
            />
            <span>{item.is_favorite ? '取消收藏' : '添加收藏'}</span>
          </button>

          <button
            type="button"
            role="menuitem"
            className="emby-action-menu-item"
            disabled={busy}
            data-testid="emby-menu-refresh"
            onClick={() => {
              onClose();
              onOpenRefresh(item);
            }}
          >
            <RefreshCw size={15} aria-hidden="true" />
            <span>刷新元数据</span>
          </button>

          {deletable ? (
            <>
              <div className="emby-action-menu-sep" role="separator" />
              <button
                type="button"
                role="menuitem"
                className="emby-action-menu-item is-danger"
                disabled={busy}
                data-testid="emby-menu-delete"
                onClick={() => {
                  onClose();
                  onOpenDelete(item);
                }}
              >
                <Trash2 size={15} aria-hidden="true" />
                <span>{embyDeleteActionLabel(item, 'full')}</span>
              </button>
            </>
          ) : null}
        </>
      )}
    </div>,
    document.body,
  );
}

interface FolderCrumb {
  id: string;
  name: string;
  type?: string;
  item?: EmbyBrowseItem;
}

export interface EmbySummaryState {
  configured: boolean | null;
  total: number;
  countText: string;
  loading: boolean;
  serverUrl: string;
}

export interface EmbyBrowserViewProps {
  query: string;
  actorFilter: string;
  onActorFilterChange: (actor: string) => void;
  onClearQuery: () => void;
  onOpenDetail: (item: EmbyBrowseItem, serverUrl?: string) => void;
  activeDetailId?: string | null;
  onNavigate?: (page: NavPage, subTab?: string) => void;
  refreshNonce?: number;
  onSummaryChange?: (summary: EmbySummaryState) => void;
  onItemMutated?: (updated: EmbyBrowseItem) => void;
  onItemDeleted?: (itemId: string) => void;
}

export function EmbyBrowserView({
  query,
  actorFilter,
  onActorFilterChange,
  onClearQuery,
  onOpenDetail,
  activeDetailId,
  onNavigate,
  refreshNonce = 0,
  onSummaryChange,
  onItemMutated,
  onItemDeleted,
}: EmbyBrowserViewProps) {
  const [mode, setMode] = useState<EmbyTabMode>(() =>
    query || actorFilter ? 'movies' : 'home',
  );
  const [aspect, setAspect] = useState<EmbyAspectMode>('posters');
  const [parentId, setParentId] = useState<string>('');
  const [folderPath, setFolderPath] = useState<FolderCrumb[]>([]);
  const [sortBy, setSortBy] = useState<string>('DateCreated');
  const [sortOrder, setSortOrder] = useState<'Descending' | 'Ascending'>('Descending');
  const [statusFilter, setStatusFilter] = useState<string>('');
  const [genre, setGenre] = useState<string>('');
  const [alphaFilter, setAlphaFilter] = useState<string>('');
  const [page, setPage] = useState<number>(1);

  const toast = useToast();
  const [configured, setConfigured] = useState<boolean | null>(null);
  const [serverUrl, setServerUrl] = useState<string>('');
  const [views, setViews] = useState<EmbyLibraryView[]>([]);
  const [scanningEmby, setScanningEmby] = useState<boolean>(false);
  const [quickBusyId, setQuickBusyId] = useState<string | null>(null);
  const [actionMenu, setActionMenu] = useState<ActionMenuState | null>(null);
  const [refreshModalItem, setRefreshModalItem] = useState<EmbyBrowseItem | null>(null);
  const [deleteModalItem, setDeleteModalItem] = useState<EmbyBrowseItem | null>(null);
  const [selection, setSelection] = useState({ query, actorFilter });
  const refreshTimerRef = useRef<number | null>(null);
  const onSummaryRef = useRef(onSummaryChange);
  onSummaryRef.current = onSummaryChange;

  useEffect(() => {
    return () => {
      if (refreshTimerRef.current !== null) {
        window.clearTimeout(refreshTimerRef.current);
        refreshTimerRef.current = null;
      }
    };
  }, []);

  // 外部搜索或在详情抽屉选择演员时，自动切至影片视图并重置页码。
  if (query !== selection.query || actorFilter !== selection.actorFilter) {
    const queryAdded = Boolean(query && query !== selection.query);
    const actorAdded = Boolean(actorFilter && actorFilter !== selection.actorFilter);
    setSelection({ query, actorFilter });
    setPage(1);
    if (actorAdded) {
      setAlphaFilter('');
      setFolderPath([]);
      if (mode === 'home' || mode === 'actors' || mode === 'folders') {
        setMode('movies');
      }
    } else if (queryAdded && mode === 'home') {
      setFolderPath([]);
      setMode('movies');
    }
  }

  const isHomeMode = mode === 'home';
  const currentFolderId =
    folderPath.length > 0 ? folderPath[folderPath.length - 1]!.id : '';
  const inFolderContext = folderPath.length > 0;
  const apiMode: EmbyBrowseMode =
    mode === 'actors'
      ? 'actors'
      : mode === 'folders' || (mode === 'table' && inFolderContext)
        ? 'folders'
        : 'movies';
  const effectiveParentId =
    apiMode === 'folders' ? currentFolderId || undefined : parentId || undefined;

  // 首页聚合数据请求
  const loadHome = useCallback(
    (signal: AbortSignal) => api.getEmbyHome(signal),
    [refreshNonce],
  );
  const homeReq = useLibraryRequest(loadHome, isHomeMode);
  const homeData = homeReq.data;

  // 平铺/目录/演员/列表请求
  const loadLibrary = useCallback(
    (signal: AbortSignal) => {
      const useSort = apiMode !== 'actors' && !(apiMode === 'folders' && sortBy === 'DateCreated');
      return api.browseEmbyLibrary(
        {
          mode: apiMode,
          parent_id: effectiveParentId,
          q: query || undefined,
          sort_by: useSort ? sortBy : undefined,
          sort_order: useSort ? sortOrder : undefined,
          filter: apiMode === 'movies' ? statusFilter : undefined,
          genre: apiMode === 'movies' ? genre : undefined,
          name_starts_with: apiMode === 'folders' ? undefined : alphaFilter,
          person: apiMode === 'movies' ? actorFilter : undefined,
          limit: LIBRARY_PAGE_SIZE,
          start: (page - 1) * LIBRARY_PAGE_SIZE,
        },
        signal,
      );
    },
    [
      apiMode,
      effectiveParentId,
      query,
      sortBy,
      sortOrder,
      statusFilter,
      genre,
      alphaFilter,
      actorFilter,
      page,
      refreshNonce,
    ],
  );
  const browseReq = useLibraryRequest(loadLibrary, !isHomeMode);
  const browseData = browseReq.data;
  const items = browseData?.items ?? [];
  const browseTotal = browseData?.total ?? 0;

  useEffect(() => {
    if (!homeData) return;
    setConfigured(homeData.configured);
    setServerUrl(homeData.server_url ?? '');
    setViews(homeData.views ?? []);
  }, [homeData]);

  useEffect(() => {
    if (!browseData) return;
    setConfigured(browseData.configured);
    setServerUrl(browseData.server_url ?? '');
    setViews(browseData.views ?? []);
    const last = Math.max(1, Math.ceil(browseTotal / LIBRARY_PAGE_SIZE));
    if (page > last) setPage(last);
  }, [browseData, browseTotal, page]);

  const loadGenres = useCallback(
    (signal: AbortSignal) => api.getEmbyGenres(parentId || undefined, signal),
    [parentId, refreshNonce],
  );
  const genreResult = useLibraryRequest(
    loadGenres,
    configured === true && !isHomeMode && apiMode === 'movies',
  );
  const genres = genreResult.data?.items ?? [];

  const homeTotal = useMemo(() => {
    if (!homeData) return 0;
    const fromViews = (homeData.views ?? []).reduce(
      (sum, v) => sum + (typeof v.item_count === 'number' ? v.item_count : 0),
      0,
    );
    if (fromViews > 0) return fromViews;
    return (homeData.sections ?? []).reduce(
      (sum, s) => sum + (typeof s.total === 'number' ? s.total : 0),
      0,
    );
  }, [homeData]);

  const activeTotal = isHomeMode ? homeTotal : browseTotal;
  const activeLoading = isHomeMode ? homeReq.loading : browseReq.loading;
  const activeError = isHomeMode ? homeReq.error : browseReq.error;
  const activeConfigured = isHomeMode
    ? (homeData?.configured ?? configured)
    : (browseData?.configured ?? configured);

  const countText = useMemo(() => {
    if (activeError) return '读取失败';
    if (activeConfigured === false) return '未配置';
    if (mode === 'actors') return `${activeTotal} 位演员`;
    return `${activeTotal} 项`;
  }, [activeConfigured, mode, activeTotal, activeError]);

  useEffect(() => {
    onSummaryRef.current?.({
      configured: activeConfigured,
      total: activeTotal,
      countText,
      loading: activeLoading,
      serverUrl,
    });
  }, [activeConfigured, activeTotal, countText, activeLoading, serverUrl]);

  const selectedViewName = useMemo(() => {
    if (!parentId) return '';
    return views.find((v) => v.id === parentId)?.name ?? '';
  }, [views, parentId]);

  const isHomeModeRef = useRef(isHomeMode);
  isHomeModeRef.current = isHomeMode;
  const homeReloadRef = useRef(homeReq.reload);
  homeReloadRef.current = homeReq.reload;
  const browseReloadRef = useRef(browseReq.reload);
  browseReloadRef.current = browseReq.reload;

  const reloadActiveView = useCallback(() => {
    if (isHomeModeRef.current) {
      homeReloadRef.current();
    } else {
      browseReloadRef.current();
    }
  }, []);

  const handleScanSingleLibrary = useCallback(
    async (libraryId: string, libraryName?: string) => {
      if (scanningEmby) return;
      const targetId = libraryId.trim();
      setScanningEmby(true);
      try {
        const res = await api.refreshEmbyLibrary(targetId || undefined);
        if (targetId) {
          toast.success(
            '已触发 Emby 分库扫描刷新',
            libraryName ? `分库：${libraryName}` : res.message || undefined,
          );
        } else {
          toast.success('已触发 Emby 全库扫描刷新', res.message || undefined);
        }
      } catch (err) {
        toast.error(
          '触发 Emby 扫描失败',
          err instanceof Error ? err.message : undefined,
        );
      } finally {
        setScanningEmby(false);
      }
    },
    [scanningEmby, toast],
  );

  const handleScanEmbyLibrary = useCallback(async () => {
    await handleScanSingleLibrary(parentId, selectedViewName);
  }, [handleScanSingleLibrary, parentId, selectedViewName]);

  const closeActionMenu = useCallback(() => {
    setActionMenu(null);
  }, []);

  const openActionMenu = useCallback(
    (item: EmbyBrowseItem, triggerEl: HTMLElement, isLibraryView = false) => {
      setActionMenu((prev) => {
        if (prev && prev.item.id === item.id && prev.triggerEl === triggerEl) {
          return null;
        }
        return {
          item,
          anchorRect: triggerEl.getBoundingClientRect(),
          triggerEl,
          isLibraryView,
        };
      });
    },
    [],
  );

  const handleQuickTogglePlayed = useCallback(
    async (item: EmbyBrowseItem) => {
      if (quickBusyId !== null) return;
      const nextWatched = !item.watched;
      setQuickBusyId(item.id);
      try {
        const res = await api.setEmbyItemPlayed(item.id, nextWatched);
        const confirmed = typeof res.played === 'boolean' ? res.played : nextWatched;
        const updated: EmbyBrowseItem = {
          ...item,
          watched: confirmed,
          ...(confirmed ? { playback_pct: 0 } : {}),
        };
        setFolderPath((prev) =>
          prev.map((crumb) =>
            crumb.id === item.id
              ? { ...crumb, item: crumb.item ? { ...crumb.item, ...updated } : updated }
              : crumb,
          ),
        );
        toast.success(confirmed ? '已标为已看' : '已取消已看');
        reloadActiveView();
        onItemMutated?.(updated);
      } catch (err) {
        toast.error(
          nextWatched ? '标为已看失败' : '取消已看失败',
          err instanceof Error ? err.message : undefined,
        );
      } finally {
        setQuickBusyId(null);
      }
    },
    [quickBusyId, toast, reloadActiveView, onItemMutated],
  );

  const handleQuickToggleFavorite = useCallback(
    async (item: EmbyBrowseItem) => {
      if (quickBusyId !== null) return;
      const nextFavorite = !item.is_favorite;
      setQuickBusyId(item.id);
      try {
        const res = await api.setEmbyItemFavorite(item.id, nextFavorite);
        const confirmed =
          typeof res.favorite === 'boolean' ? res.favorite : nextFavorite;
        const updated: EmbyBrowseItem = {
          ...item,
          is_favorite: confirmed,
        };
        setFolderPath((prev) =>
          prev.map((crumb) =>
            crumb.id === item.id
              ? { ...crumb, item: crumb.item ? { ...crumb.item, ...updated } : updated }
              : crumb,
          ),
        );
        toast.success(confirmed ? '已添加到 Emby 收藏' : '已取消 Emby 收藏');
        reloadActiveView();
        onItemMutated?.(updated);
      } catch (err) {
        toast.error(
          nextFavorite ? '收藏失败' : '取消收藏失败',
          err instanceof Error ? err.message : undefined,
        );
      } finally {
        setQuickBusyId(null);
      }
    },
    [quickBusyId, toast, reloadActiveView, onItemMutated],
  );

  const handleModalRefreshed = useCallback(
    (refreshedItem: EmbyBrowseItem) => {
      if (refreshTimerRef.current !== null) {
        window.clearTimeout(refreshTimerRef.current);
      }
      refreshTimerRef.current = window.setTimeout(() => {
        refreshTimerRef.current = null;
        reloadActiveView();
        onItemMutated?.(refreshedItem);
      }, 1500);
    },
    [reloadActiveView, onItemMutated],
  );

  const handleModalDeleted = useCallback(
    (deletedId: string) => {
      setActionMenu((prev) => (prev?.item.id === deletedId ? null : prev));
      const crumbIdx = folderPath.findIndex((c) => c.id === deletedId);
      if (crumbIdx !== -1) {
        setFolderPath((prev) => prev.slice(0, crumbIdx));
        setPage(1);
      } else {
        reloadActiveView();
      }
      onItemDeleted?.(deletedId);
    },
    [folderPath, reloadActiveView, onItemDeleted],
  );

  const sectionByViewId = useMemo(() => {
    const map = new Map<string, EmbyHomeSection>();
    for (const sec of homeData?.sections ?? []) {
      map.set(sec.view_id, sec);
    }
    return map;
  }, [homeData?.sections]);

  const hasFilters = Boolean(
    parentId ||
      query ||
      statusFilter ||
      genre ||
      alphaFilter ||
      actorFilter ||
      folderPath.length > 0,
  );

  const resetFilters = () => {
    setParentId('');
    setFolderPath([]);
    setStatusFilter('');
    setGenre('');
    setAlphaFilter('');
    onActorFilterChange('');
    onClearQuery();
    setPage(1);
  };

  const goHome = () => {
    setMode('home');
    setParentId('');
    setFolderPath([]);
    setStatusFilter('');
    setGenre('');
    setAlphaFilter('');
    onActorFilterChange('');
    onClearQuery();
    setPage(1);
  };

  const enterLibraryView = (viewId: string) => {
    setParentId(viewId);
    setFolderPath([]);
    setStatusFilter('');
    setGenre('');
    setAlphaFilter('');
    setPage(1);
    setMode('movies');
  };

  const handleOpenItem = (item: EmbyBrowseItem) => {
    if (isEmbyContainerItem(item)) {
      const displayName = cleanDisplayTitle(item.name || item.original_title, item.id);
      setFolderPath((prev) => [
        ...prev,
        { id: item.id, name: displayName, type: item.type, item },
      ]);
      setMode((cur) => (cur === 'table' ? 'table' : 'folders'));
      setPage(1);
      return;
    }
    onOpenDetail(item, serverUrl);
  };

  const renderTile = (
    item: EmbyBrowseItem,
    forcedVariant?: EmbyAspectMode,
    options?: { inShelf?: boolean },
  ) => {
    const container = isEmbyContainerItem(item);
    const isSeries = item.type === 'Series';
    const tileVariant: 'poster' | 'backdrop' =
      forcedVariant === 'backdrops' ||
      (!options?.inShelf && mode === 'folders' && folderPath.length === 0)
        ? 'backdrop'
        : 'poster';
    const title = cleanDisplayTitle(item.name || item.original_title, item.id);
    const kindLabel = embyItemKindLabel(item);
    const subLine = container
      ? [
          kindLabel,
          item.production_year ? String(item.production_year) : '',
          typeof item.child_count === 'number' && item.child_count > 0
            ? `${item.child_count} 项`
            : '',
        ]
          .filter(Boolean)
          .join(' · ')
      : buildPosterSubLine(item, tileVariant);

    const leftBadge = container
      ? typeof item.child_count === 'number' && item.child_count > 0
        ? `${item.child_count} 项`
        : kindLabel
      : item.quality_tier || '';

    const corners = (
      <>
        {leftBadge ? (
          <div className="emby-corner-marks-left">
            <span className="chip-on-art">{leftBadge}</span>
          </div>
        ) : null}
        {item.watched || item.is_favorite ? (
          <div className="emby-corner-marks">
            {item.is_favorite ? (
              <span className="emby-fav-badge" title="已收藏" aria-label="已收藏">
                <Heart size={11} fill="currentColor" aria-hidden="true" />
              </span>
            ) : null}
            {item.watched ? (
              <span className="emby-watched-badge" title="已观看" aria-label="已观看">
                <Check size={12} strokeWidth={2.5} aria-hidden="true" />
              </span>
            ) : null}
          </div>
        ) : null}
      </>
    );

    const menuTrigger = (
      <button
        type="button"
        className="emby-tile-menu-trigger"
        aria-label={`更多操作：${title}`}
        aria-haspopup="menu"
        aria-expanded={!actionMenu?.isLibraryView && actionMenu?.item.id === item.id}
        data-testid={`emby-tile-menu-${item.id}`}
        onClick={(e) => {
          e.stopPropagation();
          openActionMenu(item, e.currentTarget, false);
        }}
      >
        <MoreVertical size={15} aria-hidden="true" />
      </button>
    );

    return (
      <MediaTile
        key={item.id}
        variant={tileVariant}
        selected={activeDetailId === item.id}
        isFolder={container}
        glowSeed={item.id}
        testId={
          container
            ? `emby-folder-card-${item.id}`
            : tileVariant === 'poster'
              ? `emby-poster-card-${item.id}`
              : `emby-backdrop-card-${item.id}`
        }
        ariaLabel={
          container
            ? `进入 Emby ${kindLabel} ${title}`
            : `查看 Emby ${kindLabel} ${title} ${tileVariant === 'poster' ? '详情' : '剧照与详情'}`
        }
        onOpen={() => handleOpenItem(item)}
        cover={
          <EmbyMediaCover
            sources={buildItemCoverSources(item, tileVariant, 420)}
            alt={title}
            seed={item.id}
            title={title}
            variant={tileVariant}
            isFolder={container && !isSeries}
            isSeries={isSeries}
          />
        }
        cornerMarks={corners}
        overlayActions={menuTrigger}
        rating={embyEffectiveRating(item)}
        playbackPct={container ? undefined : item.playback_pct}
        title={title}
        subLine={subLine}
      />
    );
  };

  const renderHomeSkeleton = () => (
    <div className="emby-home-container" data-testid="library-loading">
      <div className="emby-home-section">
        <Skeleton size="sm" width="sm" />
        <div className="emby-home-skeleton-views">
          {Array.from({ length: 4 }, (_, i) => (
            <div key={i} className="emby-skeleton-card">
              <Skeleton className="emby-skeleton-backdrop" />
              <Skeleton size="sm" width="55" />
            </div>
          ))}
        </div>
      </div>

      {[0, 1].map((row) => (
        <div key={row} className="emby-home-section">
          <Skeleton size="sm" width="sm" />
          <div className="emby-home-skeleton-posters">
            {Array.from({ length: 6 }, (_, i) => (
              <div key={i} className="emby-skeleton-card">
                <Skeleton className="emby-skeleton-poster" />
                <Skeleton size="sm" width="88" />
                <Skeleton size="xs" width="55" />
              </div>
            ))}
          </div>
        </div>
      ))}
    </div>
  );

  const renderBrowseSkeleton = () => {
    if (mode === 'table') {
      return (
        <div className="panel-body" data-testid="library-loading">
          {[0, 1, 2, 3, 4].map((i) => (
            <Skeleton key={i} size="row" width="full" />
          ))}
        </div>
      );
    }
    if (mode === 'actors') {
      return (
        <div className="emby-actor-grid" data-testid="library-loading">
          {Array.from({ length: 8 }, (_, i) => (
            <div key={i} className="emby-skeleton-actor">
              <Skeleton className="emby-skeleton-circle" />
              <Skeleton size="sm" width="70" />
              <Skeleton size="xs" width="55" />
            </div>
          ))}
        </div>
      );
    }
    const isPoster =
      (mode === 'movies' || (mode === 'folders' && folderPath.length > 0)) &&
      aspect === 'posters';
    return (
      <div
        className={isPoster ? 'emby-poster-grid' : 'emby-backdrop-grid'}
        data-testid="library-loading"
      >
        {Array.from({ length: isPoster ? 8 : 6 }, (_, i) => (
          <div key={i} className="emby-skeleton-card">
            <Skeleton className={isPoster ? 'emby-skeleton-poster' : 'emby-skeleton-backdrop'} />
            <Skeleton size="sm" width="88" />
            <Skeleton size="xs" width="55" />
          </div>
        ))}
      </div>
    );
  };

  const renderUnconfigured = () => (
    <div className="panel-body" data-testid="emby-unconfigured-empty">
      <EmptyState
        icon={<Tv size={20} />}
        title="尚未配置 Emby 实库连接"
        description="配置 Emby 服务地址与 API Key 后，即可在此直接浏览分库片源与海报墙。"
        actions={
          onNavigate ? (
            <Button
              size="sm"
              variant="primary"
              onClick={() => onNavigate('settings', 'emby')}
              data-testid="emby-goto-settings"
            >
              <SettingsIcon size={14} aria-hidden="true" />
              前往 Emby 设置
            </Button>
          ) : undefined
        }
      />
    </div>
  );

  const renderError = (errMsg: string, onRetry: () => void) => (
    <div className="panel-body" data-testid="emby-error-empty">
      <EmptyState
        icon={<Tv size={20} />}
        title="读取 Emby 实库失败"
        description={errMsg}
        actions={
          <>
            <Button size="sm" variant="primary" onClick={onRetry}>
              <RefreshCw size={14} aria-hidden="true" />
              重试连接
            </Button>
            {onNavigate ? (
              <Button
                size="sm"
                onClick={() => onNavigate('settings', 'emby')}
                data-testid="emby-goto-settings"
              >
                <SettingsIcon size={14} aria-hidden="true" />
                检查 Emby 设置
              </Button>
            ) : null}
          </>
        }
      />
    </div>
  );

  let body: ReactNode;
  if (isHomeMode) {
    if (homeReq.loading && !homeData) {
      body = renderHomeSkeleton();
    } else if (homeData?.configured === false) {
      body = renderUnconfigured();
    } else if (homeReq.error) {
      body = renderError(homeReq.error, homeReq.reload);
    } else {
      const homeViews = homeData?.views ?? [];
      const homeResume = homeData?.resume ?? [];
      const homeSections = homeData?.sections ?? [];
      if (homeViews.length === 0 && homeResume.length === 0 && homeSections.length === 0) {
        body = (
          <div className="panel-body">
            <EmptyState
              icon={<Clapperboard size={20} />}
              title="Emby 媒体库暂无内容"
              description="当前 Emby 账号下尚未发现媒体库或可浏览的影片条目。"
              actions={
                <Button size="sm" onClick={homeReq.reload}>
                  <RefreshCw size={14} aria-hidden="true" />
                  重新同步
                </Button>
              }
            />
          </div>
        );
      } else {
        body = (
          <div className="emby-home-container" data-testid="emby-home-view">
            {/* 第一层：媒体库横向入口卡片行 */}
            {homeViews.length > 0 ? (
              <section className="emby-home-section" aria-label="媒体库入口">
                <div className="emby-shelf-head">
                  <h3 className="emby-shelf-title">媒体库</h3>
                  <span className="emby-shelf-count tnum">{homeViews.length} 个分库</span>
                </div>
                <HorizontalShelf
                  label="媒体库"
                  testId="emby-home-views"
                  className="emby-shelf-views"
                >
                  {homeViews.map((v, idx) => (
                    <LibraryViewCard
                      key={v.id}
                      view={v}
                      index={idx}
                      section={sectionByViewId.get(v.id)}
                      menuOpen={Boolean(actionMenu?.isLibraryView && actionMenu.item.id === v.id)}
                      onSelect={enterLibraryView}
                      onOpenMenu={(viewItem, el) => openActionMenu(viewItem, el, true)}
                    />
                  ))}
                </HorizontalShelf>
              </section>
            ) : null}

            {/* 第二层：继续观看 16:9 剧照行（仅在有记录时渲染） */}
            {homeResume.length > 0 ? (
              <section className="emby-home-section" aria-label="继续观看">
                <div className="emby-shelf-head">
                  <h3 className="emby-shelf-title">继续观看</h3>
                  <span className="emby-shelf-count tnum">{homeResume.length} 项</span>
                </div>
                <HorizontalShelf
                  label="继续观看"
                  testId="emby-home-resume"
                  className="emby-shelf-resume"
                >
                  {homeResume.map((item) => (
                    <ResumeCard
                      key={item.id}
                      item={item}
                      selected={activeDetailId === item.id}
                      menuOpen={!actionMenu?.isLibraryView && actionMenu?.item.id === item.id}
                      onOpen={() => onOpenDetail(item, serverUrl)}
                      onOpenMenu={(target, el) => openActionMenu(target, el, false)}
                    />
                  ))}
                </HorizontalShelf>
              </section>
            ) : null}

            {/* 第三层：各媒体库最新内容横向 2:3 海报行 */}
            {homeSections.map((sec) => (
              <section
                key={sec.view_id}
                className="emby-home-section"
                aria-label={`${sec.view_name} 最新内容`}
                data-testid={`emby-home-section-${sec.view_id}`}
              >
                <div className="emby-shelf-head">
                  <button
                    type="button"
                    className="emby-shelf-head-btn"
                    aria-label={`查看 ${sec.view_name} 全部内容（共 ${sec.total} 项）`}
                    onClick={() => enterLibraryView(sec.view_id)}
                  >
                    <span className="emby-shelf-title">{sec.view_name}</span>
                    <span className="emby-shelf-count tnum">{sec.total} 项</span>
                    <ChevronRight size={16} className="emby-shelf-chevron" aria-hidden="true" />
                  </button>
                </div>
                <HorizontalShelf
                  label={sec.view_name}
                  className="emby-shelf-posters"
                >
                  {sec.items.map((item) => (
                    <div key={item.id} className="emby-shelf-poster-slot">
                      {renderTile(item, 'posters', { inShelf: true })}
                    </div>
                  ))}
                </HorizontalShelf>
              </section>
            ))}
          </div>
        );
      }
    }
  } else if (browseReq.loading && items.length === 0) {
    body = renderBrowseSkeleton();
  } else if (browseData?.configured === false) {
    body = renderUnconfigured();
  } else if (browseReq.error) {
    body = renderError(browseReq.error, browseReq.reload);
  } else if (mode === 'actors') {
    if (items.length === 0) {
      body = (
        <div className="panel-body">
          <EmptyState
            icon={<Users size={20} />}
            title="暂无 Emby 演员信息"
            description={
              hasFilters
                ? '当前分库或筛选条件下没有匹配的演员。'
                : '当前 Emby 媒体库中尚未包含演员元数据。'
            }
            actions={
              hasFilters ? (
                <Button size="sm" onClick={resetFilters}>
                  重置筛选
                </Button>
              ) : undefined
            }
          />
        </div>
      );
    } else {
      body = (
        <div className="emby-actor-grid" data-testid="library-actor-grid">
          {items.map((actorItem) => {
            const actorName = (actorItem.name || actorItem.id || '').trim();
            const portraitUrl =
              actorItem.id && actorItem.has_primary !== false
                ? buildEmbyImageUrl(actorItem.id, 'Primary', 420)
                : null;
            const rating = embyEffectiveRating(actorItem);
            const countSuffix =
              typeof actorItem.child_count === 'number' && actorItem.child_count > 0
                ? `（${actorItem.child_count} 部）`
                : '';
            return (
              <button
                key={actorItem.id || actorName}
                type="button"
                role="button"
                tabIndex={0}
                className="emby-actor-card"
                aria-label={`筛选 Emby 演员 ${actorName}${countSuffix}`}
                data-testid={`actor-card-${actorName}`}
                onClick={() => {
                  onActorFilterChange(actorName);
                  onClearQuery();
                  setAlphaFilter('');
                  setMode('movies');
                  setPage(1);
                }}
              >
                <ActorPortrait name={actorName || '?'} imageUrl={portraitUrl} />
                <span className="emby-actor-name" title={actorName}>
                  {actorName}
                </span>
                <div className="emby-actor-stats tnum">
                  {typeof actorItem.child_count === 'number' && actorItem.child_count > 0 ? (
                    <span>{actorItem.child_count} 部</span>
                  ) : (
                    <span>演员</span>
                  )}
                  {actorItem.size ? <span>{formatBytes(actorItem.size)}</span> : null}
                  {rating > 0 ? (
                    <span className="emby-actor-rating">
                      <Star size={11} fill="currentColor" aria-hidden="true" />
                      {rating.toFixed(1)}
                    </span>
                  ) : null}
                </div>
              </button>
            );
          })}
        </div>
      );
    }
  } else if (items.length === 0) {
    body = (
      <div className="panel-body">
        <EmptyState
          icon={<Clapperboard size={20} />}
          title="当前 Emby 筛选下暂无内容"
          description={
            hasFilters ? '尝试切换分库、清除筛选或返回上级目录。' : 'Emby 媒体库中暂无条目。'
          }
          actions={
            hasFilters ? (
              <Button size="sm" onClick={resetFilters}>
                重置筛选
              </Button>
            ) : undefined
          }
        />
      </div>
    );
  } else if (mode === 'table') {
    body = (
      <TableWrap data-testid="library-table">
        <table className="tbl emby-table">
          <thead>
            <tr>
              <th>片名 / 类型</th>
              <th>演职员</th>
              <th>规格 / 体积</th>
              <th>状态</th>
              <th>评分</th>
              <th>路径</th>
              <th className="emby-table-actions-col">操作</th>
            </tr>
          </thead>
          <tbody>
            {items.map((item) => {
              const title = cleanDisplayTitle(item.name || item.original_title, item.id);
              const container = isEmbyContainerItem(item);
              const isSeries = item.type === 'Series';
              const kindLabel = embyItemKindLabel(item);
              const names = Array.isArray(item.actors) ? item.actors : [];
              const rating = embyEffectiveRating(item);
              return (
                <tr
                  key={item.id}
                  role="button"
                  tabIndex={0}
                  className={activeDetailId === item.id ? 'is-selected' : undefined}
                  aria-label={
                    container
                      ? `进入 ${kindLabel} ${title}`
                      : `查看 Emby ${kindLabel} ${title} 详情`
                  }
                  onClick={() => handleOpenItem(item)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' || e.key === ' ') {
                      e.preventDefault();
                      handleOpenItem(item);
                    }
                  }}
                >
                  <td>
                    <InlineRow gap="2" className="u-min-w-0">
                      {isSeries ? (
                        <Tv size={14} aria-hidden="true" />
                      ) : container ? (
                        <Folder size={14} aria-hidden="true" />
                      ) : null}
                      <span className="t-item trunc u-max-w-cell-md">{title}</span>
                      {item.original_title && item.original_title !== title ? (
                        <span className="t-meta mono trunc">{item.original_title}</span>
                      ) : null}
                    </InlineRow>
                  </td>
                  <td className="t-meta">{names.slice(0, 3).join('、') || '—'}</td>
                  <td className="mono tnum u-nowrap">
                    <InlineRow gap="1">
                      {item.quality_tier ? (
                        <span className="badge b-accent">{item.quality_tier}</span>
                      ) : null}
                      {item.video_codec ? <span className="badge">{item.video_codec}</span> : null}
                      <span className="t-meta">
                        {item.size
                          ? formatBytes(item.size)
                          : container && item.child_count
                            ? `${item.child_count} 项`
                            : '—'}
                      </span>
                    </InlineRow>
                  </td>
                  <td>
                    <InlineRow gap="1">
                      {item.watched ? (
                        <span className="badge b-ok">已观看</span>
                      ) : container ? (
                        <span className="badge">{kindLabel}</span>
                      ) : (
                        <span className="badge">未观看</span>
                      )}
                      {item.is_favorite ? <span className="badge b-warn">收藏</span> : null}
                    </InlineRow>
                  </td>
                  <td className="tnum">
                    {rating > 0 ? (
                      <span className="emby-table-rating">
                        <Star size={12} fill="currentColor" aria-hidden="true" />
                        {rating}
                      </span>
                    ) : (
                      <span className="t-meta">—</span>
                    )}
                  </td>
                  <td className="mono t-meta trunc u-max-w-cell-sm" title={item.path || ''}>
                    {item.path || '—'}
                  </td>
                  <td
                    className="emby-table-actions-cell"
                    onClick={(e) => e.stopPropagation()}
                    onKeyDown={(e) => e.stopPropagation()}
                  >
                    <button
                      type="button"
                      className="emby-table-menu-trigger"
                      aria-label={`更多操作：${title}`}
                      aria-haspopup="menu"
                      aria-expanded={!actionMenu?.isLibraryView && actionMenu?.item.id === item.id}
                      data-testid={`emby-table-menu-${item.id}`}
                      onClick={(e) => {
                        e.stopPropagation();
                        openActionMenu(item, e.currentTarget, false);
                      }}
                    >
                      <MoreVertical size={15} aria-hidden="true" />
                    </button>
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </TableWrap>
    );
  } else {
    const effectiveAspect: EmbyAspectMode =
      mode === 'folders' && folderPath.length === 0 ? 'backdrops' : aspect;
    body = (
      <div
        className={effectiveAspect === 'posters' ? 'emby-poster-grid' : 'emby-backdrop-grid'}
        data-testid={
          effectiveAspect === 'posters' ? 'library-poster-grid' : 'library-backdrop-grid'
        }
      >
        {items.map((it) => renderTile(it, effectiveAspect))}
      </div>
    );
  }

  return (
    <>
      {/* Emby 浏览模式条（首页模式保持极简干净；平铺/目录/演员/列表模式显示筛选与排序工具） */}
      {activeConfigured !== false ? (
        <div
          className={`emby-subbar${isHomeMode ? ' is-home' : ''}`}
          data-testid="lib-subbar"
        >
          <div className="emby-subbar-group">
            <div className="seg" role="group" aria-label="Emby 浏览模式">
              {MODE_OPTIONS.map((opt) => (
                <button
                  key={opt.value}
                  type="button"
                  className={mode === opt.value ? 'on' : undefined}
                  aria-pressed={mode === opt.value}
                  data-testid={
                    opt.value === 'home' || opt.value === 'movies' || opt.value === 'folders'
                      ? `emby-mode-${opt.value}`
                      : `lib-mode-${opt.value}`
                  }
                  onClick={() => {
                    if (opt.value === 'home') {
                      goHome();
                      return;
                    }
                    setMode(opt.value);
                    if (opt.value === 'movies' || opt.value === 'actors') setFolderPath([]);
                    setPage(1);
                  }}
                >
                  {opt.label}
                </button>
              ))}
            </div>

            {!isHomeMode && (mode === 'movies' || (mode === 'folders' && folderPath.length > 0)) ? (
              <div className="seg" role="group" aria-label="卡片比例" data-testid="lib-mode-switch">
                <button
                  type="button"
                  className={aspect === 'posters' ? 'on' : undefined}
                  aria-pressed={aspect === 'posters'}
                  data-testid="lib-mode-posters"
                  onClick={() => setAspect('posters')}
                >
                  海报 2:3
                </button>
                <button
                  type="button"
                  className={aspect === 'backdrops' ? 'on' : undefined}
                  aria-pressed={aspect === 'backdrops'}
                  data-testid="lib-mode-backdrops"
                  onClick={() => setAspect('backdrops')}
                >
                  剧照 16:9
                </button>
              </div>
            ) : null}

            {!isHomeMode &&
            (mode === 'movies' ||
              mode === 'actors' ||
              (mode === 'table' && !inFolderContext)) &&
            views.length > 0 ? (
              <>
                <span className="emby-subbar-divider" aria-hidden="true" />
                <div
                  className="emby-views-inline"
                  role="group"
                  aria-label="Emby 媒体分库"
                  data-testid="emby-views-bar"
                >
                  <Chip
                    active={parentId === ''}
                    aria-label="全部 Emby 分库"
                    data-testid="emby-view-all"
                    onClick={() => {
                      setParentId('');
                      setGenre('');
                      setPage(1);
                    }}
                  >
                    全部
                  </Chip>
                  {views.map((v) => (
                    <Chip
                      key={v.id}
                      active={parentId === v.id}
                      aria-label={`Emby 分库 ${v.name}`}
                      data-testid={`emby-view-${v.id}`}
                      onClick={() => {
                        setParentId(parentId === v.id ? '' : v.id);
                        setGenre('');
                        setPage(1);
                      }}
                    >
                      {v.name}
                    </Chip>
                  ))}
                </div>
              </>
            ) : null}
          </div>

          {!isHomeMode || activeConfigured === true ? (
            <div className="emby-subbar-tools">
              {!isHomeMode ? (
                <>
                  {actorFilter ? (
                    <button
                      type="button"
                      className="emby-actor-active-chip"
                      aria-label={`清除演员筛选 ${actorFilter}`}
                      data-testid="active-actor-chip"
                      onClick={() => {
                        onActorFilterChange('');
                        setPage(1);
                      }}
                    >
                      <span>演员: {actorFilter}</span>
                      <X size={12} aria-hidden="true" />
                    </button>
                  ) : null}

                  {apiMode === 'movies' ? (
                    <>
                      <select
                        className="input emby-filter-select"
                        aria-label="观看与收藏筛选"
                        data-testid="emby-status-filter"
                        value={statusFilter}
                        onChange={(e) => {
                          setStatusFilter(e.target.value);
                          setPage(1);
                        }}
                      >
                        {WATCH_FILTER_OPTIONS.map((opt) => (
                          <option key={opt.value || 'all'} value={opt.value}>
                            {opt.label}
                          </option>
                        ))}
                      </select>

                      <select
                        className="input emby-filter-select"
                        aria-label="按类型筛选"
                        data-testid="emby-genre-filter"
                        value={genre}
                        disabled={genreResult.loading}
                        onChange={(e) => {
                          setGenre(e.target.value);
                          setPage(1);
                        }}
                      >
                        <option value="">{genreResult.loading ? '读取类型中…' : '全部类型'}</option>
                        {genre && !genres.includes(genre) && <option value={genre}>{genre}</option>}
                        {genres.map((g) => (
                          <option key={g} value={g}>
                            {g}
                          </option>
                        ))}
                      </select>
                      {genreResult.error && (
                        <Button size="sm" onClick={genreResult.reload}>
                          重试读取类型
                        </Button>
                      )}
                    </>
                  ) : null}

                  {mode !== 'actors' ? (
                    <>
                      <select
                        className="input emby-filter-select"
                        aria-label="排序字段"
                        data-testid="emby-sort-select"
                        value={sortBy}
                        onChange={(e) => {
                          setSortBy(e.target.value);
                          setPage(1);
                        }}
                      >
                        {SORT_OPTIONS.map((opt) => (
                          <option key={opt.value} value={opt.value}>
                            {opt.label}
                          </option>
                        ))}
                      </select>

                      <Button
                        size="sm"
                        aria-label={sortOrder === 'Descending' ? '切换为升序' : '切换为降序'}
                        data-testid="emby-sort-order"
                        onClick={() => {
                          setSortOrder((o) => (o === 'Descending' ? 'Ascending' : 'Descending'));
                          setPage(1);
                        }}
                      >
                        {sortOrder === 'Descending' ? (
                          <ArrowDownWideNarrow size={14} aria-hidden="true" />
                        ) : (
                          <ArrowUpNarrowWide size={14} aria-hidden="true" />
                        )}
                        {sortOrder === 'Descending' ? '降序' : '升序'}
                      </Button>
                    </>
                  ) : null}
                </>
              ) : null}

              {activeConfigured === true ? (
                <Button
                  size="sm"
                  loading={scanningEmby}
                  disabled={scanningEmby}
                  data-testid="emby-scan-library-btn"
                  aria-label={parentId ? '扫描当前 Emby 分库' : '扫描 Emby 媒体库'}
                  title={
                    parentId && selectedViewName
                      ? `触发 Emby 扫描分库「${selectedViewName}」`
                      : '触发 Emby 全库扫描刷新'
                  }
                  onClick={() => void handleScanEmbyLibrary()}
                >
                  {!scanningEmby ? <ScanLine size={14} aria-hidden="true" /> : null}
                  扫描 Emby 库
                </Button>
              ) : null}
            </div>
          ) : null}
        </div>
      ) : null}

      {/* 分库/搜索返回首页上下文条（从首页点击分库卡片或搜索进入影片模式时提供一键返回首页） */}
      {!isHomeMode && activeConfigured !== false && mode === 'movies' && (selectedViewName || query) ? (
        <div className="emby-context-bar" data-testid="emby-context-bar">
          <Button
            size="sm"
            variant="ghost"
            onClick={goHome}
            data-testid="emby-back-home"
          >
            <ArrowLeft size={14} aria-hidden="true" />
            返回首页
          </Button>
          {selectedViewName ? (
            <span className="emby-context-current">
              <ChevronRight size={13} className="emby-crumb-sep" aria-hidden="true" />
              <span>{selectedViewName}</span>
            </span>
          ) : null}
          {query ? (
            <span className="emby-context-query">
              搜索：“{query}”
            </span>
          ) : null}
        </div>
      ) : null}

      {/* 文件夹面包屑条（在文件夹模式，或下钻文件夹后切换到列表模式时均保留目录上下文） */}
      {!isHomeMode &&
      activeConfigured !== false &&
      (mode === 'folders' || (mode === 'table' && inFolderContext)) ? (
        <nav
          className="emby-breadcrumbs"
          aria-label="Emby 文件夹路径"
          data-testid="emby-folder-breadcrumbs"
        >
          {folderPath.length > 0 ? (
            <Button
              size="sm"
              variant="ghost"
              onClick={() => {
                setFolderPath((prev) => prev.slice(0, -1));
                setPage(1);
              }}
            >
              <ArrowLeft size={14} aria-hidden="true" />
              返回上级
            </Button>
          ) : null}
          <button
            type="button"
            className={`emby-crumb-btn${folderPath.length === 0 ? ' is-current' : ''}`}
            onClick={() => {
              setFolderPath([]);
              setPage(1);
            }}
          >
            我的媒体
          </button>
          {folderPath.map((crumb, idx) => {
            const isCurrent = idx === folderPath.length - 1;
            return (
              <span key={crumb.id} className="u-inline-flex u-items-center u-gap-1">
                <ChevronRight size={13} className="emby-crumb-sep" aria-hidden="true" />
                <button
                  type="button"
                  className={`emby-crumb-btn${isCurrent ? ' is-current' : ''}`}
                  onClick={() => {
                    setFolderPath((prev) => prev.slice(0, idx + 1));
                    setPage(1);
                  }}
                >
                  {crumb.name}
                </button>
              </span>
            );
          })}
          {folderPath.length > 0 ? (() => {
            const currentCrumb = folderPath[folderPath.length - 1]!;
            const currentCrumbItem: EmbyBrowseItem = currentCrumb.item ?? {
              id: currentCrumb.id,
              name: currentCrumb.name,
              type: currentCrumb.type,
              is_folder: true,
            };
            const isCollectionCrumb =
              currentCrumb.type === 'CollectionFolder' ||
              currentCrumb.type === 'UserView';
            return (
              <div className="emby-crumb-actions" data-testid="emby-crumb-actions">
                {isCollectionCrumb ? (
                  <Button
                    size="sm"
                    loading={scanningEmby}
                    disabled={scanningEmby}
                    data-testid="emby-crumb-scan-btn"
                    onClick={() =>
                      void handleScanSingleLibrary(currentCrumb.id, currentCrumb.name)
                    }
                  >
                    {!scanningEmby ? <ScanLine size={13} aria-hidden="true" /> : null}
                    扫描刷新此分库
                  </Button>
                ) : (
                  <>
                    <Button
                      size="sm"
                      data-testid="emby-crumb-refresh-btn"
                      onClick={() => setRefreshModalItem(currentCrumbItem)}
                    >
                      <RefreshCw size={13} aria-hidden="true" />
                      刷新元数据
                    </Button>
                    <Button
                      size="sm"
                      data-testid="emby-crumb-detail-btn"
                      onClick={() => onOpenDetail(currentCrumbItem, serverUrl)}
                    >
                      <Info size={13} aria-hidden="true" />
                      详情
                    </Button>
                    {isEmbyDeletableItem(currentCrumbItem) ? (
                      <Button
                        size="sm"
                        className="btn-danger"
                        data-testid="emby-crumb-delete-btn"
                        onClick={() => setDeleteModalItem(currentCrumbItem)}
                      >
                        <Trash2 size={13} aria-hidden="true" />
                        {embyDeleteActionLabel(currentCrumbItem, 'crumb')}
                      </Button>
                    ) : null}
                  </>
                )}
                {mode === 'table' && inFolderContext ? (
                  <button
                    type="button"
                    className="emby-actor-active-chip"
                    aria-label="退出当前文件夹"
                    data-testid="emby-exit-folder"
                    onClick={() => {
                      setFolderPath([]);
                      setPage(1);
                    }}
                  >
                    <span>退出目录</span>
                    <X size={12} aria-hidden="true" />
                  </button>
                ) : null}
              </div>
            );
          })() : null}
        </nav>
      ) : null}

      {/* A-Z & # 字母索引条（首页模式隐藏） */}
      {!isHomeMode && activeConfigured === true && apiMode !== 'folders' ? (
        <div
          className="emby-alpha-bar"
          role="group"
          aria-label="首字母快速筛选"
          data-testid="emby-alpha-bar"
        >
          {ALPHA_KEYS.map((letter) => {
            const active = alphaFilter === letter;
            return (
              <button
                key={letter}
                type="button"
                className={`emby-alpha-btn${active ? ' on' : ''}`}
                aria-pressed={active}
                data-testid={`emby-alpha-${letter === '#' ? 'hash' : letter}`}
                onClick={() => {
                  setAlphaFilter((prev) => (prev === letter ? '' : letter));
                  setPage(1);
                }}
              >
                {letter}
              </button>
            );
          })}
        </div>
      ) : null}

      <div aria-busy={activeLoading}>{body}</div>
      {!isHomeMode ? <LibraryPager page={page} total={browseTotal} onChange={setPage} /> : null}

      {actionMenu ? (
        <EmbyActionMenuPortal
          menu={actionMenu}
          serverUrl={serverUrl}
          busy={quickBusyId === actionMenu.item.id || scanningEmby}
          onClose={closeActionMenu}
          onEnter={(target, isView) => {
            if (isView) enterLibraryView(target.id);
            else handleOpenItem(target);
          }}
          onInspect={(target) => onOpenDetail(target, serverUrl)}
          onScanLibrary={(libId, libName) => void handleScanSingleLibrary(libId, libName)}
          onTogglePlayed={(target) => void handleQuickTogglePlayed(target)}
          onToggleFavorite={(target) => void handleQuickToggleFavorite(target)}
          onOpenRefresh={(target) => setRefreshModalItem(target)}
          onOpenDelete={(target) => setDeleteModalItem(target)}
        />
      ) : null}

      <EmbyRefreshMetadataModal
        open={refreshModalItem !== null}
        item={refreshModalItem}
        onClose={() => setRefreshModalItem(null)}
        onRefreshed={handleModalRefreshed}
      />

      <EmbyDeleteItemModal
        open={deleteModalItem !== null}
        item={deleteModalItem}
        onClose={() => setDeleteModalItem(null)}
        onDeleted={handleModalDeleted}
      />
    </>
  );
}
