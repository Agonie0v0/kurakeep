/**
 * 与后端 `internal/metadata/locked_fields.go` 完全对齐的 20 组字段锁别名表。
 * 每组第 0 项为规范键（canonical key）。
 */
export const FIELD_LOCK_ALIAS_GROUPS: readonly (readonly string[])[] = [
  ['title', 'translated_title'],
  ['original_title', 'originaltitle', 'original-title'],
  ['sorttitle', 'sort_title'],
  ['summary', 'plot', 'translated_summary', 'original_summary'],
  ['release_date', 'premiered', 'releasedate', 'release-date'],
  ['series', 'set'],
  ['maker', 'studio'],
  ['number', 'num'],
  ['original_number', 'originalnumber'],
  ['actors', 'actor'],
  ['genres', 'genre'],
  ['tags', 'tag'],
  ['score', 'rating'],
  ['homepage', 'website'],
  ['cover', 'cover_url', 'big_cover_url'],
  ['poster', 'poster_url', 'hd_poster_url'],
  ['thumb', 'thumb_url', 'big_thumb_url'],
  ['extra_fanart', 'extrafanart', 'extra-fanart'],
  ['trailer', 'trailer_url'],
  ['dateadded', 'date_added'],
];

const FIELD_LOCK_EQUIVALENTS: Record<string, readonly string[]> = (() => {
  const map: Record<string, readonly string[]> = {};
  for (const group of FIELD_LOCK_ALIAS_GROUPS) {
    for (const key of group) {
      map[key] = group;
    }
  }
  return map;
})();

export function fieldLockAliases(key: string): readonly string[] {
  const low = key.trim().toLowerCase();
  if (!low) return [];
  return FIELD_LOCK_EQUIVALENTS[low] ?? [low];
}

export function canonicalLockField(key: string): string {
  const low = key.trim().toLowerCase();
  if (!low) return '';
  const aliases = FIELD_LOCK_EQUIVALENTS[low];
  return aliases?.[0] ?? low;
}

export function isFieldLocked(lockedFields: readonly string[], key: string): boolean {
  const aliases = fieldLockAliases(key);
  if (aliases.length === 0) return false;
  return lockedFields.some((f) => aliases.includes(f.trim().toLowerCase()));
}

export function toggleFieldLock(
  lockedFields: readonly string[],
  key: string,
): string[] {
  const low = key.trim().toLowerCase();
  if (!low) return [...lockedFields];
  const aliases = fieldLockAliases(low);
  const currentlyLocked = lockedFields.some((f) =>
    aliases.includes(f.trim().toLowerCase()),
  );
  if (currentlyLocked) {
    return lockedFields.filter((f) => !aliases.includes(f.trim().toLowerCase()));
  }
  return [...lockedFields, canonicalLockField(low)];
}

export function countLogicalLockedFields(lockedFields: readonly string[]): number {
  const seen = new Set<string>();
  for (const f of lockedFields) {
    const canon = canonicalLockField(f);
    if (!canon) continue;
    seen.add(canon);
  }
  return seen.size;
}

export function normalizeLockedFields(
  lockedFields: readonly string[] | undefined,
): string[] {
  if (!lockedFields || lockedFields.length === 0) return [];
  const seen = new Set<string>();
  for (const f of lockedFields) {
    const canon = canonicalLockField(f);
    if (!canon) continue;
    seen.add(canon);
  }
  return Array.from(seen).sort();
}
