import type { ReactNode } from 'react';
import { Eye, Lock } from 'lucide-react';
import { usePrismState } from '../lib/prism-bus';

export interface OpticVeilProps {
  children: ReactNode;
  className?: string;
  /** 极小缩略图隐藏文字胶囊，只保留透色磨砂 */
  mini?: boolean;
  /** 单卡手动揭幕覆盖（如首页主卡点按「单卡揭幕」） */
  peek?: boolean;
  /** 是否允许自身作为悬停揭幕容器（3D 弧形侧卡传 false） */
  allowHoverReveal?: boolean;
}

/**
 * 透色不透图的 PRISM 光学雾幕包装器：
 * - hover（默认）：饱满色彩折射雾化，悬停单卡或 peek 时清晰揭幕
 * - strict：完全隐身锁死，悬停不透出
 * - open：影院全清无罩
 */
export function OpticVeil({
  children,
  className = '',
  mini = false,
  peek = false,
  allowHoverReveal = true,
}: OpticVeilProps) {
  const { privacyLevel } = usePrismState();

  return (
    <div
      className={[
        'prism-media-box',
        mini ? 'is-mini' : '',
        peek ? 'is-peek' : '',
        allowHoverReveal ? 'can-hover-reveal' : '',
        className,
      ]
        .filter(Boolean)
        .join(' ')}
    >
      {children}
      <div className="prism-veil" aria-hidden="true">
        {!mini ? (
          <span className="prism-veil-pill">
            {privacyLevel === 'strict' ? (
              <>
                <Lock size={12} />
                隐身锁定
              </>
            ) : (
              <>
                <Eye size={12} />
                悬停揭幕
              </>
            )}
          </span>
        ) : null}
      </div>
    </div>
  );
}
