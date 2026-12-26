import { lazy, memo, Suspense, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import {
  Clapperboard,
  Download,
  RefreshCw,
  SlidersHorizontal,
  Star,
  X,
} from 'lucide-react';
import { HistoryDetailDrawer } from '../components/HistoryDetailDrawer';
import { useToast } from '../components/Toast';
import {
  Button,
  Chip,
  EmptyState,
  InlineRow,
  PageHeader,
  SearchInput,
  SectionTabs,
  Skeleton,
  TableWrap,
  type SectionTabItem,
} from '../components/ui';
import { ApiError, api } from '../lib/api';
import { useCategories } from '../lib/categories';
import { actionLabel, formatBytes, formatTimestamp, isTruthyFlag, safeParseJsonArray } from '../lib/format';
import type {
  EmbyBrowseItem,
  HistoryItem,
  LibraryTabId,
  NavPage,
} from '../types/api';
import type { EmbySummaryState } from './library/EmbyBrowserView';
import { LIBRARY_PAGE_SIZE, LibraryPager } from './library/LibraryPager';
import { useLibraryRequest } from './library/useLibraryRequest';
import '../styles/emby-library.css';
import '../styles/media-library.css';

const MediaIndexView = lazy(() =>
  import('./library/MediaIndexView').then((module) => ({
    default: module.MediaIndexView,
  })),
);
const LibraryRootsView = lazy(() =>
  import('./library/LibraryRootsView').then((module) => ({
    default: module.LibraryRootsView,
  })),
);
const EmbyBrowserView = lazy(() =>
  import('./library/EmbyBrowserView').then((module) => ({
    default: module.EmbyBrowserView,
  })),
);

export interface LibraryPageProps {
  activeTab?: LibraryTabId;
  onTabChange?: (tab: LibraryTabId) => void;
  initialActor?: string;
  initialQuery?: string;
  initialMissingKind?: string;
  initialRootId?: number;
  initialCategoryId?: string;
  refreshNonce?: number;
  /** 存在时自动拉取该条入库记录并打开详情抽屉 */
  focusHistoryId?: number;
  /** 可选：用于空态跳转「前往整理中心」或「前往 Emby 设置」 */
  onNavigate?: (page: NavPage, subTab?: string) => void;
}

type SuffixFilter = '' | 'C' | 'U';
type QualityFilter = '' | '4K' | '1080p' | '720p' | 'SD' | 'unknown';

const LIBRARY_TABS: ReadonlyArray<SectionTabItem<LibraryTabId>> = [
  { id: 'posters', label: '海报墙' },
  { id: 'roots', label: '索引目录' },
  { id: 'emby', label: 'Emby 媒体库' },
  { id: 'history', label: '入库记录' },
];

const QUALITY_OPTIONS = [
  ['', '全部画质'],
  ['4K', '4K'],
  ['1080p', '1080p'],
  ['720p', '720p'],
  ['SD', 'SD'],
  ['unknown', '未知画质'],
] as const;

function LibrarySearch({
  query,
  onSearch,
  placeholder,
}: {
  query: string;
  onSearch: (text: string) => void;
  placeholder: string;
}) {
  const [input, setInput] = useState(query);
  const [composing, setComposing] = useState(false);
  useEffect(() => setInput(query), [query]);
  useEffect(() => {
    if (composing || input.trim() === query) return;
    const timer = window.setTimeout(() => onSearch(input.trim()), 250);
    return () => window.clearTimeout(timer);
  }, [input, query, composing, onSearch]);

  return (
    <SearchInput
      placeholder={placeholder}
      aria-label="搜索媒体库"
      data-testid="lib-search-input"
      value={input}
      onChange={setInput}
      onCompositionStart={() => setComposing(true)}
      onCompositionEnd={() => setComposing(false)}
      onClear={() => {
        setInput('');
        onSearch('');
      }}
      onKeyDown={(event) => {
        if (event.key === 'Enter' && !event.nativeEvent.isComposing) onSearch(input.trim());
      }}
    />
  );
}

const ACTION_OPTIONS = [
  ['ingested', '仅入库成功'],
  ['', '全部记录（含预览）'],
  ['review', '待确认'],
  ['deleted_manual', '已彻底删除'],
  ['deleted_emby', 'Emby联动删除'],
  ['skipped', '已跳过'],
  ['dismissed', '已忽略'],
  ['error', '异常'],
] as const;

function SkeletonView({ view }: { view: 'posters' | 'table' }) {
  if (view === 'table') {
    return (
      <div className="panel-body" data-testid="library-loading">
        {[0, 1, 2, 3, 4].map((i) => (
          <Skeleton key={i} size="row" width="full" />
        ))}
      </div>
    );
  }
  return (
    <div className="emby-poster-grid" data-testid="library-loading">
      {Array.from({ length: 8 }, (_, i) => (
        <div key={i} className="emby-skeleton-card">
          <Skeleton className="emby-skeleton-poster" />
          <Skeleton size="sm" width="88" />
          <Skeleton size="xs" width="55" />
        </div>
      ))}
    </div>
  );
}

export const LibraryPage = memo(function LibraryPage({
  activeTab,
  onTabChange,
  initialActor = '',
  initialQuery = '',
  initialMissingKind = '',
  initialRootId,
  initialCategoryId,
  refreshNonce = 0,
  focusHistoryId,
  onNavigate,
}: LibraryPageProps) {
function embyStatusBadge(status?: string) {
  if (!status) return null;
  if (status === 'synced') return <span className="badge b-ok">Emby 已同步</span>;
  if (status === 'missing') return <span className="badge b-danger">Emby 未匹配</span>;
  if (status === 'pending') return <span className="badge b-warn">Emby 待同步</span>;
  return <span className="badge">{status}</span>;
}

  const toast = useToast();

  // 媒体库标签切换（支持 URL 深度同步）
  const [localTab, setLocalTab] = useState<LibraryTabId>(
    activeTab ?? (focusHistoryId ? 'history' : 'posters'),
  );
  const currentTab: LibraryTabId = activeTab ?? localTab;

  useEffect(() => {
    if (activeTab) setLocalTab(activeTab);
  }, [activeTab]);

  const handleTabChange = useCallback(
    (next: LibraryTabId) => {
      detailRequest.current?.abort();
      setLocalTab(next);
      if (onTabChange) onTabChange(next);
      else onNavigate?.('library', next);
    },
    [onNavigate, onTabChange],
  );

  const [indexActorFilter, setIndexActorFilter] = useState(initialActor);
  const [indexQueryFilter, setIndexQueryFilter] = useState(initialQuery.trim());
  const [indexMissingKindFilter, setIndexMissingKindFilter] = useState(initialMissingKind);
  const [indexRootIdFilter, setIndexRootIdFilter] = useState<number | undefined>(initialRootId);
  const [indexCategoryIdFilter, setIndexCategoryIdFilter] = useState<string | undefined>(initialCategoryId);
  const [indexRefreshNonce, setIndexRefreshNonce] = useState(0);
  const [indexCountText, setIndexCountText] = useState('读取中…');
  const [postersEmptyNoFilter, setPostersEmptyNoFilter] = useState(false);
  const [rootsCountText, setRootsCountText] = useState('');

  // 入库记录筛选与搜索
  const [showFilters, setShowFilters] = useState(false);
  const [appliedQuery, setAppliedQuery] = useState(initialQuery.trim());
  const isLocal = currentTab === 'history';

  // KuraKeep 入库筛选与数据
  const [mediaType, setMediaType] = useState('');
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

  // Emby 实库协调状态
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

  // 历史 / Emby 详情抽屉
  const { categories, getMeta } = useCategories();
  const [drawerItem, setDrawerItem] = useState<HistoryItem | null>(null);
  const [drawerEmbyItem, setDrawerEmbyItem] = useState<EmbyBrowseItem | null>(null);

  const detailRequest = useRef<AbortController | null>(null);

  // 概览或搜索跳转同步外部 props
  useEffect(() => {
    setActor(initialActor);
    setAppliedQuery(initialQuery.trim());
    setIndexActorFilter(initialActor);
    setIndexQueryFilter(initialQuery.trim());
    setIndexMissingKindFilter(initialMissingKind);
    setIndexRootIdFilter(initialRootId);
    setIndexCategoryIdFilter(initialCategoryId);
    setPage(1);
  }, [initialActor, initialQuery, initialMissingKind, initialRootId, initialCategoryId]);

  const handleSearch = useCallback((value: string) => {
    setPage(1);
    setAppliedQuery(value);
  }, []);

  const filters = useMemo(() => ({
    media_type: mediaType,
    action,
    q: appliedQuery,
    only_live: action === 'ingested',
    actor,
    provider,
    suffix,
    quality,
    link_status: linkStatus,
    emby_status: embyStatus,
    suspect_only: suspectOnly,
    min_rating: minRating,
    tag: selectedTag,
  }), [mediaType, action, appliedQuery, actor, provider, suffix, quality,
    linkStatus, embyStatus, suspectOnly, minRating, selectedTag]);
  const loadItems = useCallback((signal: AbortSignal) => (
    api.queryHistory({ ...filters, page, page_size: LIBRARY_PAGE_SIZE }, signal)
  ), [filters, page, refreshNonce]);
  const loadSummary = useCallback(
    (signal: AbortSignal) => api.getLibrarySummary(signal),
    [refreshNonce],
  );
  const history = useLibraryRequest(loadItems, isLocal);
  const summary = useLibraryRequest(
    loadSummary,
    (isLocal && !drawerItem && showFilters) || (currentTab === 'posters' && postersEmptyNoFilter),
  );
  const items = history.data?.items ?? [];
  const total = history.data?.total ?? 0;
  const qualityCounts = summary.data?.quality_counts ?? {};
  const summaryTags = summary.data?.tags ?? [];
  const summaryProviders = summary.data?.providers ?? [];
  const { reload: refreshItems, update: updateItems } = history;
  const { reload: refreshSummary } = summary;
  const refreshLocal = useCallback(() => {
    refreshItems();
    refreshSummary();
  }, [refreshItems, refreshSummary]);

  useEffect(() => {
    if (!history.data || page <= 1) return;
    const last = Math.max(1, Math.ceil(total / LIBRARY_PAGE_SIZE));
    if (page > last) setPage(last);
  }, [history.data, page, total]);

  // 深链：按 id 直接拉取单条记录并打开抽屉
  useEffect(() => {
    if (!focusHistoryId) return;
    setLocalTab('history');
    if (activeTab && activeTab !== 'history') {
      onTabChange?.('history');
    }
    const controller = new AbortController();
    detailRequest.current = controller;
    queueMicrotask(async () => {
      if (controller.signal.aborted) return;
      try {
        const hit = await api.getHistoryItem(focusHistoryId, controller.signal);
        if (controller.signal.aborted) return;
        setDrawerEmbyItem(null);
        setDrawerItem(hit);
      } catch (err) {
        if (controller.signal.aborted) return;
        if (err instanceof ApiError && err.status === 404) {
          toast.info('未找到该条记录', `#${focusHistoryId} 可能已被清理`);
        } else {
          toast.error('加载记录详情失败', err instanceof Error ? err.message : undefined);
        }
      }
    });
    return () => controller.abort();
  }, [focusHistoryId, toast, activeTab, onTabChange]);

  const handleItemUpdated = useCallback(
    (updated: HistoryItem) => {
      setDrawerItem((prev) => (prev?.id === updated.id ? updated : prev));
      refreshSummary();
      if (minRating || selectedTag || embyStatus || !history.data) {
        refreshItems();
      } else {
        updateItems((result) => ({
          ...result,
          items: result.items.map((item) => item.id === updated.id ? updated : item),
        }));
      }
    },
    [minRating, selectedTag, embyStatus, history.data, refreshSummary, refreshItems, updateItems],
  );

  const openHistoryDrawer = useCallback((item: HistoryItem) => {
    detailRequest.current?.abort();
    setDrawerEmbyItem(null);
    setDrawerItem(item);
  }, []);

  const openEmbyDrawer = useCallback((item: EmbyBrowseItem, serverUrl?: string) => {
    detailRequest.current?.abort();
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
      setAppliedQuery('');
      if (currentTab === 'emby') {
        setEmbyActor(actorName);
      } else {
        setActor(actorName);
        setPage(1);
      }
    },
    [currentTab],
  );

  const advancedFilters = [
    suffix === 'U' && '无码',
    quality !== '4K' && quality && (quality === 'unknown' ? '未知画质' : quality),
    provider,
    selectedTag,
    linkStatus && '仅文件失效',
    embyStatus && (embyStatus === 'missing' ? 'Emby 未匹配' : 'Emby 待同步'),
    suspectOnly && '疑似假片',
    action !== 'ingested' && ACTION_OPTIONS.find(([value]) => value === action)?.[1],
  ].filter(Boolean);
  const hasKuraKeepFilters = Boolean(
    mediaType || actor || appliedQuery || minRating || suffix || quality || advancedFilters.length,
  );

  const resetAllKuraKeepFilters = () => {
    setMediaType('');
    setQuality('');
    setProvider('');
    setSuffix('');
    setMinRating(0);
    setSelectedTag('');
    setSuspectOnly(false);
    setLinkStatus('');
    setEmbyStatus('');
    setActor('');
    setAction('ingested');
    setAppliedQuery('');
    setPage(1);
  };

  const exportHref = (format: 'csv' | 'json') => {
    const sp = new URLSearchParams();
    for (const [key, value] of Object.entries(filters)) {
      if (value) sp.set(key, String(value));
    }
    const extra = sp.toString();
    return `${api.exportHistoryUrl(format)}${extra ? `&${extra}` : ''}`;
  };

  const categoryIds = new Set(categories.filter((cat) => cat.enabled).map((cat) => cat.id));
  if (mediaType) categoryIds.add(mediaType);
  for (const item of items) {
    const id = item.media_type?.trim().toLowerCase();
    if (id) categoryIds.add(id);
  }

  function liveCountText() {
    if (currentTab === 'posters') return indexCountText;
    if (currentTab === 'roots') return rootsCountText;
    if (currentTab === 'emby') return embySummary.loading ? '读取中…' : embySummary.countText;
    if (history.loading) return '读取中…';
    if (history.error) return '读取失败';
    if (action !== 'ingested') return `${total} 条记录`;
    const ingestedTotal = summary.data?.totals.total_ingested;
    if (
      ingestedTotal !== undefined &&
      hasKuraKeepFilters &&
      total !== ingestedTotal
    ) {
      return `${total} / ${ingestedTotal} 条`;
    }
    return `${total} 条记录`;
  }

  const renderTable = () => {
    return (
      <TableWrap data-testid="library-table">
        <table className="tbl emby-table">
          <thead>
            <tr>
              <th>番号 / 片名</th>
              <th>演员</th>
              <th>规格 / 体积</th>
              <th>状态</th>
              <th>评分</th>
              <th>入库时间</th>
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
                    ? '预览'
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
                        <span className="badge b-danger">文件失效</span>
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
                  <td className="mono t-meta tnum u-nowrap">
                    {formatTimestamp(item.ts)}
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

  let historyBody: ReactNode = null;
  if (isLocal) {
    if (history.loading) {
      historyBody = <SkeletonView view="table" />;
    } else if (history.error) {
      historyBody = (
        <EmptyState
          icon={<Clapperboard />}
          title="读取入库记录失败"
          description={history.error}
          actions={<Button onClick={history.reload}>重试</Button>}
        />
      );
    } else if (items.length === 0) {
      historyBody = hasKuraKeepFilters ? (
        <div className="panel-body">
          <EmptyState
            icon={<Clapperboard size={20} />}
            title="没有符合筛选条件的入库记录"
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
            title="暂无入库记录"
            actions={
              onNavigate ? (
                <Button size="sm" variant="primary" onClick={() => onNavigate('organize', 'inbox')}>手动整理</Button>
              ) : undefined
            }
          />
        </div>
      );
    } else {
      historyBody = renderTable();
    }
  }

  return (
    <>
      <PageHeader
        title="媒体库"
        className="library-head"
        meta={<span aria-live="polite" className="tnum" data-testid="lib-source-count">{liveCountText()}</span>}
        actions={
          <>
            {onNavigate ? (
              <Button size="sm" variant="ghost" onClick={() => onNavigate('maintenance', 'backfill')}>
                缺失补齐
              </Button>
            ) : null}
            {isLocal ? (
              <div className="library-export" role="group" aria-label="导出影片记录">
                <Download aria-hidden="true" />
                {(['csv', 'json'] as const).map((format) => (
                  <a
                    key={format}
                    href={exportHref(format)}
                    download={`kurakeep-library.${format}`}
                    aria-label={`导出 ${format.toUpperCase()}`}
                    title={`导出当前影片筛选结果为 ${format.toUpperCase()}`}
                    data-testid={`export-${format}`}
                  >
                    {format.toUpperCase()}
                  </a>
                ))}
              </div>
            ) : null}
            {currentTab === 'history' || currentTab === 'emby' ? (
              <Button
                onClick={
                  isLocal
                    ? refreshLocal
                    : () => setEmbyRefreshNonce((n) => n + 1)
                }
                disabled={isLocal ? history.loading : embySummary.loading}
                aria-label={isLocal ? '刷新入库记录' : '刷新 Emby 媒体库'}
              >
                <RefreshCw
                  className={
                    (isLocal ? history.loading : embySummary.loading)
                      ? 'kk-spin'
                      : undefined
                  }
                  aria-hidden="true"
                />
                {currentTab === 'emby' ? '同步 Emby' : '刷新'}
              </Button>
            ) : null}
          </>
        }
        views={
          <SectionTabs<LibraryTabId>
            id="library"
            label="媒体库功能模块"
            tabs={LIBRARY_TABS}
            active={currentTab}
            onChange={handleTabChange}
          />
        }
      />

      <section className="panel emby-library-panel crystal-lens prism-view-glide" tabIndex={-1} aria-label="浏览媒体库">
        {currentTab === 'posters' ? (
          <Suspense fallback={<SkeletonView view="posters" />}>
            <MediaIndexView
              initialActor={indexActorFilter}
              initialQuery={indexQueryFilter}
              initialMissingKind={indexMissingKindFilter}
              initialRootId={indexRootIdFilter}
              initialCategoryId={indexCategoryIdFilter}
              legacyHistoryCount={summary.data?.totals.total_ingested ?? 0}
              refreshNonce={refreshNonce + indexRefreshNonce}
              onGoRoots={() => handleTabChange('roots')}
              onGoBackfill={() => onNavigate?.('maintenance', 'backfill')}
              onGoHistory={() => handleTabChange('history')}
              onCountTextChange={setIndexCountText}
              onEmptyStateChange={setPostersEmptyNoFilter}
            />
          </Suspense>
        ) : currentTab === 'roots' ? (
          <Suspense fallback={<SkeletonView view="table" />}>
            <LibraryRootsView
              onCountTextChange={setRootsCountText}
              onRootsChanged={() => setIndexRefreshNonce((n) => n + 1)}
            />
          </Suspense>
        ) : currentTab === 'emby' ? (
          <>
            <div className="emby-toolbar">
              <strong className="t-item">Emby 实库直连浏览</strong>
              <LibrarySearch
                key="emby"
                query={appliedQuery}
                onSearch={handleSearch}
                placeholder="搜索 Emby 片名、原名"
              />
            </div>
            <Suspense fallback={<SkeletonView view="posters" />}>
              <EmbyBrowserView
                query={appliedQuery}
                actorFilter={embyActor}
                onActorFilterChange={setEmbyActor}
                onClearQuery={() => setAppliedQuery('')}
                onOpenDetail={openEmbyDrawer}
                activeDetailId={drawerEmbyItem?.id ?? null}
                onNavigate={onNavigate}
                refreshNonce={embyRefreshNonce}
                onSummaryChange={(next) => {
                  setEmbySummary(next);
                  if (next.serverUrl) setEmbyServerUrl(next.serverUrl);
                }}
                onItemMutated={(updated) => {
                  setDrawerEmbyItem((prev) =>
                    prev?.id === updated.id ? { ...prev, ...updated } : prev,
                  );
                }}
                onItemDeleted={(deletedId) => {
                  setDrawerEmbyItem((prev) => (prev?.id === deletedId ? null : prev));
                  setIndexRefreshNonce((n) => n + 1);
                }}
              />
            </Suspense>
          </>
        ) : (
          <>
            <div className="emby-toolbar">
              <strong className="t-item">入库记录（整理流水记录）</strong>
              <LibrarySearch
                key="kurakeep-ledger"
                query={appliedQuery}
                onSearch={handleSearch}
                placeholder="搜索片名、番号、路径"
              />
            </div>

            <div className="library-filters" data-testid="lib-subbar">
                <div className="library-quick-filters">
                  <div className="library-category-line" role="group" aria-label="分类">
                    <Chip
                      active={!mediaType}
                      aria-label="全部分类"
                      data-testid="filter-all"
                      onClick={() => {
                        setMediaType('');
                        setPage(1);
                      }}
                    >
                      全部
                    </Chip>
                    {Array.from(categoryIds, getMeta).map((cat) => (
                      <Chip
                        key={cat.id}
                        active={mediaType === cat.id}
                        aria-label={`筛选${cat.name}`}
                        data-testid={`filter-${cat.id}`}
                        onClick={() => {
                          setMediaType((prev) => (prev === cat.id ? '' : cat.id));
                          setPage(1);
                        }}
                      >
                        <span className="library-category-dot" style={{ background: cat.colorMeta.dot }} aria-hidden="true" />
                        {cat.name}
                      </Chip>
                    ))}
                  </div>
                  <span className="emby-subbar-divider" aria-hidden="true" />
                  <div className="library-quick-group" role="group" aria-label="快捷筛选">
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
                      <Star aria-hidden="true" />4+
                    </Chip>
                  </div>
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
                      <span className="trunc">演员 · {actor}</span>
                      <X size={12} aria-hidden="true" />
                    </button>
                  ) : null}
                  <div className="library-filter-actions">
                    {hasKuraKeepFilters && (
                      <Button variant="ghost" onClick={resetAllKuraKeepFilters}>重置</Button>
                    )}
                    <Button
                      className="library-more"
                      aria-expanded={showFilters}
                      aria-controls="library-more-filters"
                      title={advancedFilters.join('、') || '查看全部筛选条件'}
                      onClick={() => setShowFilters((value) => !value)}
                    >
                      <SlidersHorizontal aria-hidden="true" />
                      {showFilters ? '收起' : '更多筛选'}
                      {advancedFilters.length > 0 ? ` (${advancedFilters.length})` : ''}
                    </Button>
                  </div>
                </div>
                {!showFilters && advancedFilters.length > 0 && (
                  <button type="button" className="library-filter-summary" onClick={() => setShowFilters(true)}>
                    已选 · {advancedFilters.join('、')}
                  </button>
                )}
                <div id="library-more-filters" hidden={!showFilters}>
                  {showFilters && (
                    <>
                      <div className="library-advanced-line">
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
                          aria-label="仅看文件失效"
                          data-testid="filter-deadlink"
                          onClick={() => {
                            setLinkStatus((v) => (v === 'missing' ? '' : 'missing'));
                            setPage(1);
                          }}
                        >
                          仅文件失效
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
                      </div>
                      <div className="library-advanced-line">
                        {summaryTags.length > 0 || selectedTag ? (
                          <select
                            className="input emby-filter-select"
                            aria-label="按标签筛选"
                            data-testid="filter-tag-select"
                            value={selectedTag}
                            onChange={(event) => {
                              setSelectedTag(event.target.value);
                              setPage(1);
                            }}
                          >
                            <option value="">全部标签</option>
                            {summaryTags.map((tag) => (
                              <option key={tag.name} value={tag.name}>{tag.name} ({tag.count})</option>
                            ))}
                            {selectedTag && !summaryTags.some((tag) => tag.name === selectedTag) && (
                              <option value={selectedTag}>{selectedTag}</option>
                            )}
                          </select>
                        ) : null}
                        {summaryProviders.length > 0 || provider ? (
                          <select
                            className="input emby-filter-select"
                            aria-label="按资料源筛选"
                            data-testid="filter-provider-select"
                            value={provider}
                            onChange={(e) => {
                              setProvider(e.target.value);
                              setPage(1);
                            }}
                          >
                            <option value="">全部资料源</option>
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
                        {summary.loading && <span className="t-meta" role="status">正在读取标签和资料源…</span>}
                        {summary.error && (
                          <Button size="sm" onClick={summary.reload}>重试读取标签和资料源</Button>
                        )}
                      </div>
                    </>
                  )}
                </div>
              </div>

            <div aria-busy={history.loading}>{historyBody}</div>
            <LibraryPager
              page={page}
              total={total}
              onChange={setPage}
            />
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
        onEmbyItemMutated={(updated) => {
          setDrawerEmbyItem(updated);
          setEmbyRefreshNonce((n) => n + 1);
        }}
        onEmbyItemDeleted={() => {
          setDrawerEmbyItem(null);
          setEmbyRefreshNonce((n) => n + 1);
          setIndexRefreshNonce((n) => n + 1);
        }}
      />
    </>
  );
});
