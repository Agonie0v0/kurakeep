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
}

export function CoverThumb({
  src: directSrc,
  provider,
  movieId,
  kind = 'thumb',
  alt = '封面缩略图',
  className = '',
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
      >
        <Film size={20} style={{ opacity: 0.65 }} aria-hidden="true" />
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
