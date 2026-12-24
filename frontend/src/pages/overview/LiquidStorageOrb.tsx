import { formatBytes } from '../../lib/format';

export interface LiquidStorageOrbProps {
  totalBytes: number;
  capacityBytes?: number;
  onClick: () => void;
  title?: string;
}

function splitFormattedBytes(bytes: number): { num: string; unit: string } {
  if (!Number.isFinite(bytes) || bytes <= 0) {
    return { num: '0', unit: 'B' };
  }
  const formatted = formatBytes(bytes);
  const parts = formatted.trim().split(/\s+/);
  return {
    num: parts[0] ?? '0',
    unit: parts[1] ?? 'B',
  };
}

/**
 * PRISM OS v2.5 液态水晶容量球：
 * - 双层动态旋转液面波纹 + 三颗上升微气泡
 * - 有总量上限时显示真实占用百分比；否则基于对数水位平滑映射并直接展示真实容量读数
 */
export function LiquidStorageOrb({
  totalBytes,
  capacityBytes,
  onClick,
  title = '查看容量分布台账',
}: LiquidStorageOrbProps) {
  const safeBytes = Number.isFinite(totalBytes) && totalBytes > 0 ? totalBytes : 0;
  const hasCapacity =
    typeof capacityBytes === 'number' &&
    Number.isFinite(capacityBytes) &&
    capacityBytes > 0;

  const pct = hasCapacity
    ? Math.min(98, Math.max(4, Math.round((safeBytes / capacityBytes) * 100)))
    : safeBytes <= 0
      ? 12
      : Math.min(82, Math.max(24, Math.round(Math.log10(safeBytes / (1024 ** 3) + 1) * 30)));

  // 波峰 top 偏移：fill 越高，top 越小（范围 78% -> 14%）
  const waveTopPct = Math.round(82 - pct * 0.68);
  const { num, unit } = splitFormattedBytes(safeBytes);
  const formattedTotal = safeBytes > 0 ? formatBytes(safeBytes) : '0 B';

  return (
    <button
      type="button"
      className="liquid-orb"
      onClick={onClick}
      title={title}
      aria-label={`媒体容量 ${formattedTotal}，点击查看容量分布明细`}
    >
      <span
        className="wave-layer"
        style={{ top: `${waveTopPct}%` }}
        aria-hidden="true"
      />
      <span
        className="wave-layer w2"
        style={{ top: `${Math.min(86, waveTopPct + 4)}%` }}
        aria-hidden="true"
      />
      <span className="orb-bubbles" aria-hidden="true">
        <i />
        <i />
        <i />
      </span>
      <span className="orb-readout tnum">
        {hasCapacity ? (
          <>
            <strong>{pct}%</strong>
            <small>{formattedTotal}</small>
          </>
        ) : (
          <>
            <strong>{num}</strong>
            <small>{unit}</small>
          </>
        )}
      </span>
    </button>
  );
}
