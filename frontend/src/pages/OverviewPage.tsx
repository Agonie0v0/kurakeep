import {
  lazy,
  Suspense,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type MouseEvent as ReactMouseEvent,
  type PointerEvent as ReactPointerEvent,
} from 'react';
import {
  Activity,
  Check,
  CheckCircle2,
  Clapperboard,
  Clock,
  Cloud,
  Database,
  Download,
  FlaskConical,
  FolderOpen,
  HardDrive,
  HeartPulse,
  Inbox,
  Pencil,
  Plus,
  RefreshCw,
  ScanEye,
  ShieldCheck,
  Sparkles,
  Square,
  Tags,
  Timer,
  Workflow,
  Zap,
  type LucideIcon,
} from 'lucide-react';
import { Button, Callout, Modal, ProgressBar, Skeleton } from '../components/ui';
import { HistoryDetailDrawer, coverSources } from '../components/HistoryDetailDrawer';
import { SECTION_META } from '../components/Navigation';
import { OpticVeil } from '../components/OpticVeil';
import { useToast } from '../components/Toast';
import {
  api,
  buildCnCoverUrl,
  buildEmbyImageUrl,
  buildMediaArtworkUrl,
  resolveScrapeImageUrl,
} from '../lib/api';
import { useCategories } from '../lib/categories';
import { useDiagnostics } from '../lib/diagnostics';
import {
  formatBytes,
  formatShortTime,
  normalizeReviewItem,
  phaseLabel,
} from '../lib/format';
import { isOfflineTaskActive, taskProgressPct } from '../lib/offline';
import {
  paletteForKey,
  spawnSparkles,
  useRollingNumber,
} from '../lib/prism-bus';
import type {
  BackfillSummary,
  CanonicalNavPage,
  HistoryItem,
  LibrarySummary,
  MediaItem,
  NavPage,
  OfflineTask,
  PanelResponse,
  ReviewItem,
  SystemStatus,
} from '../types/api';
import { IngestTrend } from './overview/IngestTrend';
import { LiquidStorageOrb } from './overview/LiquidStorageOrb';
import { PrismCoverflow, type HeroSlide } from './overview/PrismCoverflow';
import { useLibraryRequest } from './library/useLibraryRequest';
import '../styles/media-library.css';
import '../styles/overview.css';

const MediaDetailDrawer = lazy(() =>
  import('./library/MediaDetailDrawer').then((m) => ({
    default: m.MediaDetailDrawer,
  })),
);

function buildMediaSlideCovers(item: MediaItem): string[] {
  const out: string[] = [buildMediaArtworkUrl(item.id, 'poster')];
  if (item.history_id > 0) {
    out.push(buildCnCoverUrl(item.history_id));
  }
  if (item.emby_item_id) {
    out.push(buildEmbyImageUrl(item.emby_item_id, 'Primary'));
  }
  return Array.from(new Set(out.filter(Boolean)));
}

function formatQualityBadge(qualityTier?: string, suffix?: string): string | null {
  const q = (qualityTier || '').trim();
  const suf = (suffix || '').trim().replace(/^-+/, '');
  if (q && suf) return `${q}·${suf}`;
  if (q) return q;
  if (suf) return suf;
  return null;
}

function mediaItemToSlide(item: MediaItem): HeroSlide {
  const code = (item.number || '').trim().toUpperCase();
  const title = (
    item.title ||
    item.translated_title ||
    item.original_title ||
    item.number ||
    `#${item.id}`
  ).trim();
  return {
    key: `m:${item.id}`,
    mediaItemId: item.id,
    categoryId: item.category_id,
    code,
    title,
    actors: Array.isArray(item.actors) ? item.actors : [],
    qualityBadge: formatQualityBadge(item.quality_tier, item.suffix),
    rating: item.user_rating ?? 0,
    fileSize: item.file_size ?? 0,
    coverUrls: buildMediaSlideCovers(item),
    paletteSeed: item.number || item.id || title,
  };
}

const HERO_VIDEO_EXT_RE = /\.(?:mp4|mkv|avi|mov|wmv|ts|m2ts|flv|webm|rmvb|mpg|mpeg|m4v|3gp|strm)$/i;

/** 排除非番号多视频合集/目录型入库记录，避免首页封面轮播随机到文件夹集合 */
function isSingleWorkHistoryItem(item: HistoryItem): boolean {
  if ((item.jav_number || '').trim()) return true;
  const kept = Array.isArray(item.kept_files) ? item.kept_files : [];
  if (kept.length === 0) return Boolean((item.primary_file_id || '').trim());
  const videos = kept.filter((name) => HERO_VIDEO_EXT_RE.test((name || '').trim()));
  if (videos.length > 1) return false;
  if (videos.some((name) => /[\\/]/.test(name))) return false;
  return videos.length > 0 || Boolean((item.primary_file_id || '').trim());
}

function historyItemToSlide(item: HistoryItem): HeroSlide {
  const code = (item.jav_number || '').trim().toUpperCase();
  const title = (
    item.jav_title ||
    item.original_name ||
    item.jav_number ||
    `#${item.id}`
  ).trim();
  return {
    key: `h:${item.id}`,
    historyItem: item,
    categoryId: item.media_type,
    code,
    title,
    actors: Array.isArray(item.jav_actors) ? item.jav_actors : [],
    qualityBadge: formatQualityBadge(item.quality_tier, item.jav_suffix),
    rating: item.user_rating ?? 0,
    fileSize: item.file_size ?? 0,
    coverUrls: coverSources(item, 'poster'),
    paletteSeed: item.jav_number || item.id || item.original_name,
  };
}

export interface OverviewPageProps {
  status: SystemStatus | null;
  panel: PanelResponse | null;
  error: string;
  offlineTasks: OfflineTask[] | null | undefined;
  onRefresh: () => Promise<void>;
  onNewOffline: () => void;
  onNavigate: (page: NavPage, tab?: string) => void;
  onPreview: () => Promise<void>;
  onConfirmRun: () => void;
  onCancelRun: () => Promise<void>;
  onOpenLibrary: (opts: { focusId: number }) => void;
  onOpenReview: (id: number) => void;
  onOpenSetupWizard?: () => void;
}

const numberFmt = new Intl.NumberFormat('zh-CN');

type Shortcut = {
  name: string;
  icon: LucideIcon;
  page: NavPage | 'new';
  tab?: string;
};

function pageShortcut(page: CanonicalNavPage): Shortcut {
  const { name, icon } = SECTION_META[page];
  return { name, icon, page };
}

// 浏览器本地存储依赖数组索引（保留 0..15 顺序，新增项请追加至末尾）
const shortcuts: Shortcut[] = [
  { name: '手动整理', icon: Inbox, page: 'organize', tab: 'inbox' },
  { name: '新建下载', icon: Download, page: 'new' },
  pageShortcut('explorer'),
  { name: '画质升级', icon: ShieldCheck, page: 'maintenance', tab: 'replacement' },
  { name: '识别词与命名', icon: Tags, page: 'rules', tab: 'words' },
  { name: '番号调试', icon: FlaskConical, page: 'scraper', tab: 'search' },
  pageShortcut('organize'),
  { name: '别名学习', icon: Sparkles, page: 'rules', tab: 'learning' },
  pageShortcut('ops'),
  { name: '备份与恢复', icon: HardDrive, page: 'ops', tab: 'backup' },
  { name: '整理策略', icon: Timer, page: 'organize', tab: 'run' },
  pageShortcut('settings'),
  { name: 'Article 联动', icon: Workflow, page: 'organize', tab: 'article' },
  pageShortcut('scraper'),
  pageShortcut('actors'),
  pageShortcut('maintenance'),
];

const DEFAULT_SHORTCUTS = [13, 0, 14, 15, 1, 2];
const shortcutKey = 'kurakeep.shortcuts.v1';

function loadShortcuts(): number[] {
  try {
    const saved: unknown = JSON.parse(localStorage.getItem(shortcutKey) ?? 'null');
    if (
      Array.isArray(saved) &&
      saved.length === 6 &&
      new Set(saved).size === 6 &&
      saved.every((id) => Number.isInteger(id) && Boolean(shortcuts[id as number]))
    ) {
      return saved as number[];
    }
  } catch {
    /* 本地存储不可用时使用默认顺序 */
  }
  return DEFAULT_SHORTCUTS;
}

function handleLensPointerMove(e: ReactPointerEvent<HTMLElement>) {
  if (!window.matchMedia('(hover: hover) and (pointer: fine)').matches) return;
  const el = e.currentTarget;
  const r = el.getBoundingClientRect();
  el.style.setProperty('--mx', `${Math.round(e.clientX - r.left)}px`);
  el.style.setProperty('--my', `${Math.round(e.clientY - r.top)}px`);
}

function CapacityDialog({ close }: { close: () => void }) {
  const { data, error, reload } = useLibraryRequest(api.getLibrarySummary);
  const totalBytes = data?.total_bytes ?? 0;
  const buckets = data?.storage_ledger?.filter((bucket) => bucket.count > 0) ?? [];

  return (
    <Modal title="媒体容量台账" onClose={close}>
      <div className="capacity-list" data-testid="overview-storage-ledger">
        {error ? (
          <Callout role="alert" tone="danger" actions={<Button onClick={reload}>重试</Button>}>
            {error}
          </Callout>
        ) : null}
        {!error && !data ? <Skeleton panel /> : null}
        {data ? (
          <>
            <p>
              已入库 {numberFmt.format(data.totals.total_ingested)} 部 ·{' '}
              {totalBytes ? formatBytes(totalBytes) : '0 B'}
            </p>
            {buckets.map((bucket) => (
              <div key={bucket.key}>
                <span>
                  {bucket.label} · {numberFmt.format(bucket.count)} 部
                </span>
                <ProgressBar
                  value={totalBytes ? (100 * bucket.total_bytes) / totalBytes : 0}
                  ariaLabel={`${bucket.label} 容量占比`}
                />
                <span>{formatBytes(bucket.total_bytes)}</span>
              </div>
            ))}
            <p>
              其中 4K 影片 {numberFmt.format(data.quality_counts?.['4K'] ?? 0)} 部 · 已清理冗余文件{' '}
              {numberFmt.format(data.totals.deleted_junk)} 个
            </p>
          </>
        ) : null}
      </div>
    </Modal>
  );
}

function ShortcutsModal({
  chosen,
  onSave,
  onClose,
}: {
  chosen: number[];
  onSave: (next: number[]) => void;
  onClose: () => void;
}) {
  const [draft, setDraft] = useState<number[]>(chosen);
  const toast = useToast();

  const save = () => {
    if (draft.length !== 6) return;
    try {
      localStorage.setItem(shortcutKey, JSON.stringify(draft));
    } catch {
      toast.warning('浏览器存储不可用，快捷入口仅本次生效');
    }
    onSave(draft);
    onClose();
  };

  return (
    <Modal
      title={`自定义常用入口（${draft.length}/6）`}
      onClose={onClose}
      footer={
        <>
          <Button onClick={onClose}>取消</Button>
          <Button variant="primary" onClick={save} disabled={draft.length !== 6}>
            保存配置
          </Button>
        </>
      }
    >
      <div className="tool-choices">
        {shortcuts.map(({ name, icon: Icon }, id) => {
          const picked = draft.includes(id);
          return (
            <button
              key={id}
              type="button"
              aria-pressed={picked}
              disabled={!picked && draft.length >= 6}
              onClick={() =>
                setDraft(
                  picked ? draft.filter((v) => v !== id) : [...draft, id],
                )
              }
            >
              <Icon size={15} />
              {name}
              {picked ? <span>{draft.indexOf(id) + 1}</span> : null}
            </button>
          );
        })}
      </div>
    </Modal>
  );
}

function ReviewMiniCover({ item }: { item: ReviewItem }) {
  const norm = useMemo(() => normalizeReviewItem(item), [item]);
  const coverUrl = useMemo(() => {
    const movie = norm.movie;
    if (!movie) return null;
    return resolveScrapeImageUrl({
      provider: movie.provider,
      movieId: movie.id,
      imageUrl: movie.poster_url || movie.thumb_url || movie.cover_url,
      kind: 'primary',
    });
  }, [norm.movie]);

  const [failed, setFailed] = useState(false);
  useEffect(() => {
    setFailed(false);
  }, [coverUrl]);

  const pal = paletteForKey(norm.effectiveNumber || item.id || item.source_name);
  const bg = `radial-gradient(circle at 25% 20%, ${pal.a}, transparent 60%), linear-gradient(155deg, ${pal.b}, #0f172a)`;

  return (
    <OpticVeil mini className="rev-mini-box">
      <div className="rev-mini-fill" style={{ background: bg }}>
        {coverUrl && !failed ? (
          <img
            src={coverUrl}
            alt={norm.movie?.title || item.source_name}
            loading="lazy"
            decoding="async"
            referrerPolicy="no-referrer"
            className="prism-mini-img"
            onError={() => setFailed(true)}
          />
        ) : (
          <Clapperboard size={14} className="rev-mini-fallback" aria-hidden="true" />
        )}
      </div>
    </OpticVeil>
  );
}

function RecentMiniCover({ item }: { item: HistoryItem }) {
  const sources = useMemo(() => coverSources(item, 'poster'), [item]);
  const sourceKey = sources.join('|');
  const [idx, setIdx] = useState(0);

  useEffect(() => {
    setIdx(0);
  }, [sourceKey]);

  const src = sources[idx];
  const pal = paletteForKey(item.jav_number || item.id || item.original_name);
  const bg = `radial-gradient(circle at 25% 20%, ${pal.a}, transparent 62%), linear-gradient(155deg, ${pal.b}, #0f172a)`;

  return (
    <OpticVeil mini className="rec-mini-box">
      <div className="rev-mini-fill" style={{ background: bg }}>
        {src ? (
          <img
            key={src}
            src={src}
            alt={item.jav_title || item.original_name || item.jav_number || `#${item.id}`}
            loading="lazy"
            decoding="async"
            referrerPolicy="no-referrer"
            className="prism-mini-img"
            onError={() => setIdx((n) => n + 1)}
          />
        ) : (
          <Clapperboard size={13} className="rev-mini-fallback" aria-hidden="true" />
        )}
      </div>
    </OpticVeil>
  );
}

interface CategoryBreakdownRow {
  key: string;
  label: string;
  count: number;
  bytes: number;
  dotColor: string;
  pct: number;
}

export function OverviewPage(props: OverviewPageProps) {
  const {
    status,
    panel,
    error,
    offlineTasks,
    onRefresh,
    onNewOffline,
    onNavigate,
    onPreview,
    onConfirmRun,
    onCancelRun,
    onOpenLibrary,
    onOpenReview,
    onOpenSetupWizard,
  } = props;

  const toast = useToast();
  const { getMeta } = useCategories();
  const { diagnostics, runCheck, loading: diagLoading, error: diagError } = useDiagnostics();

  const [refreshing, setRefreshing] = useState(false);
  const [engineBusy, setEngineBusy] = useState(false);
  const [ledgerOpen, setLedgerOpen] = useState(false);
  const [shortcutsOpen, setShortcutsOpen] = useState(false);
  const [shortcutIds, setShortcutIds] = useState<number[]>(loadShortcuts);

  const [reviewItems, setReviewItems] = useState<ReviewItem[]>([]);
  const [reviewFailed, setReviewFailed] = useState(false);
  const [clearingReviewId, setClearingReviewId] = useState<number | null>(null);
  const [approvingId, setApprovingId] = useState<number | null>(null);
  const [backfill, setBackfill] = useState<BackfillSummary | null>(null);
  const [librarySummary, setLibrarySummary] = useState<LibrarySummary | null>(null);

  // 随机媒体库轮播 & 原地详情抽屉状态
  const [randomMediaItems, setRandomMediaItems] = useState<MediaItem[] | null>(null);
  const [randomHistoryItems, setRandomHistoryItems] = useState<HistoryItem[] | null>(null);
  const [shuffling, setShuffling] = useState(false);
  const [inspectMediaId, setInspectMediaId] = useState<number | null>(null);
  const [inspectHistoryItem, setInspectHistoryItem] = useState<HistoryItem | null>(null);
  const shuffleReqRef = useRef(0);
  const initialRandomFetchedRef = useRef(false);

  const loadRandomHero = useCallback(async (showSpinner = false) => {
    const reqId = ++shuffleReqRef.current;
    if (showSpinner) setShuffling(true);
    try {
      const mediaRes = await api.listMediaItems({
        page: 1,
        page_size: 9,
        sort: 'random',
        exclude_folders: true,
      });
      if (reqId !== shuffleReqRef.current) return;
      const mediaList = Array.isArray(mediaRes.items) ? mediaRes.items : [];
      if (mediaList.length > 0) {
        setRandomMediaItems(mediaList);
        setRandomHistoryItems(null);
        return;
      }
      const histRes = await api.queryHistory({
        page: 1,
        page_size: 27,
        only_live: true,
        action: 'ingested',
        sort: 'random',
      });
      if (reqId !== shuffleReqRef.current) return;
      const singleHist = (Array.isArray(histRes.items) ? histRes.items : [])
        .filter(isSingleWorkHistoryItem)
        .slice(0, 9);
      setRandomMediaItems([]);
      setRandomHistoryItems(singleHist);
    } catch {
      // 网络波动时平滑回退到 panel.recent，不清空当前展示
    } finally {
      if (showSpinner && reqId === shuffleReqRef.current) {
        window.setTimeout(() => setShuffling(false), 180);
      }
    }
  }, []);

  // 首次拿到 panel 后拉取一批媒体库随机封面（若原本为空库、后续产生入库也自动补拉）
  const hasAnyLibraryCount = (panel?.total_videos ?? panel?.totals.total_ingested ?? 0) > 0;
  useEffect(() => {
    if (!panel) return;
    if (!initialRandomFetchedRef.current) {
      initialRandomFetchedRef.current = true;
      void loadRandomHero(false);
      return;
    }
    if (
      hasAnyLibraryCount &&
      randomMediaItems !== null &&
      randomMediaItems.length === 0 &&
      (!randomHistoryItems || randomHistoryItems.length === 0)
    ) {
      void loadRandomHero(false);
    }
  }, [panel, hasAnyLibraryCount, randomMediaItems, randomHistoryItems, loadRandomHero]);

  // 拉取待确认队列（最多 4 条）
  useEffect(() => {
    if (!panel) return;
    let active = true;
    setReviewFailed(false);
    if (!panel.counts.pending) {
      setReviewItems([]);
      return;
    }
    void api
      .listReview('pending', 4)
      .then((res) => {
        if (active) setReviewItems(Array.isArray(res.items) ? res.items : []);
      })
      .catch(() => {
        if (active) setReviewFailed(true);
      });
    return () => {
      active = false;
    };
  }, [panel]);

  // 拉取缺失资产摘要
  useEffect(() => {
    if (!panel) return;
    let active = true;
    void api
      .getBackfillSummary()
      .then((sum) => {
        if (active) setBackfill(sum);
      })
      .catch(() => {});
    return () => {
      active = false;
    };
  }, [panel]);

  // 拉取分类容量汇总供分类分布卡片使用
  useEffect(() => {
    if (!panel) return;
    let active = true;
    const controller = new AbortController();
    void api
      .getLibrarySummary(controller.signal)
      .then((sum) => {
        if (active) setLibrarySummary(sum);
      })
      .catch(() => {});
    return () => {
      active = false;
      controller.abort();
    };
  }, [panel]);

  const handleRefresh = useCallback(async () => {
    if (refreshing) return;
    setRefreshing(true);
    try {
      await onRefresh();
    } finally {
      setRefreshing(false);
    }
  }, [refreshing, onRefresh]);

  const runEngineAction = async (fn: () => Promise<void>) => {
    if (engineBusy) return;
    setEngineBusy(true);
    try {
      await fn();
    } finally {
      setEngineBusy(false);
    }
  };

  const handleQuickApprove = async (
    item: ReviewItem,
    e: ReactMouseEvent<HTMLButtonElement>,
  ) => {
    if (approvingId !== null) return;
    if (!item.plan_id || item.plan_id <= 0) {
      onOpenReview(item.id);
      return;
    }
    const clickX = e.clientX;
    const clickY = e.clientY;
    setApprovingId(item.id);
    try {
      await api.approveReview(item.id, false, item.plan_id);
      spawnSparkles(clickX, clickY);
      setClearingReviewId(item.id);
      toast.success('已批准入库');
      window.setTimeout(() => {
        setClearingReviewId(null);
        setReviewItems((prev) => prev.filter((r) => r.id !== item.id));
        void onRefresh();
      }, 260);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '批准入库失败，请进入审核页面处理');
    } finally {
      setApprovingId(null);
    }
  };

  // 最近入库列表固定展示最新 5 条真实入库记录
  const recentRows = useMemo(
    () =>
      (panel?.recent ?? [])
        .filter((item) => !item.action || item.action === 'ingested')
        .slice(0, 5),
    [panel],
  );

  // 首页 3D 封面轮播优先展示随机抽样的媒体库单作品（排除多视频文件夹合集），空库或加载前平滑回退
  const heroSlides = useMemo<HeroSlide[]>(() => {
    if (randomMediaItems && randomMediaItems.length > 0) {
      return randomMediaItems.slice(0, 9).map(mediaItemToSlide);
    }
    if (randomHistoryItems && randomHistoryItems.length > 0) {
      return randomHistoryItems.slice(0, 9).map(historyItemToSlide);
    }
    return (panel?.recent ?? [])
      .filter((item) => (!item.action || item.action === 'ingested') && isSingleWorkHistoryItem(item))
      .slice(0, 9)
      .map(historyItemToSlide);
  }, [randomMediaItems, randomHistoryItems, panel]);

  const handleInspectSlide = useCallback((slide: HeroSlide) => {
    if (slide.mediaItemId) {
      setInspectHistoryItem(null);
      setInspectMediaId(slide.mediaItemId);
    } else if (slide.historyItem) {
      setInspectMediaId(null);
      setInspectHistoryItem(slide.historyItem);
    }
  }, []);

  const handleCloseMediaDrawer = useCallback(() => {
    setInspectMediaId(null);
  }, []);

  const handleMediaItemUpdated = useCallback((updated: MediaItem) => {
    setRandomMediaItems((prev) =>
      prev ? prev.map((it) => (it.id === updated.id ? updated : it)) : prev,
    );
  }, []);

  const handleMediaItemDeleted = useCallback(
    (deletedId: number) => {
      setInspectMediaId(null);
      setRandomMediaItems((prev) =>
        prev ? prev.filter((it) => it.id !== deletedId) : prev,
      );
      void onRefresh();
    },
    [onRefresh],
  );

  const handleMediaSelectActor = useCallback(() => {
    setInspectMediaId(null);
    onNavigate('actors');
  }, [onNavigate]);

  const handleCloseHistoryDrawer = useCallback(() => {
    setInspectHistoryItem(null);
  }, []);

  const handleHistoryItemUpdated = useCallback(
    (updated: HistoryItem) => {
      setInspectHistoryItem(updated);
      setRandomHistoryItems((prev) =>
        prev ? prev.map((it) => (it.id === updated.id ? updated : it)) : prev,
      );
      void onRefresh();
    },
    [onRefresh],
  );

  const handleHistorySelectActor = useCallback(() => {
    setInspectHistoryItem(null);
    onNavigate('actors');
  }, [onNavigate]);

  const totalIngested = panel?.totals.total_ingested ?? 0;
  const totalVideos = panel ? (panel.total_videos ?? totalIngested) : 0;
  const rollingTotal = useRollingNumber(totalVideos);
  const count4k = panel?.count_4k ?? 0;
  const pct4k = totalVideos > 0 ? Math.round((count4k / totalVideos) * 100) : 0;

  const activeOffline = useMemo(
    () => (offlineTasks ?? []).filter(isOfflineTaskActive),
    [offlineTasks],
  );
  const activeOfflineBytes = useMemo(
    () => activeOffline.reduce((acc, t) => acc + (t.size > 0 ? t.size : 0), 0),
    [activeOffline],
  );

  const pendingCount = panel?.counts.pending ?? 0;
  const missingCore = backfill?.items_missing_core ?? 0;
  const missingPoster = backfill?.missing_by_kind?.['poster'] ?? 0;
  const missingNfo = backfill?.missing_by_kind?.['nfo'] ?? 0;
  const dupCount = panel?.counts.duplicates ?? 0;
  const deadlinkCount = panel?.counts.deadlinks ?? 0;
  const embyPendingCount = panel?.emby_enabled ? (panel.counts.emby ?? 0) : 0;

  // 分类分布条：优先使用 librarySummary.storage_ledger，加载中时平滑回退到 panel.categories
  const categoryBreakdown = useMemo<CategoryBreakdownRow[]>(() => {
    const ledger = librarySummary?.storage_ledger ?? [];
    const activeBuckets = ledger.filter((b) => b.count > 0 || b.total_bytes > 0);
    if (activeBuckets.length > 0) {
      const sorted = [...activeBuckets]
        .sort((a, b) => b.count - a.count || b.total_bytes - a.total_bytes)
        .slice(0, 4);
      const sumCount = sorted.reduce((acc, b) => acc + b.count, 0);
      const sumBytes = sorted.reduce((acc, b) => acc + b.total_bytes, 0);
      return sorted.map((bucket) => {
        const meta = getMeta(bucket.key);
        const ratio =
          sumBytes > 0
            ? (bucket.total_bytes / sumBytes) * 100
            : sumCount > 0
              ? (bucket.count / sumCount) * 100
              : 0;
        return {
          key: bucket.key,
          label: bucket.label || meta.name,
          count: bucket.count,
          bytes: bucket.total_bytes,
          dotColor: meta.colorMeta.dot,
          pct: Math.min(100, Math.max(bucket.count > 0 ? 6 : 0, Math.round(ratio))),
        };
      });
    }

    const cats = (panel?.categories ?? []).filter((c) => c.enabled).slice(0, 4);
    const byCat = panel?.totals.by_category ?? {};
    const fallbackCounts = cats.map((cat) => {
      const direct = byCat[cat.id];
      if (typeof direct === 'number') return direct;
      if (cat.id === 'jav') return panel?.totals.jav_ingested ?? 0;
      if (cat.id === 'cn') return panel?.totals.cn_ingested ?? 0;
      return 0;
    });
    const maxCount = Math.max(1, ...fallbackCounts);
    return cats.map((cat, idx) => {
      const cnt = fallbackCounts[idx] ?? 0;
      const meta = getMeta(cat.id);
      return {
        key: cat.id,
        label: cat.name || meta.name,
        count: cnt,
        bytes: 0,
        dotColor: meta.colorMeta.dot,
        pct: cnt > 0 ? Math.min(100, Math.max(8, Math.round((cnt / maxCount) * 100))) : 0,
      };
    });
  }, [librarySummary, panel, getMeta]);

  const storageName =
    panel?.backend === '115'
      ? '115'
      : panel?.backend === 'local'
        ? '本地'
        : 'CD2';

  const storageDotClass = !panel?.storage_configured
    ? 'is-idle'
    : diagnostics?.storage.ok === true
      ? 'is-ok'
      : diagnostics?.storage.ok === false
        ? 'is-bad'
        : 'is-idle';

  const embyDotClass = !panel?.emby_enabled
    ? 'is-idle'
    : diagnostics?.emby?.ok === true
      ? 'is-ok'
      : diagnostics?.emby?.ok === false
        ? 'is-bad'
        : 'is-idle';

  const strmDotClass =
    diagnostics?.strm?.enabled === false
      ? 'is-idle'
      : diagnostics?.strm?.ok === true
        ? 'is-ok'
        : diagnostics?.strm?.ok === false
          ? 'is-bad'
          : 'is-idle';

  const runPct =
    status?.running && status.total > 0
      ? Math.min(100, Math.round((100 * status.processed) / status.total))
      : 0;

  const scheduleSubtitle = useMemo(() => {
    if (totalVideos > totalIngested && totalIngested > 0) {
      return `${numberFmt.format(totalIngested)} 个合集/作品`;
    }
    if (status?.scheduler_enabled && status.next_run_at) {
      return `下次自动整理：${formatShortTime(status.next_run_at)}`;
    }
    if (status?.last_run_at) {
      return `上次整理：${formatShortTime(status.last_run_at)}`;
    }
    return status?.configured ? '自动整理已就绪' : '请先完成存储与目录配置';
  }, [totalVideos, totalIngested, status]);

  return (
    <div className="prism-overview prism-view-glide">
      {status?.last_error ? (
        <Callout
          role="alert"
          tone="danger"
          actions={
            <Button size="sm" onClick={() => onNavigate('ops', 'logs')}>
              查看日志
            </Button>
          }
        >
          {status.last_error}
        </Callout>
      ) : null}

      {error ? (
        <Callout
          tone="danger"
          role="alert"
          actions={
            <Button
              size="sm"
              disabled={refreshing}
              onClick={() => void handleRefresh()}
            >
              <RefreshCw size={14} className={refreshing ? 'kk-spin' : ''} />
              重试
            </Button>
          }
        >
          {panel ? '刷新失败，当前显示上次数据。' : '概览暂时不可用。'}
          {error}
        </Callout>
      ) : null}

      {!panel && !error ? (
        <div role="status" aria-label="正在读取概览">
          <Skeleton panel />
        </div>
      ) : null}

      {panel ? (
        <div className="spatial-overview-shell">
          {/* UPPER HERO: Full-Width Dramatic Floating 3D Coverflow + Compact Cinema Ribbon */}
          <PrismCoverflow
            slides={heroSlides}
            shuffling={shuffling}
            onShuffle={() => void loadRandomHero(true)}
            onInspectSlide={handleInspectSlide}
            status={status}
            panel={panel}
            refreshing={refreshing}
            onRefresh={() => void handleRefresh()}
            onNavigate={onNavigate}
            onNewOffline={onNewOffline}
            onOpenSetupWizard={onOpenSetupWizard}
          />

          {/* LOWER DECK: Full-Width 4-Column Asymmetric Glass Bento Deck */}
          <section className="bento-deck" aria-label="核心概览与快捷操作">
            {/* BENTO 1: 媒体库与整理 */}
            <article
              className="crystal-lens bento-card bento-engine-card"
              data-testid="overview-kpi-grid"
              onPointerMove={handleLensPointerMove}
            >
              <div className="card-main">
                <div className="lens-head">
                  <span className="lens-title">
                    <Database size={15} />
                    媒体库与整理
                  </span>
                  <span
                    className={`prism-badge ${
                      status?.running
                        ? 'b-prism'
                        : status?.configured
                          ? 'b-ok'
                          : 'b-warn'
                    }`}
                  >
                    {status?.running
                      ? `运行中 ${status.processed}/${status.total || '—'}`
                      : status?.configured
                        ? '已就绪'
                        : '待配置'}
                  </span>
                </div>

                <div className="liquid-row">
                  <LiquidStorageOrb
                    totalBytes={panel.total_bytes}
                    onClick={() => setLedgerOpen(true)}
                  />
                  <div className="lens-odo-col">
                    <div className="lens-caption">已入库影片</div>
                    <button
                      type="button"
                      className="big-odo tnum"
                      data-testid="kpi-library"
                      onClick={() => onNavigate('library')}
                      title="进入媒体库"
                    >
                      {numberFmt.format(rollingTotal)}
                    </button>
                    <div className="lens-sub-note trunc" title={scheduleSubtitle}>
                      {scheduleSubtitle}
                    </div>
                    <div className="lens-chip-row">
                      <span className="prism-badge b-accent tnum">
                        4K {pct4k}% ({numberFmt.format(count4k)})
                      </span>
                      <button
                        type="button"
                        className="prism-badge lens-chip-btn"
                        data-testid="kpi-storage"
                        onClick={() => setLedgerOpen(true)}
                      >
                        容量明细 ›
                      </button>
                    </div>
                  </div>
                </div>

                {categoryBreakdown.length > 0 ? (
                  <div className="cat-breakdown is-compact" aria-label="媒体库分类分布">
                    {categoryBreakdown.slice(0, 3).map((row) => (
                      <button
                        key={row.key}
                        type="button"
                        className="cat-bar-row"
                        onClick={() => onNavigate('library')}
                        title={`前往媒体库查看 ${row.label}`}
                      >
                        <div className="cat-bar-top">
                          <span className="cat-bar-label trunc">
                            <i
                              className="cat-dot"
                              style={{ background: row.dotColor }}
                              aria-hidden="true"
                            />
                            {row.label}
                          </span>
                          <span className="cat-bar-nums mono tnum">
                            {numberFmt.format(row.count)} 部
                            {row.bytes > 0 ? ` · ${formatBytes(row.bytes)}` : ''}
                          </span>
                        </div>
                        <div className="cat-bar-track">
                          <i
                            style={{
                              width: `${row.pct}%`,
                              background: row.dotColor,
                            }}
                          />
                        </div>
                      </button>
                    ))}
                  </div>
                ) : null}

                <div className="health-pills" data-testid="overview-connectivity-matrix">
                  <button
                    type="button"
                    className="prism-badge health-pill"
                    onClick={() => void runCheck(false)}
                    title={diagnostics?.storage.message || `点击检测 ${storageName} 连接状态`}
                  >
                    <span className={`hp-dot ${storageDotClass}`} />
                    {storageName}
                    {diagnostics?.storage.latency_ms
                      ? ` ${diagnostics.storage.latency_ms}ms`
                      : ''}
                  </button>
                  <button
                    type="button"
                    className="prism-badge health-pill"
                    onClick={() =>
                      panel.emby_enabled
                        ? void runCheck(false)
                        : onNavigate('maintenance', 'emby')
                    }
                    title={
                      panel.emby_enabled
                        ? diagnostics?.emby?.message || '点击检测 Emby 连接状态'
                        : 'Emby 未启用，点击前往配置'
                    }
                  >
                    <span className={`hp-dot ${embyDotClass}`} />
                    Emby
                    {!panel.emby_enabled ? ' 未启用' : ''}
                  </button>
                  <button
                    type="button"
                    className="prism-badge health-pill"
                    onClick={() => onNavigate('strm')}
                    title={diagnostics?.strm?.message || '前往 STRM 同步中心'}
                  >
                    <span className={`hp-dot ${strmDotClass}`} />
                    STRM
                  </button>
                  <button
                    type="button"
                    className="prism-badge health-pill health-check-btn"
                    data-testid="overview-diagnose-btn"
                    disabled={diagLoading}
                    onClick={() => void runCheck(false)}
                    title="检测存储、Emby 与 STRM 服务连接状态"
                    aria-label="检查服务连接"
                  >
                    <HeartPulse size={12} className={diagLoading ? 'kk-spin' : ''} />
                    {diagLoading ? '检测中' : '体检'}
                  </button>
                </div>

                {diagError ? (
                  <p className="lens-inline-error" role="alert">
                    {diagError}
                  </p>
                ) : null}

                {status?.running ? (
                  <div className="lens-run-progress" role="status">
                    <div className="lens-run-progress-head">
                      <strong className="trunc">{phaseLabel(status.phase)}</strong>
                      <span className="mono tnum">{runPct}%</span>
                    </div>
                    <div className="prism-prog-bar">
                      <i style={{ width: `${runPct}%` }} />
                    </div>
                  </div>
                ) : null}
              </div>

              <div
                className={`lens-dual-actions${
                  !status?.running && !status?.configured && onOpenSetupWizard
                    ? ' is-triple'
                    : ''
                }`}
                data-testid="overview-engine-bar"
              >
                {status?.running ? (
                  <>
                    <button
                      type="button"
                      className="p-btn is-sm is-prism"
                      onClick={() => onNavigate('organize', 'run')}
                    >
                      查看进度
                    </button>
                    <button
                      type="button"
                      className="p-btn is-sm is-danger"
                      data-testid="overview-cancel-run"
                      disabled={engineBusy}
                      onClick={() => void runEngineAction(onCancelRun)}
                    >
                      <Square size={13} />
                      停止
                    </button>
                  </>
                ) : status?.configured ? (
                  <>
                    <button
                      type="button"
                      className="p-btn is-sm is-prism"
                      data-testid="overview-live-run"
                      disabled={engineBusy}
                      onClick={onConfirmRun}
                    >
                      <Zap size={14} />
                      开始整理
                    </button>
                    <button
                      type="button"
                      className="p-btn is-sm"
                      data-testid="overview-dry-run"
                      disabled={engineBusy}
                      onClick={() => void runEngineAction(onPreview)}
                    >
                      <ScanEye size={14} />
                      预览整理
                    </button>
                  </>
                ) : (
                  <>
                    {onOpenSetupWizard ? (
                      <button
                        type="button"
                        className="p-btn is-sm is-prism"
                        data-testid="overview-open-setup-wizard"
                        onClick={onOpenSetupWizard}
                      >
                        <Sparkles size={14} />
                        配置引导
                      </button>
                    ) : null}
                    {panel.storage_configured ? (
                      <button
                        type="button"
                        className={`p-btn is-sm${onOpenSetupWizard ? '' : ' is-prism'}`}
                        data-testid="overview-goto-auto-organize"
                        onClick={() => onNavigate('organize', 'routes')}
                      >
                        <FolderOpen size={14} />
                        设置目录
                      </button>
                    ) : (
                      <button
                        type="button"
                        className={`p-btn is-sm${onOpenSetupWizard ? '' : ' is-prism'}`}
                        onClick={() => onNavigate('settings', 'storage')}
                      >
                        <Cloud size={14} />
                        连接存储
                      </button>
                    )}
                    <button
                      type="button"
                      className="p-btn is-sm"
                      onClick={() => onNavigate('organize', 'inbox')}
                    >
                      <Inbox size={14} />
                      手动整理
                    </button>
                  </>
                )}
              </div>
            </article>

            {/* BENTO 2: 近 14 天入库趋势（加宽主视觉图表，默认常驻展开） */}
            <article
              className="crystal-lens bento-card bento-trend-card"
              onPointerMove={handleLensPointerMove}
            >
              <IngestTrend days={panel.daily_14d} />
            </article>

            {/* BENTO 3: 最近入库动态 */}
            <article
              className="crystal-lens bento-card bento-recent-card"
              onPointerMove={handleLensPointerMove}
            >
              <div className="lens-head">
                <div className="card-head-left">
                  <span className="lens-title">
                    <Clock size={15} />
                    最近入库
                  </span>
                  {recentRows.length > 0 ? (
                    <span className="prism-badge tnum">{recentRows.length}</span>
                  ) : null}
                </div>
                <button
                  type="button"
                  className="overview-link-btn"
                  onClick={() => onNavigate('library', 'history')}
                >
                  全部记录 ›
                </button>
              </div>

              {recentRows.length > 0 ? (
                <div className="recent-list" role="list">
                  {recentRows.map((item) => {
                    const code =
                      item.jav_number?.trim().toUpperCase() ||
                      getMeta(item.media_type).name ||
                      `#${item.id}`;
                    const title = (
                      item.jav_title ||
                      item.original_name ||
                      item.jav_number ||
                      `#${item.id}`
                    ).trim();
                    return (
                      <button
                        key={item.id}
                        type="button"
                        role="listitem"
                        className="recent-row"
                        onClick={() => onOpenLibrary({ focusId: item.id })}
                        title={title}
                      >
                        <RecentMiniCover item={item} />
                        <div className="recent-row-copy">
                          <div className="recent-row-top">
                            <span className="recent-code mono trunc">{code}</span>
                            <span className="recent-size mono tnum">
                              {item.file_size && item.file_size > 0
                                ? formatBytes(item.file_size)
                                : formatShortTime(item.ts)}
                            </span>
                          </div>
                          <span className="recent-title trunc">{title}</span>
                        </div>
                      </button>
                    );
                  })}
                </div>
              ) : (
                <div className="recent-empty-inline">
                  <span>暂无入库记录，开始整理后将显示在这里。</span>
                  <button
                    type="button"
                    className="p-btn is-xs"
                    onClick={() => onNavigate('organize', 'inbox')}
                  >
                    <Inbox size={13} />
                    手动整理
                  </button>
                </div>
              )}
            </article>

            {/* BENTO 4: 任务、维护与快捷入口 */}
            <article
              className="crystal-lens bento-card bento-ops-card"
              data-testid="overview-offline-panel"
              onPointerMove={handleLensPointerMove}
            >
              <div className="lens-head">
                <span className="lens-title">
                  <Activity size={15} />
                  任务与快捷入口
                </span>
                <button
                  type="button"
                  className="overview-subtle-btn"
                  onClick={() => setShortcutsOpen(true)}
                  title="自定义快捷入口"
                >
                  <Pencil size={12} />
                  自定义
                </button>
              </div>

              <div className="status-stack">
                {/* 离线下载 & 待确认紧凑状态 */}
                <div className="ops-dual-strip">
                  <div className="ops-strip-cell">
                    <div className="ops-strip-head">
                      <button
                        type="button"
                        className="ops-strip-link"
                        data-testid="kpi-offline"
                        onClick={() => onNavigate('offline')}
                      >
                        <Download size={13} />
                        <span>离线</span>
                        <strong className={`mono tnum${activeOffline.length > 0 ? ' is-accent' : ''}`}>
                          {offlineTasks === undefined || offlineTasks === null
                            ? '…'
                            : activeOffline.length}
                        </strong>
                      </button>
                      <button
                        type="button"
                        className="prism-badge b-accent lens-chip-btn"
                        onClick={onNewOffline}
                      >
                        <Plus size={11} />
                        新建
                      </button>
                    </div>
                  </div>

                  <div className="ops-strip-cell" data-testid="overview-review-panel">
                    <div className="ops-strip-head">
                      <button
                        type="button"
                        className="ops-strip-link"
                        data-testid="kpi-pending"
                        onClick={() => onNavigate('review')}
                      >
                        <CheckCircle2 size={13} />
                        <span>待确认</span>
                        <strong className={`mono tnum${pendingCount > 0 ? ' is-warn' : ''}`}>
                          {numberFmt.format(pendingCount)}
                        </strong>
                      </button>
                      <button
                        type="button"
                        className="overview-link-btn"
                        onClick={() => onNavigate('review')}
                      >
                        审核 ›
                      </button>
                    </div>
                  </div>
                </div>

                {/* 有活跃离线任务时展开实时进度 */}
                {activeOffline.length > 0 ? (
                  <div className="offline-mini-list">
                    {activeOffline.slice(0, 2).map((task) => {
                      const pct = taskProgressPct(task);
                      return (
                        <button
                          key={task.info_hash || task.url || task.name}
                          type="button"
                          className="off-mini-row"
                          onClick={() => onNavigate('offline')}
                        >
                          <div className="off-mini-head">
                            <span className="mono trunc">
                              {task.name || task.info_hash || '离线任务'}
                            </span>
                            <span className="mono tnum off-mini-pct">{pct}%</span>
                          </div>
                          <div className="prism-prog-bar is-thin">
                            <i style={{ width: `${pct}%` }} />
                          </div>
                        </button>
                      );
                    })}
                    {activeOfflineBytes > 0 ? (
                      <div className="status-sub-meta mono tnum">
                        活跃总计 {formatBytes(activeOfflineBytes)}
                      </div>
                    ) : null}
                  </div>
                ) : null}

                {/* 有待确认条目时展开快捷批准 */}
                {reviewItems.length > 0 ? (
                  <div className="review-mini-list">
                    {reviewItems.slice(0, 1).map((item) => {
                      const norm = normalizeReviewItem(item);
                      const title =
                        norm.movie?.title || item.manual_title || item.source_name;
                      return (
                        <div
                          key={item.id}
                          className={`review-mini-row${
                            clearingReviewId === item.id ? ' is-cleared' : ''
                          }`}
                        >
                          <ReviewMiniCover item={item} />
                          <div className="review-mini-meta">
                            <div className="review-mini-top">
                              <span className="prism-badge b-warn mono">
                                {norm.effectiveNumber || '待识别'}
                              </span>
                              <strong className="trunc" title={title}>
                                {title}
                              </strong>
                            </div>
                          </div>
                          <div className="review-mini-actions">
                            <button
                              type="button"
                              className="p-btn is-xs is-ok"
                              disabled={approvingId === item.id}
                              onClick={(e) => void handleQuickApprove(item, e)}
                            >
                              <Check size={12} />
                              批准
                            </button>
                            <button
                              type="button"
                              className="p-btn is-xs"
                              onClick={() => onOpenReview(item.id)}
                            >
                              查看
                            </button>
                          </div>
                        </div>
                      );
                    })}
                  </div>
                ) : reviewFailed ? (
                  <div className="status-inline-pill is-warn">
                    <span>待确认队列读取失败</span>
                    <button
                      type="button"
                      className="overview-link-btn"
                      onClick={() => onNavigate('review')}
                    >
                      前往处理 ›
                    </button>
                  </div>
                ) : null}

                {/* 资产维护速览 2x2 */}
                <div className="maint-grid-2x2" aria-label="资产维护速览">
                  <button
                    type="button"
                    className="maint-cell"
                    onClick={() => onNavigate('maintenance', 'backfill')}
                    title={`缺海报 ${numberFmt.format(missingPoster)} · 缺 NFO ${numberFmt.format(missingNfo)}`}
                  >
                    <span className="maint-cell-label">缺元数据</span>
                    <strong className={`tnum${missingCore > 0 ? ' is-warn' : ''}`}>
                      {numberFmt.format(missingCore)}
                    </strong>
                  </button>

                  <button
                    type="button"
                    className="maint-cell"
                    onClick={() => onNavigate('maintenance', 'cleanup')}
                  >
                    <span className="maint-cell-label">重复文件</span>
                    <strong className={`tnum${dupCount > 0 ? ' is-warn' : ''}`}>
                      {numberFmt.format(dupCount)}
                    </strong>
                  </button>

                  <button
                    type="button"
                    className="maint-cell"
                    onClick={() => onNavigate('maintenance', 'cleanup:deadlinks')}
                  >
                    <span className="maint-cell-label">失效链接</span>
                    <strong className={`tnum${deadlinkCount > 0 ? ' is-warn' : ''}`}>
                      {numberFmt.format(deadlinkCount)}
                    </strong>
                  </button>

                  <button
                    type="button"
                    className="maint-cell"
                    onClick={() => onNavigate('maintenance', 'emby')}
                  >
                    <span className="maint-cell-label">Emby 待同步</span>
                    {panel.emby_enabled ? (
                      <strong className={`tnum${embyPendingCount > 0 ? ' is-accent' : ''}`}>
                        {numberFmt.format(embyPendingCount)}
                      </strong>
                    ) : (
                      <span className="maint-cell-muted">未启用</span>
                    )}
                  </button>
                </div>

                {/* 6 项自定义快捷入口（3x2） */}
                <div className="shortcut-grid-inline" aria-label="常用功能快捷入口">
                  {shortcutIds.map((id) => {
                    const entry = shortcuts[id];
                    if (!entry) return null;
                    const { name, icon: Icon, page, tab } = entry;
                    return (
                      <button
                        key={id}
                        type="button"
                        className="shortcut-tile"
                        title={name}
                        data-testid={
                          page === 'organize' && tab === 'inbox'
                            ? 'overview-goto-manual-inbox'
                            : undefined
                        }
                        onClick={() => {
                          if (page === 'new') onNewOffline();
                          else onNavigate(page, tab);
                        }}
                      >
                        <span className="shortcut-tile-icon">
                          <Icon size={14} />
                        </span>
                        <span className="shortcut-tile-label trunc">{name}</span>
                      </button>
                    );
                  })}
                </div>
              </div>
            </article>
          </section>

          {ledgerOpen ? <CapacityDialog close={() => setLedgerOpen(false)} /> : null}
          {shortcutsOpen ? (
            <ShortcutsModal
              chosen={shortcutIds}
              onSave={setShortcutIds}
              onClose={() => setShortcutsOpen(false)}
            />
          ) : null}
          {inspectMediaId !== null ? (
            <Suspense fallback={null}>
              <MediaDetailDrawer
                itemId={inspectMediaId}
                onClose={handleCloseMediaDrawer}
                onItemUpdated={handleMediaItemUpdated}
                onItemDeleted={handleMediaItemDeleted}
                onSelectActor={handleMediaSelectActor}
              />
            </Suspense>
          ) : null}
          {inspectHistoryItem ? (
            <HistoryDetailDrawer
              item={inspectHistoryItem}
              onClose={handleCloseHistoryDrawer}
              onItemUpdated={handleHistoryItemUpdated}
              onSelectActor={handleHistorySelectActor}
            />
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
