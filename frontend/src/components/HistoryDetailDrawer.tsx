import { useEffect, useMemo, useRef, useState, type FormEvent, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import {
  AlertTriangle,
  Camera,
  Check,
  ChevronDown,
  ExternalLink,
  Link2,
  Plus,
  Sparkles,
  Star,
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
import type { EmbyBrowseItem, HistoryItem } from '../types/api';
import '../styles/emby-library.css';
import { useToast } from './Toast';
import { Badge, Button, Cluster, InlineRow, artIndexFor } from './ui';

export interface HistoryDetailContentProps {
  item: HistoryItem | null;
  onItemUpdated?: (updated: HistoryItem) => void;
  testId?: string;
  inInspector?: boolean;
  embyItem?: EmbyBrowseItem | null;
  embyServerUrl?: string;
  onSelectActor?: (actor: string) => void;
  onRequestClose?: () => void;
}

export interface HistoryDetailDrawerProps {
  item: HistoryItem | null;
  onClose: () => void;
  onItemUpdated?: (updated: HistoryItem) => void;
  embyItem?: EmbyBrowseItem | null;
  embyServerUrl?: string;
  onSelectActor?: (actor: string) => void;
}

/** 按优先级给出封面候选地址：刮削源走 MetaTube/TPDB 代理，本地/截帧走封面缓存，同步项兜底 Emby 代理。 */
export function coverSources(
  item: HistoryItem,
  variant: 'poster' | 'backdrop',
  bust?: number,
): string[] {
  const out: string[] = [];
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
    const kinds: Array<'primary' | 'thumb'> =
      variant === 'poster' ? ['primary', 'thumb'] : ['thumb', 'primary'];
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
  if (item.cover_file) {
    out.push(buildCnCoverUrl(item.id, bust ? `${item.cover_file}-${bust}` : item.cover_file));
  }
  if (item.emby_item_id) {
    const embyUrl = buildEmbyImageUrl(
      item.emby_item_id,
      variant === 'poster' ? 'Primary' : 'Backdrop',
    );
    if (embyUrl) out.push(embyUrl);
  }
  return Array.from(new Set(out.filter(Boolean)));
}

/** 按优先级给出 Emby 实库封面地址列表：Poster 优先 Primary，Backdrop 优先 Backdrop。 */
export function embyCoverSources(
  item: EmbyBrowseItem,
  variant: 'poster' | 'backdrop',
): string[] {
  const out: string[] = [];
  if (variant === 'poster') {
    if (item.has_primary !== false) out.push(buildEmbyImageUrl(item.id, 'Primary'));
    if (item.has_backdrop) out.push(buildEmbyImageUrl(item.id, 'Backdrop'));
  } else {
    if (item.has_backdrop !== false) out.push(buildEmbyImageUrl(item.id, 'Backdrop'));
    if (item.has_primary !== false) out.push(buildEmbyImageUrl(item.id, 'Primary'));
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
  children,
}: {
  sources: string[];
  alt: string;
  seed: string;
  code: string;
  variant: 'poster' | 'backdrop';
  codeSize?: CoverCodeSize;
  className?: string;
  children?: ReactNode;
}) {
  const sourceKey = sources.join('|');
  const [idx, setIdx] = useState(0);
  const [loaded, setLoaded] = useState(false);

  useEffect(() => {
    setIdx(0);
    setLoaded(false);
  }, [sourceKey]);

  const src = sources[idx];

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
        <img
          key={src}
          src={src}
          alt={alt}
          loading="lazy"
          referrerPolicy="no-referrer"
          className={`art-img is-fade${loaded ? ' is-loaded' : ''}`}
          onLoad={() => setLoaded(true)}
          onError={() => {
            setLoaded(false);
            setIdx((n) => n + 1);
          }}
        />
      ) : null}
      {children}
      <div className={codeSize ? `art-code is-${codeSize}` : 'art-code'}>{code}</div>
    </div>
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
  children,
}: {
  item: HistoryItem;
  variant: 'poster' | 'backdrop';
  bust?: number;
  codeSize?: CoverCodeSize;
  className?: string;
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
    >
      {children}
    </ArtCoverSources>
  );
}

async function refetchHistoryItem(target: HistoryItem): Promise<HistoryItem | null> {
  const q = (target.jav_number || target.original_name || '').trim();
  if (q) {
    const res = await api.queryHistory({ q, page: 1, page_size: 50, only_live: false });
    const hit = (res.items ?? []).find((it) => it.id === target.id);
    if (hit) return hit;
  }
  const fallback = await api.queryHistory({ page: 1, page_size: 200, only_live: false });
  return (fallback.items ?? []).find((it) => it.id === target.id) ?? null;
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
}: HistoryDetailContentProps) {
  const toast = useToast();
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const coverPanelRef = useRef<HTMLDetailsElement | null>(null);

  const activeKey = item ? `history:${item.id}` : embyItem ? `emby:${embyItem.id}` : '';
  const activeKeyRef = useRef(activeKey);
  activeKeyRef.current = activeKey;

  const [timestampInput, setTimestampInput] = useState('');
  const [imageUrlInput, setImageUrlInput] = useState('');
  const [busy, setBusy] = useState<'capture' | 'upload' | 'url' | null>(null);
  const [verifyingEmby, setVerifyingEmby] = useState(false);
  const [coverBust, setCoverBust] = useState(0);
  const [coverPanelOpen, setCoverPanelOpen] = useState(true);

  const [rating, setRating] = useState<number>(item?.user_rating ?? 0);
  const [hoverRating, setHoverRating] = useState<number>(0);
  const [savingRating, setSavingRating] = useState(false);

  const [tags, setTags] = useState<string[]>(() =>
    item ? safeParseJsonArray<string>(item.user_tags) : [],
  );
  const [tagInput, setTagInput] = useState('');
  const [savingTags, setSavingTags] = useState(false);

  const [resolvedServerUrl, setResolvedServerUrl] = useState<string>(embyServerUrl || '');

  useEffect(() => {
    setTimestampInput('');
    setImageUrlInput('');
    setBusy(null);
    setVerifyingEmby(false);
    setCoverBust(0);
    setCoverPanelOpen(true);
    setHoverRating(0);
    setTagInput('');
    setSavingRating(false);
    setSavingTags(false);
  }, [activeKey]);

  useEffect(() => {
    setRating(item?.user_rating ?? 0);
    setTags(item ? safeParseJsonArray<string>(item.user_tags) : []);
  }, [item]);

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

  const qualityEntries = useMemo<Array<{ label: string; value: string }>>(() => {
    const out: Array<{ label: string; value: string }> = [];
    if (embyItem && !item) {
      if (embyItem.width && embyItem.height) {
        out.push({ label: '分辨率', value: `${embyItem.width} × ${embyItem.height}` });
      }
      if (embyItem.quality_tier) out.push({ label: '画质分级', value: embyItem.quality_tier });
      if (embyItem.size) out.push({ label: '体积', value: formatBytes(embyItem.size) });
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
  }, [qualityDetail, embyItem, item]);

  const { getMeta } = useCategories();
  if (!item && !embyItem) return null;

  const isHistory = item !== null;
  const catMeta = isHistory ? getMeta(item.media_type) : null;
  const isScrape = isHistory ? catMeta?.pipeline === 'scrape' : false;
  const isDry = isHistory ? isTruthyFlag(item.dry_run) : false;
  const aiUsed = isHistory ? isTruthyFlag(item.ai_used) : false;

  const actors = isHistory
    ? safeParseJsonArray<string>(item.jav_actors)
    : Array.isArray(embyItem?.actors)
      ? embyItem.actors
      : [];
  const keptFiles = isHistory ? safeParseJsonArray<string>(item.kept_files) : [];
  const deletedFiles = isHistory ? safeParseJsonArray<string>(item.deleted_files) : [];

  const title = isHistory
    ? item.jav_title || item.original_name
    : embyItem?.name || embyItem?.original_title || '';
  const subtitle = isHistory
    ? item.jav_title && item.original_name && item.jav_title !== item.original_name
      ? item.original_name
      : ''
    : embyItem?.original_title && embyItem.original_title !== title
      ? embyItem.original_title
      : '';

  const resolutionEntry = qualityEntries.find((e) => e.label === '分辨率')?.value;
  const codecEntry = qualityEntries.find((e) => e.label === '视频编码')?.value;
  const yearText = isHistory
    ? yearFromMedia(item.ts)
    : embyItem?.production_year
      ? String(embyItem.production_year)
      : yearFromMedia(undefined, embyItem?.date_created);
  const fileSize = isHistory ? item.file_size : embyItem?.size;
  const qualityTier = isHistory ? item.quality_tier : embyItem?.quality_tier;
  const codeText = isHistory
    ? item.jav_number
      ? `${item.jav_number}${item.jav_suffix || ''}`
      : ''
    : '';

  const targetEmbyId = isHistory ? item.emby_item_id?.trim() || '' : embyItem?.id || '';
  const hasEmbyId = Boolean(targetEmbyId);
  const embyOpenUrl =
    (!isHistory && embyItem?.web_url) || buildEmbyWebUrl(targetEmbyId, resolvedServerUrl);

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
          'Emby 同步验收通过',
          updated?.emby_item_id ? `Emby ID: ${updated.emby_item_id}` : undefined,
        );
      } else {
        toast.info(
          'Emby 验收完成',
          `检查 ${res.checked} 条：已同步 ${res.synced} · 未匹配 ${res.missing}`,
        );
      }
    } catch (err) {
      toast.error('Emby 验收失败', err instanceof Error ? err.message : undefined);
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

  const embyBadge = isHistory ? (
    item.emby_status === 'synced' ? (
      <span className="badge b-ok">Emby 已同步</span>
    ) : item.emby_status === 'missing' ? (
      <span className="badge b-danger">Emby 未匹配</span>
    ) : item.emby_status === 'pending' ? (
      <span className="badge b-warn">Emby 待同步</span>
    ) : null
  ) : embyItem?.watched ? (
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
    isHistory ? (catMeta?.name ?? item.media_type) : embyItem?.type || '',
    yearText,
    qualityTier,
    resolutionEntry,
    codecEntry,
    fileSize ? formatBytes(fileSize) : '',
  ]
    .filter(Boolean)
    .join(' · ');

  return (
    <div className="emby-detail-root" data-testid={testId}>
      {/* 全宽 16:9 模糊渐变头图 */}
      <div className="emby-hero-backdrop">
        {isHistory ? (
          <MediaCover item={item} variant="backdrop" bust={coverBust} codeSize="xl" />
        ) : (
          <ArtCoverSources
            sources={embyCoverSources(embyItem!, 'backdrop')}
            alt={title}
            seed={embyItem!.id}
            code={embyItem!.type || 'Emby'}
            variant="backdrop"
            codeSize="xl"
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
              sources={embyCoverSources(embyItem!, 'poster')}
              alt={title}
              seed={embyItem!.id}
              code={embyItem!.type || 'Emby'}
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
                验收 Emby 同步
              </Button>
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
            {isDry ? <span className="badge b-warn">试运行</span> : null}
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
              云端文件链接失效（死链），请前往「库治理 → 死链巡检」检查或清理。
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
        ) : embyItem &&
          ((embyItem.user_rating ?? 0) > 0 ||
            (embyItem.community_rating ?? 0) > 0 ||
            (embyItem.tags && embyItem.tags.length > 0)) ? (
          <div className="emby-meta-section">
            {(embyItem.user_rating ?? 0) > 0 || (embyItem.community_rating ?? 0) > 0 ? (
              <div className="emby-meta-col">
                <span className="t-label">Emby 评分</span>
                <Cluster gap="2">
                  {(embyItem.user_rating ?? 0) > 0 ? (
                    <span className="badge b-warn tnum">
                      <Star size={11} fill="currentColor" aria-hidden="true" />
                      个人 {embyItem.user_rating}
                    </span>
                  ) : null}
                  {(embyItem.community_rating ?? 0) > 0 ? (
                    <span className="badge tnum">
                      社区 {embyItem.community_rating?.toFixed(1)}
                    </span>
                  ) : null}
                </Cluster>
              </div>
            ) : null}
            {embyItem.tags && embyItem.tags.length > 0 ? (
              <div className="emby-meta-col">
                <span className="t-label">Emby 标签</span>
                <Cluster gap="1" data-testid="drawer-tags">
                  {embyItem.tags.map((t) => (
                    <span key={t} className="emby-tag-chip">
                      #{t}
                    </span>
                  ))}
                </Cluster>
              </div>
            ) : null}
          </div>
        ) : null}

        {/* 圆形演职员头像栏 */}
        {actors.length > 0 ? (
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
                  <span className="badge b-warn">试运行无实片，仅支持本地 / URL</span>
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
                    ? '死链'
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
                  <span className="t-label">刮削来源</span>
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
                <span className="t-label">创建日期</span>
                <span className="kv-v mono tnum">
                  {embyItem?.date_created ? formatTimestamp(embyItem.date_created) : '—'}
                </span>
              </div>
              {qualityEntries.map((entry) => (
                <div className="emby-spec-cell" key={entry.label}>
                  <span className="t-label">{entry.label}</span>
                  <span className="kv-v mono tnum">{entry.value}</span>
                </div>
              ))}
              <div className="emby-spec-cell emby-spec-span">
                <span className="t-label">存储路径</span>
                <span className="kv-v mono u-break-all">{embyItem?.path || '—'}</span>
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
}: HistoryDetailDrawerProps) {
  const open = item !== null || (embyItem !== null && embyItem !== undefined);

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, onClose]);

  if (!open) return null;

  const heading = item
    ? item.jav_number
      ? `${item.jav_number} · ${item.jav_title || item.original_name}`
      : item.jav_title || item.original_name
    : embyItem?.name || embyItem?.original_title || 'Emby 详情';

  return createPortal(
    <div
      className="overlay"
      onClick={onClose}
      role="dialog"
      aria-modal="true"
      aria-label={heading}
    >
      <aside className="drawer emby-detail-drawer" onClick={(e) => e.stopPropagation()}>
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
            testId="history-detail-drawer"
          />
        </div>
      </aside>
    </div>,
    document.body,
  );
}
