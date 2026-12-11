import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import {
  Check,
  ChevronLeft,
  ChevronRight,
  Clapperboard,
  Download,
  Play,
  RefreshCw,
  Settings as SettingsIcon,
  Star,
  Tv,
  Users,
  X,
} from 'lucide-react';
import {
  ArtCoverSources,
  HistoryDetailDrawer,
  MediaCover,
  embyCoverSources,
  yearFromMedia,
} from '../components/HistoryDetailDrawer';
import { useToast } from '../components/Toast';
import {
  Button,
  Chip,
  EmptyState,
  InlineRow,
  PageHeader,
  SearchInput,
  Skeleton,
  TableWrap,
  artIndexFor,
} from '../components/ui';
import { api, buildCnCoverUrl, buildEmbyImageUrl, resolveScrapeImageUrl } from '../lib/api';
import { useCategories, type CategoryMeta } from '../lib/categories';
import { actionLabel, formatBytes, isTruthyFlag, safeParseJsonArray } from '../lib/format';
import type {
  ActorStat,
  EmbyBrowseItem,
  EmbyLibraryView,
  HistoryItem,
  LibraryCountItem,
  NavPage,
} from '../types/api';
import '../styles/emby-library.css';

export interface LibraryPageProps {
  initialActor?: string;
  initialQuery?: string;
  /** 存在时自动拉取该条入库记录并打开详情抽屉 */
  focusHistoryId?: number;
  /** 可选：用于空态跳转「前往待整理」或「前往 Emby 设置」 */
  onNavigate?: (page: NavPage, subTab?: string) => void;
}

type DataSource = 'kurakeep' | 'emby';
type ViewMode = 'posters' | 'backdrops' | 'actors' | 'table';
type MediaFilter = string;
type SuffixFilter = '' | 'C' | 'U';
type QualityFilter = '' | '4K' | '1080p' | '720p' | 'SD';

const PAGE_SIZE = 24;

const SOURCE_OPTIONS: ReadonlyArray<{ value: DataSource; label: string }> = [
  { value: 'kurakeep', label: 'KuraKeep 入库' },
  { value: 'emby', label: 'Emby 实库' },
];

const VIEW_OPTIONS: ReadonlyArray<{ value: ViewMode; label: string }> = [
  { value: 'posters', label: '海报墙 2:3' },
  { value: 'backdrops', label: '剧照 16:9' },
  { value: 'actors', label: '演员' },
  { value: 'table', label: '表格' },
];

const QUALITY_OPTIONS = [
  ['', '全部画质'],
  ['4K', '4K'],
  ['1080p', '1080p'],
  ['720p', '720p'],
  ['SD', 'SD'],
] as const;

const ACTION_OPTIONS = [
  ['ingested', '仅入库成功'],
  ['', '全部动作（含试运行）'],
  ['review', '待确认'],
  ['skipped', '已跳过'],
  ['dismissed', '已忽略'],
  ['error', '异常'],
] as const;

function embyEffectiveRating(item: EmbyBrowseItem): number {
  if ((item.user_rating ?? 0) > 0) return item.user_rating!;
  if ((item.community_rating ?? 0) > 0) return Number(item.community_rating!.toFixed(1));
  return 0;
}

function MediaTile({
  variant,
  selected = false,
  testId,
  ariaLabel,
  onOpen,
  cover,
  cornerMarks,
  rating,
  title,
  subLine,
}: {
  variant: 'poster' | 'backdrop';
  selected?: boolean;
  testId: string;
  ariaLabel: string;
  onOpen: () => void;
  cover: ReactNode;
  cornerMarks?: ReactNode;
  rating: number;
  title: string;
  subLine: string;
}) {
  const isPoster = variant === 'poster';
  const baseClass = isPoster ? 'emby-poster-card' : 'emby-backdrop-card';
  return (
    <button
      type="button"
      role="button"
      tabIndex={0}
      className={selected ? `${baseClass} is-selected` : baseClass}
      aria-label={ariaLabel}
      data-testid={testId}
      onClick={onOpen}
    >
      <div className={isPoster ? 'emby-poster-frame' : 'emby-backdrop-frame'}>
        {cover}
        {cornerMarks}
        <div className="emby-poster-overlay" aria-hidden="true">
          <span className="emby-poster-play">
            <Play size={18} fill="currentColor" />
          </span>
          {rating > 0 ? <span className="emby-poster-rating tnum">★ {rating}</span> : null}
        </div>
      </div>
      <div className="emby-poster-info">
        <div className={isPoster ? 'emby-poster-title' : 'emby-backdrop-title'} title={title}>
          {title}
        </div>
        <div className={`${isPoster ? 'emby-poster-sub' : 'emby-backdrop-sub'} tnum`}>{subLine}</div>
      </div>
    </button>
  );
}

function ActorTile({
  name,
  count,
  totalSize,
  avgRating,
  imageUrl,
  ariaLabel,
  onSelect,
}: {
  name: string;
  count: number;
  totalSize: number;
  avgRating: number;
  imageUrl: string | null;
  ariaLabel: string;
  onSelect: () => void;
}) {
  return (
    <button
      type="button"
      role="button"
      tabIndex={0}
      className="emby-actor-card"
      aria-label={ariaLabel}
      data-testid={`actor-card-${name}`}
      onClick={onSelect}
    >
      <ActorPortrait name={name} imageUrl={imageUrl} />
      <span className="emby-actor-name" title={name}>
        {name}
      </span>
      <div className="emby-actor-stats tnum">
        <span>{count} 部</span>
        <span>{formatBytes(totalSize)}</span>
        {avgRating > 0 ? (
          <span className="emby-actor-rating">
            <Star size={11} fill="currentColor" aria-hidden="true" />
            {avgRating.toFixed(1)}
          </span>
        ) : null}
      </div>
    </button>
  );
}

function embyStatusBadge(status?: string) {
  if (!status) return null;
  if (status === 'synced') return <span className="badge b-ok">Emby 已同步</span>;
  if (status === 'missing') return <span className="badge b-danger">Emby 未匹配</span>;
  if (status === 'pending') return <span className="badge b-warn">Emby 待同步</span>;
  return <span className="badge">{status}</span>;
}

function ActorPortrait({
  name,
  imageUrl,
}: {
  name: string;
  imageUrl: string | null;
}) {
  const [loaded, setLoaded] = useState(false);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    setLoaded(false);
    setFailed(false);
  }, [imageUrl]);

  return (
    <div className={`emby-actor-portrait art-${artIndexFor(name)}`}>
      {imageUrl && !failed ? (
        <img
          src={imageUrl}
          alt={name}
          loading="lazy"
          referrerPolicy="no-referrer"
          className={`emby-actor-portrait-img${loaded ? ' is-loaded' : ''}`}
          onLoad={() => setLoaded(true)}
          onError={() => {
            setLoaded(false);
            setFailed(true);
          }}
        />
      ) : null}
      {!loaded ? (
        <span className="emby-actor-initial" aria-hidden="true">
          {name.slice(0, 1)}
        </span>
      ) : null}
    </div>
  );
}

function SkeletonView({ view }: { view: ViewMode }) {
  if (view === 'table') {
    return (
      <div className="panel-body" data-testid="library-loading">
        {[0, 1, 2, 3, 4].map((i) => (
          <Skeleton key={i} size="row" width="full" />
        ))}
      </div>
    );
  }
  if (view === 'actors') {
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
  const poster = view === 'posters';
  return (
    <div
      className={poster ? 'emby-poster-grid' : 'emby-backdrop-grid'}
      data-testid="library-loading"
    >
      {Array.from({ length: poster ? 8 : 6 }, (_, i) => (
        <div key={i} className="emby-skeleton-card">
          <Skeleton className={poster ? 'emby-skeleton-poster' : 'emby-skeleton-backdrop'} />
          <Skeleton size="sm" width="88" />
          <Skeleton size="xs" width="55" />
        </div>
      ))}
    </div>
  );
}

export function LibraryPage({
  initialActor = '',
  initialQuery = '',
  focusHistoryId,
  onNavigate,
}: LibraryPageProps) {
  const toast = useToast();

  // 数据源与视图模式
  const [source, setSource] = useState<DataSource>('kurakeep');
  const [view, setView] = useState<ViewMode>('posters');

  // 搜索防抖
  const [queryInput, setQueryInput] = useState(initialQuery);
  const [appliedQuery, setAppliedQuery] = useState(initialQuery);

  // KuraKeep 入库筛选与数据
  const [mediaType, setMediaType] = useState<MediaFilter>('');
  const [suffix, setSuffix] = useState<SuffixFilter>('');
  const [quality, setQuality] = useState<QualityFilter>('');
  const [minRating, setMinRating] = useState<number>(0);
  const [selectedTag, setSelectedTag] = useState<string>('');
  const [linkStatus, setLinkStatus] = useState<string>('');
  const [embyStatus, setEmbyStatus] = useState<string>('');
  const [suspectOnly, setSuspectOnly] = useState(false);
  const [action, setAction] = useState<string>('ingested');
  const [actor, setActor] = useState(initialActor);
  const [page, setPage] = useState(1);
  const [items, setItems] = useState<HistoryItem[]>([]);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(true);

  // 媒体库摘要（演员墙 / 标签 / 画质计数 / 总入库数）
  const [actorStats, setActorStats] = useState<ActorStat[]>([]);
  const [summaryTags, setSummaryTags] = useState<LibraryCountItem[]>([]);
  const [qualityCounts, setQualityCounts] = useState<Record<string, number>>({});
  const [ingestedTotal, setIngestedTotal] = useState<number | null>(null);

  // Emby 实库筛选与数据
  const [embyConfigured, setEmbyConfigured] = useState<boolean | null>(null);
  const [embyServerUrl, setEmbyServerUrl] = useState<string>('');
  const [embyViews, setEmbyViews] = useState<EmbyLibraryView[]>([]);
  const [embyParentId, setEmbyParentId] = useState<string>('');
  const [embyItems, setEmbyItems] = useState<EmbyBrowseItem[]>([]);
  const [embyTotal, setEmbyTotal] = useState(0);
  const [embyPage, setEmbyPage] = useState(1);
  const [embyActor, setEmbyActor] = useState('');
  const [embyLoading, setEmbyLoading] = useState(false);
  const [embyError, setEmbyError] = useState<string | null>(null);

  // 详情抽屉 & 封面刷新
  const { categories, getMeta } = useCategories();
  const [drawerItem, setDrawerItem] = useState<HistoryItem | null>(null);
  const [drawerEmbyItem, setDrawerEmbyItem] = useState<EmbyBrowseItem | null>(null);
  const [coverBusts, setCoverBusts] = useState<Record<number, number>>({});

  const reqSeq = useRef(0);
  const embySeq = useRef(0);

  // 概览或搜索跳转同步外部 props
  useEffect(() => {
    setActor(initialActor);
    setQueryInput(initialQuery);
    setAppliedQuery(initialQuery);
    setPage(1);
    setEmbyPage(1);
  }, [initialActor, initialQuery]);

  // 搜索防抖
  useEffect(() => {
    const trimmed = queryInput.trim();
    if (trimmed === appliedQuery) return;
    const timer = window.setTimeout(() => {
      setPage(1);
      setEmbyPage(1);
      setAppliedQuery(trimmed);
    }, 280);
    return () => window.clearTimeout(timer);
  }, [queryInput, appliedQuery]);

  // 静默读取 Emby 配置地址（保证在 KuraKeep 入库抽屉中也能「在 Emby 中打开」）
  useEffect(() => {
    let cancelled = false;
    void api
      .getConfig()
      .then((cfg) => {
        if (!cancelled && cfg.emby?.base_url) {
          setEmbyServerUrl(cfg.emby.base_url);
        }
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, []);

  const loadSummary = useCallback(async () => {
    try {
      const res = await api.getLibrarySummary();
      setActorStats(Array.isArray(res.actor_stats) ? res.actor_stats : []);
      setSummaryTags(Array.isArray(res.tags) ? res.tags : []);
      setQualityCounts(res.quality_counts ?? {});
      setIngestedTotal(res.totals?.total_ingested ?? null);
    } catch {
      // 摘要失败不阻塞主列表
    }
  }, []);

  const loadItems = useCallback(async () => {
    const seq = ++reqSeq.current;
    setLoading(true);
    try {
      const res = await api.queryHistory({
        page,
        page_size: PAGE_SIZE,
        media_type: mediaType,
        action,
        q: appliedQuery,
        only_live: action === 'ingested',
        actor,
        suffix,
        quality: quality || undefined,
        link_status: linkStatus || undefined,
        emby_status: embyStatus || undefined,
        suspect_only: suspectOnly || undefined,
        min_rating: minRating > 0 ? minRating : undefined,
        tag: selectedTag || undefined,
      });
      if (seq !== reqSeq.current) return;
      setItems(Array.isArray(res.items) ? res.items : []);
      setTotal(res.total ?? 0);
    } catch (err) {
      if (seq !== reqSeq.current) return;
      toast.error('查询媒体库失败', err instanceof Error ? err.message : undefined);
    } finally {
      if (seq === reqSeq.current) setLoading(false);
    }
  }, [
    page,
    mediaType,
    action,
    appliedQuery,
    actor,
    suffix,
    quality,
    linkStatus,
    embyStatus,
    suspectOnly,
    minRating,
    selectedTag,
    toast,
  ]);

  const loadEmbyLibrary = useCallback(async () => {
    const seq = ++embySeq.current;
    setEmbyLoading(true);
    setEmbyError(null);
    try {
      const res = await api.browseEmbyLibrary({
        parent_id: embyParentId || undefined,
        q: appliedQuery || undefined,
        limit: PAGE_SIZE,
        start: (embyPage - 1) * PAGE_SIZE,
      });
      if (seq !== embySeq.current) return;
      setEmbyConfigured(res.configured);
      if (res.server_url) setEmbyServerUrl(res.server_url);
      setEmbyViews(Array.isArray(res.views) ? res.views : []);
      setEmbyItems(Array.isArray(res.items) ? res.items : []);
      setEmbyTotal(res.total ?? 0);
    } catch (err) {
      if (seq !== embySeq.current) return;
      setEmbyError(err instanceof Error ? err.message : '连接 Emby 失败');
    } finally {
      if (seq === embySeq.current) setEmbyLoading(false);
    }
  }, [embyParentId, appliedQuery, embyPage]);

  useEffect(() => {
    void loadSummary();
  }, [loadSummary]);

  useEffect(() => {
    if (source === 'kurakeep') {
      void loadItems();
    }
  }, [source, loadItems]);

  useEffect(() => {
    if (source === 'emby') {
      void loadEmbyLibrary();
    }
  }, [source, loadEmbyLibrary]);

  // 深链：按 id 找到那条记录并打开抽屉
  useEffect(() => {
    if (!focusHistoryId) return;
    let cancelled = false;
    void (async () => {
      try {
        for (let p = 1; p <= 10; p += 1) {
          const res = await api.queryHistory({ page: p, page_size: 500 });
          if (cancelled) return;
          const hit = (res.items ?? []).find((it) => it.id === focusHistoryId);
          if (hit) {
            setDrawerEmbyItem(null);
            setDrawerItem(hit);
            return;
          }
          if (p * 500 >= (res.total ?? 0)) break;
        }
        if (!cancelled) toast.info('未找到该条记录', `#${focusHistoryId} 可能已被清理`);
      } catch (err) {
        if (!cancelled) {
          toast.error('加载记录详情失败', err instanceof Error ? err.message : undefined);
        }
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [focusHistoryId, toast]);

  const handleItemUpdated = useCallback(
    (updated: HistoryItem) => {
      setCoverBusts((prev) => ({ ...prev, [updated.id]: Date.now() }));
      setItems((prev) => prev.map((it) => (it.id === updated.id ? updated : it)));
      setDrawerItem((prev) => (prev?.id === updated.id ? updated : prev));
      void loadSummary();
    },
    [loadSummary],
  );

  const openHistoryDrawer = useCallback((item: HistoryItem) => {
    setDrawerEmbyItem(null);
    setDrawerItem(item);
  }, []);

  const openEmbyDrawer = useCallback((item: EmbyBrowseItem) => {
    setDrawerItem(null);
    setDrawerEmbyItem(item);
  }, []);

  const closeDrawer = useCallback(() => {
    setDrawerItem(null);
    setDrawerEmbyItem(null);
  }, []);

  const handleSelectActor = useCallback(
    (actorName: string) => {
      if (source === 'emby') {
        setEmbyActor(actorName);
      } else {
        setActor(actorName);
        setPage(1);
      }
      setView('posters');
    },
    [source],
  );

  // KuraKeep 筛选复位
  const hasKuraKeepFilters = Boolean(
    mediaType ||
      suffix ||
      quality ||
      minRating > 0 ||
      selectedTag ||
      linkStatus ||
      embyStatus ||
      suspectOnly ||
      actor ||
      appliedQuery ||
      action !== 'ingested',
  );

  const isAllQuickActive =
    !mediaType &&
    !quality &&
    !suffix &&
    minRating === 0 &&
    !selectedTag &&
    !suspectOnly &&
    !linkStatus &&
    !embyStatus;

  const resetQuickFilters = () => {
    setMediaType('');
    setQuality('');
    setSuffix('');
    setMinRating(0);
    setSelectedTag('');
    setSuspectOnly(false);
    setLinkStatus('');
    setEmbyStatus('');
    setPage(1);
  };

  const resetAllKuraKeepFilters = () => {
    resetQuickFilters();
    setActor('');
    setAction('ingested');
    setQueryInput('');
    setAppliedQuery('');
    setPage(1);
  };

  const exportHref = (format: 'csv' | 'json') => {
    const sp = new URLSearchParams();
    if (mediaType) sp.set('media_type', mediaType);
    if (action) sp.set('action', action);
    if (appliedQuery) sp.set('q', appliedQuery);
    if (actor) sp.set('actor', actor);
    if (suffix) sp.set('suffix', suffix);
    if (quality) sp.set('quality', quality);
    if (linkStatus) sp.set('link_status', linkStatus);
    if (embyStatus) sp.set('emby_status', embyStatus);
    if (suspectOnly) sp.set('suspect_only', 'true');
    if (minRating > 0) sp.set('min_rating', String(minRating));
    if (selectedTag) sp.set('tag', selectedTag);
    if (action === 'ingested') sp.set('only_live', 'true');
    const extra = sp.toString();
    return `${api.exportHistoryUrl(format)}${extra ? `&${extra}` : ''}`;
  };

  // 演员列表（支持搜索词过滤）
  const filteredActorStats = useMemo(() => {
    const q = appliedQuery.trim().toLowerCase();
    if (!q) return actorStats;
    return actorStats.filter(
      (a) =>
        a.name.toLowerCase().includes(q) ||
        a.sample_codes.some((c) => c.toLowerCase().includes(q)),
    );
  }, [actorStats, appliedQuery]);

  // Emby 实库衍生演员统计 & 按演员过滤条目
  const embyActorStats = useMemo(() => {
    const map = new Map<
      string,
      { name: string; count: number; total_size: number; ratingSum: number; rated: number; sampleId: string }
    >();
    for (const item of embyItems) {
      const actors = Array.isArray(item.actors) ? item.actors : [];
      const r = (item.user_rating ?? 0) > 0 ? item.user_rating! : item.community_rating ?? 0;
      for (const raw of actors) {
        const name = raw.trim();
        if (!name) continue;
        const prev = map.get(name) ?? {
          name,
          count: 0,
          total_size: 0,
          ratingSum: 0,
          rated: 0,
          sampleId: item.id,
        };
        prev.count += 1;
        prev.total_size += item.size ?? 0;
        if (r > 0) {
          prev.ratingSum += r;
          prev.rated += 1;
        }
        map.set(name, prev);
      }
    }
    const q = appliedQuery.trim().toLowerCase();
    return Array.from(map.values())
      .filter((a) => !q || a.name.toLowerCase().includes(q))
      .sort((a, b) => (b.count !== a.count ? b.count - a.count : a.name.localeCompare(b.name)));
  }, [embyItems, appliedQuery]);

  const displayedEmbyItems = useMemo(() => {
    if (!embyActor) return embyItems;
    return embyItems.filter((it) => Array.isArray(it.actors) && it.actors.includes(embyActor));
  }, [embyItems, embyActor]);

  const totalPages =
    source === 'kurakeep'
      ? Math.max(1, Math.ceil(total / PAGE_SIZE))
      : Math.max(1, Math.ceil(embyTotal / PAGE_SIZE));
  const currentPage = source === 'kurakeep' ? page : embyPage;
  const currentTotal = source === 'kurakeep' ? total : embyTotal;

  const liveCountText = useMemo(() => {
    if (source === 'emby') {
      if (embyConfigured === false) return '未配置';
      if (embyActor) return `${displayedEmbyItems.length} / ${embyTotal} 部`;
      return `${embyTotal} 部`;
    }
    if (view === 'actors') {
      return `${filteredActorStats.length} 位演员`;
    }
    if (
      ingestedTotal !== null &&
      action === 'ingested' &&
      hasKuraKeepFilters &&
      total !== ingestedTotal
    ) {
      return `${total} / ${ingestedTotal} 部`;
    }
    return `${total} 部`;
  }, [
    source,
    embyConfigured,
    embyActor,
    displayedEmbyItems.length,
    embyTotal,
    view,
    filteredActorStats.length,
    ingestedTotal,
    action,
    hasKuraKeepFilters,
    total,
  ]);

  /* ==================== 各视图渲染 ==================== */

  const kurakeepCorners = (item: HistoryItem) =>
    item.link_status === 'missing' || item.emby_status === 'missing' ? (
      <div className="emby-corner-marks">
        {item.link_status === 'missing' ? (
          <span className="emby-corner-dot is-danger" title="死链" aria-label="死链" />
        ) : null}
        {item.emby_status === 'missing' ? (
          <span
            className="emby-corner-dot is-warn"
            title="Emby 未匹配"
            aria-label="Emby 未匹配"
          />
        ) : null}
      </div>
    ) : null;

  const embyCorners = (item: EmbyBrowseItem) =>
    item.watched ? (
      <div className="emby-corner-marks">
        <span className="emby-watched-badge" title="已观看" aria-label="已观看">
          <Check size={12} strokeWidth={2.5} aria-hidden="true" />
        </span>
      </div>
    ) : null;

  const renderKuraKeepTile = (item: HistoryItem, tileVariant: 'poster' | 'backdrop') => {
    const title = item.jav_title || item.original_name;
    const code = item.jav_number ? `${item.jav_number}${item.jav_suffix || ''}` : '';
    const spec = item.quality_tier || (item.file_size ? formatBytes(item.file_size) : '');
    const catMeta = getMeta(item.media_type);
    const subLine =
      tileVariant === 'poster'
        ? [code || catMeta.name, yearFromMedia(item.ts), spec]
            .filter(Boolean)
            .join(' · ') || '—'
        : [
            safeParseJsonArray<string>(item.jav_actors).slice(0, 2).join('、'),
            code,
            item.file_size ? formatBytes(item.file_size) : '',
          ]
            .filter(Boolean)
            .join(' · ') || '—';

    return (
      <MediaTile
        key={item.id}
        variant={tileVariant}
        selected={drawerItem?.id === item.id}
        testId={tileVariant === 'poster' ? `poster-card-${item.id}` : `backdrop-card-${item.id}`}
        ariaLabel={`查看 ${title} ${tileVariant === 'poster' ? '详情' : '剧照与详情'}`}
        onOpen={() => openHistoryDrawer(item)}
        cover={
          <MediaCover
            item={item}
            variant={tileVariant}
            bust={coverBusts[item.id]}
            codeSize={tileVariant === 'poster' ? 'sm' : 'md'}
          />
        }
        cornerMarks={kurakeepCorners(item)}
        rating={item.user_rating ?? 0}
        title={title}
        subLine={subLine}
      />
    );
  };

  const renderEmbyTile = (item: EmbyBrowseItem, tileVariant: 'poster' | 'backdrop') => {
    const title = item.name || item.original_title || item.id;
    const code =
      item.original_title && item.original_title !== item.name ? item.original_title : '';
    const spec = item.quality_tier || (item.size ? formatBytes(item.size) : '');
    const subLine =
      tileVariant === 'poster'
        ? [code, item.production_year ? String(item.production_year) : '', spec]
            .filter(Boolean)
            .join(' · ') || 'Emby'
        : [
            (Array.isArray(item.actors) ? item.actors : []).slice(0, 2).join('、'),
            code,
            item.size ? formatBytes(item.size) : '',
          ]
            .filter(Boolean)
            .join(' · ') || 'Emby';

    return (
      <MediaTile
        key={item.id}
        variant={tileVariant}
        selected={drawerEmbyItem?.id === item.id}
        testId={
          tileVariant === 'poster'
            ? `emby-poster-card-${item.id}`
            : `emby-backdrop-card-${item.id}`
        }
        ariaLabel={`查看 Emby 影片 ${title} ${tileVariant === 'poster' ? '详情' : '剧照与详情'}`}
        onOpen={() => openEmbyDrawer(item)}
        cover={
          <ArtCoverSources
            sources={embyCoverSources(item, tileVariant)}
            alt={title}
            seed={item.id}
            code={item.original_title || item.name || 'Emby'}
            variant={tileVariant}
            codeSize={tileVariant === 'poster' ? 'sm' : 'md'}
          />
        }
        cornerMarks={embyCorners(item)}
        rating={embyEffectiveRating(item)}
        title={title}
        subLine={subLine}
      />
    );
  };

  const renderActorsView = () => {
    if (source === 'kurakeep') {
      if (filteredActorStats.length === 0) {
        return (
          <EmptyState
            icon={<Users size={20} />}
            title="暂无演员统计"
            description={appliedQuery ? '没有匹配该关键词的演员。' : '成功入库并刮削演员信息后将在此汇聚。'}
          />
        );
      }
      return (
        <div className="emby-actor-grid" data-testid="library-actor-grid">
          {filteredActorStats.map((stat) => {
            const imgUrl =
              stat.cover_provider && stat.cover_movie_id
                ? resolveScrapeImageUrl({
                    provider: stat.cover_provider,
                    movieId: stat.cover_movie_id,
                    kind: 'primary',
                  }) || (stat.cover_history_id ? buildCnCoverUrl(stat.cover_history_id) : null)
                : stat.cover_history_id
                  ? buildCnCoverUrl(stat.cover_history_id)
                  : null;
            return (
              <ActorTile
                key={stat.name}
                name={stat.name}
                count={stat.count}
                totalSize={stat.total_size}
                avgRating={stat.avg_rating}
                imageUrl={imgUrl}
                ariaLabel={`筛选演员 ${stat.name}（${stat.count} 部）`}
                onSelect={() => {
                  setActor(stat.name);
                  setPage(1);
                  setView('posters');
                }}
              />
            );
          })}
        </div>
      );
    }

    if (embyActorStats.length === 0) {
      return (
        <EmptyState
          icon={<Users size={20} />}
          title="暂无 Emby 演员信息"
          description="当前分库或分页结果中尚未包含演员元数据。"
        />
      );
    }
    return (
      <div className="emby-actor-grid" data-testid="library-actor-grid">
        {embyActorStats.map((stat) => (
          <ActorTile
            key={stat.name}
            name={stat.name}
            count={stat.count}
            totalSize={stat.total_size}
            avgRating={stat.rated > 0 ? stat.ratingSum / stat.rated : 0}
            imageUrl={buildEmbyImageUrl(stat.sampleId, 'Primary')}
            ariaLabel={`筛选 Emby 演员 ${stat.name}（${stat.count} 部）`}
            onSelect={() => {
              setEmbyActor(stat.name);
              setView('posters');
            }}
          />
        ))}
      </div>
    );
  };

  const renderTable = () => {
    if (source === 'emby') {
      return (
        <TableWrap data-testid="library-table">
          <table className="tbl emby-table">
            <thead>
              <tr>
                <th>番号 / 片名</th>
                <th>演员</th>
                <th>规格 / 体积</th>
                <th>Emby 状态</th>
                <th>评分</th>
                <th>路径</th>
              </tr>
            </thead>
            <tbody>
              {displayedEmbyItems.map((item) => {
                const title = item.name || item.original_title || item.id;
                const names = Array.isArray(item.actors) ? item.actors : [];
                const rating = embyEffectiveRating(item);
                return (
                  <tr
                    key={item.id}
                    role="button"
                    tabIndex={0}
                    className={drawerEmbyItem?.id === item.id ? 'is-selected' : undefined}
                    aria-label={`查看 Emby 影片 ${title} 详情`}
                    onClick={() => openEmbyDrawer(item)}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter' || e.key === ' ') {
                        e.preventDefault();
                        openEmbyDrawer(item);
                      }
                    }}
                  >
                    <td>
                      <InlineRow gap="2" className="u-min-w-0">
                        {item.original_title && item.original_title !== item.name ? (
                          <span className="badge mono">{item.original_title}</span>
                        ) : null}
                        <span className="t-item trunc u-max-w-cell-md">{title}</span>
                        {item.production_year ? (
                          <span className="t-meta mono tnum">{item.production_year}</span>
                        ) : null}
                      </InlineRow>
                    </td>
                    <td className="t-meta">{names.join('、') || '—'}</td>
                    <td className="mono tnum u-nowrap">
                      <InlineRow gap="1">
                        {item.quality_tier ? (
                          <span className="badge b-accent">{item.quality_tier}</span>
                        ) : null}
                        <span className="t-meta">{item.size ? formatBytes(item.size) : '—'}</span>
                      </InlineRow>
                    </td>
                    <td>
                      {item.watched ? (
                        <span className="badge b-ok">
                          <Check size={11} aria-hidden="true" />
                          已观看
                        </span>
                      ) : (
                        <span className="badge">未观看</span>
                      )}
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
                    <td className="mono t-meta trunc u-max-w-cell-sm" title={item.path}>
                      {item.path || '—'}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </TableWrap>
      );
    }

    return (
      <TableWrap data-testid="library-table">
        <table className="tbl emby-table">
          <thead>
            <tr>
              <th>番号 / 片名</th>
              <th>演员</th>
              <th>规格 / 体积</th>
              <th>Emby 状态</th>
              <th>评分</th>
              <th>路径</th>
            </tr>
          </thead>
          <tbody>
            {items.map((item) => {
              const title = item.jav_title || item.original_name;
              const names = safeParseJsonArray<string>(item.jav_actors);
              const extra =
                item.action !== 'ingested'
                  ? actionLabel(item.action)
                  : isTruthyFlag(item.dry_run)
                    ? '试运行'
                    : '';
              const rating = item.user_rating ?? 0;
              return (
                <tr
                  key={item.id}
                  role="button"
                  tabIndex={0}
                  className={drawerItem?.id === item.id ? 'is-selected' : undefined}
                  aria-label={`查看 ${title} 详情`}
                  onClick={() => openHistoryDrawer(item)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' || e.key === ' ') {
                      e.preventDefault();
                      openHistoryDrawer(item);
                    }
                  }}
                >
                  <td>
                    <InlineRow gap="2" className="u-min-w-0">
                      {item.jav_number ? (
                        <span className="badge mono">
                          {item.jav_number}
                          {item.jav_suffix}
                        </span>
                      ) : null}
                      <span className="t-item trunc u-max-w-cell-md">{title}</span>
                      {extra ? <span className="badge b-warn">{extra}</span> : null}
                    </InlineRow>
                  </td>
                  <td className="t-meta">{names.join('、') || '—'}</td>
                  <td className="mono tnum u-nowrap">
                    <InlineRow gap="1">
                      {item.quality_tier ? (
                        <span className="badge b-accent">{item.quality_tier}</span>
                      ) : null}
                      <span className="t-meta">
                        {item.file_size ? formatBytes(item.file_size) : '—'}
                      </span>
                    </InlineRow>
                  </td>
                  <td>
                    <div className="u-flex u-wrap u-items-center u-gap-1">
                      {embyStatusBadge(item.emby_status)}
                      {item.link_status === 'missing' ? (
                        <span className="badge b-danger">死链</span>
                      ) : null}
                      {item.suspect_reason ? (
                        <span className="badge b-warn" title={item.suspect_reason}>
                          疑似假片
                        </span>
                      ) : null}
                      {!item.emby_status &&
                      item.link_status !== 'missing' &&
                      !item.suspect_reason ? (
                        <span className="t-meta">—</span>
                      ) : null}
                    </div>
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
                  <td
                    className="mono t-meta trunc u-max-w-cell-sm"
                    title={item.target_dir || item.source_path}
                  >
                    {item.target_dir || item.source_path || item.message || '—'}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </TableWrap>
    );
  };

  /* ==================== 主体内容状态分流 ==================== */
  let body;
  if (source === 'emby') {
    if (embyLoading && embyItems.length === 0) {
      body = <SkeletonView view={view} />;
    } else if (embyConfigured === false) {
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
    } else if (embyError) {
      body = (
        <div className="panel-body" data-testid="emby-error-empty">
          <EmptyState
            icon={<Tv size={20} />}
            title="读取 Emby 实库失败"
            description={embyError}
            actions={
              <>
                <Button size="sm" variant="primary" onClick={() => void loadEmbyLibrary()}>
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
    } else if (view === 'actors') {
      body = renderActorsView();
    } else if (displayedEmbyItems.length === 0) {
      body = (
        <div className="panel-body">
          <EmptyState
            icon={<Clapperboard size={20} />}
            title="当前 Emby 筛选下暂无影片"
            description={
              embyActor || appliedQuery || embyParentId
                ? '尝试切换分库或清除搜索与演员筛选。'
                : 'Emby 媒体库中暂无影片条目。'
            }
            actions={
              embyActor || appliedQuery || embyParentId ? (
                <Button
                  size="sm"
                  onClick={() => {
                    setEmbyActor('');
                    setEmbyParentId('');
                    setQueryInput('');
                    setAppliedQuery('');
                    setEmbyPage(1);
                  }}
                >
                  重置筛选
                </Button>
              ) : undefined
            }
          />
        </div>
      );
    } else if (view === 'posters') {
      body = (
        <div className="emby-poster-grid" data-testid="library-poster-grid">
          {displayedEmbyItems.map((it) => renderEmbyTile(it, 'poster'))}
        </div>
      );
    } else if (view === 'backdrops') {
      body = (
        <div className="emby-backdrop-grid" data-testid="library-backdrop-grid">
          {displayedEmbyItems.map((it) => renderEmbyTile(it, 'backdrop'))}
        </div>
      );
    } else {
      body = renderTable();
    }
  } else {
    if (view === 'actors') {
      body = renderActorsView();
    } else if (loading && items.length === 0) {
      body = <SkeletonView view={view} />;
    } else if (items.length === 0) {
      body = hasKuraKeepFilters ? (
        <div className="panel-body">
          <EmptyState
            icon={<Clapperboard size={20} />}
            title="没有符合筛选条件的影片"
            description="换个关键词，或放宽类型、画质、评分、标签或演员筛选。"
            actions={
              <Button size="sm" onClick={resetAllKuraKeepFilters}>
                重置筛选
              </Button>
            }
          />
        </div>
      ) : (
        <div className="panel-body">
          <EmptyState
            icon={<Clapperboard size={20} />}
            title="媒体库还是空的"
            description="成功整理入库的影片会自动出现在这里。"
            actions={
              onNavigate ? (
                <>
                  <Button size="sm" variant="primary" onClick={() => onNavigate('inbox', 'browse')}>
                    前往收件箱
                  </Button>
                  <Button size="sm" onClick={() => onNavigate('overview')}>
                    回到概览
                  </Button>
                </>
              ) : undefined
            }
          />
        </div>
      );
    } else if (view === 'posters') {
      body = (
        <div className="emby-poster-grid" data-testid="library-poster-grid">
          {items.map((it) => renderKuraKeepTile(it, 'poster'))}
        </div>
      );
    } else if (view === 'backdrops') {
      body = (
        <div className="emby-backdrop-grid" data-testid="library-backdrop-grid">
          {items.map((it) => renderKuraKeepTile(it, 'backdrop'))}
        </div>
      );
    } else {
      body = renderTable();
    }
  }

  const activeActorFilter = source === 'kurakeep' ? actor : embyActor;
  const showPagination =
    view !== 'actors' &&
    currentTotal > 0 &&
    (source === 'kurakeep' || (embyConfigured === true && !embyError));
  const isFetching = source === 'kurakeep' ? loading : embyLoading;

  return (
    <>
      <PageHeader
        title="媒体库"
        actions={
          source === 'kurakeep' ? (
            <>
              <a
                className="btn btn-sm"
                href={exportHref('csv')}
                download="kurakeep-library.csv"
                aria-label="导出 CSV"
                data-testid="export-csv"
              >
                <Download size={14} aria-hidden="true" />
                导出 CSV
              </a>
              <a
                className="btn btn-sm"
                href={exportHref('json')}
                download="kurakeep-library.json"
                aria-label="导出 JSON"
                data-testid="export-json"
              >
                <Download size={14} aria-hidden="true" />
                导出 JSON
              </a>
            </>
          ) : (
            <Button
              size="sm"
              loading={embyLoading}
              onClick={() => void loadEmbyLibrary()}
              aria-label="刷新 Emby 实库"
            >
              <RefreshCw size={14} aria-hidden="true" />
              同步 Emby
            </Button>
          )
        }
      />

      <section className="panel emby-library-panel">
        {/* 顶部工具栏：数据源切换 + 计数 + Emby 分库条 | 搜索框 + 4 视图分段切换 */}
        <div className="emby-toolbar">
          <div className="emby-toolbar-left">
            <div
              className="seg"
              role="group"
              aria-label="数据源"
              data-testid="lib-source-switch"
            >
              {SOURCE_OPTIONS.map((opt) => (
                <button
                  key={opt.value}
                  type="button"
                  className={source === opt.value ? 'on' : undefined}
                  aria-pressed={source === opt.value}
                  aria-label={opt.label}
                  data-testid={`lib-source-${opt.value}`}
                  onClick={() => setSource(opt.value)}
                >
                  {opt.label}
                </button>
              ))}
            </div>
            <span className="emby-source-count tnum" data-testid="lib-source-count">
              {liveCountText}
            </span>

            {source === 'emby' && embyConfigured === true && embyViews.length > 0 ? (
              <>
                <span className="emby-subbar-divider" aria-hidden="true" />
                <div
                  className="emby-views-inline"
                  role="group"
                  aria-label="Emby 媒体分库"
                  data-testid="emby-views-bar"
                >
                  <Chip
                    active={embyParentId === ''}
                    aria-label="全部 Emby 分库"
                    data-testid="emby-view-all"
                    onClick={() => {
                      setEmbyParentId('');
                      setEmbyPage(1);
                    }}
                  >
                    全部
                  </Chip>
                  {embyViews.map((v) => (
                    <Chip
                      key={v.id}
                      active={embyParentId === v.id}
                      aria-label={`Emby 分库 ${v.name}`}
                      data-testid={`emby-view-${v.id}`}
                      onClick={() => {
                        setEmbyParentId(embyParentId === v.id ? '' : v.id);
                        setEmbyPage(1);
                      }}
                    >
                      {v.name}
                    </Chip>
                  ))}
                </div>
              </>
            ) : null}
          </div>

          <div className="emby-toolbar-right">
            <SearchInput
              inputClassName="u-ctl-lg"
              placeholder={source === 'emby' ? '搜索 Emby 片名 / 原名' : '搜索番号、片名、演员'}
              aria-label="搜索媒体库"
              data-testid="lib-search-input"
              value={queryInput}
              onChange={setQueryInput}
              onClear={() => {
                setQueryInput('');
                setAppliedQuery('');
                setPage(1);
                setEmbyPage(1);
              }}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  setPage(1);
                  setEmbyPage(1);
                  setAppliedQuery(queryInput.trim());
                }
              }}
            />
            <div
              className="seg"
              role="group"
              aria-label="视图模式"
              data-testid="lib-mode-switch"
            >
              {VIEW_OPTIONS.map((opt) => (
                <button
                  key={opt.value}
                  type="button"
                  className={view === opt.value ? 'on' : undefined}
                  aria-pressed={view === opt.value}
                  aria-label={opt.label}
                  data-testid={`lib-mode-${opt.value}`}
                  onClick={() => setView(opt.value)}
                >
                  {opt.label}
                </button>
              ))}
            </div>
          </div>
        </div>

        {/* 次级筛选条（演员模式下隐藏筛选栏；Emby 模式下仅在有演员筛选时显示清除芯片） */}
        {source === 'kurakeep' && view !== 'actors' ? (
          <div className="emby-subbar" data-testid="lib-subbar">
            <div className="emby-subbar-group">
              <Chip
                active={isAllQuickActive}
                aria-label="全部筛选"
                data-testid="filter-all"
                onClick={resetQuickFilters}
              >
                全部
              </Chip>
              {(() => {
                const chipCats: CategoryMeta[] = categories
                  .filter((c) => c.enabled || c.id === mediaType)
                  .map((c) => getMeta(c.id));
                const seen = new Set(chipCats.map((c) => c.id));
                const extraCats: CategoryMeta[] = [];
                for (const it of items) {
                  const t = (it.media_type || '').trim().toLowerCase();
                  if (t && !seen.has(t)) {
                    seen.add(t);
                    extraCats.push(getMeta(t));
                  }
                }
                if (mediaType && !seen.has(mediaType)) {
                  extraCats.push(getMeta(mediaType));
                }
                return [...chipCats, ...extraCats].map((cat) => (
                  <Chip
                    key={cat.id}
                    active={mediaType === cat.id}
                    aria-label={`筛选${cat.name}`}
                    data-testid={`filter-${cat.id}`}
                    onClick={() => {
                      setMediaType((v) => (v === cat.id ? '' : cat.id));
                      setPage(1);
                    }}
                  >
                    <span
                      style={{
                        display: 'inline-block',
                        width: 6,
                        height: 6,
                        borderRadius: '999px',
                        background: cat.colorMeta.dot,
                        flexShrink: 0,
                      }}
                      aria-hidden="true"
                    />
                    {cat.name}
                  </Chip>
                ));
              })()}
              <Chip
                active={quality === '4K'}
                aria-label="筛选 4K"
                data-testid="filter-4k"
                onClick={() => {
                  setQuality((v) => (v === '4K' ? '' : '4K'));
                  setPage(1);
                }}
              >
                4K
                {qualityCounts['4K'] ? (
                  <span className="emby-chip-count">{qualityCounts['4K']}</span>
                ) : null}
              </Chip>
              <Chip
                active={suffix === 'C'}
                aria-label="筛选中字"
                data-testid="filter-csub"
                onClick={() => {
                  setSuffix((v) => (v === 'C' ? '' : 'C'));
                  setPage(1);
                }}
              >
                中字
              </Chip>
              <Chip
                active={minRating === 4}
                aria-label="筛选 4 星及以上"
                data-testid="filter-4star"
                onClick={() => {
                  setMinRating((v) => (v === 4 ? 0 : 4));
                  setPage(1);
                }}
              >
                4★+
              </Chip>

              {summaryTags.length > 0 ? <span className="emby-subbar-divider" aria-hidden="true" /> : null}
              {summaryTags.map((t) => (
                <Chip
                  key={t.name}
                  active={selectedTag === t.name}
                  aria-label={`按标签 ${t.name} 筛选`}
                  data-testid={`filter-tag-${t.name}`}
                  onClick={() => {
                    setSelectedTag((prev) => (prev === t.name ? '' : t.name));
                    setPage(1);
                  }}
                >
                  {t.name}
                  <span className="emby-chip-count">{t.count}</span>
                </Chip>
              ))}

              {activeActorFilter ? (
                <button
                  type="button"
                  className="emby-actor-active-chip"
                  aria-label={`清除演员筛选 ${activeActorFilter}`}
                  data-testid="active-actor-chip"
                  onClick={() => {
                    setActor('');
                    setPage(1);
                  }}
                >
                  <span>演员: {activeActorFilter}</span>
                  <X size={12} aria-hidden="true" />
                </button>
              ) : null}
            </div>

            <div className="emby-subbar-tools">
              <Chip
                active={suffix === 'U'}
                aria-label="筛选无码"
                data-testid="filter-uncensored"
                onClick={() => {
                  setSuffix((v) => (v === 'U' ? '' : 'U'));
                  setPage(1);
                }}
              >
                无码
              </Chip>
              <Chip
                active={suspectOnly}
                aria-label="筛选疑似假片"
                data-testid="filter-suspect"
                onClick={() => {
                  setSuspectOnly((v) => !v);
                  setPage(1);
                }}
              >
                疑似假片
              </Chip>
              <Chip
                active={linkStatus === 'missing'}
                aria-label="仅看死链"
                data-testid="filter-deadlink"
                onClick={() => {
                  setLinkStatus((v) => (v === 'missing' ? '' : 'missing'));
                  setPage(1);
                }}
              >
                仅死链
              </Chip>
              <Chip
                active={embyStatus === 'missing' || embyStatus === 'pending'}
                aria-label="筛选 Emby 待同步"
                data-testid="filter-emby-pending"
                onClick={() => {
                  setEmbyStatus((v) => (v ? '' : 'pending'));
                  setPage(1);
                }}
              >
                Emby 待同步
              </Chip>

              <select
                className="input emby-filter-select"
                aria-label="按画质筛选"
                data-testid="filter-quality-select"
                value={quality}
                onChange={(e) => {
                  setQuality(e.target.value as QualityFilter);
                  setPage(1);
                }}
              >
                {QUALITY_OPTIONS.map(([val, label]) => {
                  const cnt = val ? qualityCounts[val] : undefined;
                  return (
                    <option key={val || 'all'} value={val}>
                      {cnt ? `${label} (${cnt})` : label}
                    </option>
                  );
                })}
              </select>

              <select
                className="input emby-filter-select"
                aria-label="动作类型"
                data-testid="filter-action-select"
                value={action}
                onChange={(e) => {
                  setAction(e.target.value);
                  setPage(1);
                }}
              >
                {ACTION_OPTIONS.map(([val, label]) => (
                  <option key={val || 'all'} value={val}>
                    {label}
                  </option>
                ))}
              </select>
            </div>
          </div>
        ) : source === 'emby' &&
          view !== 'actors' &&
          activeActorFilter ? (
          <div className="emby-subbar" data-testid="lib-subbar">
            <button
              type="button"
              className="emby-actor-active-chip"
              aria-label={`清除演员筛选 ${activeActorFilter}`}
              data-testid="active-actor-chip"
              onClick={() => setEmbyActor('')}
            >
              <span>演员: {activeActorFilter}</span>
              <X size={12} aria-hidden="true" />
            </button>
          </div>
        ) : null}

        <div>{body}</div>

        {showPagination ? (
          <div className="toolbar is-bordered-top" data-testid="library-pagination">
            <span className="t-meta tnum">
              共 {currentTotal} 条 · 第 {currentPage} / {totalPages} 页
            </span>
            <div className="row-act">
              <Button
                size="sm"
                disabled={currentPage <= 1 || isFetching}
                aria-label="上一页"
                onClick={() =>
                  source === 'kurakeep'
                    ? setPage((p) => Math.max(1, p - 1))
                    : setEmbyPage((p) => Math.max(1, p - 1))
                }
              >
                <ChevronLeft size={14} aria-hidden="true" />
                上一页
              </Button>
              <Button
                size="sm"
                disabled={currentPage >= totalPages || isFetching}
                aria-label="下一页"
                onClick={() =>
                  source === 'kurakeep'
                    ? setPage((p) => Math.min(totalPages, p + 1))
                    : setEmbyPage((p) => Math.min(totalPages, p + 1))
                }
              >
                下一页
                <ChevronRight size={14} aria-hidden="true" />
              </Button>
            </div>
          </div>
        ) : null}
      </section>

      <HistoryDetailDrawer
        item={drawerItem}
        embyItem={drawerEmbyItem}
        embyServerUrl={embyServerUrl}
        onClose={closeDrawer}
        onItemUpdated={handleItemUpdated}
        onSelectActor={handleSelectActor}
      />
    </>
  );
}
