import { useState } from 'react';
import { useCategories } from '../../lib/categories';
import type { DailyStat } from '../../types/api';

function categoryCounts(day: DailyStat) {
  if (day.by_category && Object.keys(day.by_category).length) return day.by_category;
  return { jav: day.jav, cn: day.cn };
}

const width = 700;
const height = 150;

// Horizontal tangents keep each segment inside the two observed values.
function curve(values: number[], max: number) {
  const step = width / Math.max(1, values.length - 1);
  let previousY = 0;
  return values.map((value, index) => {
    const x = step * index;
    const y = height * (1 - value / max);
    const midpoint = x - step / 2;
    const segment = index ? `C${midpoint} ${previousY} ${midpoint} ${y} ${x} ${y}` : `M0 ${y}`;
    previousY = y;
    return segment;
  }).join(' ');
}

function yScale(max: number) {
  const step = Math.max(1, max / 4);
  const unit = 10 ** Math.floor(Math.log10(step));
  return 4 * unit * ([1, 2, 2.5, 5, 10].find(n => n * unit >= step && Number.isInteger(n * unit)) ?? 10);
}

export function IngestTrend({ days }: { days: DailyStat[] }) {
  const [range, setRange] = useState(14);
  const [cursor, setCursor] = useState<number | null>(null);
  const { getMeta } = useCategories();
  const series = days.slice(-range);
  const ingested = series.map(day => Object.values(categoryCounts(day)).reduce((a, b) => a + b, 0));
  const review = series.map(day => day.review);
  const total = ingested.reduce((a, b) => a + b, 0);
  const pending = review.reduce((a, b) => a + b, 0);
  const max = yScale(Math.max(0, ...ingested, ...review));
  const line = curve(ingested, max);
  const selected = cursor === null ? null : series[cursor];
  const position = (index: number) => `${100 * index / Math.max(1, series.length - 1)}%`;
  return (
    <section className="desk-panel desk-trend" data-testid="overview-trend-chart">
      <header>
        <h2>入库趋势</h2>
        <div className="trend-period" role="group" aria-label="统计周期">
          {[7, 14].map(value => (
            <button key={value} aria-pressed={value === range} onClick={() => {
              setRange(value);
              setCursor(null);
            }}>近 {value} 天</button>
          ))}
        </div>
      </header>
      <div className="trend-key" data-testid="overview-trend-legend">
        <span>已入库 <b>{total.toLocaleString()}</b></span>
        <span>转待确认 <b>{pending.toLocaleString()}</b></span>
      </div>
      <div className="trend-plot" data-range={range} onMouseLeave={() => setCursor(null)}>
        {[4, 3, 2, 1, 0].map(tick => (
          <div className="trend-gridline" key={tick} style={{ bottom: `${tick * 25}%` }}>
            <span>{(max * tick / 4).toLocaleString()}</span>
          </div>
        ))}
        <svg viewBox={`0 0 ${width} ${height}`} preserveAspectRatio="none" aria-hidden="true">
          <defs>
            <linearGradient id="trend-fill" x1="0" y1="0" x2="0" y2="1">
              <stop stopColor="var(--accent)" stopOpacity="0.23" />
              <stop offset="1" stopColor="var(--accent)" stopOpacity="0.015" />
            </linearGradient>
          </defs>
          {!!line && <>
            <path d={`${line} L${width} ${height} L0 ${height} Z`} fill="url(#trend-fill)" />
            <path d={line} className="trend-line" />
            {!!pending && <path d={curve(review, max)} className="trend-line trend-secondary" />}
          </>}
        </svg>
        {!total && !pending && cursor === null && <span className="trend-empty">这段时间暂无整理记录</span>}
        {series.map((day, i) => {
          const label = `${day.date}，已入库 ${ingested[i]}，转待确认 ${review[i]}`;
          return (
            <button key={day.date} className="trend-hit" aria-label={label}
              style={{ left: position(i), width: `${100 / Math.max(1, series.length - 1)}%` }}
              onMouseEnter={() => setCursor(i)} onClick={() => setCursor(i)}
              onFocus={() => setCursor(i)} onBlur={() => setCursor(null)}
              onKeyDown={e => { if (e.key === 'Escape') setCursor(null); }}>
              <i style={{ bottom: `${100 * (ingested[i] ?? 0) / max}%` }} />
              {(range === 7 || (i % 2 === 0 && i < series.length - 2) || i === series.length - 1) && (
                <span>{day.date.slice(5).replace('-', '/')}</span>
              )}
            </button>
          );
        })}
        {selected && cursor !== null && (
          <div className="trend-tip" style={{ left: cursor < series.length / 2 ? '70%' : '30%' }}>
            <b>{selected.date}</b>
            <span>入库 {ingested[cursor]} · 转待确认 {review[cursor]}</span>
            {Object.entries(categoryCounts(selected)).filter(([, count]) => count > 0).map(([id, count]) => (
              <span key={id}>{getMeta(id).name} {count}</span>
            ))}
          </div>
        )}
      </div>
    </section>
  );
}
