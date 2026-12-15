// The API patches individual fields, but replaces ordered lists as a whole.
export function changedFields<T extends object>(before: T | undefined, after: T): Partial<T> {
  const changes: Partial<T> = {};
  for (const key of Object.keys(after) as (keyof T)[]) {
    const value = after[key];
    if (value !== undefined && JSON.stringify(value) !== JSON.stringify(before?.[key])) {
      changes[key] = value;
    }
  }
  return changes;
}
