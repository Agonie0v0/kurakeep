import { useEffect, useState } from 'react';
import { Film } from 'lucide-react';
import { buildMetaTubeImageUrl } from '../lib/api';

export interface CoverThumbProps {
  src?: string | null;
  provider?: string;
  movieId?: string;
  kind?: 'primary' | 'thumb' | 'backdrop';
  alt?: string;
  className?: string;
  fallbackLabel?: string;
}

export function CoverThumb({
  src: directSrc,
  provider,
  movieId,
  kind = 'thumb',
  alt = '封面缩略图',
  className = '',
  fallbackLabel,
}: CoverThumbProps) {
  const src = directSrc ?? buildMetaTubeImageUrl(provider, movieId, kind);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    setFailed(false);
  }, [src]);

  if (!src || failed) {
    return (
      <div
        className={`kk-cover-thumb-fallback${className ? ` ${className}` : ''}`}
        role="img"
        aria-label={alt}
      >
        <Film size={18} className="kk-cover-fallback-icon" aria-hidden="true" />
        {fallbackLabel ? (
          <span className="kk-cover-fallback-tag kk-mono">{fallbackLabel}</span>
        ) : null}
      </div>
    );
  }

  return (
    <span className="kk-cover-thumb-wrap" style={{ display: 'inline-block', flexShrink: 0 }}>
      <img
        src={src}
        alt={alt}
        loading="lazy"
        referrerPolicy="no-referrer"
        onLoad={(e) => e.currentTarget.classList.add('loaded')}
        onError={() => setFailed(true)}
        className={`kk-cover-thumb${className ? ` ${className}` : ''}`}
      />
    </span>
  );
}
