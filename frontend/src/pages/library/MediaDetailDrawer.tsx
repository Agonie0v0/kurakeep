import {
  useCallback,
  useEffect,
  useMemo,
  useState,
  type FormEvent,
} from 'react';
import { createPortal } from 'react-dom';
import {
  AlertTriangle,
  Check,
  ExternalLink,
  FileCode2,
  Lock,
  Play,
  Plus,
  RefreshCw,
  Save,
  Star,
  Unlock,
  X,
} from 'lucide-react';
import { ArtCoverSources } from '../../components/HistoryDetailDrawer';
import { useToast } from '../../components/Toast';
import {
  Badge,
  Button,
  Callout,
  Cluster,
  InlineRow,
  SectionTabs,
  Skeleton,
  artIndexFor,
} from '../../components/ui';
import {
  api,
  buildCnCoverUrl,
  buildEmbyImageUrl,
  buildMediaArtworkUrl,
} from '../../lib/api';
import { useCategories } from '../../lib/categories';
import { formatBytes } from '../../lib/format';
import { safeExternalHref } from '../../lib/url';
import type {
  FieldTrace,
  MediaDetail,
  MediaItem,
  MediaItemMetaUpdate,
} from '../../types/api';
import {
  ActionsTabPanel,
  ArtworkTabPanel,
  NfoTabPanel,
  SubtitlesTabPanel,
} from './MediaDetailTabs';
import { VideoPlayerModal } from './VideoPlayerModal';

type DetailTab = 'meta' | 'nfo' | 'artwork' | 'subtitles' | 'actions';

/** 为媒体条目生成封面候选地址列表（本地艺术图 -> 历史封面 -> Emby 封面） */
export function mediaItemCoverSources(
  item: MediaItem,
  variant: 'poster' | 'backdrop',
  bust?: number,
): string[] {
  const out: string[] = [];
  if (variant === 'poster') {
    out.push(buildMediaArtworkUrl(item.id, 'poster', bust));
  } else {
    out.push(buildMediaArtworkUrl(item.id, 'thumb', bust));
    out.push(buildMediaArtworkUrl(item.id, 'fanart', bust));
  }
  if (item.history_id > 0) {
    out.push(buildCnCoverUrl(item.history_id, bust));
  }
  if (item.emby_item_id) {
    out.push(
      buildEmbyImageUrl(
        item.emby_item_id,
        variant === 'poster' ? 'Primary' : 'Backdrop',
      ),
    );
  }
  return Array.from(new Set(out.filter(Boolean)));
}

function parseListInput(raw: string): string[] {
  return Array.from(
    new Set(
      raw
        .split(/[,，\n]+/)
        .map((s) => s.trim())
        .filter(Boolean),
    ),
  );
}

function findTrace(traces: FieldTrace[] | undefined, candidates: string[]): FieldTrace | undefined {
  if (!traces || traces.length === 0) return undefined;
  const set = new Set(candidates.map((c) => c.toLowerCase()));
  return traces.find((t) => set.has((t.field || '').toLowerCase()));
}

function FieldLabelWithLockAndTrace({
  label,
  htmlFor,
  lockKey,
  lockedFields,
  onToggleLock,
  trace,
}: {
  label: string;
  htmlFor?: string;
  lockKey: string;
  lockedFields: string[];
  onToggleLock: (key: string) => void;
  trace?: FieldTrace;
}) {
  const [expanded, setExpanded] = useState(false);
  const isLocked = lockedFields.some((f) => f.toLowerCase() === lockKey.toLowerCase());
  const hasDiff =
    trace &&
    trace.original_value &&
    trace.translated_value &&
    trace.original_value !== trace.translated_value;

  return (
    <div className="u-grid u-gap-1">
      <div className="media-field-head">
        <div className="media-field-head-left">
          {htmlFor ? (
            <label className="t-label" htmlFor={htmlFor}>
              {label}
            </label>
          ) : (
            <span className="t-label">{label}</span>
          )}
          {trace?.provider ? (
            <button
              type="button"
              className="media-trace-pill"
              title={trace.reason || `数据来源: ${trace.provider}`}
              onClick={() => setExpanded((v) => !v)}
            >
              <span>{trace.provider}</span>
              {hasDiff ? <span>· 译</span> : null}
            </button>
          ) : null}
        </div>
        <button
          type="button"
          className={`media-lock-btn${isLocked ? ' is-locked' : ''}`}
          aria-pressed={isLocked}
          aria-label={isLocked ? `解锁 ${label}` : `锁定 ${label}`}
          data-testid={`media-lock-${lockKey}`}
          onClick={() => onToggleLock(lockKey)}
        >
          {isLocked ? <Lock size={11} aria-hidden="true" /> : <Unlock size={11} aria-hidden="true" />}
          {isLocked ? '已锁定' : '未锁定'}
        </button>
      </div>

      {expanded && trace ? (
        <div className="media-trace-detail">
          <div>
            来源：<strong className="mono">{trace.provider}</strong>
            {trace.reason ? ` (${trace.reason})` : ''}
          </div>
          {trace.original_value ? (
            <div className="u-break-all">原值：{trace.original_value}</div>
          ) : null}
          {trace.translated_value ? (
            <div className="u-break-all">译值：{trace.translated_value}</div>
          ) : null}
          {trace.source_url ? (
            <div className="mono u-break-all">URL：{trace.source_url}</div>
          ) : null}
          {trace.candidates && trace.candidates.length > 0 ? (
            <div className="u-grid u-gap-1">
              <span>其他候选：</span>
              {trace.candidates.map((c, idx) => (
                <div key={idx} className="mono u-break-all">
                  • [{c.provider}] {c.value}
                </div>
              ))}
            </div>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}

export interface MediaDetailDrawerProps {
  itemId: number | null;
  onClose: () => void;
  onItemUpdated?: (item: MediaItem) => void;
  onItemDeleted?: (id: number) => void;
  onSelectActor?: (actor: string) => void;
}

export function MediaDetailDrawer({
  itemId,
  onClose,
  onItemUpdated,
  onItemDeleted,
  onSelectActor,
}: MediaDetailDrawerProps) {
  const toast = useToast();
  const { getMeta } = useCategories();

  const [activeTab, setActiveTab] = useState<DetailTab>('meta');
  const [detail, setDetail] = useState<MediaDetail | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [artBust, setArtBust] = useState(0);

  // 元数据编辑表单状态
  const [number, setNumber] = useState('');
  const [title, setTitle] = useState('');
  const [originalTitle, setOriginalTitle] = useState('');
  const [summary, setSummary] = useState('');
  const [originalSummary, setOriginalSummary] = useState('');
  const [releaseDate, setReleaseDate] = useState('');
  const [year, setYear] = useState('');
  const [runtime, setRuntime] = useState('');
  const [director, setDirector] = useState('');
  const [maker, setMaker] = useState('');
  const [label, setLabel] = useState('');
  const [series, setSeries] = useState('');
  const [actorsText, setActorsText] = useState('');
  const [genresText, setGenresText] = useState('');
  const [tagsText, setTagsText] = useState('');
  const [lockedFields, setLockedFields] = useState<string[]>([]);
  const [lockData, setLockData] = useState(false);

  const [hasSubtitle, setHasSubtitle] = useState(false);
  const [isUncensored, setIsUncensored] = useState(false);
  const [isVR, setIsVR] = useState(false);
  const [isHDR, setIsHDR] = useState(false);

  const [userRating, setUserRating] = useState(0);
  const [hoverRating, setHoverRating] = useState(0);
  const [userTags, setUserTags] = useState<string[]>([]);
  const [tagInput, setTagInput] = useState('');

  const [savingMeta, setSavingMeta] = useState(false);
  const [quickBusy, setQuickBusy] = useState<'probe' | 'rescrape' | null>(null);

  const [playerOpen, setPlayerOpen] = useState(false);
  const [playerKind, setPlayerKind] = useState<'feature' | 'trailer'>('feature');
  const [cropOpen, setCropOpen] = useState(false);
  const [subtitleEditorOpen, setSubtitleEditorOpen] = useState(false);
  const [deleteConfirmOpen, setDeleteConfirmOpen] = useState(false);
  const hasChildModalOpen =
    playerOpen || cropOpen || subtitleEditorOpen || deleteConfirmOpen;

  const syncFormFromDetail = useCallback((d: MediaDetail) => {
    const it = d.item;
    setNumber(it.number || '');
    setTitle(it.translated_title || it.title || '');
    setOriginalTitle(it.original_title || '');
    setSummary(it.translated_summary || it.summary || '');
    setOriginalSummary(it.original_summary || '');
    setReleaseDate(it.release_date || '');
    setYear(it.year > 0 ? String(it.year) : '');
    setRuntime(it.runtime > 0 ? String(it.runtime) : '');
    setDirector(it.director || '');
    setMaker(it.maker || '');
    setLabel(it.label || '');
    setSeries(it.series || '');
    setActorsText((it.actors ?? []).join(', '));
    setGenresText((it.genres ?? []).join(', '));
    setTagsText((it.tags ?? []).join(', '));
    setLockedFields(Array.isArray(it.locked_fields) ? it.locked_fields : []);
    setHasSubtitle(Boolean(it.has_subtitle));
    setIsUncensored(Boolean(it.is_uncensored));
    setIsVR(Boolean(it.is_vr));
    setIsHDR(Boolean(it.is_hdr));
    setUserRating(it.user_rating ?? 0);
    setUserTags(Array.isArray(it.user_tags) ? it.user_tags : []);
  }, []);

  const loadDetail = useCallback(
    async (id: number, signal?: AbortSignal) => {
      setLoading(true);
      setError('');
      try {
        const res = await api.getMediaItem(id, signal);
        if (signal?.aborted) return;
        setDetail(res);
        syncFormFromDetail(res);
      } catch (err) {
        if (signal?.aborted) return;
        setError(err instanceof Error ? err.message : '加载影片详情失败');
      } finally {
        if (!signal?.aborted) setLoading(false);
      }
    },
    [syncFormFromDetail],
  );

  useEffect(() => {
    if (!itemId) {
      setDetail(null);
      return;
    }
    setActiveTab('meta');
    setPlayerOpen(false);
    setCropOpen(false);
    setSubtitleEditorOpen(false);
    setDeleteConfirmOpen(false);
    setTagInput('');
    setLockData(false);
    const ctrl = new AbortController();
    void loadDetail(itemId, ctrl.signal);
    return () => ctrl.abort();
  }, [itemId, loadDetail]);

  useEffect(() => {
    if (!itemId) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !hasChildModalOpen) onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [itemId, hasChildModalOpen, onClose]);

  const parsedTraces = useMemo<FieldTrace[]>(() => {
    if (detail?.field_traces && detail.field_traces.length > 0) {
      return detail.field_traces;
    }
    const raw = detail?.item.field_traces_json;
    if (!raw || raw === '{}') return [];
    try {
      const parsed = JSON.parse(raw);
      return Array.isArray(parsed) ? (parsed as FieldTrace[]) : [];
    } catch {
      return [];
    }
  }, [detail]);

  if (!itemId) return null;

  const item = detail?.item ?? null;
  const hasTrailer = Boolean(
    detail?.assets.some((a) => a.kind === 'trailer' && a.status === 'present'),
  );

  const handleDetailUpdated = (next: MediaDetail) => {
    setDetail(next);
    syncFormFromDetail(next);
    setArtBust(Date.now());
    onItemUpdated?.(next.item);
  };

  const toggleFieldLock = (key: string) => {
    const low = key.toLowerCase();
    setLockedFields((prev) =>
      prev.some((f) => f.toLowerCase() === low)
        ? prev.filter((f) => f.toLowerCase() !== low)
        : [...prev, low],
    );
  };

  const handleSaveMeta = async (e?: FormEvent) => {
    e?.preventDefault();
    if (!item) return;
    setSavingMeta(true);
    try {
      const patch: MediaItemMetaUpdate = {
        number: number.trim(),
        title: title.trim(),
        translated_title: title.trim(),
        original_title: originalTitle.trim(),
        summary: summary.trim(),
        translated_summary: summary.trim(),
        original_summary: originalSummary.trim(),
        release_date: releaseDate.trim(),
        year: year.trim() ? Number(year.trim()) || 0 : 0,
        runtime: runtime.trim() ? Number(runtime.trim()) || 0 : 0,
        director: director.trim(),
        maker: maker.trim(),
        label: label.trim(),
        series: series.trim(),
        actors: parseListInput(actorsText),
        genres: parseListInput(genresText),
        tags: parseListInput(tagsText),
        user_rating: userRating,
        user_tags: userTags,
        has_subtitle: hasSubtitle,
        is_uncensored: isUncensored,
        is_vr: isVR,
        is_hdr: isHDR,
        locked_fields: lockedFields,
        lock_data: lockData,
        sync_nfo: true,
      };
      const updated = await api.updateMediaItem(item.id, patch);
      handleDetailUpdated(updated);
      toast.success('元数据已保存并同步 movie.nfo');
    } catch (err) {
      toast.error('保存元数据失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSavingMeta(false);
    }
  };

  const handleQuickRate = async (star: number) => {
    if (!item) return;
    const nextRating = userRating === star ? 0 : star;
    const prev = userRating;
    setUserRating(nextRating);
    try {
      const updated = await api.updateMediaItem(item.id, { user_rating: nextRating });
      handleDetailUpdated(updated);
    } catch (err) {
      setUserRating(prev);
      toast.error('更新评分失败', err instanceof Error ? err.message : undefined);
    }
  };

  const handleAddUserTag = async (e: FormEvent) => {
    e.preventDefault();
    if (!item) return;
    const clean = tagInput.trim();
    if (!clean) return;
    if (userTags.includes(clean)) {
      setTagInput('');
      return;
    }
    const next = [...userTags, clean];
    setTagInput('');
    setUserTags(next);
    try {
      const updated = await api.updateMediaItem(item.id, { user_tags: next });
      handleDetailUpdated(updated);
    } catch (err) {
      toast.error('添加标签失败', err instanceof Error ? err.message : undefined);
    }
  };

  const handleRemoveUserTag = async (target: string) => {
    if (!item) return;
    const next = userTags.filter((t) => t !== target);
    setUserTags(next);
    try {
      const updated = await api.updateMediaItem(item.id, { user_tags: next });
      handleDetailUpdated(updated);
    } catch (err) {
      toast.error('删除标签失败', err instanceof Error ? err.message : undefined);
    }
  };

  const handleQuickProbe = async () => {
    if (!item || quickBusy) return;
    setQuickBusy('probe');
    try {
      const res = await api.probeMediaItem(item.id);
      if (res.probed) {
        toast.success(`探测成功：${res.quality_tier} (LTX: ${res.ltx_quality_tier})`);
        await loadDetail(item.id);
      } else {
        toast.warning('未能获取有效媒体流信息', res.error);
      }
    } catch (err) {
      toast.error('探测画质失败', err instanceof Error ? err.message : undefined);
    } finally {
      setQuickBusy(null);
    }
  };

  const handleQuickRescrape = async () => {
    if (!item || quickBusy) return;
    setQuickBusy('rescrape');
    try {
      const res = await api.rescrapeMediaItem(item.id, {});
      if (res.item) handleDetailUpdated(res.item);
      if (res.conflict) {
        setActiveTab('actions');
        toast.warning('存在多候选冲突，请在「操作与文件」标签中选择');
      } else {
        toast.success('原地重刮完成');
      }
    } catch (err) {
      toast.error('重刮失败', err instanceof Error ? err.message : undefined);
    } finally {
      setQuickBusy(null);
    }
  };

  const catMeta = item ? getMeta(item.category_id) : null;
  const heroTitle = item ? item.translated_title || item.title || item.original_title || item.number : '加载中…';
  const heroSub =
    item && item.original_title && item.original_title !== heroTitle
      ? item.original_title
      : '';

  return createPortal(
    <div
      className="overlay"
      onClick={() => {
        if (!hasChildModalOpen) onClose();
      }}
      role="dialog"
      aria-modal="true"
      aria-label={heroTitle}
    >
      <aside
        className="drawer media-detail-drawer"
        data-testid="media-detail-drawer"
        onClick={(e) => e.stopPropagation()}
      >
        <button
          type="button"
          className="emby-drawer-close"
          onClick={onClose}
          aria-label="关闭详情"
          data-testid="media-drawer-close-btn"
        >
          <X size={18} aria-hidden="true" />
        </button>

        <div className="emby-drawer-scroll">
          {loading && !detail ? (
            <div className="media-drawer-panel">
              <Skeleton size="hero" />
              <Skeleton size="row" />
              <Skeleton size="tall" />
            </div>
          ) : error && !detail ? (
            <div className="media-drawer-panel">
              <Callout
                tone="danger"
                icon={<AlertTriangle size={16} />}
                title="无法读取影片详情"
                actions={
                  <Button size="sm" onClick={() => void loadDetail(itemId)}>
                    重试
                  </Button>
                }
              >
                {error}
              </Callout>
            </div>
          ) : detail && item ? (
            <div className="emby-detail-root">
              {/* 宽屏头图 + 海报 + 核心操作 */}
              <div className="emby-hero-backdrop">
                <ArtCoverSources
                  sources={mediaItemCoverSources(item, 'backdrop', artBust)}
                  alt={heroTitle}
                  seed={item.number || String(item.id)}
                  code={item.number || catMeta?.name || '影片'}
                  variant="backdrop"
                  codeSize="xl"
                />
                <div className="emby-hero-backdrop-fade" aria-hidden="true" />
              </div>

              <div className="emby-hero-header">
                <div className="emby-hero-poster">
                  <ArtCoverSources
                    sources={mediaItemCoverSources(item, 'poster', artBust)}
                    alt={heroTitle}
                    seed={item.number || String(item.id)}
                    code={item.number || catMeta?.name || '影片'}
                    variant="poster"
                    codeSize="sm"
                  />
                </div>

                <div className="emby-hero-main">
                  <h2 className="emby-hero-title">{heroTitle}</h2>
                  {heroSub ? <div className="emby-hero-subtitle mono">{heroSub}</div> : null}

                  <div className="emby-hero-meta">
                    <span className="mono tnum">
                      {[
                        item.number,
                        catMeta?.name ?? item.category_id,
                        item.year > 0 ? String(item.year) : '',
                        item.runtime > 0 ? `${item.runtime} 分钟` : '',
                        item.quality_tier,
                        item.file_size ? formatBytes(item.file_size) : '',
                      ]
                        .filter(Boolean)
                        .join(' · ')}
                    </span>
                    {item.provider ? <span className="badge mono">{item.provider}</span> : null}
                    {item.has_subtitle ? <Badge variant="ok">中字</Badge> : null}
                    {item.is_uncensored ? <Badge variant="coral">无码</Badge> : null}
                    {item.is_vr ? <Badge variant="info">VR</Badge> : null}
                    {item.is_hdr ? <Badge variant="warn">HDR</Badge> : null}
                    {item.emby_status === 'synced' ? (
                      <Badge variant="ok">
                        <Check size={11} aria-hidden="true" />
                        Emby 已同步
                      </Badge>
                    ) : null}
                    {item.link_status === 'missing' ? (
                      <Badge variant="danger">文件失效</Badge>
                    ) : null}
                  </div>

                  <div className="emby-hero-actions">
                    <Button
                      size="sm"
                      variant="primary"
                      onClick={() => {
                        setPlayerKind('feature');
                        setPlayerOpen(true);
                      }}
                      data-testid="media-play-feature-btn"
                    >
                      <Play size={14} aria-hidden="true" />
                      播放正片
                    </Button>
                    {hasTrailer ? (
                      <Button
                        size="sm"
                        onClick={() => {
                          setPlayerKind('trailer');
                          setPlayerOpen(true);
                        }}
                        data-testid="media-play-trailer-btn"
                      >
                        <Play size={14} aria-hidden="true" />
                        预告片
                      </Button>
                    ) : null}
                    <Button
                      size="sm"
                      loading={quickBusy === 'rescrape'}
                      disabled={quickBusy !== null}
                      onClick={() => void handleQuickRescrape()}
                    >
                      <RefreshCw size={13} aria-hidden="true" />
                      重刮
                    </Button>
                    <Button
                      size="sm"
                      loading={quickBusy === 'probe'}
                      disabled={quickBusy !== null}
                      onClick={() => void handleQuickProbe()}
                    >
                      <FileCode2 size={13} aria-hidden="true" />
                      探测画质
                    </Button>
                    {(() => {
                      const safeHomepage = safeExternalHref(item.homepage);
                      return safeHomepage ? (
                        <a
                          href={safeHomepage}
                          target="_blank"
                          rel="noopener noreferrer"
                          className="btn btn-sm btn-ghost"
                        >
                          <ExternalLink size={13} aria-hidden="true" />
                          源站
                        </a>
                      ) : null;
                    })()}
                  </div>
                </div>
              </div>

              {/* 抽屉内标签页 */}
              <div className="media-drawer-tabs">
                <SectionTabs
                  id="media-detail"
                  label="媒体详情面板"
                  active={activeTab}
                  onChange={setActiveTab}
                  tabs={[
                    { id: 'meta', label: '元数据编辑' },
                    { id: 'nfo', label: 'NFO 编辑' },
                    { id: 'artwork', label: '图片管理' },
                    { id: 'subtitles', label: '字幕管理' },
                    { id: 'actions', label: '重刮 / 整理 / 文件' },
                  ]}
                />
              </div>

              <div className="media-drawer-panel">
                {activeTab === 'meta' ? (
                  <div className="u-grid u-gap-4" data-testid="media-meta-tab">
                    {/* 个人评分 & 自定义标签 */}
                    <div className="emby-meta-section">
                      <div className="emby-meta-col">
                        <span className="t-label">个人评分</span>
                        <div
                          className="emby-stars"
                          role="group"
                          aria-label="个人评分"
                          onMouseLeave={() => setHoverRating(0)}
                        >
                          {[1, 2, 3, 4, 5].map((star) => {
                            const filled = star <= (hoverRating || userRating);
                            return (
                              <button
                                key={star}
                                type="button"
                                className={`emby-star-btn${filled ? ' is-filled' : ''}`}
                                aria-label={`评 ${star} 星`}
                                onMouseEnter={() => setHoverRating(star)}
                                onClick={() => void handleQuickRate(star)}
                              >
                                <Star
                                  size={17}
                                  fill={filled ? 'currentColor' : 'none'}
                                  aria-hidden="true"
                                />
                              </button>
                            );
                          })}
                          <span className="emby-rating-value tnum">
                            {userRating > 0 ? `${userRating} / 5` : '未评分'}
                          </span>
                        </div>
                      </div>

                      <div className="emby-meta-col">
                        <span className="t-label">个人标签</span>
                        <div className="emby-tags-row">
                          {userTags.map((t) => (
                            <span key={t} className="emby-tag-chip">
                              <span>#{t}</span>
                              <button
                                type="button"
                                className="emby-tag-remove"
                                aria-label={`移除标签 ${t}`}
                                onClick={() => void handleRemoveUserTag(t)}
                              >
                                <X size={11} aria-hidden="true" />
                              </button>
                            </span>
                          ))}
                          <form className="emby-tag-add-form" onSubmit={handleAddUserTag}>
                            <input
                              type="text"
                              className="input emby-tag-input"
                              placeholder="+ 添加标签"
                              value={tagInput}
                              onChange={(e) => setTagInput(e.target.value)}
                            />
                            <Button type="submit" size="sm" disabled={!tagInput.trim()}>
                              <Plus size={13} aria-hidden="true" />
                            </Button>
                          </form>
                        </div>
                      </div>
                    </div>

                    {/* 演员快捷跳转条 */}
                    {item.actors && item.actors.length > 0 && onSelectActor ? (
                      <div className="emby-section-block">
                        <span className="t-label">点击演员筛选媒体库</span>
                        <div className="emby-cast-list">
                          {item.actors.map((name) => (
                            <button
                              key={name}
                              type="button"
                              className="emby-cast-btn"
                              onClick={() => {
                                onSelectActor(name);
                                onClose();
                              }}
                            >
                              <span
                                className={`emby-cast-avatar art-${artIndexFor(name)}`}
                                aria-hidden="true"
                              >
                                {name.slice(0, 1)}
                              </span>
                              <span>{name}</span>
                            </button>
                          ))}
                        </div>
                      </div>
                    ) : null}

                    {/* 主表单：字段锁 + FieldTraces 溯源 */}
                    <form className="u-grid u-gap-3" onSubmit={(e) => void handleSaveMeta(e)}>
                      <div className="media-field-grid">
                        <div className="media-field-row">
                          <FieldLabelWithLockAndTrace
                            label="番号"
                            htmlFor="meta-number"
                            lockKey="num"
                            lockedFields={lockedFields}
                            onToggleLock={toggleFieldLock}
                            trace={findTrace(parsedTraces, ['number', 'num'])}
                          />
                          <input
                            id="meta-number"
                            className="input is-sm mono"
                            value={number}
                            onChange={(e) => setNumber(e.target.value)}
                          />
                        </div>

                        <div className="media-field-row">
                          <FieldLabelWithLockAndTrace
                            label="发行日期"
                            htmlFor="meta-release"
                            lockKey="premiered"
                            lockedFields={lockedFields}
                            onToggleLock={toggleFieldLock}
                            trace={findTrace(parsedTraces, ['release_date', 'premiered'])}
                          />
                          <input
                            id="meta-release"
                            className="input is-sm mono"
                            placeholder="YYYY-MM-DD"
                            value={releaseDate}
                            onChange={(e) => setReleaseDate(e.target.value)}
                          />
                        </div>

                        <div className="media-field-row is-span-2">
                          <FieldLabelWithLockAndTrace
                            label="译名 / 主标题"
                            htmlFor="meta-title"
                            lockKey="title"
                            lockedFields={lockedFields}
                            onToggleLock={toggleFieldLock}
                            trace={findTrace(parsedTraces, ['title', 'translated_title'])}
                          />
                          <input
                            id="meta-title"
                            className="input is-sm"
                            value={title}
                            onChange={(e) => setTitle(e.target.value)}
                            data-testid="media-meta-title-input"
                          />
                        </div>

                        <div className="media-field-row is-span-2">
                          <FieldLabelWithLockAndTrace
                            label="原始标题 (Original Title)"
                            htmlFor="meta-orig-title"
                            lockKey="originaltitle"
                            lockedFields={lockedFields}
                            onToggleLock={toggleFieldLock}
                            trace={findTrace(parsedTraces, ['original_title', 'originaltitle'])}
                          />
                          <input
                            id="meta-orig-title"
                            className="input is-sm"
                            value={originalTitle}
                            onChange={(e) => setOriginalTitle(e.target.value)}
                          />
                        </div>

                        <div className="media-field-row is-span-2">
                          <FieldLabelWithLockAndTrace
                            label="剧情简介（译文 / 主简介）"
                            htmlFor="meta-summary"
                            lockKey="plot"
                            lockedFields={lockedFields}
                            onToggleLock={toggleFieldLock}
                            trace={findTrace(parsedTraces, ['summary', 'translated_summary', 'plot'])}
                          />
                          <textarea
                            id="meta-summary"
                            className="media-textarea"
                            value={summary}
                            onChange={(e) => setSummary(e.target.value)}
                          />
                        </div>

                        <div className="media-field-row is-span-2">
                          <label className="t-label" htmlFor="meta-orig-summary">
                            原始简介 (Original Summary)
                          </label>
                          <textarea
                            id="meta-orig-summary"
                            className="media-textarea"
                            value={originalSummary}
                            onChange={(e) => setOriginalSummary(e.target.value)}
                          />
                        </div>

                        <div className="media-field-row">
                          <FieldLabelWithLockAndTrace
                            label="年份"
                            htmlFor="meta-year"
                            lockKey="year"
                            lockedFields={lockedFields}
                            onToggleLock={toggleFieldLock}
                            trace={findTrace(parsedTraces, ['year'])}
                          />
                          <input
                            id="meta-year"
                            type="number"
                            className="input is-sm tnum"
                            value={year}
                            onChange={(e) => setYear(e.target.value)}
                          />
                        </div>

                        <div className="media-field-row">
                          <FieldLabelWithLockAndTrace
                            label="时长（分钟）"
                            htmlFor="meta-runtime"
                            lockKey="runtime"
                            lockedFields={lockedFields}
                            onToggleLock={toggleFieldLock}
                            trace={findTrace(parsedTraces, ['runtime'])}
                          />
                          <input
                            id="meta-runtime"
                            type="number"
                            className="input is-sm tnum"
                            value={runtime}
                            onChange={(e) => setRuntime(e.target.value)}
                          />
                        </div>

                        <div className="media-field-row">
                          <FieldLabelWithLockAndTrace
                            label="导演"
                            htmlFor="meta-director"
                            lockKey="director"
                            lockedFields={lockedFields}
                            onToggleLock={toggleFieldLock}
                            trace={findTrace(parsedTraces, ['director'])}
                          />
                          <input
                            id="meta-director"
                            className="input is-sm"
                            value={director}
                            onChange={(e) => setDirector(e.target.value)}
                          />
                        </div>

                        <div className="media-field-row">
                          <FieldLabelWithLockAndTrace
                            label="片商 / 制作商"
                            htmlFor="meta-maker"
                            lockKey="maker"
                            lockedFields={lockedFields}
                            onToggleLock={toggleFieldLock}
                            trace={findTrace(parsedTraces, ['maker', 'studio'])}
                          />
                          <input
                            id="meta-maker"
                            className="input is-sm"
                            value={maker}
                            onChange={(e) => setMaker(e.target.value)}
                          />
                        </div>

                        <div className="media-field-row">
                          <FieldLabelWithLockAndTrace
                            label="厂牌 (Label)"
                            htmlFor="meta-label"
                            lockKey="label"
                            lockedFields={lockedFields}
                            onToggleLock={toggleFieldLock}
                            trace={findTrace(parsedTraces, ['label'])}
                          />
                          <input
                            id="meta-label"
                            className="input is-sm"
                            value={label}
                            onChange={(e) => setLabel(e.target.value)}
                          />
                        </div>

                        <div className="media-field-row">
                          <FieldLabelWithLockAndTrace
                            label="系列 (Series)"
                            htmlFor="meta-series"
                            lockKey="set"
                            lockedFields={lockedFields}
                            onToggleLock={toggleFieldLock}
                            trace={findTrace(parsedTraces, ['series', 'set'])}
                          />
                          <input
                            id="meta-series"
                            className="input is-sm"
                            value={series}
                            onChange={(e) => setSeries(e.target.value)}
                          />
                        </div>

                        <div className="media-field-row is-span-2">
                          <FieldLabelWithLockAndTrace
                            label="演员（逗号分隔）"
                            htmlFor="meta-actors"
                            lockKey="actors"
                            lockedFields={lockedFields}
                            onToggleLock={toggleFieldLock}
                            trace={findTrace(parsedTraces, ['actors'])}
                          />
                          <input
                            id="meta-actors"
                            className="input is-sm"
                            value={actorsText}
                            onChange={(e) => setActorsText(e.target.value)}
                          />
                        </div>

                        <div className="media-field-row">
                          <FieldLabelWithLockAndTrace
                            label="类型 / Genres（逗号分隔）"
                            htmlFor="meta-genres"
                            lockKey="genres"
                            lockedFields={lockedFields}
                            onToggleLock={toggleFieldLock}
                            trace={findTrace(parsedTraces, ['genres'])}
                          />
                          <input
                            id="meta-genres"
                            className="input is-sm"
                            value={genresText}
                            onChange={(e) => setGenresText(e.target.value)}
                          />
                        </div>

                        <div className="media-field-row">
                          <FieldLabelWithLockAndTrace
                            label="刮削标签 / Tags（逗号分隔）"
                            htmlFor="meta-tags"
                            lockKey="tags"
                            lockedFields={lockedFields}
                            onToggleLock={toggleFieldLock}
                            trace={findTrace(parsedTraces, ['tags'])}
                          />
                          <input
                            id="meta-tags"
                            className="input is-sm"
                            value={tagsText}
                            onChange={(e) => setTagsText(e.target.value)}
                          />
                        </div>
                      </div>

                      {/* 媒体属性标记 */}
                      <div className="media-surface-box">
                        <div className="media-check-grid">
                          <label className="media-check-label">
                            <input
                              type="checkbox"
                              checked={hasSubtitle}
                              onChange={(e) => setHasSubtitle(e.target.checked)}
                            />
                            包含中文字幕
                          </label>
                          <label className="media-check-label">
                            <input
                              type="checkbox"
                              checked={isUncensored}
                              onChange={(e) => setIsUncensored(e.target.checked)}
                            />
                            无码版本
                          </label>
                          <label className="media-check-label">
                            <input
                              type="checkbox"
                              checked={isVR}
                              onChange={(e) => setIsVR(e.target.checked)}
                            />
                            VR
                          </label>
                          <label className="media-check-label">
                            <input
                              type="checkbox"
                              checked={isHDR}
                              onChange={(e) => setIsHDR(e.target.checked)}
                            />
                            HDR
                          </label>
                          <label className="media-check-label">
                            <input
                              type="checkbox"
                              checked={lockData}
                              onChange={(e) => setLockData(e.target.checked)}
                            />
                            写入 NFO &lt;lockdata&gt;true&lt;/lockdata&gt;
                          </label>
                        </div>

                        {parsedTraces.length > 0 ? (
                          <div className="u-grid u-gap-1">
                            <span className="t-label">全部字段来源溯源 (FieldTraces)</span>
                            <Cluster gap="1">
                              {parsedTraces.map((tr, i) => (
                                <span
                                  key={`${tr.field}-${i}`}
                                  className="badge mono"
                                  title={tr.reason || tr.source_url || ''}
                                >
                                  {tr.field}: {tr.provider || '—'}
                                  {tr.locked ? ' 🔒' : ''}
                                </span>
                              ))}
                            </Cluster>
                          </div>
                        ) : null}
                      </div>

                      <InlineRow justify="between" wrap gap="2">
                        <span className="t-meta">
                          已锁定 {lockedFields.length} 个字段（重刮与 NFO 合并时将保留锁定值）
                        </span>
                        <Button
                          type="submit"
                          variant="primary"
                          loading={savingMeta}
                          data-testid="media-meta-save-btn"
                        >
                          <Save size={14} aria-hidden="true" />
                          保存元数据并同步 NFO
                        </Button>
                      </InlineRow>
                    </form>
                  </div>
                ) : null}

                {activeTab === 'nfo' ? (
                  <NfoTabPanel
                    itemId={item.id}
                    onDetailUpdated={handleDetailUpdated}
                  />
                ) : null}

                {activeTab === 'artwork' ? (
                  <ArtworkTabPanel
                    detail={detail}
                    artBust={artBust}
                    onArtworkMutated={() => {
                      setArtBust(Date.now());
                      void loadDetail(item.id);
                    }}
                    onPlayTrailer={() => {
                      setPlayerKind('trailer');
                      setPlayerOpen(true);
                    }}
                    onCropOpenChange={setCropOpen}
                  />
                ) : null}

                {activeTab === 'subtitles' ? (
                  <SubtitlesTabPanel
                    detail={detail}
                    onDetailRefresh={() => void loadDetail(item.id)}
                    onSubtitleEditorOpenChange={setSubtitleEditorOpen}
                  />
                ) : null}

                {activeTab === 'actions' ? (
                  <ActionsTabPanel
                    detail={detail}
                    onDetailUpdated={handleDetailUpdated}
                    onItemDeleted={(deletedId) => {
                      onItemDeleted?.(deletedId);
                      onClose();
                    }}
                    onConfirmDeleteOpenChange={setDeleteConfirmOpen}
                  />
                ) : null}
              </div>
            </div>
          ) : null}
        </div>
      </aside>

      {item ? (
        <VideoPlayerModal
          open={playerOpen}
          itemId={item.id}
          title={heroTitle}
          initialKind={playerKind}
          hasTrailer={hasTrailer}
          onClose={() => setPlayerOpen(false)}
        />
      ) : null}
    </div>,
    document.body,
  );
}
