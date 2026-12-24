import type { ReactNode } from 'react';
import { Eye, Lock } from 'lucide-react';
import { usePrismState } from '../lib/prism-bus';

export interface OpticVeilProps {
  children: ReactNode;
  className?: string;
  /** 极小缩略图隐藏文字胶囊，只保留透色磨砂 */
  mini?: boolean;
  /** 单卡临时显示封面开关（如首页主卡点按「查看封面」） */
  peek?: boolean;
  /** 是否允许自身作为悬停查看容器（3D 弧形侧卡传 false） */
  allowHoverReveal?: boolean;
}

/**
 * 三级隐私遮罩包装器：
 * - hover（默认）：封面柔化模糊，悬停单卡或 peek 时清晰查看
 * - strict：始终遮罩，悬停不会显示原图
 * - open：关闭遮罩，直接显示原图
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
                已遮罩
              </>
            ) : (
              <>
                <Eye size={12} />
                悬停查看
              </>
            )}
          </span>
        ) : null}
      </div>
    </div>
  );
}
