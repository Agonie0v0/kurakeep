import { useEffect, useState } from 'react';
import { Film } from 'lucide-react';
import { buildMetaTubeImageUrl } from '../lib/api';

interface CoverThumbProps {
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
  className = 'h-16 w-24',
}: CoverThumbProps) {
  const src = directSrc ?? buildMetaTubeImageUrl(provider, movieId, kind);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    setFailed(false);
  }, [src]);

  if (!src || failed) {
    return (
      <div
        className={`flex shrink-0 items-center justify-center rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-subtle)] text-[var(--text-muted)] ${className}`}
      >
        <Film className="h-5 w-5 opacity-70" />
      </div>
    );
  }

  return (
    <img
      src={src}
      alt={alt}
      loading="lazy"
      onError={() => setFailed(true)}
      className={`shrink-0 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-subtle)] object-cover ${className}`}
    />
  );
}
