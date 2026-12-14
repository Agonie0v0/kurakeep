import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import {
  ChevronLeft,
  ChevronRight,
  Clapperboard,
  Download,
  RefreshCw,
  Star,
  Users,
  X,
} from 'lucide-react';
import {
  ActorPortrait,
  HistoryDetailDrawer,
  MediaCover,
  MediaTile,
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
} from '../components/ui';
import { ApiError, api, buildCnCoverUrl, resolveScrapeImageUrl } from '../lib/api';
import { useCategories, type CategoryMeta } from '../lib/categories';
import { actionLabel, formatBytes, isTruthyFlag, safeParseJsonArray } from '../lib/format';
import type {
  ActorStat,
  EmbyBrowseItem,
  HistoryItem,
  LibraryCountItem,
  NavPage,
} from '../types/api';
import { EmbyBrowserView, type EmbySummaryState } from './library/EmbyBrowserView';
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
  const [provider, setProvider] = useState<string>('');
  const [suspectOnly, setSuspectOnly] = useState(false);
  const [action, setAction] = useState<string>('ingested');
  const [actor, setActor] = useState(initialActor);
  const [page, setPage] = useState(1);
  const [items, setItems] = useState<HistoryItem[]>([]);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(true);

  // 媒体库摘要（演员墙 / 标签 / 刮削源 / 画质计数 / 总入库数）
  const [actorStats, setActorStats] = useState<ActorStat[]>([]);
  const [summaryTags, setSummaryTags] = useState<LibraryCountItem[]>([]);
  const [summaryProviders, setSummaryProviders] = useState<LibraryCountItem[]>([]);
  const [qualityCounts, setQualityCounts] = useState<Record<string, number>>({});
  const [ingestedTotal, setIngestedTotal] = useState<number | null>(null);

  // Emby 实库协调状态（视图与接口由 EmbyBrowserView 独立管理）
  const [embyServerUrl, setEmbyServerUrl] = useState<string>('');
  const [embyActor, setEmbyActor] = useState('');
  const [embyRefreshNonce, setEmbyRefreshNonce] = useState(0);
  const [embySummary, setEmbySummary] = useState<EmbySummaryState>({
    configured: null,
    total: 0,
    countText: '0 项',
    loading: false,
    serverUrl: '',
  });

  // 详情抽屉 & 封面刷新
  const { categories, getMeta } = useCategories();
  const [drawerItem, setDrawerItem] = useState<HistoryItem | null>(null);
  const [drawerEmbyItem, setDrawerEmbyItem] = useState<EmbyBrowseItem | null>(null);
  const [coverBusts, setCoverBusts] = useState<Record<number, number>>({});

  const reqSeq = useRef(0);

  // 概览或搜索跳转同步外部 props
  useEffect(() => {
    setActor(initialActor);
    setQueryInput(initialQuery);
    setAppliedQuery(initialQuery);
    setPage(1);
  }, [initialActor, initialQuery]);

  // 搜索防抖
  useEffect(() => {
    const trimmed = queryInput.trim();
    if (trimmed === appliedQuery) return;
    const timer = window.setTimeout(() => {
      setPage(1);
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
      setSummaryProviders(Array.isArray(res.providers) ? res.providers : []);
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
        provider: provider || undefined,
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
    provider,
    suffix,
    quality,
    linkStatus,
    embyStatus,
    suspectOnly,
    minRating,
    selectedTag,
    toast,
  ]);

  useEffect(() => {
    void loadSummary();
  }, [loadSummary]);

  useEffect(() => {
    if (source === 'kurakeep') {
      void loadItems();
    }
  }, [source, loadItems]);

  // 深链：按 id 直接拉取单条记录并打开抽屉
  useEffect(() => {
    if (!focusHistoryId) return;
    let cancelled = false;
    void (async () => {
      try {
        const hit = await api.getHistoryItem(focusHistoryId);
        if (cancelled) return;
        setDrawerEmbyItem(null);
        setDrawerItem(hit);
      } catch (err) {
        if (cancelled) return;
        if (err instanceof ApiError && err.status === 404) {
          toast.info('未找到该条记录', `#${focusHistoryId} 可能已被清理`);
        } else {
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

  const openEmbyDrawer = useCallback((item: EmbyBrowseItem, serverUrl?: string) => {
    setDrawerItem(null);
    if (serverUrl) setEmbyServerUrl(serverUrl);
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
        setView('posters');
      }
    },
    [source],
  );

  // KuraKeep 筛选复位
  const hasKuraKeepFilters = Boolean(
    mediaType ||
      suffix ||
      quality ||
      provider ||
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
    !provider &&
    !suffix &&
    minRating === 0 &&
    !selectedTag &&
    !suspectOnly &&
    !linkStatus &&
    !embyStatus;

  const resetQuickFilters = () => {
    setMediaType('');
    setQuality('');
    setProvider('');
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
    if (provider) sp.set('provider', provider);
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

  const totalPages = Math.max(1, Math.ceil(total / PAGE_SIZE));

  const liveCountText = useMemo(() => {
    if (source === 'emby') {
      return embySummary.countText;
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
    embySummary.countText,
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

  const renderActorsView = () => {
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
  };

  const renderTable = () => {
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
  let body: ReactNode = null;
  if (source === 'kurakeep') {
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

  const showPagination = source === 'kurakeep' && view !== 'actors' && total > 0;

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
              loading={embySummary.loading}
              onClick={() => setEmbyRefreshNonce((n) => n + 1)}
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
              }}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  setPage(1);
                  setAppliedQuery(queryInput.trim());
                }
              }}
            />
            {source === 'kurakeep' ? (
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
            ) : null}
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

              {actor ? (
                <button
                  type="button"
                  className="emby-actor-active-chip"
                  aria-label={`清除演员筛选 ${actor}`}
                  data-testid="active-actor-chip"
                  onClick={() => {
                    setActor('');
                    setPage(1);
                  }}
                >
                  <span>演员: {actor}</span>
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
                active={embyStatus === 'pending'}
                aria-label="筛选 Emby 待同步"
                data-testid="filter-emby-pending"
                onClick={() => {
                  setEmbyStatus((v) => (v === 'pending' ? '' : 'pending'));
                  setPage(1);
                }}
              >
                Emby 待同步
              </Chip>
              <Chip
                active={embyStatus === 'missing'}
                aria-label="筛选 Emby 未匹配"
                data-testid="filter-emby-missing"
                onClick={() => {
                  setEmbyStatus((v) => (v === 'missing' ? '' : 'missing'));
                  setPage(1);
                }}
              >
                Emby 未匹配
              </Chip>

              {summaryProviders.length > 0 || provider ? (
                <select
                  className="input emby-filter-select"
                  aria-label="按刮削源筛选"
                  data-testid="filter-provider-select"
                  value={provider}
                  onChange={(e) => {
                    setProvider(e.target.value);
                    setPage(1);
                  }}
                >
                  <option value="">全部刮削源</option>
                  {summaryProviders.map((p) => (
                    <option key={p.name} value={p.name}>
                      {p.count ? `${p.name} (${p.count})` : p.name}
                    </option>
                  ))}
                  {provider && !summaryProviders.some((p) => p.name === provider) ? (
                    <option value={provider}>{provider}</option>
                  ) : null}
                </select>
              ) : null}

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
        ) : null}

        {source === 'emby' ? (
          <EmbyBrowserView
            query={appliedQuery}
            actorFilter={embyActor}
            onActorFilterChange={setEmbyActor}
            onClearQuery={() => {
              setQueryInput('');
              setAppliedQuery('');
            }}
            onOpenDetail={openEmbyDrawer}
            activeDetailId={drawerEmbyItem?.id ?? null}
            onNavigate={onNavigate}
            refreshNonce={embyRefreshNonce}
            onSummaryChange={(next) => {
              setEmbySummary(next);
              if (next.serverUrl) setEmbyServerUrl(next.serverUrl);
            }}
          />
        ) : (
          <>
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
                    <ChevronLeft size={14} aria-hidden="true" />
                    上一页
                  </Button>
                  <Button
                    size="sm"
                    disabled={page >= totalPages || loading}
                    aria-label="下一页"
                    onClick={() => setPage((p) => Math.min(totalPages, p + 1))}
                  >
                    下一页
                    <ChevronRight size={14} aria-hidden="true" />
                  </Button>
                </div>
              </div>
            ) : null}
          </>
        )}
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
