import { useEffect, useState, type ReactNode } from 'react';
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
  className?: string;
}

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
  className,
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
      className="art-img"
      onError={() => setFailed(true)}
    />
  ) : null;

  if (variant === 'banner') {
    return (
      <div
        className={[art, 'art-banner', className].filter(Boolean).join(' ')}
        role="img"
        aria-label={alt}
      >
        {img}
        {top ? <div className="art-top">{top}</div> : null}
        {code ? (
          <div className="art-code">
            {code}
          </div>
        ) : null}
      </div>
    );
  }

  return (
    <div
      className={[showImg ? 'thumb is-photo' : `thumb ${art}`, className].filter(Boolean).join(' ')}
      role="img"
      aria-label={alt}
    >
      {img}
      {!showImg && code ? <span className="art-code">{code}</span> : null}
    </div>
  );
}
