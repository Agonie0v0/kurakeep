import { useId, useState } from 'react';
import { BarChart3, TrendingUp } from 'lucide-react';
import { useCategories } from '../../lib/categories';
import type { DailyStat } from '../../types/api';

function categoryCounts(day: DailyStat) {
  if (day.by_category && Object.keys(day.by_category).length) return day.by_category;
  return { jav: day.jav, cn: day.cn };
}

const W = 320;
const H = 114;
const PX = 10;
const PY = 12;

type RangeDays = 7 | 14 | 30;
type WaveMode = 'curve' | 'bars';

interface PointDatum {
  date: string;
  shortDate: string;
  ingested: number;
  review: number;
  x: number;
  y: number;
  day: DailyStat;
}

function buildSmoothPath(points: ReadonlyArray<{ x: number; y: number }>): string {
  const first = points[0];
  if (!first) return '';
  if (points.length === 1) {
    return `M ${PX} ${first.y.toFixed(1)} L ${(W - PX).toFixed(1)} ${first.y.toFixed(1)}`;
  }
  let d = `M ${first.x.toFixed(1)} ${first.y.toFixed(1)}`;
  for (let i = 0; i < points.length - 1; i += 1) {
    const curr = points[i]!;
    const next = points[i + 1]!;
    const cx = ((curr.x + next.x) / 2).toFixed(1);
    d += ` C ${cx} ${curr.y.toFixed(1)}, ${cx} ${next.y.toFixed(1)}, ${next.x.toFixed(1)} ${next.y.toFixed(1)}`;
  }
  return d;
}

export interface IngestTrendProps {
  days: DailyStat[];
  /** 嵌入 Crystal Lens 卡片内部时省略外层卡片壳与标题 */
  compact?: boolean;
}

export function IngestTrend({ days, compact = false }: IngestTrendProps) {
  const [range, setRange] = useState<RangeDays>(14);
  const [mode, setMode] = useState<WaveMode>('curve');
  const [cursor, setCursor] = useState<number | null>(null);
  const uid = useId().replace(/:/g, '');
  const { getMeta } = useCategories();

  const series = days.slice(-range);
  const ingestedList = series.map((day) =>
    Object.values(categoryCounts(day)).reduce((a, b) => a + b, 0),
  );
  const reviewList = series.map((day) => day.review ?? 0);
  const totalIngested = ingestedList.reduce((a, b) => a + b, 0);
  const totalReview = reviewList.reduce((a, b) => a + b, 0);
  const maxVal = Math.max(1, ...ingestedList, ...reviewList) * 1.15;

  const usableW = W - PX * 2;
  const usableH = H - PY * 2;

  const points: PointDatum[] = series.map((day, i) => {
    const val = ingestedList[i] ?? 0;
    const rev = reviewList[i] ?? 0;
    const x =
      series.length <= 1
        ? W / 2
        : PX + (i * usableW) / (series.length - 1);
    const y = H - PY - (val / maxVal) * usableH;
    return {
      date: day.date,
      shortDate: day.date.slice(5),
      ingested: val,
      review: rev,
      x,
      y,
      day,
    };
  });

  const reviewPoints = series.map((_, i) => ({
    x:
      series.length <= 1
        ? W / 2
        : PX + (i * usableW) / (series.length - 1),
    y: H - PY - ((reviewList[i] ?? 0) / maxVal) * usableH,
  }));

  const curvePath = buildSmoothPath(points);
  const firstPt = points[0];
  const lastPt = points[points.length - 1];
  const areaPath =
    curvePath && firstPt && lastPt
      ? `${curvePath} L ${lastPt.x.toFixed(1)} ${(H - PY).toFixed(1)} L ${firstPt.x.toFixed(1)} ${(H - PY).toFixed(1)} Z`
      : '';
  const reviewPath = totalReview > 0 ? buildSmoothPath(reviewPoints) : '';

  const hovered = cursor !== null ? points[cursor] : undefined;
  const barSlot = usableW / Math.max(1, points.length);
  const barWidth = Math.max(6, Math.min(20, barSlot - 4));

  const strokeGradId = `wv-stroke-${uid}`;
  const fillGradId = `wv-fill-${uid}`;
  const barGradId = `wv-bar-${uid}`;

  const chartBody = (
    <>
      <div
        className="wave-chart"
        data-range={range}
        onMouseLeave={() => setCursor(null)}
      >
        {points.length > 0 ? (
          <svg
            viewBox={`0 0 ${W} ${H + 14}`}
            preserveAspectRatio="none"
            aria-label={`近 ${range} 天入库趋势图`}
          >
            <defs>
              <linearGradient id={strokeGradId} x1="0" y1="0" x2="1" y2="0">
                <stop offset="0%" stopColor="var(--dyn-a)" />
                <stop offset="50%" stopColor="var(--dyn-c)" />
                <stop offset="100%" stopColor="var(--dyn-b)" />
              </linearGradient>
              <linearGradient id={fillGradId} x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stopColor="var(--dyn-b)" stopOpacity="0.34" />
                <stop offset="100%" stopColor="var(--dyn-b)" stopOpacity="0.01" />
              </linearGradient>
              <linearGradient id={barGradId} x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stopColor="var(--dyn-c)" />
                <stop offset="100%" stopColor="var(--dyn-b)" />
              </linearGradient>
            </defs>

            {/* Subtle horizontal reference rails */}
            <line
              x1={PX}
              y1={PY}
              x2={W - PX}
              y2={PY}
              stroke="var(--prism-hairline)"
              strokeDasharray="3 4"
            />
            <line
              x1={PX}
              y1={H - PY}
              x2={W - PX}
              y2={H - PY}
              stroke="var(--prism-hairline)"
            />

            {mode === 'bars' ? (
              points.map((pt, i) => {
                const slotX = PX + i * barSlot + (barSlot - barWidth) / 2;
                const bh = Math.max(
                  pt.ingested > 0 ? 4 : 2,
                  (pt.ingested / maxVal) * usableH,
                );
                const by = H - PY - bh;
                const isActive = cursor === i || (cursor === null && i === points.length - 1);
                return (
                  <g
                    key={pt.date}
                    className="wv-pt"
                    tabIndex={0}
                    role="button"
                    aria-label={`${pt.date}，入库 ${pt.ingested}，转待确认 ${pt.review}`}
                    onMouseEnter={() => setCursor(i)}
                    onFocus={() => setCursor(i)}
                    onBlur={() => setCursor(null)}
                    onClick={() => setCursor(i)}
                    onKeyDown={(e) => {
                      if (e.key === 'Escape') setCursor(null);
                    }}
                  >
                    <rect
                      x={slotX.toFixed(1)}
                      y={PY}
                      width={barWidth.toFixed(1)}
                      height={usableH}
                      fill="transparent"
                    />
                    <rect
                      x={slotX.toFixed(1)}
                      y={by.toFixed(1)}
                      width={barWidth.toFixed(1)}
                      height={bh.toFixed(1)}
                      rx="4.5"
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
                    strokeDasharray="3 3"
                    strokeLinecap="round"
                    opacity="0.72"
                  />
                ) : null}
                {curvePath ? (
                  <path
                    d={curvePath}
                    fill="none"
                    stroke={`url(#${strokeGradId})`}
                    strokeWidth="2.8"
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
                      aria-label={`${pt.date}，入库 ${pt.ingested}，转待确认 ${pt.review}`}
                      onMouseEnter={() => setCursor(i)}
                      onFocus={() => setCursor(i)}
                      onBlur={() => setCursor(null)}
                      onClick={() => setCursor(i)}
                      onKeyDown={(e) => {
                        if (e.key === 'Escape') setCursor(null);
                      }}
                    >
                      <circle cx={pt.x.toFixed(1)} cy={pt.y.toFixed(1)} r="10" fill="transparent" />
                      <circle
                        cx={pt.x.toFixed(1)}
                        cy={pt.y.toFixed(1)}
                        r={isActive ? '4.8' : '3.2'}
                        fill={isActive ? 'var(--dyn-c)' : 'var(--prism-lens-strong)'}
                        stroke="var(--dyn-c)"
                        strokeWidth="2"
                      />
                    </g>
                  );
                })}
              </>
            )}

            {firstPt ? (
              <text
                x={PX}
                y={H + 10}
                fill="var(--muted)"
                fontSize="9.5"
                fontFamily="var(--mono)"
              >
                {firstPt.shortDate}
              </text>
            ) : null}
            {lastPt && lastPt !== firstPt ? (
              <text
                x={W - PX}
                y={H + 10}
                textAnchor="end"
                fill="var(--muted)"
                fontSize="9.5"
                fontFamily="var(--mono)"
              >
                {lastPt.shortDate}
              </text>
            ) : null}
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
              top: `${Math.max(16, (hovered.y / H) * 100)}%`,
            }}
          >
            <strong className="mono">{hovered.shortDate}</strong>
            <span> · +{hovered.ingested} 部</span>
            {hovered.review > 0 ? <span> · 待审 {hovered.review}</span> : null}
            {Object.entries(categoryCounts(hovered.day))
              .filter(([, count]) => count > 0)
              .slice(0, 2)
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
            近 {range} 天 +{totalIngested.toLocaleString('zh-CN')} 部
          </span>
          {totalReview > 0 ? (
            <span className="prism-badge b-warn tnum">
              待审 {totalReview.toLocaleString('zh-CN')}
            </span>
          ) : null}
        </div>
        <div className="wave-controls">
          <button
            type="button"
            className="prism-glass-orb wave-mode-btn"
            onClick={() => setMode((m) => (m === 'curve' ? 'bars' : 'curve'))}
            title={mode === 'curve' ? '切换为晶体柱状图' : '切换为流光曲线图'}
            aria-label={mode === 'curve' ? '切换为柱状图' : '切换为曲线图'}
          >
            {mode === 'curve' ? <BarChart3 size={13} /> : <TrendingUp size={13} />}
          </button>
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
                {d}D
              </button>
            ))}
          </div>
        </div>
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
    <section className="crystal-lens" data-testid="overview-trend-chart">
      <div className="lens-head">
        <span className="lens-title">
          <TrendingUp size={15} />
          入库光波趋势
        </span>
      </div>
      {chartBody}
    </section>
  );
}
