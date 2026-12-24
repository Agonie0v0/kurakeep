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

function itemDisplayCode(item: HistoryItem): string {
  return (item.jav_number || item.media_type || `#${item.id}`).trim().toUpperCase();
}

function itemQualityBadge(item: HistoryItem): string {
  const q = (item.quality_tier || '').trim();
  const suf = (item.jav_suffix || '').trim().replace(/^-+/, '');
  if (q && suf) return `${q}·${suf}`;
  if (q) return q;
  if (suf) return suf;
  return item.media_type ? item.media_type.toUpperCase() : 'HD';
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
          <Clapperboard size={28} />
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
  const arcItems = useMemo(() => items.slice(0, 7), [items]);
  const count = arcItems.length;
  const { privacyLevel } = usePrismState();
  const { getMeta } = useCategories();

  const [arcIdx, setArcIdx] = useState<number>(() => (count >= 3 ? 2 : 0));
  const [peekFront, setPeekFront] = useState(false);

  const arenaRef = useRef<HTMLDivElement | null>(null);
  const dragStartXRef = useRef<number | null>(null);
  const didDragRef = useRef(false);
  const wheelLockRef = useRef(0);
  const initializedRef = useRef(false);

  // 首次有数据时居中定位到第 3 张（7 卡对称中心）；后续数量变化时安全夹紧
  useEffect(() => {
    if (count === 0) {
      setArcIdx(0);
      return;
    }
    if (!initializedRef.current) {
      initializedRef.current = true;
      setArcIdx(count >= 3 ? 2 : 0);
      return;
    }
    setArcIdx((prev) => (prev >= count ? Math.max(0, count - 1) : prev));
  }, [count]);

  const safeIdx = count > 0 ? ((arcIdx % count) + count) % count : 0;
  const focusedItem = count > 0 ? arcItems[safeIdx] : undefined;
  const focusedCategory = focusedItem ? getMeta(focusedItem.media_type) : null;

  // 切换隐私模式时重置单卡查看状态
  useEffect(() => {
    setPeekFront(false);
  }, [privacyLevel]);

  // 将当前焦点的配色同步到全局背景调色板，卸载时复原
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

  // 键盘左右方向键切换焦点卡片（输入框或弹窗打开时自动避让）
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

  // 非被动滚轮监听：横向/纵向滚轮切换轮播卡片
  useEffect(() => {
    const el = arenaRef.current;
    if (!el || count <= 1) return;
    const onWheel = (e: WheelEvent) => {
      const delta = Math.abs(e.deltaX) > Math.abs(e.deltaY) ? e.deltaX : e.deltaY;
      if (Math.abs(delta) < 12) return;
      const now = Date.now();
      if (now - wheelLockRef.current < 220) {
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

  const handleCardPointerMove = (e: ReactPointerEvent<HTMLElement>) => {
    if (!window.matchMedia('(hover: hover) and (pointer: fine)').matches) return;
    const el = e.currentTarget;
    const r = el.getBoundingClientRect();
    el.style.setProperty('--mx', `${Math.round(e.clientX - r.left)}px`);
    el.style.setProperty('--my', `${Math.round(e.clientY - r.top)}px`);
  };

  const handleArenaPointerMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const el = arenaRef.current;
    if (!el) return;
    if (!window.matchMedia('(hover: hover) and (pointer: fine)').matches) return;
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
      className="crystal-lens coverflow-card"
      aria-label="最近入库封面轮播"
      onPointerMove={handleCardPointerMove}
    >
      <div className="coverflow-halo" aria-hidden="true" />

      {/* Header Micro-Row */}
      <div className="coverflow-head">
        <div className="coverflow-head-left">
          <span className="lens-title">
            <Clapperboard size={15} />
            最近入库
          </span>
          <span className="prism-badge tnum">
            {count > 0 ? `最新 ${count} 部` : '0 部'}
          </span>
        </div>

        <div className="coverflow-head-right">
          <span className="coverflow-privacy-note trunc" title={privacyMeta.tip}>
            隐私遮罩：{privacyMeta.label}
          </span>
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

      {/* Main 3D Carousel or Clean Empty Onboarding */}
      {count > 0 ? (
        <div
          ref={arenaRef}
          className="coverflow-arena"
          data-testid="overview-poster-wall"
          onPointerMove={handleArenaPointerMove}
          onPointerLeave={handleArenaPointerLeave}
          onPointerDown={handleArenaPointerDown}
          onPointerUp={handleArenaPointerUp}
        >
          {arcItems.map((item, idx) => {
            let off = (idx - safeIdx + count) % count;
            if (off > count / 2) off -= count;
            const d = Math.abs(off);
            const hide = d > 3;
            const isFront = off === 0;
            const pal = paletteForKey(item.jav_number || item.id || item.original_name);
            const actorsText =
              item.jav_actors?.length
                ? item.jav_actors.slice(0, 2).join(' / ')
                : item.jav_provider || '媒体库';

            const cardStyle = {
              '--i': off,
              '--d': d,
              zIndex: 10 - d,
              opacity: hide ? 0 : 1,
              pointerEvents: hide ? 'none' : 'auto',
            } as CSSProperties;

            return (
              <button
                key={item.id}
                type="button"
                className={`arc-card${isFront && peekFront ? ' is-peek' : ''}`}
                data-testid="overview-poster-card"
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
                    {itemDisplayCode(item)}
                  </span>
                  <span className="prism-badge b-prism mono">
                    {itemQualityBadge(item)}
                  </span>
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
        <div className="coverflow-empty" data-testid="overview-poster-wall">
          <div className="coverflow-empty-emblem" aria-hidden="true">
            <Clapperboard size={24} />
          </div>
          <div className="coverflow-empty-copy">
            <h2>欢迎使用 KuraKeep</h2>
            <p>
              媒体库暂无已入库影片。完成目录配置、新建离线下载，或从收件箱手动整理后，最新入库封面将在此展示。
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
                连接云盘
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

      {/* Integrated Sleek Bottom Strip */}
      <div className="coverflow-strip" aria-label="轮播控制条">
        <div className="coverflow-strip-left">
          <div className="coverflow-step-group">
            <button
              type="button"
              className="prism-glass-orb coverflow-icon-btn"
              disabled={count <= 1}
              onClick={() => stepArc(-1)}
              aria-label="上一部"
            >
              <ChevronLeft size={15} />
            </button>
            <button
              type="button"
              className="prism-glass-orb coverflow-icon-btn"
              disabled={count <= 1}
              onClick={() => stepArc(1)}
              aria-label="下一部"
            >
              <ChevronRight size={15} />
            </button>
          </div>

          {focusedItem ? (
            <div className="coverflow-strip-meta">
              <span className="prism-badge b-accent mono">
                {itemDisplayCode(focusedItem)}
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
                <span className="arc-dots" role="tablist" aria-label="切换封面焦点">
                  {arcItems.map((m, i) => (
                    <button
                      key={m.id}
                      type="button"
                      role="tab"
                      aria-selected={i === safeIdx}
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
              <span className="coverflow-strip-empty-note trunc">
                {running
                  ? `${phaseLabel(status?.phase ?? '')} (${status?.processed ?? 0}/${status?.total || '—'})`
                  : configured && (showNext || status?.last_run_at)
                    ? showNext
                      ? `下次自动整理：${formatShortTime(status?.next_run_at)}`
                      : `上次整理：${formatShortTime(status?.last_run_at)}`
                    : '完成配置并整理影片后将在此轮播最新封面'}
              </span>
            </div>
          )}
        </div>

        <div className="coverflow-strip-actions">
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
        </div>
      </div>
    </section>
  );
}
