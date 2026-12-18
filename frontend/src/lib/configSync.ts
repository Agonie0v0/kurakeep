type ConfigUpdatedListener = (source?: string) => void;

const listeners = new Set<ConfigUpdatedListener>();

export function notifyConfigUpdated(source?: string): void {
  for (const listener of Array.from(listeners)) {
    try {
      listener(source);
    } catch {
      // Ignore listener errors so remaining subscribers still receive updates.
    }
  }
}

export function onConfigUpdated(cb: ConfigUpdatedListener): () => void {
  listeners.add(cb);
  return () => {
    listeners.delete(cb);
  };
}
