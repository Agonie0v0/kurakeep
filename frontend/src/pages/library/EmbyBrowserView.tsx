import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  ArrowDownWideNarrow,
  ArrowLeft,
  ArrowUpNarrowWide,
  Check,
  ChevronRight,
  Clapperboard,
  Folder,
  Heart,
  RefreshCw,
  Settings as SettingsIcon,
  Star,
  Tv,
  Users,
  X,
} from 'lucide-react';
import {
  ActorPortrait,
  ArtCoverSources,
  MediaTile,
  embyCoverSources,
} from '../../components/HistoryDetailDrawer';
import {
  Button,
  Chip,
  EmptyState,
  InlineRow,
  Skeleton,
  TableWrap,
} from '../../components/ui';
import { api, buildEmbyImageUrl } from '../../lib/api';
import { formatBytes } from '../../lib/format';
import type {
  EmbyBrowseItem,
  EmbyBrowseMode,
  EmbyLibraryView,
  NavPage,
} from '../../types/api';

type EmbyTabMode = 'movies' | 'folders' | 'actors' | 'table';
type EmbyAspectMode = 'posters' | 'backdrops';

const PAGE_SIZE = 24;

const MODE_OPTIONS: ReadonlyArray<{ value: EmbyTabMode; label: string }> = [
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

const FOLDER_TYPES = new Set([
  'Folder',
  'CollectionFolder',
  'BoxSet',
  'UserView',
  'Series',
  'Season',
]);

export function embyEffectiveRating(item: EmbyBrowseItem): number {
  if ((item.user_rating ?? 0) > 0) return item.user_rating!;
  if ((item.community_rating ?? 0) > 0) return Number(item.community_rating!.toFixed(1));
  return 0;
}

function isEmbyFolder(item: EmbyBrowseItem): boolean {
  return Boolean(item.is_folder) || (item.type ? FOLDER_TYPES.has(item.type) : false);
}

interface FolderCrumb {
  id: string;
  name: string;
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
}: EmbyBrowserViewProps) {
  const [mode, setMode] = useState<EmbyTabMode>('movies');
  const [aspect, setAspect] = useState<EmbyAspectMode>('posters');
  const [parentId, setParentId] = useState<string>('');
  const [folderPath, setFolderPath] = useState<FolderCrumb[]>([]);
  const [sortBy, setSortBy] = useState<string>('DateCreated');
  const [sortOrder, setSortOrder] = useState<'Descending' | 'Ascending'>('Descending');
  const [statusFilter, setStatusFilter] = useState<string>('');
  const [genre, setGenre] = useState<string>('');
  const [alphaFilter, setAlphaFilter] = useState<string>('');
  const [page, setPage] = useState<number>(1);

  const [configured, setConfigured] = useState<boolean | null>(null);
  const [serverUrl, setServerUrl] = useState<string>('');
  const [views, setViews] = useState<EmbyLibraryView[]>([]);
  const [genres, setGenres] = useState<string[]>([]);
  const [items, setItems] = useState<EmbyBrowseItem[]>([]);
  const [total, setTotal] = useState<number>(0);
  const [loading, setLoading] = useState<boolean>(true);
  const [error, setError] = useState<string | null>(null);

  const reqSeqRef = useRef(0);
  const prevActorRef = useRef(actorFilter);
  const onSummaryRef = useRef(onSummaryChange);
  onSummaryRef.current = onSummaryChange;

  useEffect(() => {
    if (actorFilter && actorFilter !== prevActorRef.current) {
      setPage(1);
      setMode((cur) => (cur === 'actors' || cur === 'folders' ? 'movies' : cur));
    }
    prevActorRef.current = actorFilter;
  }, [actorFilter]);

  useEffect(() => {
    setPage(1);
  }, [query]);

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

  const loadLibrary = useCallback(async () => {
    const seq = ++reqSeqRef.current;
    setLoading(true);
    setError(null);
    try {
      const res = await api.browseEmbyLibrary({
        mode: apiMode,
        parent_id: effectiveParentId,
        q: query || undefined,
        sort_by:
          apiMode === 'actors'
            ? undefined
            : apiMode === 'folders' && sortBy === 'DateCreated'
              ? undefined
              : sortBy,
        sort_order:
          apiMode === 'actors'
            ? undefined
            : apiMode === 'folders' && sortBy === 'DateCreated'
              ? undefined
              : sortOrder,
        filter: apiMode === 'movies' ? statusFilter || undefined : undefined,
        genre: apiMode === 'movies' ? genre || undefined : undefined,
        name_starts_with:
          apiMode === 'movies' || apiMode === 'actors'
            ? alphaFilter || undefined
            : undefined,
        person: apiMode === 'movies' ? actorFilter || undefined : undefined,
        limit: PAGE_SIZE,
        start: (page - 1) * PAGE_SIZE,
      });
      if (seq !== reqSeqRef.current) return;
      setConfigured(res.configured);
      if (res.server_url) setServerUrl(res.server_url);
      setViews(Array.isArray(res.views) ? res.views : []);
      setItems(Array.isArray(res.items) ? res.items : []);
      setTotal(res.total ?? 0);
    } catch (err) {
      if (seq !== reqSeqRef.current) return;
      setError(err instanceof Error ? err.message : '连接 Emby 失败');
    } finally {
      if (seq === reqSeqRef.current) setLoading(false);
    }
  }, [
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
  ]);

  useEffect(() => {
    void loadLibrary();
  }, [loadLibrary]);

  useEffect(() => {
    if (configured === false || apiMode !== 'movies') return;
    let cancelled = false;
    void api
      .getEmbyGenres(parentId || undefined)
      .then((res) => {
        if (cancelled || !res.configured) return;
        const list = Array.isArray(res.items) ? res.items : [];
        setGenres(list);
        if (genre && !list.includes(genre)) setGenre('');
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [configured, apiMode, parentId, genre]);

  const countText = useMemo(() => {
    if (configured === false) return '未配置';
    if (mode === 'actors') return `${total} 位演员`;
    return `${total} 项`;
  }, [configured, mode, total]);

  useEffect(() => {
    onSummaryRef.current?.({
      configured,
      total,
      countText,
      loading,
      serverUrl,
    });
  }, [configured, total, countText, loading, serverUrl]);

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

  const handleOpenItem = (item: EmbyBrowseItem) => {
    if (isEmbyFolder(item)) {
      setFolderPath((prev) => [...prev, { id: item.id, name: item.name || item.id }]);
      setMode((cur) => (cur === 'table' ? 'table' : 'folders'));
      setPage(1);
      return;
    }
    onOpenDetail(item, serverUrl);
  };

  const renderTile = (item: EmbyBrowseItem, forcedVariant?: EmbyAspectMode) => {
    const folder = isEmbyFolder(item);
    const tileVariant: 'poster' | 'backdrop' =
      forcedVariant === 'backdrops' || (mode === 'folders' && folderPath.length === 0)
        ? 'backdrop'
        : 'poster';
    const title = item.name || item.original_title || item.id;
    const code =
      item.original_title && item.original_title !== item.name ? item.original_title : '';
    const spec = item.quality_tier || (item.size ? formatBytes(item.size) : '');
    const subLine = folder
      ? [
          item.type === 'CollectionFolder' ? '我的媒体' : '文件夹',
          typeof item.child_count === 'number' ? `${item.child_count} 项` : '',
        ]
          .filter(Boolean)
          .join(' · ')
      : tileVariant === 'poster'
        ? [
            code,
            item.production_year ? String(item.production_year) : '',
            item.runtime_minutes ? `${item.runtime_minutes} 分钟` : '',
            spec,
          ]
            .filter(Boolean)
            .join(' · ') || 'Emby'
        : [
            (Array.isArray(item.actors) ? item.actors : []).slice(0, 2).join('、'),
            code,
            item.size ? formatBytes(item.size) : '',
          ]
            .filter(Boolean)
            .join(' · ') || 'Emby';

    const leftBadge = folder
      ? typeof item.child_count === 'number'
        ? `${item.child_count} 项`
        : '文件夹'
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

    return (
      <MediaTile
        key={item.id}
        variant={tileVariant}
        selected={activeDetailId === item.id}
        isFolder={folder}
        testId={
          folder
            ? `emby-folder-card-${item.id}`
            : tileVariant === 'poster'
              ? `emby-poster-card-${item.id}`
              : `emby-backdrop-card-${item.id}`
        }
        ariaLabel={
          folder
            ? `打开 Emby 文件夹 ${title}`
            : `查看 Emby 影片 ${title} ${tileVariant === 'poster' ? '详情' : '剧照与详情'}`
        }
        onOpen={() => handleOpenItem(item)}
        cover={
          <ArtCoverSources
            sources={embyCoverSources(item, tileVariant, 420)}
            alt={title}
            seed={item.id}
            code={item.original_title || item.name || 'Emby'}
            variant={tileVariant}
            codeSize={tileVariant === 'poster' ? 'sm' : 'md'}
          />
        }
        cornerMarks={corners}
        rating={embyEffectiveRating(item)}
        playbackPct={folder ? undefined : item.playback_pct}
        title={title}
        subLine={subLine}
      />
    );
  };

  const renderSkeleton = () => {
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

  let body;
  if (loading && items.length === 0) {
    body = renderSkeleton();
  } else if (configured === false) {
    body = (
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
  } else if (error) {
    body = (
      <div className="panel-body" data-testid="emby-error-empty">
        <EmptyState
          icon={<Tv size={20} />}
          title="读取 Emby 实库失败"
          description={error}
          actions={
            <>
              <Button size="sm" variant="primary" onClick={() => void loadLibrary()}>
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
            </tr>
          </thead>
          <tbody>
            {items.map((item) => {
              const title = item.name || item.original_title || item.id;
              const folder = isEmbyFolder(item);
              const names = Array.isArray(item.actors) ? item.actors : [];
              const rating = embyEffectiveRating(item);
              return (
                <tr
                  key={item.id}
                  role="button"
                  tabIndex={0}
                  className={activeDetailId === item.id ? 'is-selected' : undefined}
                  aria-label={folder ? `打开文件夹 ${title}` : `查看 Emby 影片 ${title} 详情`}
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
                      {folder ? <Folder size={14} aria-hidden="true" /> : null}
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
                        {item.size ? formatBytes(item.size) : folder && item.child_count ? `${item.child_count} 项` : '—'}
                      </span>
                    </InlineRow>
                  </td>
                  <td>
                    <InlineRow gap="1">
                      {item.watched ? (
                        <span className="badge b-ok">已观看</span>
                      ) : folder ? (
                        <span className="badge">目录</span>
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

  const totalPages = Math.max(1, Math.ceil(total / PAGE_SIZE));
  const showPagination = configured === true && !error && total > 0;

  return (
    <>
      {/* Emby 浏览模式条 & 分库快捷胶囊 + 筛选排序条 */}
      {configured !== false ? (
        <div className="emby-subbar" data-testid="lib-subbar">
          <div className="emby-subbar-group">
            <div className="seg" role="group" aria-label="Emby 浏览模式">
              {MODE_OPTIONS.map((opt) => (
                <button
                  key={opt.value}
                  type="button"
                  className={mode === opt.value ? 'on' : undefined}
                  aria-pressed={mode === opt.value}
                  data-testid={
                    opt.value === 'movies' || opt.value === 'folders'
                      ? `emby-mode-${opt.value}`
                      : `lib-mode-${opt.value}`
                  }
                  onClick={() => {
                    setMode(opt.value);
                    setPage(1);
                  }}
                >
                  {opt.label}
                </button>
              ))}
            </div>

            {mode === 'movies' || (mode === 'folders' && folderPath.length > 0) ? (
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

            {(mode === 'movies' ||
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

          <div className="emby-subbar-tools">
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

            {mode === 'movies' ? (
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
                  onChange={(e) => {
                    setGenre(e.target.value);
                    setPage(1);
                  }}
                >
                  <option value="">全部类型</option>
                  {genres.map((g) => (
                    <option key={g} value={g}>
                      {g}
                    </option>
                  ))}
                </select>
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
          </div>
        </div>
      ) : null}

      {/* 文件夹面包屑条（在文件夹模式，或下钻文件夹后切换到列表模式时均保留目录上下文） */}
      {configured !== false &&
      (mode === 'folders' || (mode === 'table' && inFolderContext)) ? (
        <nav className="emby-breadcrumbs" aria-label="Emby 文件夹路径" data-testid="emby-folder-breadcrumbs">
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
          {mode === 'table' && inFolderContext ? (
            <button
              type="button"
              className="emby-actor-active-chip u-ml-auto"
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
        </nav>
      ) : null}

      {/* A-Z & # 字母索引条 */}
      {configured === true && (mode === 'movies' || mode === 'actors') ? (
        <div className="emby-alpha-bar" role="group" aria-label="首字母快速筛选" data-testid="emby-alpha-bar">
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

      <div>{body}</div>

      {showPagination ? (
        <div className="toolbar is-bordered-top" data-testid="library-pagination">
          <span className="t-meta tnum">
            共 {total} 条 · 第 {page} / {totalPages} 页
          </span>
          <div className="row-act">
            <Button
              size="sm"
              disabled={page <= 1 || loading}
              aria-label="上一页"
              onClick={() => setPage((p) => Math.max(1, p - 1))}
            >
              上一页
            </Button>
            <Button
              size="sm"
              disabled={page >= totalPages || loading}
              aria-label="下一页"
              onClick={() => setPage((p) => Math.min(totalPages, p + 1))}
            >
              下一页
            </Button>
          </div>
        </div>
      ) : null}
    </>
  );
}
