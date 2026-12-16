import { useEffect, useState, type ReactNode } from 'react';
import { artIndexFor } from '../../components/ui';
import { resolveScrapeImageUrl } from '../../lib/api';
import { useCategories } from '../../lib/categories';
import { usePrivacyMode } from '../../lib/theme';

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
  const [privacyMode] = usePrivacyMode();
  const resolvedUrl =
    src && (src.startsWith('/') || src.startsWith('data:') || src.startsWith('blob:'))
      ? src
      : resolveScrapeImageUrl({
          provider,
          movieId,
          imageUrl: src,
          kind,
        });
  const url = privacyMode ? '' : resolvedUrl;
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    setFailed(false);
  }, [url]);
  const showImg = !privacyMode && Boolean(url) && !failed;
  const art = `art art-${artIndexFor(seed ?? code ?? '')}`;

  const img = showImg ? (
    <img
      src={url ?? undefined}
      alt={alt}
      decoding="async"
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
