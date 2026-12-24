import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type PointerEvent as ReactPointerEvent,
} from 'react';
import {
  ChevronLeft,
  ChevronRight,
  Clapperboard,
  Cloud,
  Download,
  Eye,
  EyeOff,
  FolderOpen,
  Inbox,
  RefreshCw,
  ScanEye,
  Sparkles,
} from 'lucide-react';
import { coverSources } from '../../components/HistoryDetailDrawer';
import { OpticVeil } from '../../components/OpticVeil';
import { useCategories } from '../../lib/categories';
import { formatBytes, formatShortTime, phaseLabel } from '../../lib/format';
import {
  PRIVACY_LEVEL_META,
  paletteForKey,
  setDynamicPrismPalette,
  usePrismState,
  type PrismPalette,
} from '../../lib/prism-bus';
import type { HistoryItem, NavPage, PanelResponse, SystemStatus } from '../../types/api';

export interface PrismCoverflowProps {
  items: HistoryItem[];
  status: SystemStatus | null;
  panel: PanelResponse | null;
  refreshing: boolean;
  onRefresh: () => void;
  onConfirmRun: () => void;
  onCancelRun: () => Promise<void>;
  onNavigate: (page: NavPage, tab?: string) => void;
  onNewOffline: () => void;
  onOpenLibrary: (opts: { focusId: number }) => void;
  onOpenSetupWizard?: () => void;
}

function itemDisplayTitle(item: HistoryItem): string {
  return (item.jav_title || item.original_name || item.jav_number || `#${item.id}`).trim();
}

function itemDisplayCode(item: HistoryItem, categoryName: string): string {
  const num = (item.jav_number || '').trim();
  if (num) return num.toUpperCase();
  return categoryName || `#${item.id}`;
}

function itemQualityBadge(item: HistoryItem): string | null {
  const q = (item.quality_tier || '').trim();
  const suf = (item.jav_suffix || '').trim().replace(/^-+/, '');
  if (q && suf) return `${q}·${suf}`;
  if (q) return q;
  if (suf) return suf;
  return null;
}

function ArcPosterImage({
  item,
  palette,
}: {
  item: HistoryItem;
  palette: PrismPalette;
}) {
  const sources = useMemo(() => coverSources(item, 'poster'), [item]);
  const sourceKey = sources.join('|');
  const [idx, setIdx] = useState(0);
  const [loaded, setLoaded] = useState(false);

  useEffect(() => {
    setIdx(0);
    setLoaded(false);
  }, [sourceKey]);

  const src = sources[idx];
  const fallbackBg = `radial-gradient(circle at 22% 18%, ${palette.a}, transparent 58%), radial-gradient(circle at 80% 78%, ${palette.c}, transparent 56%), linear-gradient(155deg, ${palette.b}, #0f172a)`;

  return (
    <div className="arc-media-fill" style={{ background: fallbackBg }}>
      {src ? (
        <img
          key={src}
          src={src}
          alt={itemDisplayTitle(item)}
          loading="lazy"
          decoding="async"
          referrerPolicy="no-referrer"
          className={`prism-arc-img${loaded ? ' is-loaded' : ''}`}
          onLoad={() => setLoaded(true)}
          onError={() => {
            setLoaded(false);
            setIdx((n) => n + 1);
          }}
        />
      ) : null}
      {!loaded ? (
        <span className="arc-placeholder-icon" aria-hidden="true">
          <Clapperboard size={30} />
        </span>
      ) : null}
    </div>
  );
}

export function PrismCoverflow({
  items,
  status,
  panel,
  refreshing,
  onRefresh,
  onNavigate,
  onNewOffline,
  onOpenLibrary,
  onOpenSetupWizard,
}: PrismCoverflowProps) {
  const arcItems = useMemo(() => items.slice(0, 9), [items]);
  const count = arcItems.length;
  const { privacyLevel } = usePrismState();
  const { getMeta } = useCategories();

  const [arcIdx, setArcIdx] = useState<number>(() =>
    count >= 5 ? Math.min(4, Math.floor(count / 2)) : count >= 3 ? 1 : 0,
  );
  const [peekFront, setPeekFront] = useState(false);

  const arenaRef = useRef<HTMLDivElement | null>(null);
  const dragStartXRef = useRef<number | null>(null);
  const didDragRef = useRef(false);
  const wheelLockRef = useRef(0);
  const initializedRef = useRef(false);

  useEffect(() => {
    if (count === 0) {
      setArcIdx(0);
      return;
    }
    if (!initializedRef.current) {
      initializedRef.current = true;
      setArcIdx(count >= 5 ? Math.min(4, Math.floor(count / 2)) : count >= 3 ? 1 : 0);
      return;
    }
    setArcIdx((prev) => (prev >= count ? Math.max(0, count - 1) : prev));
  }, [count]);

  const safeIdx = count > 0 ? ((arcIdx % count) + count) % count : 0;
  const focusedItem = count > 0 ? arcItems[safeIdx] : undefined;
  const focusedCategory = focusedItem ? getMeta(focusedItem.media_type) : null;

  useEffect(() => {
    setPeekFront(false);
  }, [privacyLevel]);

  const activePalette = useMemo(
    () =>
      focusedItem
        ? paletteForKey(focusedItem.jav_number || focusedItem.id || focusedItem.original_name)
        : null,
    [focusedItem],
  );

  useEffect(() => {
    setDynamicPrismPalette(activePalette);
  }, [activePalette]);

  useEffect(() => {
    return () => {
      setDynamicPrismPalette(null);
    };
  }, []);

  const stepArc = useCallback(
    (delta: number) => {
      if (count <= 1) return;
      setArcIdx((prev) => ((prev + delta) % count + count) % count);
      setPeekFront(false);
    },
    [count],
  );

  useEffect(() => {
    if (count <= 1) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return;
      if (e.metaKey || e.ctrlKey || e.altKey) return;
      const active = document.activeElement as HTMLElement | null;
      const tag = active?.tagName;
      if (
        tag === 'INPUT' ||
        tag === 'TEXTAREA' ||
        tag === 'SELECT' ||
        active?.isContentEditable
      ) {
        return;
      }
      if (document.querySelector('[role="dialog"], .kk-modal, .cmdk')) return;
      e.preventDefault();
      stepArc(e.key === 'ArrowRight' ? 1 : -1);
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [count, stepArc]);

  useEffect(() => {
    const el = arenaRef.current;
    if (!el || count <= 1) return;
    const onWheel = (e: WheelEvent) => {
      if (e.ctrlKey || e.metaKey) return;
      const delta = Math.abs(e.deltaX) > Math.abs(e.deltaY) ? e.deltaX : e.deltaY;
      if (Math.abs(delta) < 12) return;
      const now = Date.now();
      if (now - wheelLockRef.current < 210) {
        e.preventDefault();
        return;
      }
      wheelLockRef.current = now;
      e.preventDefault();
      stepArc(delta > 0 ? 1 : -1);
    };
    el.addEventListener('wheel', onWheel, { passive: false });
    return () => el.removeEventListener('wheel', onWheel);
  }, [count, stepArc]);

  const handleArenaPointerMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const el = arenaRef.current;
    if (!el) return;
    if (!window.matchMedia('(hover: hover) and (pointer: fine) and (prefers-reduced-motion: no-preference)').matches) return;
    const r = el.getBoundingClientRect();
    if (r.width <= 0 || r.height <= 0) return;
    const px = ((e.clientX - r.left) / r.width - 0.5) * 9;
    const py = -((e.clientY - r.top) / r.height - 0.5) * 6;
    el.style.setProperty('--px', `${px.toFixed(2)}deg`);
    el.style.setProperty('--py', `${py.toFixed(2)}deg`);
  };

  const handleArenaPointerLeave = () => {
    const el = arenaRef.current;
    if (!el) return;
    el.style.setProperty('--px', '0deg');
    el.style.setProperty('--py', '0deg');
  };

  const handleArenaPointerDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    dragStartXRef.current = e.clientX;
    didDragRef.current = false;
  };

  const handleArenaPointerUp = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (dragStartXRef.current === null) return;
    const dx = e.clientX - dragStartXRef.current;
    dragStartXRef.current = null;
    if (Math.abs(dx) > 40 && count > 1) {
      didDragRef.current = true;
      stepArc(dx < 0 ? 1 : -1);
      window.setTimeout(() => {
        didDragRef.current = false;
      }, 120);
    }
  };

  const running = Boolean(status?.running);
  const configured = Boolean(status?.configured);
  const hasDrive = Boolean(panel?.storage_configured);
  const showNext = Boolean(status?.scheduler_enabled && status?.next_run_at);
  const privacyMeta = PRIVACY_LEVEL_META[privacyLevel];

  return (
    <section
      className={focusedItem ? 'coverflow-stage' : 'coverflow-stage is-empty'}
      aria-label={focusedItem ? '最近入库封面轮播' : '入库准备'}
    >
      <div className="coverflow-halo" aria-hidden="true" />
      <div className="coverflow-floor" aria-hidden="true" />

      {count > 0 ? (
        <div
          ref={arenaRef}
          className="coverflow-arena"
          data-testid="overview-poster-wall"
          onPointerMove={handleArenaPointerMove}
          onPointerLeave={handleArenaPointerLeave}
          onPointerDown={handleArenaPointerDown}
          onPointerUp={handleArenaPointerUp}
          onPointerCancel={() => { dragStartXRef.current = null; }}
        >
          {arcItems.map((item, idx) => {
            let off = (idx - safeIdx + count) % count;
            if (off > count / 2) off -= count;
            const d = Math.abs(off);
            const hide = d > 4;
            const isFront = off === 0;
            const pal = paletteForKey(item.jav_number || item.id || item.original_name);
            const itemCat = getMeta(item.media_type);
            const qualityBadge = itemQualityBadge(item);
            const actorsText =
              item.jav_actors?.length
                ? item.jav_actors.slice(0, 2).join(' / ')
                : itemCat.name || '媒体库';

            const cardStyle = {
              '--i': off,
              '--d': d,
              zIndex: 12 - d,
              opacity: hide ? 0 : 1,
              pointerEvents: hide ? 'none' : 'auto',
            } as CSSProperties;

            return (
              <button
                key={item.id}
                type="button"
                className={`arc-card${isFront && peekFront ? ' is-peek' : ''}${
                  d === 4 ? ' is-outer-4' : d === 3 ? ' is-outer-3' : d === 2 ? ' is-outer-2' : ''
                }`}
                data-testid="overview-poster-card"
                tabIndex={isFront ? 0 : -1}
                data-front={isFront ? 'true' : 'false'}
                style={cardStyle}
                title={itemDisplayTitle(item)}
                onClick={() => {
                  if (didDragRef.current) return;
                  if (isFront) {
                    onOpenLibrary({ focusId: item.id });
                  } else {
                    setArcIdx(idx);
                    setPeekFront(false);
                  }
                }}
              >
                <OpticVeil
                  className="arc-veil-box"
                  allowHoverReveal={isFront}
                  peek={isFront && peekFront}
                  mini={!isFront}
                >
                  <ArcPosterImage item={item} palette={pal} />
                </OpticVeil>

                <div className="arc-grad" aria-hidden="true" />
                <div className="arc-glint" aria-hidden="true" />

                <div className="arc-top-badges">
                  <span className="prism-badge b-dark mono trunc">
                    {itemDisplayCode(item, itemCat.name)}
                  </span>
                  {qualityBadge ? (
                    <span className="prism-badge b-prism mono">
                      {qualityBadge}
                    </span>
                  ) : null}
                </div>

                <div className="arc-meta">
                  <strong className="trunc">{itemDisplayTitle(item)}</strong>
                  <small className="trunc">
                    {actorsText}
                    {item.user_rating && item.user_rating > 0 ? ` · ★ ${item.user_rating}` : ''}
                    {item.file_size && item.file_size > 0 ? ` · ${formatBytes(item.file_size)}` : ''}
                  </small>
                </div>
              </button>
            );
          })}
        </div>
      ) : (
        <div className="crystal-lens coverflow-empty" data-testid="overview-poster-wall">
          <div className="coverflow-empty-emblem" aria-hidden="true">
            <Clapperboard size={26} />
          </div>
          <div className="coverflow-empty-copy">
            <h2>{configured ? '还没有最近入库记录' : hasDrive ? '设置整理目录' : '连接你的存储'}</h2>
            <p>
              {configured
                ? '从收件箱选择文件，或新建离线下载。入库后就能在这里浏览封面。'
                : hasDrive
                  ? '指定收件箱和分类目录后，就可以预览文件去向。'
                  : '选择本地目录、CloudDrive2 或 115 网盘，然后设置收件箱和存放目录。'}
            </p>
          </div>
          <div className="coverflow-empty-actions">
            {!configured && onOpenSetupWizard ? (
              <button
                type="button"
                className="p-btn is-sm is-prism"
                onClick={onOpenSetupWizard}
              >
                <Sparkles size={14} />
                首次配置引导
              </button>
            ) : !configured && hasDrive ? (
              <button
                type="button"
                className="p-btn is-sm is-prism"
                onClick={() => onNavigate('settings', 'storage&sub=routes')}
              >
                <FolderOpen size={14} />
                设置整理目录
              </button>
            ) : !configured ? (
              <button
                type="button"
                className="p-btn is-sm is-prism"
                onClick={() => onNavigate('settings', 'storage')}
              >
                <Cloud size={14} />
                连接存储
              </button>
            ) : null}
            <button type="button" className="p-btn is-sm" onClick={onNewOffline}>
              <Download size={14} />
              新建离线
            </button>
            <button
              type="button"
              className="p-btn is-sm"
              onClick={() => onNavigate('organize', 'inbox')}
            >
              <Inbox size={14} />
              手动整理
            </button>
          </div>
        </div>
      )}

      {/* Floating Frosted Glass Hero Control Ribbon */}
      <div className="hero-ribbon" aria-label="轮播控制条">
        <div className="hero-ribbon-left">
          {count > 1 && (
            <div className="coverflow-step-group">
              <button
                type="button"
                className="prism-glass-orb coverflow-icon-btn"
                onClick={() => stepArc(-1)}
                aria-label="上一部"
              >
                <ChevronLeft size={15} />
              </button>
              <button
                type="button"
                className="prism-glass-orb coverflow-icon-btn"
                onClick={() => stepArc(1)}
                aria-label="下一部"
              >
                <ChevronRight size={15} />
              </button>
            </div>
          )}

          {focusedItem ? (
            <div className="coverflow-strip-meta">
              <span className="prism-badge b-accent mono">
                {itemDisplayCode(focusedItem, focusedCategory?.name ?? '')}
              </span>
              <strong className="coverflow-strip-title trunc" title={itemDisplayTitle(focusedItem)}>
                {itemDisplayTitle(focusedItem)}
              </strong>
              {focusedCategory ? (
                <span
                  className="prism-badge cat-pill"
                  style={{
                    background: focusedCategory.colorMeta.bg,
                    color: focusedCategory.colorMeta.text,
                    borderColor: focusedCategory.colorMeta.border,
                  }}
                >
                  {focusedCategory.name}
                </span>
              ) : null}
              {focusedItem.file_size && focusedItem.file_size > 0 ? (
                <span className="coverflow-strip-size mono tnum">
                  {formatBytes(focusedItem.file_size)}
                </span>
              ) : null}
              {count > 1 ? (
                <span className="arc-dots" role="group" aria-label="选择封面">
                  {arcItems.map((m, i) => (
                    <button
                      key={m.id}
                      type="button"
                      aria-pressed={i === safeIdx}
                      className={i === safeIdx ? 'is-on' : ''}
                      onClick={() => {
                        setArcIdx(i);
                        setPeekFront(false);
                      }}
                      aria-label={itemDisplayTitle(m)}
                    />
                  ))}
                </span>
              ) : null}
            </div>
          ) : (
            <div className="coverflow-strip-meta">
              <span className="coverflow-strip-empty-note trunc" title={privacyMeta.tip}>
                {running
                  ? `${phaseLabel(status?.phase ?? '')} (${status?.processed ?? 0}/${status?.total || '—'})`
                  : configured && (showNext || status?.last_run_at)
                    ? showNext
                      ? `下次自动整理：${formatShortTime(status?.next_run_at)}`
                      : `上次整理：${formatShortTime(status?.last_run_at)}`
                    : `封面隐私：${privacyMeta.label}`}
              </span>
            </div>
          )}
        </div>

        <div className="hero-ribbon-actions">
          {focusedItem && privacyLevel === 'hover' ? (
            <button
              type="button"
              className={`p-btn is-xs${peekFront ? ' is-ok' : ''}`}
              onClick={() => setPeekFront((v) => !v)}
            >
              {peekFront ? <EyeOff size={13} /> : <Eye size={13} />}
              {peekFront ? '恢复遮罩' : '查看封面'}
            </button>
          ) : null}

          {focusedItem ? (
            <button
              type="button"
              className="p-btn is-xs"
              onClick={() => onOpenLibrary({ focusId: focusedItem.id })}
            >
              <ScanEye size={13} />
              查看详情
            </button>
          ) : null}

          <button
            type="button"
            className="overview-link-btn"
            onClick={() => onNavigate('library')}
          >
            进入媒体库 ›
          </button>

          <button
            type="button"
            className="prism-glass-orb coverflow-icon-btn"
            data-testid="overview-refresh-btn"
            disabled={refreshing}
            onClick={onRefresh}
            aria-label="刷新概览"
            title="刷新概览"
          >
            <RefreshCw size={13} className={refreshing ? 'kk-spin' : ''} />
          </button>
        </div>
      </div>
    </section>
  );
}
