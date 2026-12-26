import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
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
import { OpticVeil } from '../../components/OpticVeil';
import { useToast } from '../../components/Toast';
import {
  Badge,
  Button,
  Callout,
  Cluster,
  ConfirmDialog,
  InlineRow,
  SectionTabs,
  Skeleton,
  artIndexFor,
} from '../../components/ui';
import {
  api,
  buildActorAvatarUrl,
  buildCnCoverUrl,
  buildEmbyImageUrl,
  buildMediaArtworkUrl,
  type NFODeliveryResult,
} from '../../lib/api';
import { useCategories } from '../../lib/categories';
import {
  countLogicalLockedFields,
  fieldLockAliases,
  isFieldLocked,
  normalizeLockedFields,
  toggleFieldLock as toggleFieldLockList,
} from '../../lib/fieldLocks';
import { formatBytes } from '../../lib/format';
import { paletteForKey } from '../../lib/prism-bus';
import { safeExternalHref } from '../../lib/url';
import type {
  FieldTrace,
  MediaActorLink,
  MediaDetail,
  MediaItem,
  MediaItemMetaUpdate,
  NFODocumentView,
} from '../../types/api';
import {
  ActionsTabPanel,
  ArtworkTabPanel,
  NfoTabPanel,
  SubtitlesTabPanel,
} from './MediaDetailTabs';
import { openVideoPlayer, useVideoPlayerOpen } from './videoPlayerBus';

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

function serializeMetaSnapshot(fields: {
  number: string;
  title: string;
  originalTitle: string;
  summary: string;
  originalSummary: string;
  releaseDate: string;
  year: string;
  runtime: string;
  director: string;
  maker: string;
  label: string;
  series: string;
  actors: string[];
  genres: string[];
  tags: string[];
  lockedFields: string[];
  lockData: boolean | null;
  hasSubtitle: boolean;
  isUncensored: boolean;
  isVR: boolean;
  isHDR: boolean;
}): string {
  return JSON.stringify({
    number: fields.number.trim(),
    title: fields.title.trim(),
    originalTitle: fields.originalTitle.trim(),
    summary: fields.summary.trim(),
    originalSummary: fields.originalSummary.trim(),
    releaseDate: fields.releaseDate.trim(),
    year: fields.year.trim(),
    runtime: fields.runtime.trim(),
    director: fields.director.trim(),
    maker: fields.maker.trim(),
    label: fields.label.trim(),
    series: fields.series.trim(),
    actors: fields.actors,
    genres: fields.genres,
    tags: fields.tags,
    lockedFields: normalizeLockedFields(fields.lockedFields),
    lockData: fields.lockData,
    hasSubtitle: fields.hasSubtitle,
    isUncensored: fields.isUncensored,
    isVR: fields.isVR,
    isHDR: fields.isHDR,
  });
}

type PendingUnsavedAction =
  | { kind: 'close' }
  | { kind: 'switch'; nextItemId: number | null }
  | { kind: 'actor'; actor: string }
  | { kind: 'reload-nfo' };

function findTrace(traces: FieldTrace[] | undefined, candidates: string[]): FieldTrace | undefined {
  if (!traces || traces.length === 0) return undefined;
  const set = new Set<string>();
  for (const c of candidates) {
    const low = c.trim().toLowerCase();
    if (!low) continue;
    set.add(low);
    for (const alias of fieldLockAliases(low)) {
      set.add(alias);
    }
  }
  return traces.find((t) => set.has((t.field || '').trim().toLowerCase()));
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
  const isLocked = isFieldLocked(lockedFields, lockKey);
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

function DetailActorChipAvatar({
  name,
  link,
  bust,
}: {
  name: string;
  link?: MediaActorLink;
  bust?: number;
}) {
  const hasCandidate = Boolean(
    link && link.actor_id > 0 && (link.avatar_cache || link.avatar_url),
  );
  const [step, setStep] = useState<'local' | 'remote' | 'none'>(
    hasCandidate ? 'local' : 'none',
  );
  const [loaded, setLoaded] = useState(false);

  useEffect(() => {
    setStep(hasCandidate ? 'local' : 'none');
    setLoaded(false);
  }, [hasCandidate, link?.actor_id, link?.avatar_cache, link?.avatar_url, bust]);

  const src =
    step === 'none' || !link || link.actor_id <= 0
      ? null
      : step === 'local'
        ? buildActorAvatarUrl(link.actor_id, bust)
        : link.avatar_url || null;

  return (
    <span className={`emby-cast-avatar art-${artIndexFor(name)}`} aria-hidden="true">
      {src ? (
        <OpticVeil mini className="prism-avatar-veil">
          <img
            src={src}
            alt=""
            loading="lazy"
            decoding="async"
            referrerPolicy="no-referrer"
            className="emby-cast-avatar-img"
            onLoad={() => setLoaded(true)}
            onError={() => {
              setLoaded(false);
              if (step === 'local' && link?.avatar_url) {
                setStep('remote');
              } else {
                setStep('none');
              }
            }}
          />
        </OpticVeil>
      ) : null}
      {!loaded ? <span>{name.slice(0, 1)}</span> : null}
    </span>
  );
}

export interface MediaDetailDrawerProps {
  itemId: number | null;
  onClose: () => void;
  onCancelSwitch?: (currentItemId: number) => void;
  onItemUpdated?: (item: MediaItem) => void;
  onItemDeleted?: (id: number) => void;
  onSelectActor?: (actor: string) => void;
}

export function MediaDetailDrawer({
  itemId,
  onClose,
  onCancelSwitch,
  onItemUpdated,
  onItemDeleted,
  onSelectActor,
}: MediaDetailDrawerProps) {
  const toast = useToast();
  const { getMeta } = useCategories();

  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;
  const onCancelSwitchRef = useRef(onCancelSwitch);
  onCancelSwitchRef.current = onCancelSwitch;
  const onItemUpdatedRef = useRef(onItemUpdated);
  onItemUpdatedRef.current = onItemUpdated;
  const onItemDeletedRef = useRef(onItemDeleted);
  onItemDeletedRef.current = onItemDeleted;
  const onSelectActorRef = useRef(onSelectActor);
  onSelectActorRef.current = onSelectActor;

  const [displayedItemId, setDisplayedItemId] = useState<number | null>(itemId);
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
  const [lockData, setLockData] = useState<boolean | null>(null);
  const [lockDataBaseline, setLockDataBaseline] = useState<boolean | null>(null);
  const lockDataTouchedRef = useRef(false);
  const lockDataInputRef = useRef<HTMLInputElement | null>(null);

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

  // NFO XML 编辑态提升至抽屉层，切 Tab 不覆盖未保存修改
  const [nfoLoadedItemId, setNfoLoadedItemId] = useState<number | null>(null);
  const [nfoLoading, setNfoLoading] = useState(false);
  const [nfoSaving, setNfoSaving] = useState(false);
  const [nfoError, setNfoError] = useState('');
  const [nfoDocInfo, setNfoDocInfo] = useState<NFODocumentView['document']>(null);
  const [nfoXml, setNfoXml] = useState('');
  const [nfoBaselineXml, setNfoBaselineXml] = useState('');
  const [nfoDelivery, setNfoDelivery] = useState<NFODeliveryResult | null>(null);
  const nfoReqSeqRef = useRef(0);

  const videoPlayerOpen = useVideoPlayerOpen();
  const [cropOpen, setCropOpen] = useState(false);
  const [subtitleEditorOpen, setSubtitleEditorOpen] = useState(false);
  const [deleteConfirmOpen, setDeleteConfirmOpen] = useState(false);
  const [unsavedConfirm, setUnsavedConfirm] = useState<PendingUnsavedAction | null>(null);
  const bypassUnsavedRef = useRef(false);

  const hasChildModalOpen =
    videoPlayerOpen ||
    cropOpen ||
    subtitleEditorOpen ||
    deleteConfirmOpen ||
    unsavedConfirm !== null;

  const detailRef = useRef<MediaDetail | null>(null);
  detailRef.current = detail;

  const syncFormFromDetail = useCallback(
    (
      d: MediaDetail,
      preserveDirtyFrom?: MediaItem | null,
      savedLockData?: boolean | null,
    ) => {
      const it = d.item;
      if (!preserveDirtyFrom || preserveDirtyFrom.id !== it.id) {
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
        const nextLockData = savedLockData !== undefined ? savedLockData : null;
        lockDataTouchedRef.current = false;
        setLockData(nextLockData);
        setLockDataBaseline(nextLockData);
        setHasSubtitle(Boolean(it.has_subtitle));
        setIsUncensored(Boolean(it.is_uncensored));
        setIsVR(Boolean(it.is_vr));
        setIsHDR(Boolean(it.is_hdr));
        setUserRating(it.user_rating ?? 0);
        setUserTags(Array.isArray(it.user_tags) ? it.user_tags : []);
        return;
      }

      const prev = preserveDirtyFrom;
      const prevTitle = prev.translated_title || prev.title || '';
      const nextTitle = it.translated_title || it.title || '';
      const prevSummary = prev.translated_summary || prev.summary || '';
      const nextSummary = it.translated_summary || it.summary || '';
      const prevYear = prev.year > 0 ? String(prev.year) : '';
      const nextYear = it.year > 0 ? String(it.year) : '';
      const prevRuntime = prev.runtime > 0 ? String(prev.runtime) : '';
      const nextRuntime = it.runtime > 0 ? String(it.runtime) : '';

      setNumber((cur) =>
        cur.trim() === (prev.number || '').trim() ? it.number || '' : cur,
      );
      setTitle((cur) => (cur.trim() === prevTitle.trim() ? nextTitle : cur));
      setOriginalTitle((cur) =>
        cur.trim() === (prev.original_title || '').trim() ? it.original_title || '' : cur,
      );
      setSummary((cur) => (cur.trim() === prevSummary.trim() ? nextSummary : cur));
      setOriginalSummary((cur) =>
        cur.trim() === (prev.original_summary || '').trim() ? it.original_summary || '' : cur,
      );
      setReleaseDate((cur) =>
        cur.trim() === (prev.release_date || '').trim() ? it.release_date || '' : cur,
      );
      setYear((cur) => (cur.trim() === prevYear ? nextYear : cur));
      setRuntime((cur) => (cur.trim() === prevRuntime ? nextRuntime : cur));
      setDirector((cur) =>
        cur.trim() === (prev.director || '').trim() ? it.director || '' : cur,
      );
      setMaker((cur) =>
        cur.trim() === (prev.maker || '').trim() ? it.maker || '' : cur,
      );
      setLabel((cur) =>
        cur.trim() === (prev.label || '').trim() ? it.label || '' : cur,
      );
      setSeries((cur) =>
        cur.trim() === (prev.series || '').trim() ? it.series || '' : cur,
      );
      setActorsText((cur) =>
        JSON.stringify(parseListInput(cur)) ===
        JSON.stringify(parseListInput((prev.actors ?? []).join(', ')))
          ? (it.actors ?? []).join(', ')
          : cur,
      );
      setGenresText((cur) =>
        JSON.stringify(parseListInput(cur)) ===
        JSON.stringify(parseListInput((prev.genres ?? []).join(', ')))
          ? (it.genres ?? []).join(', ')
          : cur,
      );
      setTagsText((cur) =>
        JSON.stringify(parseListInput(cur)) ===
        JSON.stringify(parseListInput((prev.tags ?? []).join(', ')))
          ? (it.tags ?? []).join(', ')
          : cur,
      );
      setLockedFields((cur) =>
        JSON.stringify(normalizeLockedFields(cur)) ===
        JSON.stringify(normalizeLockedFields(prev.locked_fields ?? []))
          ? Array.isArray(it.locked_fields)
            ? it.locked_fields
            : []
          : cur,
      );
      setHasSubtitle((cur) =>
        cur === Boolean(prev.has_subtitle) ? Boolean(it.has_subtitle) : cur,
      );
      setIsUncensored((cur) =>
        cur === Boolean(prev.is_uncensored) ? Boolean(it.is_uncensored) : cur,
      );
      setIsVR((cur) => (cur === Boolean(prev.is_vr) ? Boolean(it.is_vr) : cur));
      setIsHDR((cur) => (cur === Boolean(prev.is_hdr) ? Boolean(it.is_hdr) : cur));
      setUserRating(it.user_rating ?? 0);
      setUserTags(Array.isArray(it.user_tags) ? it.user_tags : []);
    },
    [],
  );

  const resetNfoState = useCallback(() => {
    nfoReqSeqRef.current += 1;
    setNfoLoadedItemId(null);
    setNfoLoading(false);
    setNfoSaving(false);
    setNfoError('');
    setNfoDocInfo(null);
    setNfoXml('');
    setNfoBaselineXml('');
    setNfoDelivery(null);
  }, []);

  const loadNfo = useCallback(async (id: number) => {
    const seq = ++nfoReqSeqRef.current;
    setNfoLoading(true);
    setNfoError('');
    try {
      const res = await api.getMediaItemNFO(id);
      if (seq !== nfoReqSeqRef.current) return;
      const nextXml = res.xml ?? '';
      const doc = res.document ?? null;
      setNfoXml(nextXml);
      setNfoBaselineXml(nextXml);
      setNfoDocInfo(doc);
      setNfoLoadedItemId(id);
      if (doc && typeof doc === 'object') {
        const docLock = Boolean(doc.LockData);
        setLockDataBaseline(docLock);
        if (!lockDataTouchedRef.current) {
          setLockData(docLock);
        }
      }
    } catch (err) {
      if (seq !== nfoReqSeqRef.current) return;
      setNfoError(err instanceof Error ? err.message : '读取 NFO 失败');
    } finally {
      if (seq === nfoReqSeqRef.current) {
        setNfoLoading(false);
      }
    }
  }, []);

  const loadDetail = useCallback(
    async (
      id: number,
      signal?: AbortSignal,
      opts?: { preserveDirtyMeta?: boolean; notifyUpdated?: boolean },
    ) => {
      setLoading(true);
      setError('');
      try {
        const res = await api.getMediaItem(id, signal);
        if (signal?.aborted) return;
        const prevItem = opts?.preserveDirtyMeta ? detailRef.current?.item ?? null : null;
        setDetail(res);
        syncFormFromDetail(res, prevItem);
        if (opts?.notifyUpdated) {
          onItemUpdatedRef.current?.(res.item);
        }
      } catch (err) {
        if (signal?.aborted) return;
        setError(err instanceof Error ? err.message : '加载影片详情失败');
      } finally {
        if (!signal?.aborted) setLoading(false);
      }
    },
    [syncFormFromDetail],
  );

  const metaDirty = useMemo(() => {
    const it = detail?.item;
    if (!it || it.id !== displayedItemId) return false;
    const baseline = serializeMetaSnapshot({
      number: it.number || '',
      title: it.translated_title || it.title || '',
      originalTitle: it.original_title || '',
      summary: it.translated_summary || it.summary || '',
      originalSummary: it.original_summary || '',
      releaseDate: it.release_date || '',
      year: it.year > 0 ? String(it.year) : '',
      runtime: it.runtime > 0 ? String(it.runtime) : '',
      director: it.director || '',
      maker: it.maker || '',
      label: it.label || '',
      series: it.series || '',
      actors: parseListInput((it.actors ?? []).join(', ')),
      genres: parseListInput((it.genres ?? []).join(', ')),
      tags: parseListInput((it.tags ?? []).join(', ')),
      lockedFields: Array.isArray(it.locked_fields) ? it.locked_fields : [],
      lockData: lockDataBaseline,
      hasSubtitle: Boolean(it.has_subtitle),
      isUncensored: Boolean(it.is_uncensored),
      isVR: Boolean(it.is_vr),
      isHDR: Boolean(it.is_hdr),
    });
    const current = serializeMetaSnapshot({
      number,
      title,
      originalTitle,
      summary,
      originalSummary,
      releaseDate,
      year,
      runtime,
      director,
      maker,
      label,
      series,
      actors: parseListInput(actorsText),
      genres: parseListInput(genresText),
      tags: parseListInput(tagsText),
      lockedFields,
      lockData,
      hasSubtitle,
      isUncensored,
      isVR,
      isHDR,
    });
    return baseline !== current;
  }, [
    detail,
    displayedItemId,
    number,
    title,
    originalTitle,
    summary,
    originalSummary,
    releaseDate,
    year,
    runtime,
    director,
    maker,
    label,
    series,
    actorsText,
    genresText,
    tagsText,
    lockedFields,
    lockData,
    lockDataBaseline,
    hasSubtitle,
    isUncensored,
    isVR,
    isHDR,
  ]);

  const nfoDirty =
    displayedItemId !== null &&
    nfoLoadedItemId === displayedItemId &&
    nfoXml !== nfoBaselineXml;
  const hasUnsavedChanges = metaDirty || nfoDirty;
  const hasUnsavedChangesRef = useRef(hasUnsavedChanges);
  hasUnsavedChangesRef.current = hasUnsavedChanges;
  const nfoDirtyRef = useRef(nfoDirty);
  nfoDirtyRef.current = nfoDirty;

  // 拦截外部切换 itemId（关闭或切换至其他条目）时的未保存修改
  useEffect(() => {
    if (itemId === displayedItemId) {
      bypassUnsavedRef.current = false;
      return;
    }
    if (bypassUnsavedRef.current) {
      bypassUnsavedRef.current = false;
      setUnsavedConfirm(null);
      setDisplayedItemId(itemId);
      return;
    }
    if (displayedItemId !== null && hasUnsavedChangesRef.current) {
      setUnsavedConfirm({ kind: 'switch', nextItemId: itemId });
      return;
    }
    setUnsavedConfirm(null);
    setDisplayedItemId(itemId);
  }, [itemId, displayedItemId]);

  useEffect(() => {
    resetNfoState();
    if (!displayedItemId) {
      setDetail(null);
      return;
    }
    setActiveTab('meta');
    setCropOpen(false);
    setSubtitleEditorOpen(false);
    setDeleteConfirmOpen(false);
    setUnsavedConfirm(null);
    setTagInput('');
    lockDataTouchedRef.current = false;
    setLockData(null);
    setLockDataBaseline(null);
    const ctrl = new AbortController();
    void loadDetail(displayedItemId, ctrl.signal);
    return () => ctrl.abort();
  }, [displayedItemId, loadDetail, resetNfoState]);

  useEffect(() => {
    if (lockDataInputRef.current) {
      lockDataInputRef.current.indeterminate = lockData === null;
    }
  }, [lockData, activeTab, detail]);

  // 离开 NFO 标签时清理旧错误状态，避免之前加载失败永久锁死后续重新加载
  useEffect(() => {
    if (activeTab !== 'nfo' && nfoError) {
      setNfoError('');
    }
  }, [activeTab, nfoError]);

  // 切入「NFO 编辑」标签时按需懒加载，切走再切回时不重拉覆盖；失败时不自动死循环重试
  useEffect(() => {
    if (
      activeTab !== 'nfo' ||
      !displayedItemId ||
      nfoLoadedItemId === displayedItemId ||
      nfoLoading ||
      Boolean(nfoError)
    ) {
      return;
    }
    void loadNfo(displayedItemId);
  }, [activeTab, displayedItemId, nfoLoadedItemId, nfoLoading, nfoError, loadNfo]);

  const requestClose = useCallback(() => {
    if (hasUnsavedChangesRef.current) {
      setUnsavedConfirm({ kind: 'close' });
      return;
    }
    bypassUnsavedRef.current = true;
    setDisplayedItemId(null);
    onCloseRef.current();
  }, []);

  const requestSelectActor = useCallback((name: string) => {
    if (!onSelectActorRef.current) return;
    if (hasUnsavedChangesRef.current) {
      setUnsavedConfirm({ kind: 'actor', actor: name });
      return;
    }
    bypassUnsavedRef.current = true;
    setDisplayedItemId(null);
    onSelectActorRef.current(name);
    onCloseRef.current();
  }, []);

  useEffect(() => {
    if (!displayedItemId) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !hasChildModalOpen) requestClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [displayedItemId, hasChildModalOpen, requestClose]);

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

  const actorLinkMap = useMemo(() => {
    const map = new Map<string, MediaActorLink>();
    for (const link of detail?.actors ?? []) {
      const key = (link.name || '').trim().toLowerCase();
      if (key && !map.has(key)) {
        map.set(key, link);
      }
    }
    return map;
  }, [detail?.actors]);

  if (!displayedItemId) return null;

  const item = detail?.item ?? null;
  const hasTrailer = Boolean(
    detail?.assets.some((a) => a.kind === 'trailer' && a.status === 'present'),
  );

  const handleDetailUpdated = (
    next: MediaDetail,
    opts?: {
      preserveNfo?: boolean;
      preserveDirtyMeta?: boolean;
      savedLockData?: boolean | null;
    },
  ) => {
    const prevItem = opts?.preserveDirtyMeta ? detailRef.current?.item ?? null : null;
    setDetail(next);
    syncFormFromDetail(next, prevItem, opts?.savedLockData);
    setArtBust(Date.now());
    if (!opts?.preserveNfo && !nfoDirtyRef.current) {
      setNfoLoadedItemId(null);
      setNfoError('');
    }
    onItemUpdatedRef.current?.(next.item);
  };

  const toggleFieldLock = (key: string) => {
    setLockedFields((prev) => toggleFieldLockList(prev, key));
  };

  const handleSaveNfo = async () => {
    if (!item) return;
    if (!nfoXml.trim()) {
      toast.warning('NFO XML 内容不能为空');
      return;
    }
    setNfoSaving(true);
    try {
      const updated = await api.updateMediaItemNFO(item.id, nfoXml);
      handleDetailUpdated(updated, { preserveNfo: true });
      const del = updated.nfo_delivery ?? null;
      setNfoDelivery(del);
      setNfoBaselineXml(nfoXml);
      const status = del?.status;
      if (!status || status === 'synced') {
        toast.success('movie.nfo 已保存并同步元数据');
        void loadNfo(item.id);
      } else if (status === 'failed') {
        toast.error(
          'NFO 已保存到数据库，但写入磁盘失败',
          del?.warnings?.join('；') || undefined,
        );
      } else if (status === 'partial') {
        toast.warning(
          'NFO 已保存到数据库，部分目标写入存在警告',
          del?.warnings?.join('；') || undefined,
        );
      } else {
        toast.warning(
          'NFO 仅保存在数据库缓存中（未配置写入目标）',
          del?.warnings?.join('；') || undefined,
        );
      }
    } catch (err) {
      toast.error('保存 NFO 失败', err instanceof Error ? err.message : undefined);
    } finally {
      setNfoSaving(false);
    }
  };

  const handleRequestReloadNfo = () => {
    if (!item) return;
    if (nfoDirty) {
      setUnsavedConfirm({ kind: 'reload-nfo' });
      return;
    }
    setNfoDelivery(null);
    void loadNfo(item.id);
  };

  const handleCancelUnsavedAction = () => {
    const action = unsavedConfirm;
    setUnsavedConfirm(null);
    if (action?.kind === 'switch' && displayedItemId !== null) {
      onCancelSwitchRef.current?.(displayedItemId);
    }
  };

  const handleConfirmUnsavedAction = () => {
    const action = unsavedConfirm;
    setUnsavedConfirm(null);
    if (!action) return;
    if (action.kind === 'reload-nfo') {
      if (item) {
        setNfoDelivery(null);
        void loadNfo(item.id);
      }
      return;
    }
    if (action.kind === 'switch') {
      setDisplayedItemId(action.nextItemId);
      if (action.nextItemId === null) {
        bypassUnsavedRef.current = true;
        onCloseRef.current();
      }
      return;
    }
    if (action.kind === 'actor') {
      bypassUnsavedRef.current = true;
      setDisplayedItemId(null);
      onSelectActorRef.current?.(action.actor);
      onCloseRef.current();
      return;
    }
    bypassUnsavedRef.current = true;
    setDisplayedItemId(null);
    onCloseRef.current();
  };

  const handleSaveMeta = async (e?: FormEvent) => {
    e?.preventDefault();
    if (!item) return;
    setSavingMeta(true);
    try {
      const savedLockData = lockData;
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
        ...(savedLockData !== null ? { lock_data: savedLockData } : {}),
        sync_nfo: true,
      };
      const updated = await api.updateMediaItem(item.id, patch);
      handleDetailUpdated(updated, { savedLockData });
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
      setDetail(updated);
      setUserRating(updated.item.user_rating ?? nextRating);
      if (!nfoDirtyRef.current) {
        setNfoLoadedItemId(null);
        setNfoError('');
      }
      onItemUpdatedRef.current?.(updated.item);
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
    const prevTags = userTags;
    const next = [...userTags, clean];
    setTagInput('');
    setUserTags(next);
    try {
      const updated = await api.updateMediaItem(item.id, { user_tags: next });
      setDetail(updated);
      setUserTags(Array.isArray(updated.item.user_tags) ? updated.item.user_tags : next);
      if (!nfoDirtyRef.current) {
        setNfoLoadedItemId(null);
        setNfoError('');
      }
      onItemUpdatedRef.current?.(updated.item);
    } catch (err) {
      setUserTags(prevTags);
      toast.error('添加标签失败', err instanceof Error ? err.message : undefined);
    }
  };

  const handleRemoveUserTag = async (target: string) => {
    if (!item) return;
    const prevTags = userTags;
    const next = userTags.filter((t) => t !== target);
    setUserTags(next);
    try {
      const updated = await api.updateMediaItem(item.id, { user_tags: next });
      setDetail(updated);
      setUserTags(Array.isArray(updated.item.user_tags) ? updated.item.user_tags : next);
      if (!nfoDirtyRef.current) {
        setNfoLoadedItemId(null);
        setNfoError('');
      }
      onItemUpdatedRef.current?.(updated.item);
    } catch (err) {
      setUserTags(prevTags);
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
        await loadDetail(item.id, undefined, {
          preserveDirtyMeta: true,
          notifyUpdated: true,
        });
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
  const drawerPalette = paletteForKey(item?.number || item?.id || displayedItemId);

  return createPortal(
    <div
      className="overlay"
      onClick={() => {
        if (!hasChildModalOpen) requestClose();
      }}
      role="dialog"
      aria-modal="true"
      aria-label={heroTitle}
    >
      <aside
        className="drawer media-detail-drawer prism-glass-drawer"
        data-testid="media-detail-drawer"
        onClick={(e) => e.stopPropagation()}
      >
        <button
          type="button"
          className="emby-drawer-close"
          onClick={requestClose}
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
                  <Button size="sm" onClick={() => void loadDetail(displayedItemId)}>
                    重试
                  </Button>
                }
              >
                {error}
              </Callout>
            </div>
          ) : detail && item ? (
            <div
              className="emby-detail-root"
              style={
                {
                  '--drawer-halo-a': drawerPalette.a,
                  '--drawer-halo-b': drawerPalette.b,
                  '--drawer-halo-c': drawerPalette.c,
                } as CSSProperties
              }
            >
              {/* 宽屏头图 + 柔和氛围背景 + 海报 + 核心操作 */}
              <div className="emby-hero-backdrop">
                <div className="prism-drawer-halo" aria-hidden="true" />
                <ArtCoverSources
                  sources={mediaItemCoverSources(item, 'backdrop', artBust)}
                  alt={heroTitle}
                  seed={item.number || String(item.id)}
                  code={item.number || catMeta?.name || '影片'}
                  variant="backdrop"
                  codeSize="xl"
                  mini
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
                        openVideoPlayer({
                          itemId: item.id,
                          title: heroTitle,
                          initialKind: 'feature',
                          hasTrailer,
                        });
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
                          openVideoPlayer({
                            itemId: item.id,
                            title: heroTitle,
                            initialKind: 'trailer',
                            hasTrailer,
                          });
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
                    { id: 'meta', label: '元数据编辑', dot: metaDirty, dotTone: 'warn' },
                    { id: 'nfo', label: 'NFO 编辑', dot: nfoDirty, dotTone: 'warn' },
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
                          {item.actors.map((name) => {
                            const link = actorLinkMap.get(name.trim().toLowerCase());
                            return (
                              <button
                                key={name}
                                type="button"
                                className="emby-cast-btn"
                                onClick={() => requestSelectActor(name)}
                              >
                                <DetailActorChipAvatar
                                  name={name}
                                  link={link}
                                  bust={artBust}
                                />
                                <span>{name}</span>
                              </button>
                            );
                          })}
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
                              ref={lockDataInputRef}
                              type="checkbox"
                              checked={lockData === true}
                              data-testid="media-meta-lockdata-checkbox"
                              onChange={(e) => {
                                lockDataTouchedRef.current = true;
                                setLockData(e.target.checked);
                              }}
                            />
                            写入 NFO &lt;lockdata&gt;true&lt;/lockdata&gt;
                            {lockData === null ? (
                              <span className="t-meta">（保持原值）</span>
                            ) : null}
                          </label>
                        </div>

                        {lockData === null ? (
                          <span className="t-meta" data-testid="media-lockdata-hint">
                            未加载 NFO 时保持原锁定状态；勾选/取消可显式覆盖。
                          </span>
                        ) : null}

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
                          已锁定 {countLogicalLockedFields(lockedFields)} 个字段（重刮与 NFO 合并时将保留锁定值）
                          {metaDirty ? ' · 有未保存修改' : ''}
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
                    loading={nfoLoading}
                    saving={nfoSaving}
                    error={nfoError}
                    docInfo={nfoDocInfo}
                    xml={nfoXml}
                    dirty={nfoDirty}
                    delivery={nfoDelivery}
                    onXmlChange={setNfoXml}
                    onReload={handleRequestReloadNfo}
                    onSave={() => void handleSaveNfo()}
                  />
                ) : null}

                {activeTab === 'artwork' ? (
                  <ArtworkTabPanel
                    detail={detail}
                    artBust={artBust}
                    onArtworkMutated={() => {
                      setArtBust(Date.now());
                      void loadDetail(item.id, undefined, {
                        preserveDirtyMeta: true,
                        notifyUpdated: true,
                      });
                    }}
                    onPlayTrailer={() => {
                      openVideoPlayer({
                        itemId: item.id,
                        title: heroTitle,
                        initialKind: 'trailer',
                        hasTrailer: true,
                      });
                    }}
                    onCropOpenChange={setCropOpen}
                  />
                ) : null}

                {activeTab === 'subtitles' ? (
                  <SubtitlesTabPanel
                    detail={detail}
                    onDetailRefresh={() =>
                      void loadDetail(item.id, undefined, {
                        preserveDirtyMeta: true,
                        notifyUpdated: true,
                      })
                    }
                    onSubtitleEditorOpenChange={setSubtitleEditorOpen}
                  />
                ) : null}

                {activeTab === 'actions' ? (
                  <ActionsTabPanel
                    detail={detail}
                    onDetailUpdated={handleDetailUpdated}
                    onItemDeleted={(deletedId) => {
                      bypassUnsavedRef.current = true;
                      setDisplayedItemId(null);
                      onItemDeletedRef.current?.(deletedId);
                      onCloseRef.current();
                    }}
                    onConfirmDeleteOpenChange={setDeleteConfirmOpen}
                  />
                ) : null}
              </div>
            </div>
          ) : null}
        </div>
      </aside>

      <ConfirmDialog
        open={unsavedConfirm !== null}
        title={
          unsavedConfirm?.kind === 'reload-nfo'
            ? '放弃未保存的 NFO 编辑？'
            : '存在未保存的修改'
        }
        tone="warning"
        confirmLabel={
          unsavedConfirm?.kind === 'reload-nfo' ? '放弃并重新加载' : '放弃修改并离开'
        }
        cancelLabel="继续编辑"
        description={
          unsavedConfirm?.kind === 'reload-nfo'
            ? '重新加载将从服务端拉取最新 movie.nfo 并覆盖你当前未保存的 XML 编辑。'
            : `当前${[metaDirty ? '元数据' : '', nfoDirty ? 'NFO 源码' : ''].filter(Boolean).join('与')}有未保存的修改，确定放弃这些修改吗？`
        }
        onCancel={handleCancelUnsavedAction}
        onConfirm={handleConfirmUnsavedAction}
      />
    </div>,
    document.body,
  );
}
