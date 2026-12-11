export interface BrandMarkProps {
  size?: number;
  className?: string;
}

/**
 * KuraKeep 专属「K-Vault」几何品牌徽标：
 * 圆角竖柱结合对称斜切构成字母 K，右侧夹角内嵌向内归档的影视三角。
 */
export function BrandMark({ size = 20, className }: BrandMarkProps) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 32 32"
      fill="none"
      className={className}
      aria-hidden="true"
    >
      <rect x="4.8" y="5" width="4.6" height="22" rx="2.3" fill="currentColor" />
      <path
        d="M19.6 5H25.4L16.6 16L25.4 27H19.6L11 16.7V15.3L19.6 5Z"
        fill="currentColor"
      />
      <path
        d="M20.6 15.49L26.4 11.81Q27.2 11.3 27.2 12.3V19.7Q27.2 20.7 26.4 20.19L20.6 16.51Q19.8 16 20.6 15.49Z"
        fill="currentColor"
      />
    </svg>
  );
}
