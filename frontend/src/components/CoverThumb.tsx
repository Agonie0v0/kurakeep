import { useEffect, useState } from 'react';
import { Film } from 'lucide-react';
import { buildScraperImageUrl } from '../lib/api';
import { usePrivacyMode } from '../lib/theme';

export interface CoverThumbProps {
  src?: string | null;
  provider?: string;
  movieId?: string;
  kind?: 'primary' | 'thumb' | 'backdrop' | 'poster' | 'cover' | 'fanart';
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
  const [privacyMode] = usePrivacyMode();
  const rawSrc = directSrc ?? buildScraperImageUrl({ provider, id: movieId, kind });
  const src = privacyMode ? null : rawSrc;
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
    <span className="kk-cover-thumb-wrap u-inline-flex u-shrink-0">
      <img
        src={src}
        alt={alt}
        loading="lazy"
        referrerPolicy="no-referrer"
        onLoad={(e) => e.currentTarget.classList.add('loaded')}
        onError={() => setFailed(true)}
        className={`kk-cover-thumb art-img${className ? ` ${className}` : ''}`}
      />
    </span>
  );
}
