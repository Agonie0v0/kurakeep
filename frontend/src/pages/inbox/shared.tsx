import { useEffect, useState, type CSSProperties, type ReactNode } from 'react';
import { artIndexFor, Badge } from '../../components/ui';
import { buildMetaTubeImageUrl } from '../../lib/api';

/** 日区 / 国产 类型徽标（对应原型 .b-jav / .b-cn） */
export function TypeBadge({ type }: { type: string }) {
  const isJav = type === 'jav';
  return (
    <Badge variant="neutral" className={isJav ? 'b-jav' : 'b-cn'}>
      {isJav ? '日区' : '国产'}
    </Badge>
  );
}

export interface CoverArtProps {
  /** 直接指定图片地址；缺省时由 provider + movieId 推导 MetaTube 图片 */
  src?: string | null;
  provider?: string;
  movieId?: string;
  kind?: 'primary' | 'thumb' | 'backdrop';
  /** 无图时渐变占位上显示的番号 / 标签 */
  code?: string;
  /** 决定渐变配色，缺省取 code */
  seed?: string;
  variant?: 'thumb' | 'banner';
  /** banner 左上 / 右上的 chip（.chip-on-art） */
  top?: ReactNode;
  alt?: string;
  style?: CSSProperties;
}

const IMG_STYLE: CSSProperties = {
  position: 'absolute',
  inset: 0,
  width: '100%',
  height: '100%',
  objectFit: 'cover',
  zIndex: 0,
};

/**
 * 封面：有真实图片时展示图片，加载失败 / 无图时回退到原型的渐变占位（.art-n）。
 * thumb = 列表行缩略图（.thumb）；banner = 核验面板封面横幅（最高 11rem）。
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
  style,
}: CoverArtProps) {
  const url = src ?? buildMetaTubeImageUrl(provider, movieId, kind);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    setFailed(false);
  }, [url]);
  const showImg = Boolean(url) && !failed;
  const art = `art art-${artIndexFor(seed ?? code ?? '')}`;

  const img = showImg ? (
    <img
      src={url ?? undefined}
      alt={alt}
      loading="lazy"
      referrerPolicy="no-referrer"
      style={IMG_STYLE}
      onError={() => setFailed(true)}
    />
  ) : null;

  if (variant === 'banner') {
    return (
      <div
        className={art}
        role="img"
        aria-label={alt}
        style={{
          aspectRatio: '21 / 9',
          maxHeight: '11rem',
          width: '100%',
          borderRadius: '0.625rem',
          padding: '0.875rem',
          ...style,
        }}
      >
        {img}
        {top ? <div className="art-top">{top}</div> : null}
        {code ? (
          <div className="art-code" style={{ fontSize: '1.375rem' }}>
            {code}
          </div>
        ) : null}
      </div>
    );
  }

  return (
    <div
      className={showImg ? 'thumb' : `thumb ${art}`}
      role="img"
      aria-label={alt}
      style={{
        position: 'relative',
        overflow: 'hidden',
        ...(showImg ? { background: 'var(--surface-3)' } : null),
        ...style,
      }}
    >
      {img}
      {!showImg && code ? <span className="art-code">{code}</span> : null}
    </div>
  );
}
