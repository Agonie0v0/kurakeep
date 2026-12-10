export function getErrorMessage(err: unknown): string | undefined {
  return err instanceof Error ? err.message : undefined;
}

export function getMediaBadgeMeta(
  mediaType: string,
  suffix = '',
): { className: string; label: string } {
  const isJav = mediaType === 'jav';
  return {
    className: isJav ? 'b-jav' : 'b-cn',
    label: `${isJav ? '日区' : '国产'}${suffix}`,
  };
}
