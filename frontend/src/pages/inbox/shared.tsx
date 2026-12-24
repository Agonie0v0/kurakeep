import { useEffect, useState, type ReactNode } from 'react';
import { OpticVeil } from '../../components/OpticVeil';
import { artIndexFor } from '../../components/ui';
import { resolveScrapeImageUrl } from '../../lib/api';
import { useCategories } from '../../lib/categories';

/** 分段路径展示：上级目录柔和弱化，末级文件名/目录名高亮突出 */
export function SegmentedPath({
  path,
  className = '',
}: {
  path: string;
  className?: string;
}) {
  const trimmed = path.replace(/[\\/]+$/, '');
  const slashIdx = Math.max(trimmed.lastIndexOf('/'), trimmed.lastIndexOf('\\'));
  if (slashIdx < 0) {
    return (
      <span className={['prism-path-seg', className].filter(Boolean).join(' ')} title={path}>
        <span className="prism-path-leaf">{path}</span>
      </span>
    );
  }
  const parent = trimmed.slice(0, slashIdx + 1);
  const leaf = trimmed.slice(slashIdx + 1);
  return (
    <span className={['prism-path-seg', className].filter(Boolean).join(' ')} title={path}>
      <span className="prism-path-parent">{parent}</span>
      <span className="prism-path-leaf">{leaf}</span>
    </span>
  );
}

/** 动态媒体分类徽标（使用分类色板 Token） */
export function TypeBadge({ type, labelOverride }: { type: string; labelOverride?: string }) {
  const { getMeta } = useCategories();
  const meta = getMeta(type);
  const label = labelOverride ?? meta.name;
  return (
    <span
      className="badge"
      style={{
        background: meta.colorMeta.bg,
        borderColor: meta.colorMeta.border,
        color: meta.colorMeta.text,
      }}
    >
      <span
        style={{
          display: 'inline-block',
          width: 6,
          height: 6,
          borderRadius: '999px',
          background: meta.colorMeta.dot,
          flexShrink: 0,
        }}
        aria-hidden="true"
      />
      {label}
    </span>
  );
}

export interface CoverArtProps {
  /** 直接指定图片地址；缺省时由 provider + movieId 通过统一刮削图片代理推导 */
  src?: string | null;
  provider?: string;
  movieId?: string;
  kind?: 'poster' | 'primary' | 'thumb' | 'cover' | 'backdrop' | 'fanart';
  /** 无图时渐变占位上显示的番号 / 标签 */
  code?: string;
  /** 决定渐变配色，缺省取 code */
  seed?: string;
  variant?: 'thumb' | 'banner';
  /** banner 左上 / 右上的 chip（.chip-on-art） */
  top?: ReactNode;
  alt?: string;
  className?: string;
  /** 缩略图隐藏隐私遮罩胶囊文案，仅保留模糊效果 */
  miniVeil?: boolean;
}

/**
 * 封面：有真实图片时通过 <OpticVeil> 隐私遮罩包装展示（hover 悬停查看 / strict 锁定 / open 显示原图），
 * 加载失败或无图时回退到渐变占位（.art-n）。
 */
export function CoverArt({
  src,
  provider,
  movieId,
  kind = 'thumb',
  code,
  seed,
  variant = 'thumb',
  top,
  alt = '封面',
  className,
  miniVeil,
}: CoverArtProps) {
  const resolvedUrl =
    src && (src.startsWith('/') || src.startsWith('data:') || src.startsWith('blob:'))
      ? src
      : resolveScrapeImageUrl({
          provider,
          movieId,
          imageUrl: src,
          kind,
        });
  const url = resolvedUrl || '';
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    setFailed(false);
  }, [url]);
  const showImg = Boolean(url) && !failed;
  const art = `art art-${artIndexFor(seed ?? code ?? '')}`;
  const isMini = miniVeil ?? variant === 'thumb';

  const img = showImg ? (
    <img
      src={url}
      alt={alt}
      decoding="async"
      referrerPolicy="no-referrer"
      className="art-img"
      onError={() => setFailed(true)}
    />
  ) : null;

  if (variant === 'banner') {
    const inner = (
      <div
        className={[art, 'art-banner', className].filter(Boolean).join(' ')}
        role="img"
        aria-label={alt}
      >
        {img}
        {top ? <div className="art-top">{top}</div> : null}
        {code ? <div className="art-code">{code}</div> : null}
      </div>
    );
    return showImg ? <OpticVeil mini={isMini}>{inner}</OpticVeil> : inner;
  }

  const thumbInner = (
    <div
      className={[showImg ? 'thumb is-photo' : `thumb ${art}`, className].filter(Boolean).join(' ')}
      role="img"
      aria-label={alt}
    >
      {img}
      {!showImg && code ? <span className="art-code">{code}</span> : null}
    </div>
  );

  return showImg ? <OpticVeil mini={isMini}>{thumbInner}</OpticVeil> : thumbInner;
}
