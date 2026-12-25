import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type KeyboardEvent as ReactKeyboardEvent,
  type MouseEvent as ReactMouseEvent,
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
  Shuffle,
  Sparkles,
} from 'lucide-react';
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
import type {
  HistoryItem,
  NavPage,
  PanelResponse,
  SystemStatus,
} from '../../types/api';

export interface HeroSlide {
  key: string;
  mediaItemId?: number;
  historyItem?: HistoryItem;
  categoryId: string;
  code: string;
  title: string;
  actors: string[];
  qualityBadge: string | null;
  rating: number;
  fileSize: number;
  coverUrls: string[];
  paletteSeed: string | number;
}

export interface PrismCoverflowProps {
  slides: HeroSlide[];
  shuffling: boolean;
  onShuffle: () => void;
  onInspectSlide: (slide: HeroSlide) => void;
  status: SystemStatus | null;
  panel: PanelResponse | null;
  refreshing: boolean;
  onRefresh: () => void;
  onNavigate: (page: NavPage, tab?: string) => void;
  onNewOffline: () => void;
  onOpenSetupWizard?: () => void;
}

function ArcPosterImage({
  slide,
  palette,
}: {
  slide: HeroSlide;
  palette: PrismPalette;
}) {
  const sourceKey = slide.coverUrls.join('|');
  const [idx, setIdx] = useState(0);
  const [loaded, setLoaded] = useState(false);

  useEffect(() => {
    setIdx(0);
    setLoaded(false);
  }, [sourceKey]);

  const src = slide.coverUrls[idx];
  const fallbackBg = `radial-gradient(circle at 22% 18%, ${palette.a}, transparent 58%), radial-gradient(circle at 80% 78%, ${palette.c}, transparent 56%), linear-gradient(155deg, ${palette.b}, #0f172a)`;

  return (
    <div className="arc-media-fill" style={{ background: fallbackBg }}>
      {src ? (
        <img
          key={src}
          src={src}
          alt={slide.title}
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
  slides,
  shuffling,
  onShuffle,
  onInspectSlide,
  status,
  panel,
  refreshing,
  onRefresh,
  onNavigate,
  onNewOffline,
  onOpenSetupWizard,
}: PrismCoverflowProps) {
  const arcSlides = useMemo(() => slides.slice(0, 9), [slides]);
  const count = arcSlides.length;
  const batchSignature = useMemo(() => arcSlides.map((s) => s.key).join(','), [arcSlides]);
  const { privacyLevel } = usePrismState();
  const { getMeta } = useCategories();

  const defaultCenterIndex = useCallback(
    (len: number) => (len >= 5 ? Math.min(4, Math.floor(len / 2)) : len >= 3 ? 1 : 0),
    [],
  );

  const [arcIdx, setArcIdx] = useState<number>(() => defaultCenterIndex(count));
  const [peekFront, setPeekFront] = useState(false);

  const arenaRef = useRef<HTMLDivElement | null>(null);
  const dragStartXRef = useRef<number | null>(null);
  const didDragRef = useRef(false);
  const wheelLockRef = useRef(0);
  const prevBatchRef = useRef<string>('');

  useEffect(() => {
    if (count === 0) {
      setArcIdx(0);
      prevBatchRef.current = '';
      return;
    }
    if (prevBatchRef.current !== batchSignature) {
      prevBatchRef.current = batchSignature;
      setArcIdx(defaultCenterIndex(count));
      setPeekFront(false);
      return;
    }
    setArcIdx((prev) => (prev >= count ? Math.max(0, count - 1) : prev));
  }, [count, batchSignature, defaultCenterIndex]);

  const safeIdx = count > 0 ? ((arcIdx % count) + count) % count : 0;
  const focusedSlide = count > 0 ? arcSlides[safeIdx] : undefined;
  const focusedCategory = focusedSlide ? getMeta(focusedSlide.categoryId) : null;

  useEffect(() => {
    setPeekFront(false);
  }, [privacyLevel]);

  const activePalette = useMemo(
    () => (focusedSlide ? paletteForKey(focusedSlide.paletteSeed) : null),
    [focusedSlide],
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

  const handleCardActivate = (slide: HeroSlide, idx: number, isFront: boolean) => {
    if (didDragRef.current) return;
    if (isFront) {
      onInspectSlide(slide);
    } else {
      setArcIdx(idx);
      setPeekFront(false);
    }
  };

  const handleCardKeyDown = (
    e: ReactKeyboardEvent<HTMLDivElement>,
    slide: HeroSlide,
    idx: number,
    isFront: boolean,
  ) => {
    if (e.key === 'Enter' || e.key === ' ') {
      e.preventDefault();
      handleCardActivate(slide, idx, isFront);
    }
  };

  const handleTogglePeek = (e: ReactMouseEvent<HTMLButtonElement>) => {
    e.stopPropagation();
    setPeekFront((v) => !v);
  };

  const running = Boolean(status?.running);
  const configured = Boolean(status?.configured);
  const hasDrive = Boolean(panel?.storage_configured);
  const showNext = Boolean(status?.scheduler_enabled && status?.next_run_at);
  const privacyMeta = PRIVACY_LEVEL_META[privacyLevel];

  return (
    <section
      className={focusedSlide ? 'coverflow-stage' : 'coverflow-stage is-empty'}
      aria-label={focusedSlide ? '媒体库随机封面轮播' : '入库准备'}
    >
      <div className="coverflow-halo" aria-hidden="true" />
      <div className="coverflow-floor" aria-hidden="true" />

      {count > 0 ? (
        <div
          ref={arenaRef}
          className={`coverflow-arena${shuffling ? ' is-shuffling' : ''}`}
          data-testid="overview-poster-wall"
          onPointerMove={handleArenaPointerMove}
          onPointerLeave={handleArenaPointerLeave}
          onPointerDown={handleArenaPointerDown}
          onPointerUp={handleArenaPointerUp}
          onPointerCancel={() => { dragStartXRef.current = null; }}
        >
          {arcSlides.map((slide, idx) => {
            let off = (idx - safeIdx + count) % count;
            if (off > count / 2) off -= count;
            const d = Math.abs(off);
            const hide = d > 4;
            const isFront = off === 0;
            const pal = paletteForKey(slide.paletteSeed);
            const itemCat = getMeta(slide.categoryId);
            const displayCode = slide.code || itemCat.name || '媒体库';
            const actorsText =
              slide.actors.length > 0
                ? slide.actors.slice(0, 2).join(' / ')
                : itemCat.name || '媒体库';

            const cardStyle = {
              '--i': off,
              '--d': d,
              zIndex: 12 - d,
              opacity: hide ? 0 : 1,
              pointerEvents: hide ? 'none' : 'auto',
            } as CSSProperties;

            return (
              <div
                key={slide.key}
                role="button"
                tabIndex={isFront ? 0 : -1}
                className={`arc-card${isFront && peekFront ? ' is-peek' : ''}${
                  d === 4 ? ' is-outer-4' : d === 3 ? ' is-outer-3' : d === 2 ? ' is-outer-2' : ''
                }`}
                data-testid="overview-poster-card"
                data-front={isFront ? 'true' : 'false'}
                style={cardStyle}
                title={isFront ? `${slide.title}（点击查看详情）` : slide.title}
                aria-label={isFront ? `查看 ${slide.title} 详情` : `切换到 ${slide.title}`}
                onClick={() => handleCardActivate(slide, idx, isFront)}
                onKeyDown={(e) => handleCardKeyDown(e, slide, idx, isFront)}
              >
                <OpticVeil
                  className="arc-veil-box"
                  allowHoverReveal={isFront}
                  peek={isFront && peekFront}
                  mini={!isFront}
                >
                  <ArcPosterImage slide={slide} palette={pal} />
                </OpticVeil>

                <div className="arc-grad" aria-hidden="true" />
                <div className="arc-glint" aria-hidden="true" />

                <div className="arc-top-badges">
                  <span className="prism-badge b-dark mono trunc">
                    {displayCode}
                  </span>
                  {slide.qualityBadge ? (
                    <span className="prism-badge b-prism mono">
                      {slide.qualityBadge}
                    </span>
                  ) : null}
                </div>

                {/* Direct on-poster privacy peek lock micro-orb (hover mode only, front poster only) */}
                {isFront && privacyLevel === 'hover' ? (
                  <button
                    type="button"
                    className={`arc-peek-orb${peekFront ? ' is-active' : ''}`}
                    onClick={handleTogglePeek}
                    onPointerDown={(e) => e.stopPropagation()}
                    aria-pressed={peekFront}
                    aria-label={peekFront ? '恢复封面遮罩' : '锁定显示封面'}
                    title={peekFront ? '恢复封面遮罩' : '锁定显示封面'}
                  >
                    {peekFront ? <EyeOff size={13} /> : <Eye size={13} />}
                  </button>
                ) : null}

                <div className="arc-meta">
                  <strong className="trunc">{slide.title}</strong>
                  <small className="trunc">
                    {actorsText}
                    {slide.rating > 0 ? ` · ★ ${slide.rating}` : ''}
                    {slide.fileSize > 0 ? ` · ${formatBytes(slide.fileSize)}` : ''}
                  </small>
                </div>
              </div>
            );
          })}
        </div>
      ) : (
        <div className="crystal-lens coverflow-empty" data-testid="overview-poster-wall">
          <div className="coverflow-empty-emblem" aria-hidden="true">
            <Clapperboard size={26} />
          </div>
          <div className="coverflow-empty-copy">
            <h2>{configured ? '还没有媒体库藏品' : hasDrive ? '设置整理目录' : '连接你的存储'}</h2>
            <p>
              {configured
                ? '从收件箱整理文件、扫描现有媒体库，或新建离线下载，入库后将在此随机展示封面。'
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
                onClick={() => onNavigate('organize', 'routes')}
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

      {/* Compact Floating Cinema Hero Control Ribbon */}
      <div className="hero-ribbon" aria-label="轮播控制条">
        <div className="hero-ribbon-left">
          {count > 1 ? (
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
          ) : null}

          {focusedSlide ? (
            <div className="coverflow-strip-meta">
              <span className="prism-badge b-accent mono">
                {focusedSlide.code || focusedCategory?.name || '媒体库'}
              </span>
              <strong className="coverflow-strip-title trunc" title={focusedSlide.title}>
                {focusedSlide.title}
              </strong>
              {focusedSlide.fileSize > 0 ? (
                <span className="coverflow-strip-size mono tnum">
                  {formatBytes(focusedSlide.fileSize)}
                </span>
              ) : null}
              {count > 1 ? (
                <span className="arc-dots" role="group" aria-label="选择封面">
                  {arcSlides.map((m, i) => (
                    <button
                      key={m.key}
                      type="button"
                      aria-pressed={i === safeIdx}
                      className={i === safeIdx ? 'is-on' : ''}
                      onClick={() => {
                        setArcIdx(i);
                        setPeekFront(false);
                      }}
                      aria-label={m.title}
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
          {count > 0 ? (
            <>
              <span className="hero-ribbon-sep" aria-hidden="true" />
              <button
                type="button"
                className="hero-shuffle-btn"
                data-testid="overview-shuffle-btn"
                disabled={shuffling}
                onClick={onShuffle}
                title="从媒体库随机换一批影片"
              >
                <Shuffle size={13} className={shuffling ? 'kk-spin' : ''} />
                <span>换一批</span>
              </button>
            </>
          ) : null}

          <button
            type="button"
            className="overview-link-btn"
            onClick={() => onNavigate('library')}
          >
            媒体库 ›
          </button>

          <button
            type="button"
            className="prism-glass-orb coverflow-icon-btn"
            data-testid="overview-refresh-btn"
            disabled={refreshing}
            onClick={onRefresh}
            aria-label="刷新概览"
            title="刷新概览数据"
          >
            <RefreshCw size={13} className={refreshing ? 'kk-spin' : ''} />
          </button>
        </div>
      </div>
    </section>
  );
}
