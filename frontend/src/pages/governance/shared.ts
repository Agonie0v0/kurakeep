import { DEFAULT_CATEGORIES, getCategoryMeta, type CategoryMeta } from '../../lib/categories';
import type { CategoryConfig } from '../../types/api';

export function getErrorMessage(err: unknown): string | undefined {
  return err instanceof Error ? err.message : undefined;
}

export function getMediaBadgeMeta(
  mediaType: string,
  suffix = '',
  categories: readonly CategoryConfig[] = DEFAULT_CATEGORIES,
): { className: string; label: string; colorMeta: CategoryMeta['colorMeta'] } {
  const meta = getCategoryMeta(categories, mediaType);
  return {
    className: '',
    label: `${meta.name}${suffix}`,
    colorMeta: meta.colorMeta,
  };
}
