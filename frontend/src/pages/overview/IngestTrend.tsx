import { useEffect, useId, useMemo, useRef, useState } from 'react';
import { BarChart3, TrendingUp } from 'lucide-react';
import { useCategories } from '../../lib/categories';
import type { DailyStat } from '../../types/api';

function categoryCounts(day: DailyStat): Record<string, number> {
  if (day.by_category && Object.keys(day.by_category).length > 0) {
    return day.by_category;
  }
  return { jav: day.jav, cn: day.cn };
}

type RangeDays = 7 | 14 | 30;
type ChartMode = 'curve' | 'bars';

interface PointDatum {
  date: string;
  shortDate: string;
  ingested: number;
  review: number;
  x: number;
  y: number;
  day: DailyStat;
}

const PAD_LEFT = 28;
const PAD_RIGHT = 14;
const PAD_TOP = 14;
const PAD_BOTTOM = 24;

function buildSmoothPath(
  points: ReadonlyArray<{ x: number; y: number }>,
  leftX: number,
  rightX: number,
): string {
  const first = points[0];
  if (!first) return '';
  if (points.length === 1) {
    return `M ${leftX.toFixed(1)} ${first.y.toFixed(1)} L ${rightX.toFixed(1)} ${first.y.toFixed(1)}`;
  }
  let d = `M ${first.x.toFixed(1)} ${first.y.toFixed(1)}`;
  for (let i = 0; i < points.length - 1; i += 1) {
    const curr = points[i];
    const next = points[i + 1];
    if (!curr || !next) continue;
    const cx = ((curr.x + next.x) / 2).toFixed(1);
    d += ` C ${cx} ${curr.y.toFixed(1)}, ${cx} ${next.y.toFixed(1)}, ${next.x.toFixed(1)} ${next.y.toFixed(1)}`;
  }
  return d;
}

export interface IngestTrendProps {
  days: DailyStat[];
  /** 嵌入外层卡片内部时省略外层玻璃卡片壳与标题 */
  compact?: boolean;
}

const numberFmt = new Intl.NumberFormat('zh-CN');

export function IngestTrend({ days, compact = false }: IngestTrendProps) {
  const [range, setRange] = useState<RangeDays>(14);
  const [mode, setMode] = useState<ChartMode>('curve');
  const [cursor, setCursor] = useState<number | null>(null);
  const [boxSize, setBoxSize] = useState<{ w: number; h: number }>({ w: 640, h: 164 });
  const chartBoxRef = useRef<HTMLDivElement | null>(null);
  const uid = useId().replace(/:/g, '');
  const { getMeta } = useCategories();

  useEffect(() => {
    const el = chartBoxRef.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const sync = () => {
      const rect = el.getBoundingClientRect();
      const nextW = Math.max(240, Math.round(rect.width));
      const nextH = Math.max(132, Math.round(rect.height));
      setBoxSize((prev) =>
        Math.abs(prev.w - nextW) > 2 || Math.abs(prev.h - nextH) > 2
          ? { w: nextW, h: nextH }
          : prev,
      );
    };
    sync();
    const ro = new ResizeObserver(sync);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  const series = useMemo(() => days.slice(-range), [days, range]);
  const ingestedList = useMemo(
    () =>
      series.map((day) =>
        Object.values(categoryCounts(day)).reduce((a, b) => a + b, 0),
      ),
    [series],
  );
  const reviewList = useMemo(() => series.map((day) => day.review ?? 0), [series]);

  const totalIngested = useMemo(
    () => ingestedList.reduce((a, b) => a + b, 0),
    [ingestedList],
  );
  const totalReview = useMemo(
    () => reviewList.reduce((a, b) => a + b, 0),
    [reviewList],
  );
  const rawMax = Math.max(1, ...ingestedList, ...reviewList);
  const maxVal = rawMax <= 4 ? Math.max(4, rawMax + 1) : Math.ceil(rawMax * 1.15);
  const midVal = Math.round(maxVal / 2);

  const W = boxSize.w;
  const H = boxSize.h;
  const usableW = Math.max(80, W - PAD_LEFT - PAD_RIGHT);
  const usableH = Math.max(60, H - PAD_TOP - PAD_BOTTOM);
  const baselineY = H - PAD_BOTTOM;
  const midY = PAD_TOP + usableH / 2;

  const points: PointDatum[] = useMemo(
    () =>
      series.map((day, i) => {
        const val = ingestedList[i] ?? 0;
        const rev = reviewList[i] ?? 0;
        const x =
          series.length <= 1
            ? PAD_LEFT + usableW / 2
            : PAD_LEFT + (i * usableW) / (series.length - 1);
        const y = baselineY - (val / maxVal) * usableH;
        const safeDate = typeof day.date === 'string' ? day.date : '';
        return {
          date: safeDate,
          shortDate: safeDate.slice(5) || safeDate,
          ingested: val,
          review: rev,
          x,
          y,
          day,
        };
      }),
    [series, ingestedList, reviewList, usableW, baselineY, maxVal, usableH],
  );

  const reviewPoints = useMemo(
    () =>
      series.map((_, i) => ({
        x:
          series.length <= 1
            ? PAD_LEFT + usableW / 2
            : PAD_LEFT + (i * usableW) / (series.length - 1),
        y: baselineY - ((reviewList[i] ?? 0) / maxVal) * usableH,
      })),
    [series, reviewList, usableW, baselineY, maxVal, usableH],
  );

  const curvePath = buildSmoothPath(points, PAD_LEFT, W - PAD_RIGHT);
  const firstPt = points[0];
  const lastPt = points[points.length - 1];
  const areaPath =
    curvePath && firstPt && lastPt
      ? `${curvePath} L ${lastPt.x.toFixed(1)} ${baselineY.toFixed(1)} L ${firstPt.x.toFixed(1)} ${baselineY.toFixed(1)} Z`
      : '';
  const reviewPath =
    totalReview > 0 ? buildSmoothPath(reviewPoints, PAD_LEFT, W - PAD_RIGHT) : '';

  const hovered = cursor !== null ? points[cursor] : undefined;
  const barSlot = usableW / Math.max(1, points.length);
  const barWidth = Math.max(8, Math.min(28, barSlot * 0.62));

  const xLabelIndices = useMemo(() => {
    const n = points.length;
    if (n <= 1) return n === 1 ? [0] : [];
    const maxLabels = W >= 620 ? 7 : W >= 420 ? 5 : 3;
    if (n <= maxLabels) return points.map((_, idx) => idx);
    const step = (n - 1) / (maxLabels - 1);
    const picked = new Set<number>([0, n - 1]);
    for (let k = 1; k < maxLabels - 1; k += 1) {
      picked.add(Math.round(k * step));
    }
    return Array.from(picked).sort((a, b) => a - b);
  }, [points, W]);

  const strokeGradId = `wv-stroke-${uid}`;
  const fillGradId = `wv-fill-${uid}`;
  const barGradId = `wv-bar-${uid}`;

  const avgPerDay =
    series.length > 0 ? (totalIngested / series.length).toFixed(1) : '0.0';

  const headerControls = (
    <div className="trend-controls">
      <div className="lens-seg-mini" role="group" aria-label="图表样式">
        <button
          type="button"
          className={mode === 'curve' ? 'is-active' : ''}
          aria-pressed={mode === 'curve'}
          onClick={() => setMode('curve')}
        >
          <TrendingUp size={12} />
          曲线
        </button>
        <button
          type="button"
          className={mode === 'bars' ? 'is-active' : ''}
          aria-pressed={mode === 'bars'}
          onClick={() => setMode('bars')}
        >
          <BarChart3 size={12} />
          柱状
        </button>
      </div>
      <div className="lens-seg-mini" role="group" aria-label="统计周期">
        {([7, 14, 30] as const).map((d) => (
          <button
            key={d}
            type="button"
            className={range === d ? 'is-active' : ''}
            aria-pressed={range === d}
            onClick={() => {
              setRange(d);
              setCursor(null);
            }}
          >
            {d}天
          </button>
        ))}
      </div>
    </div>
  );

  const chartBody = (
    <>
      <div
        ref={chartBoxRef}
        className="wave-chart"
        data-range={range}
        onMouseLeave={() => setCursor(null)}
      >
        {points.length > 0 ? (
          <svg
            width={W}
            height={H}
            viewBox={`0 0 ${W} ${H}`}
            aria-label={`近 ${range} 天入库趋势图`}
          >
            <defs>
              <linearGradient id={strokeGradId} x1="0" y1="0" x2="1" y2="0">
                <stop offset="0%" stopColor="var(--dyn-a)" />
                <stop offset="50%" stopColor="var(--dyn-c)" />
                <stop offset="100%" stopColor="var(--dyn-b)" />
              </linearGradient>
              <linearGradient id={fillGradId} x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stopColor="var(--dyn-b)" stopOpacity="0.3" />
                <stop offset="100%" stopColor="var(--dyn-b)" stopOpacity="0.01" />
              </linearGradient>
              <linearGradient id={barGradId} x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stopColor="var(--dyn-c)" />
                <stop offset="100%" stopColor="var(--dyn-b)" />
              </linearGradient>
            </defs>

            {/* 水平参考线与刻度 */}
            <line
              x1={PAD_LEFT}
              y1={PAD_TOP}
              x2={W - PAD_RIGHT}
              y2={PAD_TOP}
              stroke="var(--prism-hairline)"
              strokeDasharray="3 4"
            />
            <text
              x={PAD_LEFT - 6}
              y={PAD_TOP + 3}
              textAnchor="end"
              fill="var(--muted)"
              fontSize="10"
              fontFamily="var(--mono)"
            >
              {maxVal}
            </text>

            <line
              x1={PAD_LEFT}
              y1={midY}
              x2={W - PAD_RIGHT}
              y2={midY}
              stroke="var(--prism-hairline)"
              strokeDasharray="3 4"
              opacity="0.7"
            />
            <text
              x={PAD_LEFT - 6}
              y={midY + 3}
              textAnchor="end"
              fill="var(--muted)"
              fontSize="10"
              fontFamily="var(--mono)"
            >
              {midVal}
            </text>

            <line
              x1={PAD_LEFT}
              y1={baselineY}
              x2={W - PAD_RIGHT}
              y2={baselineY}
              stroke="var(--prism-hairline-hi)"
            />
            <text
              x={PAD_LEFT - 6}
              y={baselineY + 3}
              textAnchor="end"
              fill="var(--muted)"
              fontSize="10"
              fontFamily="var(--mono)"
            >
              0
            </text>

            {hovered && mode === 'curve' ? (
              <line
                x1={hovered.x.toFixed(1)}
                y1={PAD_TOP}
                x2={hovered.x.toFixed(1)}
                y2={baselineY}
                stroke="var(--prism-hairline-hi)"
                strokeDasharray="2 3"
              />
            ) : null}

            {mode === 'bars' ? (
              points.map((pt, i) => {
                const slotX = PAD_LEFT + i * barSlot + (barSlot - barWidth) / 2;
                const bh = Math.max(
                  pt.ingested > 0 ? 5 : 2,
                  (pt.ingested / maxVal) * usableH,
                );
                const by = baselineY - bh;
                const isActive =
                  cursor === i || (cursor === null && i === points.length - 1);
                return (
                  <g
                    key={pt.date}
                    className="wv-pt"
                    tabIndex={0}
                    role="button"
                    aria-label={`${pt.date}，入库 ${pt.ingested}，待确认 ${pt.review}`}
                    onMouseEnter={() => setCursor(i)}
                    onFocus={() => setCursor(i)}
                    onBlur={() => setCursor(null)}
                    onClick={() => setCursor(i)}
                    onKeyDown={(e) => {
                      if (e.key === 'Escape') setCursor(null);
                    }}
                  >
                    <rect
                      x={(PAD_LEFT + i * barSlot).toFixed(1)}
                      y={PAD_TOP}
                      width={barSlot.toFixed(1)}
                      height={usableH}
                      fill="transparent"
                    />
                    <rect
                      x={slotX.toFixed(1)}
                      y={by.toFixed(1)}
                      width={barWidth.toFixed(1)}
                      height={bh.toFixed(1)}
                      rx="4"
                      fill={`url(#${barGradId})`}
                      opacity={isActive ? 1 : 0.72}
                    />
                  </g>
                );
              })
            ) : (
              <>
                {areaPath ? <path d={areaPath} fill={`url(#${fillGradId})`} /> : null}
                {reviewPath ? (
                  <path
                    d={reviewPath}
                    fill="none"
                    stroke="var(--warn)"
                    strokeWidth="1.6"
                    strokeDasharray="4 3"
                    strokeLinecap="round"
                    opacity="0.78"
                  />
                ) : null}
                {curvePath ? (
                  <path
                    d={curvePath}
                    fill="none"
                    stroke={`url(#${strokeGradId})`}
                    strokeWidth="2.5"
                    strokeLinecap="round"
                  />
                ) : null}
                {points.map((pt, i) => {
                  const isActive = cursor === i;
                  return (
                    <g
                      key={pt.date}
                      className="wv-pt"
                      tabIndex={0}
                      role="button"
                      aria-label={`${pt.date}，入库 ${pt.ingested}，待确认 ${pt.review}`}
                      onMouseEnter={() => setCursor(i)}
                      onFocus={() => setCursor(i)}
                      onBlur={() => setCursor(null)}
                      onClick={() => setCursor(i)}
                      onKeyDown={(e) => {
                        if (e.key === 'Escape') setCursor(null);
                      }}
                    >
                      <rect
                        x={(pt.x - Math.max(10, barSlot / 2)).toFixed(1)}
                        y={PAD_TOP}
                        width={Math.max(20, barSlot).toFixed(1)}
                        height={usableH}
                        fill="transparent"
                      />
                      <circle
                        cx={pt.x.toFixed(1)}
                        cy={pt.y.toFixed(1)}
                        r={isActive ? '4.8' : '3'}
                        fill={isActive ? 'var(--dyn-c)' : 'var(--prism-lens-strong)'}
                        stroke="var(--dyn-c)"
                        strokeWidth="2"
                      />
                    </g>
                  );
                })}
              </>
            )}

            {/* 日期横轴标签 */}
            {xLabelIndices.map((idx) => {
              const pt = points[idx];
              if (!pt) return null;
              const barCenterX = PAD_LEFT + idx * barSlot + barSlot / 2;
              const tx = mode === 'bars' ? barCenterX : pt.x;
              const anchor =
                idx === 0
                  ? 'start'
                  : idx === points.length - 1
                    ? 'end'
                    : 'middle';
              return (
                <text
                  key={pt.date}
                  x={tx.toFixed(1)}
                  y={H - 5}
                  textAnchor={anchor}
                  fill="var(--muted)"
                  fontSize="10"
                  fontFamily="var(--mono)"
                >
                  {pt.shortDate}
                </text>
              );
            })}
          </svg>
        ) : null}

        {totalIngested === 0 && totalReview === 0 && cursor === null ? (
          <div className="wave-empty">近 {range} 天暂无入库记录</div>
        ) : null}

        {hovered ? (
          <div
            className="wave-tip is-show"
            style={{
              left: `${Math.min(82, Math.max(18, (hovered.x / W) * 100))}%`,
              top: `${Math.max(18, (hovered.y / H) * 100)}%`,
            }}
          >
            <strong className="mono">{hovered.shortDate}</strong>
            <span> · +{hovered.ingested} 部</span>
            {hovered.review > 0 ? <span> · 待确认 {hovered.review}</span> : null}
            {Object.entries(categoryCounts(hovered.day))
              .filter(([, count]) => count > 0)
              .slice(0, 3)
              .map(([id, count]) => (
                <span key={id} className="wave-tip-cat">
                  · {getMeta(id).name} {count}
                </span>
              ))}
          </div>
        ) : null}
      </div>

      <div className="wave-footer" data-testid="overview-trend-legend">
        <div className="wave-legend-badges">
          <span className="prism-badge b-accent tnum">
            近 {range} 天共入库 {numberFmt.format(totalIngested)} 部
          </span>
          <span className="prism-badge tnum">日均 {avgPerDay} 部</span>
          {totalReview > 0 ? (
            <span className="prism-badge b-warn tnum">
              转待确认 {numberFmt.format(totalReview)}
            </span>
          ) : null}
        </div>
        {compact ? headerControls : (
          <span className="wave-hint">悬停节点查看分类明细</span>
        )}
      </div>
    </>
  );

  if (compact) {
    return (
      <div className="wave-compact" data-testid="overview-trend-chart">
        {chartBody}
      </div>
    );
  }

  return (
    <div className="trend-panel" data-testid="overview-trend-chart">
      <div className="lens-head trend-head">
        <span className="lens-title">
          <TrendingUp size={15} />
          入库趋势
        </span>
        {headerControls}
      </div>
      {chartBody}
    </div>
  );
}
