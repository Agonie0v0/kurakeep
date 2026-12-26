import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type FormEvent,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
} from 'react';
import { createPortal } from 'react-dom';
import {
  AlertTriangle,
  Camera,
  Check,
  ChevronDown,
  Clapperboard,
  ExternalLink,
  Eye,
  EyeOff,
  Heart,
  Link2,
  Play,
  Plus,
  RefreshCw,
  Sparkles,
  Star,
  Trash2,
  Tv,
  Upload,
  X,
} from 'lucide-react';
import {
  api,
  buildCnCoverUrl,
  buildEmbyImageUrl,
  resolveScrapeImageUrl,
} from '../lib/api';
import { useCategories } from '../lib/categories';
import {
  actionLabel,
  coverSourceLabel,
  formatBytes,
  formatTimestamp,
  isTruthyFlag,
  safeParseJsonArray,
} from '../lib/format';
import { paletteForKey } from '../lib/prism-bus';
import { safeExternalHref } from '../lib/url';
import type {
  EmbyAncestorNode,
  EmbyBrowseItem,
  EmbyBrowsePerson,
  HistoryItem,
} from '../types/api';
import { formatNavHash } from './Navigation';
import { OpticVeil } from './OpticVeil';
import '../styles/emby-library.css';
import { useToast } from './Toast';
import { Badge, Button, Cluster, InlineRow, Modal, artIndexFor } from './ui';

export interface HistoryDetailContentProps {
  item: HistoryItem | null;
  onItemUpdated?: (updated: HistoryItem) => void;
  testId?: string;
  inInspector?: boolean;
  embyItem?: EmbyBrowseItem | null;
  embyServerUrl?: string;
  onSelectActor?: (actor: string) => void;
  onRequestClose?: () => void;
  onEmbyItemMutated?: (updated: EmbyBrowseItem) => void;
  onEmbyItemDeleted?: (itemId: string) => void;
  onModalOpenChange?: (open: boolean) => void;
}

export interface HistoryDetailDrawerProps {
  item: HistoryItem | null;
  onClose: () => void;
  onItemUpdated?: (updated: HistoryItem) => void;
  embyItem?: EmbyBrowseItem | null;
  embyServerUrl?: string;
  onSelectActor?: (actor: string) => void;
  onEmbyItemMutated?: (updated: EmbyBrowseItem) => void;
  onEmbyItemDeleted?: (itemId: string) => void;
}

/** 按优先级给出封面候选地址：已入库条目优先读本地缓存封面与 Emby 本地代理，缺省时再回退外站刮削图片代理。 */
export function coverSources(
  item: HistoryItem,
  variant: 'poster' | 'backdrop',
  bust?: number,
): string[] {
  const out: string[] = [];
  const localCoverUrl = item.cover_file
    ? buildCnCoverUrl(item.id, bust ? `${item.cover_file}-${bust}` : item.cover_file)
    : '';
  const embyUrl = item.emby_item_id
    ? buildEmbyImageUrl(
        item.emby_item_id,
        variant === 'poster' ? 'Primary' : 'Backdrop',
      )
    : '';

  if (variant === 'poster') {
    if (localCoverUrl) out.push(localCoverUrl);
    if (embyUrl) out.push(embyUrl);
  } else {
    if (embyUrl) out.push(embyUrl);
    if (localCoverUrl) out.push(localCoverUrl);
  }

  const provider = (item.jav_provider || '').trim().toLowerCase();
  if (provider === 'tpdb') {
    const tpdbUrl = resolveScrapeImageUrl({
      provider: item.jav_provider,
      movieId: item.jav_id,
      imageUrl: item.jav_cover_url,
      kind: variant === 'poster' ? 'primary' : 'backdrop',
    });
    if (tpdbUrl) out.push(tpdbUrl);
  } else if (item.jav_provider && item.jav_id) {
    const kinds: Array<'primary' | 'thumb' | 'backdrop'> =
      variant === 'poster' ? ['primary', 'thumb'] : ['backdrop', 'thumb', 'primary'];
    for (const kind of kinds) {
      const url = resolveScrapeImageUrl({
        provider: item.jav_provider,
        movieId: item.jav_id,
        imageUrl: item.jav_cover_url,
        kind,
      });
      if (url) out.push(url);
    }
  } else if (item.jav_cover_url) {
    const resolved = resolveScrapeImageUrl({
      imageUrl: item.jav_cover_url,
      kind: variant === 'poster' ? 'primary' : 'backdrop',
    });
    if (resolved) out.push(resolved);
  }
  return Array.from(new Set(out.filter(Boolean)));
}

/** 按优先级给出 Emby 实库封面地址列表：Poster 优先 Primary，Backdrop 优先 Backdrop。 */
export function embyCoverSources(
  item: EmbyBrowseItem,
  variant: 'poster' | 'backdrop',
  maxWidth?: number,
): string[] {
  const out: string[] = [];
  if (variant === 'poster') {
    if (item.has_primary !== false) out.push(buildEmbyImageUrl(item.id, 'Primary', maxWidth));
    if (item.has_backdrop) out.push(buildEmbyImageUrl(item.id, 'Backdrop', maxWidth));
  } else {
    if (item.has_backdrop !== false) out.push(buildEmbyImageUrl(item.id, 'Backdrop', maxWidth));
    if (item.has_primary !== false) out.push(buildEmbyImageUrl(item.id, 'Primary', maxWidth));
  }
  return Array.from(new Set(out.filter(Boolean)));
}

export type CoverCodeSize = 'sm' | 'md' | 'lg' | 'xl';

export function ArtCoverSources({
  sources,
  alt,
  seed,
  code,
  variant,
  codeSize,
  className,
  mini = false,
  allowHoverReveal = true,
  children,
}: {
  sources: string[];
  alt: string;
  seed: string;
  code: string;
  variant: 'poster' | 'backdrop';
  codeSize?: CoverCodeSize;
  className?: string;
  mini?: boolean;
  allowHoverReveal?: boolean;
  children?: ReactNode;
}) {
  const sourceKey = sources.join('|');
  const prevSourceKeyRef = useRef(sourceKey);
  const imgRef = useRef<HTMLImageElement | null>(null);
  const [idx, setIdx] = useState(0);
  const [loaded, setLoaded] = useState(false);

  useLayoutEffect(() => {
    if (prevSourceKeyRef.current !== sourceKey) {
      prevSourceKeyRef.current = sourceKey;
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

  return (
    <div
      className={[
        `art art-${artIndexFor(seed)} ${variant}`,
        loaded ? 'is-img-loaded' : '',
        className,
      ]
        .filter(Boolean)
        .join(' ')}
    >
      {src ? (
        <OpticVeil
          mini={mini || !loaded}
          allowHoverReveal={allowHoverReveal}
          className="prism-cover-veil"
        >
          <img
            ref={imgRef}
            key={src}
            src={src}
            loading="lazy"
            alt={alt}
            decoding="async"
            referrerPolicy="no-referrer"
            className={`art-img is-fade${loaded ? ' is-loaded' : ''}`}
            onLoad={() => setLoaded(true)}
            onError={() => {
              setLoaded(false);
              setIdx((n) => n + 1);
            }}
          />
        </OpticVeil>
      ) : null}
      {!loaded && <Clapperboard className="art-placeholder" aria-hidden="true" />}
      {children}
      <div className={codeSize ? `art-code is-${codeSize}` : 'art-code'}>{code}</div>
    </div>
  );
}

/** 演员圆形头像（修复浏览器同步缓存竞态，并支持三级隐私遮罩） */
export function ActorPortrait({
  name,
  imageUrl,
}: {
  name: string;
  imageUrl: string | null;
}) {
  const prevUrlRef = useRef(imageUrl);
  const imgRef = useRef<HTMLImageElement | null>(null);
  const [loaded, setLoaded] = useState(false);
  const [failed, setFailed] = useState(false);

  useLayoutEffect(() => {
    if (prevUrlRef.current !== imageUrl) {
      prevUrlRef.current = imageUrl;
      setLoaded(false);
      setFailed(false);
    }
  }, [imageUrl]);

  useLayoutEffect(() => {
    const img = imgRef.current;
    if (!imageUrl || failed || !img) {
      setLoaded(false);
      return;
    }
    if (img.complete && img.naturalWidth > 0) {
      setLoaded(true);
    }
  }, [imageUrl, failed]);

  return (
    <div className={`emby-actor-portrait art-${artIndexFor(name)}`}>
      {imageUrl && !failed ? (
        <OpticVeil mini className="prism-avatar-veil">
          <img
            ref={imgRef}
            src={imageUrl}
            loading="lazy"
            alt={name}
            decoding="async"
            referrerPolicy="no-referrer"
            className={`emby-actor-portrait-img${loaded ? ' is-loaded' : ''}`}
            onLoad={() => setLoaded(true)}
            onError={() => {
              setLoaded(false);
              setFailed(true);
            }}
          />
        </OpticVeil>
      ) : null}
      {!loaded ? (
        <span className="emby-actor-initial" aria-hidden="true">
          {name.slice(0, 1)}
        </span>
      ) : null}
    </div>
  );
}

/** 媒体库海报 / 剧照卡片（3D 倾角 + 镜面高光 + 氛围阴影） */
export function MediaTile({
  variant,
  selected = false,
  testId,
  ariaLabel,
  onOpen,
  cover,
  cornerMarks,
  rating,
  playbackPct,
  title,
  subLine,
  isFolder = false,
  glowSeed,
}: {
  variant: 'poster' | 'backdrop';
  selected?: boolean;
  testId: string;
  ariaLabel: string;
  onOpen: () => void;
  cover: ReactNode;
  cornerMarks?: ReactNode;
  rating: number;
  playbackPct?: number;
  title: string;
  subLine: string;
  isFolder?: boolean;
  glowSeed?: string;
}) {
  const isPoster = variant === 'poster';
  const baseClass = isPoster ? 'emby-poster-card poster-card' : 'emby-backdrop-card poster-card';
  const cardRef = useRef<HTMLButtonElement | null>(null);
  const glow = useMemo(() => paletteForKey(glowSeed ?? title), [glowSeed, title]);
  const pct =
    typeof playbackPct === 'number' && playbackPct > 0
      ? Math.min(100, Math.max(2, Math.round(playbackPct)))
      : 0;

  const handlePointerMove = useCallback((e: ReactPointerEvent<HTMLButtonElement>) => {
    const el = cardRef.current;
    if (!el || typeof window === 'undefined') return;
    if (
      !window.matchMedia('(hover: hover) and (pointer: fine)').matches ||
      window.matchMedia('(prefers-reduced-motion: reduce)').matches
    ) {
      return;
    }
    const r = el.getBoundingClientRect();
    if (r.width <= 0 || r.height <= 0) return;
    const px = Math.max(0, Math.min(1, (e.clientX - r.left) / r.width));
    const py = Math.max(0, Math.min(1, (e.clientY - r.top) / r.height));
    const rx = ((0.5 - py) * 7.5).toFixed(2);
    const ry = ((px - 0.5) * 9.5).toFixed(2);
    el.style.transform = `perspective(760px) rotateX(${rx}deg) rotateY(${ry}deg) translateY(-4px)`;
    el.style.setProperty('--gx', `${(px * 100).toFixed(1)}%`);
    el.style.setProperty('--gy', `${(py * 100).toFixed(1)}%`);
  }, []);

  const handlePointerLeave = useCallback(() => {
    const el = cardRef.current;
    if (!el) return;
    el.style.transform = '';
  }, []);

  return (
    <button
      ref={cardRef}
      type="button"
      role="button"
      tabIndex={0}
      className={selected ? `${baseClass} is-selected` : baseClass}
      style={
        {
          '--card-glow': glow.a,
          '--card-glow-b': glow.b,
        } as CSSProperties
      }
      aria-label={ariaLabel}
      data-testid={testId}
      onClick={onOpen}
      onPointerMove={handlePointerMove}
      onPointerLeave={handlePointerLeave}
    >
      <div className={isPoster ? 'emby-poster-frame' : 'emby-backdrop-frame'}>
        {cover}
        <div className="prism-card-glare" aria-hidden="true" />
        {cornerMarks}
        {!isFolder ? (
          <div className="emby-poster-overlay" aria-hidden="true">
            <span className="emby-poster-play">
              <Play size={18} fill="currentColor" />
            </span>
          </div>
        ) : null}
        {!isFolder && rating > 0 ? (
          <span className="emby-poster-rating prism-card-rating tnum">★ {rating}</span>
        ) : null}
        {pct > 0 ? (
          <div
            className="emby-playback-bar"
            role="progressbar"
            aria-valuenow={pct}
            aria-valuemin={0}
            aria-valuemax={100}
            aria-label={`播放进度 ${pct}%`}
          >
            <span className="emby-playback-bar-fill" style={{ width: `${pct}%` }} />
          </div>
        ) : null}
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

/**
 * 影片封面：有真实封面时盖在渐变占位之上，全部加载失败则保留渐变占位（带番号）。
 * 渲染 .art 容器，children 放在封面上层（如 .art-top 徽标）。
 */
export function MediaCover({
  item,
  variant,
  bust,
  codeSize,
  className,
  mini = false,
  children,
}: {
  item: HistoryItem;
  variant: 'poster' | 'backdrop';
  bust?: number;
  codeSize?: CoverCodeSize;
  className?: string;
  mini?: boolean;
  children?: ReactNode;
}) {
  const { getMeta } = useCategories();
  const sources = useMemo(() => coverSources(item, variant, bust), [item, variant, bust]);
  const catMeta = getMeta(item.media_type);
  const code = item.jav_number || catMeta.name;
  const seed = item.jav_number || item.original_name || String(item.id);
  const alt = item.jav_title || item.original_name;

  return (
    <ArtCoverSources
      sources={sources}
      alt={alt}
      seed={seed}
      code={code}
      variant={variant}
      codeSize={codeSize}
      className={className}
      mini={mini}
    >
      {children}
    </ArtCoverSources>
  );
}

async function refetchHistoryItem(target: HistoryItem): Promise<HistoryItem | null> {
  try {
    return await api.getHistoryItem(target.id);
  } catch {
    return null;
  }
}

function buildEmbyWebUrl(itemId: string, serverUrl?: string): string {
  const cleanId = itemId.trim();
  const base = (serverUrl || '').trim().replace(/\/+$/, '');
  if (!cleanId || !base) return '';
  return `${base}/web/index.html#!/item?id=${encodeURIComponent(cleanId)}`;
}

export function yearFromMedia(ts?: number | string, dateCreated?: string): string {
  const source = dateCreated || ts;
  if (!source) return '';
  const formatted = formatTimestamp(source);
  const match = formatted.match(/^(\d{4})/);
  return match?.[1] ?? '';
}

export function HistoryDetailContent({
  item,
  onItemUpdated,
  testId,
  inInspector = false,
  embyItem = null,
  embyServerUrl,
  onSelectActor,
  onRequestClose,
  onEmbyItemMutated,
  onEmbyItemDeleted,
  onModalOpenChange,
}: HistoryDetailContentProps) {
  const toast = useToast();
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const coverPanelRef = useRef<HTMLDetailsElement | null>(null);
  const refreshTimerRef = useRef<number | null>(null);
  const onModalOpenChangeRef = useRef(onModalOpenChange);
  onModalOpenChangeRef.current = onModalOpenChange;

  const activeKey = item ? `history:${item.id}` : embyItem ? `emby:${embyItem.id}` : '';
  const activeKeyRef = useRef(activeKey);
  activeKeyRef.current = activeKey;

  const [timestampInput, setTimestampInput] = useState('');
  const [imageUrlInput, setImageUrlInput] = useState('');
  const [busy, setBusy] = useState<'capture' | 'upload' | 'url' | null>(null);
  const [embyBusy, setEmbyBusy] = useState<'played' | 'favorite' | 'refresh' | 'delete' | null>(
    null,
  );
  const [verifyingEmby, setVerifyingEmby] = useState(false);
  const [coverBust, setCoverBust] = useState(0);
  const [coverPanelOpen, setCoverPanelOpen] = useState(true);

  const [refreshModalOpen, setRefreshModalOpen] = useState(false);
  const [replaceMetadata, setReplaceMetadata] = useState(false);
  const [replaceImages, setReplaceImages] = useState(false);

  const [deleteModalOpen, setDeleteModalOpen] = useState(false);
  const [cleanKuraKeep, setCleanKuraKeep] = useState(true);
  const [deleteCloudSource, setDeleteCloudSource] = useState(false);

  const [rating, setRating] = useState<number>(item?.user_rating ?? 0);
  const [hoverRating, setHoverRating] = useState<number>(0);
  const [savingRating, setSavingRating] = useState(false);

  const [tags, setTags] = useState<string[]>(() =>
    item ? safeParseJsonArray<string>(item.user_tags) : [],
  );
  const [tagInput, setTagInput] = useState('');
  const [savingTags, setSavingTags] = useState(false);

  const [resolvedServerUrl, setResolvedServerUrl] = useState<string>(embyServerUrl || '');
  const [embyDetail, setEmbyDetail] = useState<EmbyBrowseItem | null>(null);
  const [embyAncestors, setEmbyAncestors] = useState<EmbyAncestorNode[]>([]);
  const embyDetailId = !item ? embyItem?.id || '' : '';

  useEffect(() => {
    setEmbyDetail(null);
    setEmbyAncestors([]);
    if (!embyDetailId) return;
    let cancelled = false;
    void api
      .getEmbyItemDetail(embyDetailId)
      .then((res) => {
        if (cancelled) return;
        if (res.item) {
          setEmbyDetail((prev) =>
            prev && prev.id === res.item.id
              ? { ...res.item, watched: prev.watched, is_favorite: prev.is_favorite }
              : res.item,
          );
        }
        if (Array.isArray(res.ancestors)) setEmbyAncestors(res.ancestors);
        if (res.server_url) setResolvedServerUrl(res.server_url);
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [embyDetailId]);

  const hasSubModalOpen = refreshModalOpen || deleteModalOpen;

  useEffect(() => {
    onModalOpenChangeRef.current?.(hasSubModalOpen);
    return () => {
      onModalOpenChangeRef.current?.(false);
    };
  }, [hasSubModalOpen]);

  useEffect(() => {
    setTimestampInput('');
    setImageUrlInput('');
    setBusy(null);
    setEmbyBusy(null);
    setVerifyingEmby(false);
    setCoverBust(0);
    setCoverPanelOpen(true);
    setHoverRating(0);
    setTagInput('');
    setSavingRating(false);
    setSavingTags(false);
    setRefreshModalOpen(false);
    setReplaceMetadata(false);
    setReplaceImages(false);
    setDeleteModalOpen(false);
    setCleanKuraKeep(true);
    setDeleteCloudSource(false);
    if (refreshTimerRef.current !== null) {
      window.clearTimeout(refreshTimerRef.current);
      refreshTimerRef.current = null;
    }
  }, [activeKey]);

  useEffect(() => {
    return () => {
      if (refreshTimerRef.current !== null) {
        window.clearTimeout(refreshTimerRef.current);
        refreshTimerRef.current = null;
      }
    };
  }, []);

  const itemTagsKey = item ? JSON.stringify(safeParseJsonArray<string>(item.user_tags)) : '';

  useEffect(() => {
    setRating(item?.user_rating ?? 0);
    setTags(itemTagsKey ? (JSON.parse(itemTagsKey) as string[]) : []);
  }, [item?.id, item?.user_rating, itemTagsKey]);

  useEffect(() => {
    if (embyServerUrl) {
      setResolvedServerUrl(embyServerUrl);
      return;
    }
    const needUrl = Boolean((item?.emby_item_id || embyItem?.id) && !embyItem?.web_url);
    if (!needUrl) return;
    let cancelled = false;
    void api
      .getConfig()
      .then((cfg) => {
        if (!cancelled && cfg.emby?.base_url) {
          setResolvedServerUrl(cfg.emby.base_url);
        }
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [embyServerUrl, item?.emby_item_id, embyItem?.id, embyItem?.web_url]);

  const qualityDetail = useMemo<Record<string, unknown> | null>(() => {
    if (!item?.quality_json || !item.quality_json.trim()) return null;
    try {
      const parsed = JSON.parse(item.quality_json);
      return parsed && typeof parsed === 'object' && !Array.isArray(parsed)
        ? (parsed as Record<string, unknown>)
        : null;
    } catch {
      return null;
    }
  }, [item?.quality_json]);

  const activeEmby =
    !item && embyItem
      ? embyDetail && embyDetail.id === embyItem.id
        ? { ...embyItem, ...embyDetail }
        : embyItem
      : null;

  const qualityEntries = useMemo<Array<{ label: string; value: string }>>(() => {
    const out: Array<{ label: string; value: string }> = [];
    if (activeEmby && !item) {
      if (activeEmby.width && activeEmby.height) {
        out.push({ label: '分辨率', value: `${activeEmby.width} × ${activeEmby.height}` });
      }
      if (activeEmby.quality_tier) out.push({ label: '画质分级', value: activeEmby.quality_tier });
      if (activeEmby.video_codec) out.push({ label: '视频编码', value: activeEmby.video_codec });
      if (activeEmby.container) out.push({ label: '容器格式', value: activeEmby.container.toUpperCase() });
      if (activeEmby.runtime_minutes && activeEmby.runtime_minutes > 0) {
        out.push({ label: '时长', value: `${activeEmby.runtime_minutes} 分钟` });
      }
      if (activeEmby.size) out.push({ label: '体积', value: formatBytes(activeEmby.size) });
      return out;
    }
    if (!qualityDetail) return out;
    const w = qualityDetail.width;
    const h = qualityDetail.height;
    if (typeof w === 'number' && typeof h === 'number' && w > 0 && h > 0) {
      out.push({ label: '分辨率', value: `${w} × ${h}` });
    }
    const labelMap: Record<string, string> = {
      video_codec: '视频编码',
      codec: '视频编码',
      audio_codec: '音频编码',
      bitrate: '码率',
      bit_rate: '码率',
      duration: '时长',
      duration_sec: '时长',
      fps: '帧率',
      container: '容器',
      tier: '画质分级',
    };
    const seen = new Set<string>();
    for (const [k, v] of Object.entries(qualityDetail)) {
      if (k === 'width' || k === 'height' || v === null || v === undefined || v === '') continue;
      const lbl = labelMap[k] ?? k;
      if (seen.has(lbl)) continue;
      seen.add(lbl);
      let formatted = String(v);
      if ((k === 'duration' || k === 'duration_sec') && typeof v === 'number' && v > 0) {
        const mins = Math.floor(v / 60);
        const secs = Math.round(v % 60);
        formatted = mins > 0 ? `${mins} 分 ${secs} 秒` : `${secs} 秒`;
      } else if ((k === 'bitrate' || k === 'bit_rate') && typeof v === 'number' && v > 1000) {
        formatted = `${(v / 1_000_000).toFixed(2)} Mbps`;
      }
      out.push({ label: lbl, value: formatted });
    }
    return out;
  }, [qualityDetail, activeEmby, embyDetail, embyItem, item]);

  const { getMeta } = useCategories();
  if (!item && !activeEmby) return null;

  const isHistory = item !== null;
  const catMeta = isHistory ? getMeta(item.media_type) : null;
  const isScrape = isHistory ? catMeta?.pipeline === 'scrape' : false;
  const isDry = isHistory ? isTruthyFlag(item.dry_run) : false;
  const aiUsed = isHistory ? isTruthyFlag(item.ai_used) : false;

  const actors = isHistory
    ? safeParseJsonArray<string>(item.jav_actors)
    : Array.isArray(activeEmby?.actors)
      ? activeEmby.actors
      : [];
  const embyPeople: EmbyBrowsePerson[] = !isHistory
    ? Array.isArray(activeEmby?.people) && activeEmby.people.length > 0
      ? activeEmby.people
      : actors.map((name) => ({ name }))
    : [];
  const keptFiles = isHistory ? safeParseJsonArray<string>(item.kept_files) : [];
  const deletedFiles = isHistory ? safeParseJsonArray<string>(item.deleted_files) : [];

  const title = isHistory
    ? item.jav_title || item.original_name
    : activeEmby?.name || activeEmby?.original_title || '';
  const subtitle = isHistory
    ? item.jav_title && item.original_name && item.jav_title !== item.original_name
      ? item.original_name
      : ''
    : activeEmby?.original_title && activeEmby.original_title !== title
      ? activeEmby.original_title
      : '';

  const resolutionEntry = qualityEntries.find((e) => e.label === '分辨率')?.value;
  const codecEntry = qualityEntries.find((e) => e.label === '视频编码')?.value;
  const yearText = isHistory
    ? yearFromMedia(item.ts)
    : activeEmby?.production_year
      ? String(activeEmby.production_year)
      : activeEmby?.premiere_date
        ? activeEmby.premiere_date.slice(0, 4)
        : yearFromMedia(undefined, activeEmby?.date_created);
  const fileSize = isHistory ? item.file_size : activeEmby?.size;
  const qualityTier = isHistory ? item.quality_tier : activeEmby?.quality_tier;
  const codeText = isHistory
    ? item.jav_number
      ? `${item.jav_number}${item.jav_suffix || ''}`
      : ''
    : '';

  const targetEmbyId = isHistory ? item.emby_item_id?.trim() || '' : activeEmby?.id || '';
  const hasEmbyId = Boolean(targetEmbyId);
  const rawEmbyOpenUrl =
    (!isHistory && activeEmby?.web_url) || buildEmbyWebUrl(targetEmbyId, resolvedServerUrl);
  const embyOpenUrl = safeExternalHref(rawEmbyOpenUrl);

  const handleCapture = async () => {
    if (!item) return;
    const targetId = item.id;
    const targetKey = `history:${targetId}`;
    const rawSec = timestampInput.trim();
    let sec: number | undefined;
    if (rawSec !== '') {
      const parsed = Number(rawSec);
      if (Number.isNaN(parsed) || parsed < 0) {
        toast.warning('请输入有效秒数（≥ 0）');
        return;
      }
      sec = parsed;
    }
    setBusy('capture');
    try {
      const res = await api.captureHistoryCover(targetId, sec);
      if (activeKeyRef.current === targetKey) setCoverBust(Date.now());
      onItemUpdated?.(res.item);
      toast.success('封面抽帧完成');
    } catch (err) {
      toast.error('抽帧失败', err instanceof Error ? err.message : undefined);
    } finally {
      if (activeKeyRef.current === targetKey) setBusy(null);
    }
  };

  const handleFileSelected = async (file: File | undefined) => {
    if (!item || !file) return;
    const targetId = item.id;
    const targetKey = `history:${targetId}`;
    setBusy('upload');
    try {
      const res = await api.uploadHistoryCoverFile(targetId, file);
      if (activeKeyRef.current === targetKey) setCoverBust(Date.now());
      onItemUpdated?.(res.item);
      toast.success('封面已替换');
    } catch (err) {
      toast.error('上传失败', err instanceof Error ? err.message : undefined);
    } finally {
      if (activeKeyRef.current === targetKey) setBusy(null);
      if (fileInputRef.current) fileInputRef.current.value = '';
    }
  };

  const handleUploadUrl = async () => {
    if (!item) return;
    const targetId = item.id;
    const targetKey = `history:${targetId}`;
    const u = imageUrlInput.trim();
    if (!u) {
      toast.warning('请输入 http/https 图片链接');
      return;
    }
    setBusy('url');
    try {
      const res = await api.uploadHistoryCoverUrl(targetId, u);
      if (activeKeyRef.current === targetKey) {
        setImageUrlInput('');
        setCoverBust(Date.now());
      }
      onItemUpdated?.(res.item);
      toast.success('封面已替换');
    } catch (err) {
      toast.error('拉取图片失败', err instanceof Error ? err.message : undefined);
    } finally {
      if (activeKeyRef.current === targetKey) setBusy(null);
    }
  };

  const handleVerifyEmby = async () => {
    if (!item || verifyingEmby) return;
    const targetId = item.id;
    const targetKey = `history:${targetId}`;
    setVerifyingEmby(true);
    try {
      const res = await api.verifyEmby({ history_ids: [targetId], refresh: true });
      const updated = await refetchHistoryItem(item);
      if (updated && activeKeyRef.current === targetKey) {
        onItemUpdated?.(updated);
      }
      if (res.synced > 0) {
        toast.success(
          'Emby 已同步',
          updated?.emby_item_id ? `Emby ID: ${updated.emby_item_id}` : undefined,
        );
      } else {
        toast.info(
          'Emby 检查完成',
          `检查 ${res.checked} 条：已同步 ${res.synced} · 未匹配 ${res.missing}`,
        );
      }
    } catch (err) {
      toast.error('检查 Emby 失败', err instanceof Error ? err.message : undefined);
    } finally {
      if (activeKeyRef.current === targetKey) setVerifyingEmby(false);
    }
  };

  const handleRate = async (star: number) => {
    if (!item || savingRating) return;
    const targetId = item.id;
    const targetKey = `history:${targetId}`;
    const prevRating = rating;
    const nextRating = prevRating === star ? 0 : star;
    setRating(nextRating);
    setSavingRating(true);
    try {
      const res = await api.updateHistoryMeta(targetId, { user_rating: nextRating });
      if (activeKeyRef.current === targetKey) {
        setRating(res.item.user_rating ?? nextRating);
      }
      onItemUpdated?.(res.item);
    } catch (err) {
      if (activeKeyRef.current === targetKey) setRating(prevRating);
      toast.error('更新评分失败', err instanceof Error ? err.message : undefined);
    } finally {
      if (activeKeyRef.current === targetKey) setSavingRating(false);
    }
  };

  const commitTags = async (nextTags: string[], prevTags: string[], clearInput: boolean) => {
    if (!item || savingTags) return;
    const targetId = item.id;
    const targetKey = `history:${targetId}`;
    setTags(nextTags);
    if (clearInput) setTagInput('');
    setSavingTags(true);
    try {
      const res = await api.updateHistoryMeta(targetId, { user_tags: nextTags });
      if (activeKeyRef.current === targetKey) {
        setTags(safeParseJsonArray<string>(res.item.user_tags));
      }
      onItemUpdated?.(res.item);
    } catch (err) {
      if (activeKeyRef.current === targetKey) setTags(prevTags);
      toast.error('更新标签失败', err instanceof Error ? err.message : undefined);
    } finally {
      if (activeKeyRef.current === targetKey) setSavingTags(false);
    }
  };

  const handleAddTag = (e: FormEvent) => {
    e.preventDefault();
    const clean = tagInput.trim();
    if (!clean) return;
    if (tags.includes(clean)) {
      setTagInput('');
      return;
    }
    void commitTags([...tags, clean], tags, true);
  };

  const handleRemoveTag = (target: string) => {
    void commitTags(
      tags.filter((t) => t !== target),
      tags,
      false,
    );
  };

  const handleToggleEmbyPlayed = async () => {
    if (!activeEmby || embyBusy !== null) return;
    const targetId = activeEmby.id;
    const targetKey = `emby:${targetId}`;
    const nextWatched = !activeEmby.watched;
    const prevDetail = embyDetail;
    const optimistic: EmbyBrowseItem = {
      ...activeEmby,
      watched: nextWatched,
      ...(nextWatched ? { playback_pct: 0 } : {}),
    };
    setEmbyDetail(optimistic);
    setEmbyBusy('played');
    try {
      const res = await api.setEmbyItemPlayed(targetId, nextWatched);
      const confirmed: EmbyBrowseItem = {
        ...optimistic,
        watched: typeof res.played === 'boolean' ? res.played : nextWatched,
      };
      if (activeKeyRef.current === targetKey) {
        setEmbyDetail(confirmed);
      }
      onEmbyItemMutated?.(confirmed);
      toast.success(confirmed.watched ? '已标为已看' : '已取消已看');
    } catch (err) {
      if (activeKeyRef.current === targetKey) {
        setEmbyDetail(prevDetail);
      }
      toast.error(
        nextWatched ? '标为已看失败' : '取消已看失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      if (activeKeyRef.current === targetKey) setEmbyBusy(null);
    }
  };

  const handleToggleEmbyFavorite = async () => {
    if (!activeEmby || embyBusy !== null) return;
    const targetId = activeEmby.id;
    const targetKey = `emby:${targetId}`;
    const nextFavorite = !activeEmby.is_favorite;
    const prevDetail = embyDetail;
    const optimistic: EmbyBrowseItem = {
      ...activeEmby,
      is_favorite: nextFavorite,
    };
    setEmbyDetail(optimistic);
    setEmbyBusy('favorite');
    try {
      const res = await api.setEmbyItemFavorite(targetId, nextFavorite);
      const confirmed: EmbyBrowseItem = {
        ...optimistic,
        is_favorite: typeof res.favorite === 'boolean' ? res.favorite : nextFavorite,
      };
      if (activeKeyRef.current === targetKey) {
        setEmbyDetail(confirmed);
      }
      onEmbyItemMutated?.(confirmed);
      toast.success(confirmed.is_favorite ? '已添加到 Emby 收藏' : '已取消 Emby 收藏');
    } catch (err) {
      if (activeKeyRef.current === targetKey) {
        setEmbyDetail(prevDetail);
      }
      toast.error(
        nextFavorite ? '收藏失败' : '取消收藏失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      if (activeKeyRef.current === targetKey) setEmbyBusy(null);
    }
  };

  const handleConfirmRefreshEmbyMetadata = async () => {
    if (!activeEmby || embyBusy !== null) return;
    const targetId = activeEmby.id;
    const targetKey = `emby:${targetId}`;
    const fallbackItem = activeEmby;
    setEmbyBusy('refresh');
    try {
      const res = await api.refreshEmbyItem(targetId, {
        replace_metadata: replaceMetadata,
        replace_images: replaceImages,
      });
      if (activeKeyRef.current === targetKey) {
        setRefreshModalOpen(false);
      }
      toast.success(
        '已触发 Emby 元数据刷新',
        res.message || 'Emby 正在后台更新，稍后将自动刷新详情',
      );
      if (refreshTimerRef.current !== null) {
        window.clearTimeout(refreshTimerRef.current);
      }
      refreshTimerRef.current = window.setTimeout(() => {
        refreshTimerRef.current = null;
        if (activeKeyRef.current !== targetKey) return;
        void api
          .getEmbyItemDetail(targetId)
          .then((detailRes) => {
            if (activeKeyRef.current !== targetKey) return;
            if (detailRes.item) {
              setEmbyDetail(detailRes.item);
              onEmbyItemMutated?.(detailRes.item);
            } else {
              onEmbyItemMutated?.(fallbackItem);
            }
            if (Array.isArray(detailRes.ancestors)) {
              setEmbyAncestors(detailRes.ancestors);
            }
            if (detailRes.server_url) {
              setResolvedServerUrl(detailRes.server_url);
            }
          })
          .catch(() => {
            if (activeKeyRef.current === targetKey) {
              onEmbyItemMutated?.(fallbackItem);
            }
          });
      }, 1500);
    } catch (err) {
      toast.error('触发 Emby 元数据刷新失败', err instanceof Error ? err.message : undefined);
    } finally {
      if (activeKeyRef.current === targetKey) setEmbyBusy(null);
    }
  };

  const handleConfirmDeleteEmbyItem = async () => {
    if (!activeEmby || embyBusy !== null) return;
    const targetId = activeEmby.id;
    const targetKey = `emby:${targetId}`;
    setEmbyBusy('delete');
    try {
      const res = await api.deleteEmbyItem(targetId, {
        clean_kurakeep: cleanKuraKeep,
        delete_cloud_source: deleteCloudSource,
      });
      const summaryParts: string[] = [];
      if (res.kurakeep_cleaned > 0) {
        summaryParts.push(`已清理 KuraKeep 索引 ${res.kurakeep_cleaned} 条`);
      } else if (cleanKuraKeep) {
        summaryParts.push('无匹配 KuraKeep 索引需清理');
      }
      if (res.cloud_deleted) {
        summaryParts.push('云盘源文件已删除');
      }
      const warnings = Array.isArray(res.warnings) ? res.warnings.filter(Boolean) : [];
      if (warnings.length > 0) {
        summaryParts.push(`提示：${warnings.join('；')}`);
      }
      const detailText = summaryParts.join(' · ') || undefined;
      if (warnings.length > 0) {
        toast.warning('已从 Emby 删除条目（含部分提示）', detailText);
      } else {
        toast.success('已从 Emby 删除条目', detailText);
      }
      if (activeKeyRef.current === targetKey) {
        setDeleteModalOpen(false);
      }
      onEmbyItemDeleted?.(targetId);
      onRequestClose?.();
    } catch (err) {
      toast.error(
        '删除 Emby 条目失败',
        err instanceof Error ? err.message : '请检查 Emby 账户删除权限或媒体目录是否只读挂载',
      );
    } finally {
      if (activeKeyRef.current === targetKey) setEmbyBusy(null);
    }
  };

  const embyBadge = isHistory ? (
    item.emby_status === 'synced' ? (
      <span className="badge b-ok">Emby 已同步</span>
    ) : item.emby_status === 'missing' ? (
      <span className="badge b-danger">Emby 未匹配</span>
    ) : item.emby_status === 'pending' ? (
      <span className="badge b-warn">Emby 待同步</span>
    ) : null
  ) : activeEmby?.watched ? (
    <span className="badge b-ok">
      <Check size={11} aria-hidden="true" />
      已观看
    </span>
  ) : (
    <span className="badge">未观看</span>
  );

  const displayedStars = hoverRating || rating;

  const heroSummary = [
    codeText,
    isHistory ? (catMeta?.name ?? item.media_type) : activeEmby?.type || '',
    yearText,
    !isHistory && activeEmby?.runtime_minutes ? `${activeEmby.runtime_minutes} 分钟` : '',
    qualityTier,
    resolutionEntry,
    codecEntry,
    fileSize ? formatBytes(fileSize) : '',
  ]
    .filter(Boolean)
    .join(' · ');

  const drawerPalette = paletteForKey(
    isHistory ? item.jav_number || item.original_name || String(item.id) : activeEmby!.id,
  );

  return (
    <div
      className="emby-detail-root"
      data-testid={testId}
      style={
        {
          '--drawer-halo-a': drawerPalette.a,
          '--drawer-halo-b': drawerPalette.b,
          '--drawer-halo-c': drawerPalette.c,
        } as CSSProperties
      }
    >
      {/* 全宽 16:9 模糊渐变头图 + 柔和氛围背景 */}
      <div className="emby-hero-backdrop">
        <div className="prism-drawer-halo" aria-hidden="true" />
        {isHistory ? (
          <MediaCover item={item} variant="backdrop" bust={coverBust} codeSize="xl" mini />
        ) : (
          <ArtCoverSources
            sources={embyCoverSources(activeEmby!, 'backdrop')}
            alt={title}
            seed={activeEmby!.id}
            code={activeEmby!.type || 'Emby'}
            variant="backdrop"
            codeSize="xl"
            mini
          />
        )}
        <div className="emby-hero-backdrop-fade" aria-hidden="true" />
      </div>

      {/* 重叠海报 + 大标题 + 元信息 + 主操作区 */}
      <div className="emby-hero-header">
        <div className="emby-hero-poster">
          {isHistory ? (
            <MediaCover item={item} variant="poster" bust={coverBust} codeSize="sm" />
          ) : (
            <ArtCoverSources
              sources={embyCoverSources(activeEmby!, 'poster', 420)}
              alt={title}
              seed={activeEmby!.id}
              code={activeEmby!.type || 'Emby'}
              variant="poster"
              codeSize="sm"
            />
          )}
        </div>

        <div className="emby-hero-main">
          <h2 className="emby-hero-title">{title}</h2>
          {subtitle ? <div className="emby-hero-subtitle mono">{subtitle}</div> : null}

          <div className="emby-hero-meta">
            {heroSummary ? <span className="mono tnum">{heroSummary}</span> : null}
            {embyBadge}
            {!isHistory && activeEmby?.is_favorite ? (
              <span className="badge b-warn">已收藏</span>
            ) : null}
            {!isHistory &&
            typeof activeEmby?.playback_pct === 'number' &&
            activeEmby.playback_pct > 0 &&
            activeEmby.playback_pct < 100 ? (
              <span className="badge b-accent tnum">
                已播 {Math.round(activeEmby.playback_pct)}%
              </span>
            ) : null}
          </div>

          <div className="emby-hero-actions">
            {hasEmbyId ? (
              embyOpenUrl ? (
                <a
                  href={embyOpenUrl}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="btn btn-primary btn-sm"
                  data-testid="drawer-open-emby"
                >
                  <ExternalLink size={14} aria-hidden="true" />
                  在 Emby 中打开
                </a>
              ) : (
                <Button
                  size="sm"
                  variant="primary"
                  disabled
                  data-testid="drawer-open-emby"
                  aria-label="在 Emby 中打开（未获取到服务地址）"
                >
                  <ExternalLink size={14} aria-hidden="true" />
                  在 Emby 中打开
                </Button>
              )
            ) : isHistory ? (
              <Button
                size="sm"
                variant="primary"
                loading={verifyingEmby}
                disabled={isDry || item.action !== 'ingested' || verifyingEmby}
                onClick={() => void handleVerifyEmby()}
                data-testid="drawer-verify-emby"
              >
                <Tv size={14} aria-hidden="true" />
                检查 Emby 同步
              </Button>
            ) : null}

            {!isHistory && activeEmby ? (
              <>
                <Button
                  size="sm"
                  loading={embyBusy === 'played'}
                  disabled={embyBusy !== null}
                  onClick={() => void handleToggleEmbyPlayed()}
                  data-testid="drawer-emby-toggle-played"
                >
                  {embyBusy !== 'played' ? (
                    activeEmby.watched ? (
                      <EyeOff size={14} aria-hidden="true" />
                    ) : (
                      <Eye size={14} aria-hidden="true" />
                    )
                  ) : null}
                  {activeEmby.watched ? '取消已看' : '标为已看'}
                </Button>

                <Button
                  size="sm"
                  className={activeEmby.is_favorite ? 'emby-action-favorited' : undefined}
                  loading={embyBusy === 'favorite'}
                  disabled={embyBusy !== null}
                  onClick={() => void handleToggleEmbyFavorite()}
                  data-testid="drawer-emby-toggle-favorite"
                >
                  {embyBusy !== 'favorite' ? (
                    <Heart
                      size={14}
                      fill={activeEmby.is_favorite ? 'currentColor' : 'none'}
                      aria-hidden="true"
                    />
                  ) : null}
                  {activeEmby.is_favorite ? '取消收藏' : '收藏'}
                </Button>

                <Button
                  size="sm"
                  loading={embyBusy === 'refresh'}
                  disabled={embyBusy !== null}
                  onClick={() => {
                    setReplaceMetadata(false);
                    setReplaceImages(false);
                    setRefreshModalOpen(true);
                  }}
                  data-testid="drawer-emby-refresh-meta"
                >
                  {embyBusy !== 'refresh' ? <RefreshCw size={14} aria-hidden="true" /> : null}
                  刷新元数据
                </Button>

                <Button
                  size="sm"
                  className="btn-danger"
                  disabled={embyBusy !== null}
                  onClick={() => {
                    setCleanKuraKeep(true);
                    setDeleteCloudSource(false);
                    setDeleteModalOpen(true);
                  }}
                  data-testid="drawer-emby-delete"
                >
                  <Trash2 size={14} aria-hidden="true" />
                  删除条目
                </Button>
              </>
            ) : null}

            {isHistory && !isScrape ? (
              <Button
                size="sm"
                onClick={() => {
                  setCoverPanelOpen(true);
                  coverPanelRef.current?.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
                }}
              >
                <Camera size={14} aria-hidden="true" />
                换封面 / 截帧
              </Button>
            ) : null}

            {isHistory && item.action !== 'ingested' ? (
              <span className={`badge ${item.action === 'error' ? 'b-danger' : 'b-warn'}`}>
                {actionLabel(item.action)}
              </span>
            ) : null}
            {isDry ? <span className="badge b-warn">预览</span> : null}
            {aiUsed ? (
              <Badge variant="info">
                <Sparkles size={11} aria-hidden="true" />
                AI
              </Badge>
            ) : null}
          </div>
        </div>
      </div>

      {/* 主体内容区 */}
      <div className="emby-drawer-body">
        {isHistory && item.link_status === 'missing' ? (
          <div className="notice-bar is-danger" role="status" data-testid="drawer-deadlink-alert">
            <span className="u-inline-flex u-items-center u-gap-2">
              <AlertTriangle size={14} aria-hidden="true" />
              云盘文件已失效
                <a className="text-button" href={formatNavHash('governance', 'deadlinks')}>查看失效文件</a>
            </span>
          </div>
        ) : null}

        {isHistory && item.suspect_reason ? (
          <div className="notice-bar" role="status">
            <span className="u-inline-flex u-items-center u-gap-2">
              <AlertTriangle size={14} aria-hidden="true" />
              疑似假片告警：{item.suspect_reason}
            </span>
          </div>
        ) : null}

        {/* 交互式 5 星评分 & #标签（双列结构） */}
        {isHistory ? (
          <div className="emby-meta-section">
            <div className="emby-meta-col">
              <span className="t-label">评分</span>
              <div
                className="emby-stars"
                role="group"
                aria-label="个人评分"
                data-testid="drawer-rating"
                onMouseLeave={() => setHoverRating(0)}
              >
                {[1, 2, 3, 4, 5].map((star) => {
                  const filled = star <= displayedStars;
                  return (
                    <button
                      key={star}
                      type="button"
                      className={`emby-star-btn${filled ? ' is-filled' : ''}`}
                      aria-label={
                        rating === star ? `清除评分（当前 ${star} 星）` : `评 ${star} 星`
                      }
                      aria-pressed={rating >= star}
                      disabled={savingRating}
                      data-testid={`rating-star-${star}`}
                      onMouseEnter={() => setHoverRating(star)}
                      onClick={() => void handleRate(star)}
                    >
                      <Star
                        size={17}
                        fill={filled ? 'currentColor' : 'none'}
                        aria-hidden="true"
                      />
                    </button>
                  );
                })}
                <span className="emby-rating-value tnum" data-testid="drawer-rating-value">
                  {rating > 0 ? `${rating} / 5` : '未评分'}
                </span>
              </div>
            </div>

            <div className="emby-meta-col">
              <span className="t-label">标签</span>
              <div className="emby-tags-row" data-testid="drawer-tags">
                {tags.map((t) => (
                  <span key={t} className="emby-tag-chip">
                    <span>#{t}</span>
                    <button
                      type="button"
                      className="emby-tag-remove"
                      aria-label={`删除标签 ${t}`}
                      disabled={savingTags}
                      data-testid={`tag-remove-${t}`}
                      onClick={() => handleRemoveTag(t)}
                    >
                      <X size={11} aria-hidden="true" />
                    </button>
                  </span>
                ))}
                <form className="emby-tag-add-form" onSubmit={handleAddTag}>
                  <input
                    type="text"
                    className="input emby-tag-input"
                    value={tagInput}
                    onChange={(e) => setTagInput(e.target.value)}
                    placeholder="+ 添加标签"
                    aria-label="新增标签"
                    disabled={savingTags}
                    data-testid="tag-input"
                  />
                  <Button
                    type="submit"
                    size="sm"
                    disabled={savingTags || !tagInput.trim()}
                    aria-label="添加标签"
                    data-testid="tag-add-btn"
                  >
                    <Plus size={13} aria-hidden="true" />
                    添加
                  </Button>
                </form>
              </div>
            </div>
          </div>
        ) : activeEmby &&
          ((activeEmby.user_rating ?? 0) > 0 ||
            (activeEmby.community_rating ?? 0) > 0 ||
            (activeEmby.tags && activeEmby.tags.length > 0)) ? (
          <div className="emby-meta-section">
            {(activeEmby.user_rating ?? 0) > 0 || (activeEmby.community_rating ?? 0) > 0 ? (
              <div className="emby-meta-col">
                <span className="t-label">Emby 评分</span>
                <Cluster gap="2">
                  {(activeEmby.user_rating ?? 0) > 0 ? (
                    <span className="badge b-warn tnum">
                      <Star size={11} fill="currentColor" aria-hidden="true" />
                      个人 {activeEmby.user_rating}
                    </span>
                  ) : null}
                  {(activeEmby.community_rating ?? 0) > 0 ? (
                    <span className="badge tnum">
                      社区 {activeEmby.community_rating?.toFixed(1)}
                    </span>
                  ) : null}
                </Cluster>
              </div>
            ) : null}
            {activeEmby.tags && activeEmby.tags.length > 0 ? (
              <div className="emby-meta-col">
                <span className="t-label">Emby 标签</span>
                <Cluster gap="1" data-testid="drawer-tags">
                  {activeEmby.tags.map((t) => (
                    <span key={t} className="emby-tag-chip">
                      #{t}
                    </span>
                  ))}
                </Cluster>
              </div>
            ) : null}
          </div>
        ) : null}

        {!isHistory && activeEmby?.overview ? (
          <div className="emby-section-block" data-testid="drawer-overview">
            <span className="t-label">剧情简介</span>
            <p className="emby-overview-text">{activeEmby.overview}</p>
          </div>
        ) : null}

        {/* 圆形演职员头像栏 */}
        {isHistory && actors.length > 0 ? (
          <div className="emby-section-block" data-testid="drawer-actors">
            <span className="t-label">演职员</span>
            <div className="emby-cast-list">
              {actors.map((actorName) => (
                <button
                  key={actorName}
                  type="button"
                  role="button"
                  tabIndex={0}
                  className="emby-cast-btn"
                  aria-label={`按演员 ${actorName} 筛选`}
                  data-testid={`drawer-actor-${actorName}`}
                  onClick={() => {
                    onSelectActor?.(actorName);
                    onRequestClose?.();
                  }}
                >
                  <span className={`emby-cast-avatar art-${artIndexFor(actorName)}`} aria-hidden="true">
                    {actorName.slice(0, 1)}
                  </span>
                  <span>{actorName}</span>
                </button>
              ))}
            </div>
          </div>
        ) : !isHistory && embyPeople.length > 0 ? (
          <div className="emby-section-block" data-testid="drawer-actors">
            <span className="t-label">演职员</span>
            <div className="emby-cast-list">
              {embyPeople.map((person, idx) => (
                <button
                  key={`${person.id || person.name}-${idx}`}
                  type="button"
                  role="button"
                  tabIndex={0}
                  className="emby-cast-btn"
                  aria-label={`按演员 ${person.name} 筛选`}
                  data-testid={`drawer-actor-${person.name}`}
                  onClick={() => {
                    onSelectActor?.(person.name);
                    onRequestClose?.();
                  }}
                >
                  <span className={`emby-cast-avatar art-${artIndexFor(person.name)}`} aria-hidden="true">
                    {person.id ? (
                      <OpticVeil mini className="prism-avatar-veil">
                        <img
                          src={buildEmbyImageUrl(person.id, 'Primary', 160)}
                          alt=""
                          decoding="async"
                          referrerPolicy="no-referrer"
                          className="emby-cast-avatar-img"
                          onError={(e) => {
                            e.currentTarget.style.display = 'none';
                          }}
                        />
                      </OpticVeil>
                    ) : null}
                    <span>{person.name.slice(0, 1)}</span>
                  </span>
                  <span>
                    {person.name}
                    {person.role ? ` · ${person.role}` : ''}
                  </span>
                </button>
              ))}
            </div>
          </div>
        ) : null}

        {/* 非刮削分类本地封面工坊（紧凑折叠区块） */}
        {isHistory && !isScrape ? (
          <details
            ref={coverPanelRef}
            className="emby-collapse"
            open={coverPanelOpen}
            onToggle={(e) => setCoverPanelOpen(e.currentTarget.open)}
            data-testid="cn-cover-panel"
          >
            <summary className="emby-collapse-summary">
              <span>封面工坊 · {coverSourceLabel(item.cover_source)}</span>
              <ChevronDown size={15} aria-hidden="true" />
            </summary>
            <div className="emby-collapse-body">
              <InlineRow gap="2" wrap>
                {isDry ? (
                  <span className="badge b-warn">预览仅支持本地图片或网址</span>
                ) : (
                  <>
                    <input
                      type="number"
                      min={0}
                      step={1}
                      value={timestampInput}
                      onChange={(e) => setTimestampInput(e.target.value)}
                      placeholder="留空自动择优 / 秒数"
                      aria-label="抽帧时间点（秒）"
                      className="input tnum u-ctl-md"
                    />
                    <Button
                      size="sm"
                      variant="primary"
                      loading={busy === 'capture'}
                      disabled={busy !== null}
                      onClick={() => void handleCapture()}
                    >
                      <Camera size={13} aria-hidden="true" />
                      FFmpeg 重新截图
                    </Button>
                  </>
                )}
                <input
                  ref={fileInputRef}
                  type="file"
                  accept="image/*"
                  hidden
                  onChange={(e) => void handleFileSelected(e.target.files?.[0])}
                />
                <Button
                  size="sm"
                  loading={busy === 'upload'}
                  disabled={busy !== null}
                  onClick={() => fileInputRef.current?.click()}
                >
                  <Upload size={13} aria-hidden="true" />
                  上传本地封面
                </Button>
              </InlineRow>
              <InlineRow gap="2">
                <input
                  type="url"
                  value={imageUrlInput}
                  onChange={(e) => setImageUrlInput(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') void handleUploadUrl();
                  }}
                  placeholder="http(s) 图片链接..."
                  aria-label="远程封面图片链接"
                  className="input mono u-flex-1"
                />
                <Button
                  size="sm"
                  loading={busy === 'url'}
                  disabled={busy !== null}
                  onClick={() => void handleUploadUrl()}
                >
                  <Link2 size={13} aria-hidden="true" />
                  URL 替换
                </Button>
              </InlineRow>
            </div>
          </details>
        ) : null}

        {/* 紧凑 2x2 键值技术规格表 */}
        <div className="emby-spec-grid" data-testid="drawer-tech-specs">
          <div className="emby-spec-cell">
            <span className="t-label">Emby ID</span>
            <span className="kv-v mono trunc" title={targetEmbyId || '—'}>
              {targetEmbyId || '—'}
            </span>
          </div>

          {isHistory ? (
            <>
              <div className="emby-spec-cell">
                <span className="t-label">链接状态</span>
                <span className="kv-v">
                  {item.link_status === 'missing'
                    ? '文件失效'
                    : item.link_status === 'ok'
                      ? '正常'
                      : '未巡检'}
                </span>
              </div>
              <div className="emby-spec-cell">
                <span className="t-label">入库时间</span>
                <span className="kv-v mono tnum">{formatTimestamp(item.ts)}</span>
              </div>
              <div className="emby-spec-cell">
                <span className="t-label">存储路径</span>
                <span className="kv-v mono trunc" title={item.target_dir || '—'}>
                  {item.target_dir || '—'}
                </span>
              </div>
              {qualityEntries.map((entry) => (
                <div className="emby-spec-cell" key={entry.label}>
                  <span className="t-label">{entry.label}</span>
                  <span className="kv-v mono tnum">{entry.value}</span>
                </div>
              ))}
              {item.jav_provider ? (
                <div className="emby-spec-cell">
                  <span className="t-label">资料来源</span>
                  <span className="kv-v mono">
                    {item.jav_provider}
                    {item.jav_id ? ` / ${item.jav_id}` : ''}
                  </span>
                </div>
              ) : null}
              {item.fingerprint ? (
                <div className="emby-spec-cell">
                  <span className="t-label">媒体指纹</span>
                  <span className="kv-v mono trunc" title={item.fingerprint}>
                    {item.fingerprint}
                  </span>
                </div>
              ) : null}
              {item.last_checked_at ? (
                <div className="emby-spec-cell">
                  <span className="t-label">最近巡检</span>
                  <span className="kv-v mono tnum">{formatTimestamp(item.last_checked_at)}</span>
                </div>
              ) : null}
              {!inInspector ? (
                <div className="emby-spec-cell">
                  <span className="t-label">记录编号</span>
                  <span className="kv-v mono tnum">#{item.id}</span>
                </div>
              ) : null}

              <div className="emby-spec-cell emby-spec-span">
                <span className="t-label">源路径</span>
                <span className="kv-v mono u-break-all">
                  {item.source_path || item.original_name || '—'}
                </span>
              </div>
              {item.message ? (
                <div className="emby-spec-cell emby-spec-span">
                  <span className="t-label">处理说明</span>
                  <span className="kv-v">{item.message}</span>
                </div>
              ) : null}
            </>
          ) : (
            <>
              <div className="emby-spec-cell">
                <span className="t-label">创建 / 首映日期</span>
                <span className="kv-v mono tnum">
                  {activeEmby?.premiere_date
                    ? activeEmby.premiere_date.slice(0, 10)
                    : activeEmby?.date_created
                      ? formatTimestamp(activeEmby.date_created)
                      : '—'}
                </span>
              </div>
              {activeEmby?.studios && activeEmby.studios.length > 0 ? (
                <div className="emby-spec-cell">
                  <span className="t-label">制片方 / 片商</span>
                  <span className="kv-v">{activeEmby.studios.join('、')}</span>
                </div>
              ) : null}
              {qualityEntries.map((entry) => (
                <div className="emby-spec-cell" key={entry.label}>
                  <span className="t-label">{entry.label}</span>
                  <span className="kv-v mono tnum">{entry.value}</span>
                </div>
              ))}
              {embyAncestors.length > 0 ? (
                <div className="emby-spec-cell emby-spec-span">
                  <span className="t-label">所属目录层级</span>
                  <span className="kv-v">
                    {embyAncestors.map((a) => a.name).join(' / ')}
                  </span>
                </div>
              ) : null}
              <div className="emby-spec-cell emby-spec-span">
                <span className="t-label">存储路径</span>
                <span className="kv-v mono u-break-all">{activeEmby?.path || '—'}</span>
              </div>
            </>
          )}
        </div>

        {/* 保留 / 清理文件列表 */}
        {isHistory
          ? [
              { key: 'kept', label: '保留文件', files: keptFiles, testId: 'drawer-kept-files', del: false },
              {
                key: 'deleted',
                label: '已清理垃圾',
                files: deletedFiles,
                testId: 'drawer-deleted-files',
                del: true,
              },
            ].map((g) =>
              g.del && g.files.length === 0 ? null : (
                <div className="kv" key={g.key}>
                  <span className="t-label">
                    {g.label} ({g.files.length})
                  </span>
                  {g.files.length === 0 ? (
                    <span className="t-meta">无记录</span>
                  ) : (
                    <Cluster gap="2" data-testid={g.testId}>
                      {g.files.map((f, idx) => (
                        <span
                          key={`${f}-${idx}`}
                          className={`badge is-wrap mono${g.del ? ' b-danger' : ''}`}
                        >
                          {f}
                        </span>
                      ))}
                    </Cluster>
                  )}
                </div>
              ),
            )
          : null}
      </div>
      {!isHistory && activeEmby ? (
        <>
          <Modal
            open={refreshModalOpen}
            title="刷新 Emby 元数据"
            className="emby-action-modal"
            close={embyBusy === 'refresh' ? undefined : () => setRefreshModalOpen(false)}
            footer={
              <>
                <Button
                  size="sm"
                  disabled={embyBusy === 'refresh'}
                  onClick={() => setRefreshModalOpen(false)}
                >
                  取消
                </Button>
                <Button
                  size="sm"
                  variant="primary"
                  loading={embyBusy === 'refresh'}
                  disabled={embyBusy === 'refresh'}
                  onClick={() => void handleConfirmRefreshEmbyMetadata()}
                  data-testid="emby-refresh-confirm-btn"
                >
                  确认刷新
                </Button>
              </>
            }
          >
            <div className="emby-action-modal-body">
              <p className="emby-modal-lead">
                默认仅扫描补全缺失的元数据与图片；如需强制重新拉取，请勾选下方选项：
              </p>
              <div className="emby-modal-target">
                <div className="emby-modal-target-title">{title}</div>
                {activeEmby.path ? (
                  <div className="emby-modal-target-path mono">{activeEmby.path}</div>
                ) : null}
              </div>
              <div className="emby-modal-options">
                <label className="emby-modal-option">
                  <input
                    type="checkbox"
                    checked={replaceMetadata}
                    disabled={embyBusy === 'refresh'}
                    onChange={(e) => setReplaceMetadata(e.target.checked)}
                    data-testid="emby-refresh-replace-metadata"
                  />
                  <span className="emby-modal-option-copy">
                    <strong>强制替换已有元数据</strong>
                    <span>重新从刮削源覆盖标题、简介、标签与演职员信息</span>
                  </span>
                </label>
                <label className="emby-modal-option">
                  <input
                    type="checkbox"
                    checked={replaceImages}
                    disabled={embyBusy === 'refresh'}
                    onChange={(e) => setReplaceImages(e.target.checked)}
                    data-testid="emby-refresh-replace-images"
                  />
                  <span className="emby-modal-option-copy">
                    <strong>强制替换已有图片</strong>
                    <span>重新下载并覆盖 Emby 中的海报、背景图与缩略图</span>
                  </span>
                </label>
              </div>
            </div>
          </Modal>

          <Modal
            open={deleteModalOpen}
            title="删除 Emby 媒体条目"
            className="emby-action-modal"
            close={embyBusy === 'delete' ? undefined : () => setDeleteModalOpen(false)}
            footer={
              <>
                <Button
                  size="sm"
                  disabled={embyBusy === 'delete'}
                  onClick={() => setDeleteModalOpen(false)}
                >
                  取消
                </Button>
                <Button
                  size="sm"
                  variant="danger"
                  loading={embyBusy === 'delete'}
                  disabled={embyBusy === 'delete'}
                  onClick={() => void handleConfirmDeleteEmbyItem()}
                  data-testid="emby-delete-confirm-btn"
                >
                  {embyBusy === 'delete' ? '正在删除…' : '确认删除'}
                </Button>
              </>
            }
          >
            <div className="emby-action-modal-body">
              <div className="emby-modal-warning" role="alert">
                <AlertTriangle size={16} aria-hidden="true" />
                <span>
                  该操作会调用 Emby 原生删除接口，将此条目从 Emby 移除并删除其本地映射文件（如
                  .strm 或本地视频文件）。
                </span>
              </div>

              <div className="emby-modal-target">
                <div className="emby-modal-target-title">{title}</div>
                <div className="emby-modal-target-path mono">
                  {activeEmby.path || `Emby ID: ${activeEmby.id}`}
                </div>
              </div>

              <div className="emby-modal-options">
                <label className="emby-modal-option">
                  <input
                    type="checkbox"
                    checked={cleanKuraKeep}
                    disabled={embyBusy === 'delete'}
                    onChange={(e) => setCleanKuraKeep(e.target.checked)}
                    data-testid="emby-delete-clean-kurakeep"
                  />
                  <span className="emby-modal-option-copy">
                    <strong>同时清理 KuraKeep 对应入库索引与本地 STRM</strong>
                    <span>防止下次 STRM 同步后重新出现</span>
                  </span>
                </label>

                <label className="emby-modal-option is-danger">
                  <input
                    type="checkbox"
                    checked={deleteCloudSource}
                    disabled={embyBusy === 'delete'}
                    onChange={(e) => setDeleteCloudSource(e.target.checked)}
                    data-testid="emby-delete-cloud-source"
                  />
                  <span className="emby-modal-option-copy">
                    <strong>同时删除云盘源文件</strong>
                    <span>不可恢复，谨慎勾选</span>
                  </span>
                </label>
              </div>
            </div>
          </Modal>
        </>
      ) : null}
    </div>
  );
}

export function HistoryDetailDrawer({
  item,
  onClose,
  onItemUpdated,
  embyItem = null,
  embyServerUrl,
  onSelectActor,
  onEmbyItemMutated,
  onEmbyItemDeleted,
}: HistoryDetailDrawerProps) {
  const open = item !== null || (embyItem !== null && embyItem !== undefined);
  const [subModalOpen, setSubModalOpen] = useState(false);
  const subModalOpenRef = useRef(subModalOpen);
  subModalOpenRef.current = subModalOpen;
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;

  useEffect(() => {
    if (!open) {
      setSubModalOpen(false);
      return;
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !subModalOpenRef.current) {
        onCloseRef.current();
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open]);

  if (!open) return null;

  const heading = item
    ? item.jav_number
      ? `${item.jav_number} · ${item.jav_title || item.original_name}`
      : item.jav_title || item.original_name
    : embyItem?.name || embyItem?.original_title || 'Emby 详情';

  return createPortal(
    <div
      className="overlay"
      onClick={() => {
        if (!subModalOpenRef.current) onClose();
      }}
      role="dialog"
      aria-modal="true"
      aria-label={heading}
    >
      <aside className="drawer emby-detail-drawer prism-glass-drawer" onClick={(e) => e.stopPropagation()}>
        <button
          type="button"
          className="emby-drawer-close"
          onClick={onClose}
          aria-label="关闭详情"
          data-testid="drawer-close-btn"
        >
          <X size={18} aria-hidden="true" />
        </button>
        <div className="emby-drawer-scroll">
          <HistoryDetailContent
            item={item}
            embyItem={embyItem}
            embyServerUrl={embyServerUrl}
            onItemUpdated={onItemUpdated}
            onSelectActor={onSelectActor}
            onRequestClose={onClose}
            onEmbyItemMutated={onEmbyItemMutated}
            onEmbyItemDeleted={onEmbyItemDeleted}
            onModalOpenChange={setSubModalOpen}
            testId="history-detail-drawer"
          />
        </div>
      </aside>
    </div>,
    document.body,
  );
}
