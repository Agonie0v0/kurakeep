import { useEffect, useRef, useState } from 'react';
import type { AppearanceProfile } from '../lib/theme-presets';
import type { LogEntry, StrmSyncProgress, SystemStatus, UpdateState } from '../types/api';

interface UseEventStreamOptions {
  enabled: boolean;
  syncStatus: (signal: AbortSignal) => Promise<boolean>;
  onStatus?: (status: SystemStatus) => void;
  onLog?: (logs: LogEntry[]) => void;
  onUpdate?: (state: UpdateState) => void;
  onAppearance?: (profile?: AppearanceProfile) => void;
  onStrmSync?: (progress: StrmSyncProgress) => void;
}

export function useEventStream({ enabled, onStatus, onLog, onUpdate, onAppearance, onStrmSync, syncStatus }: UseEventStreamOptions) {
  const [connected, setConnected] = useState(false);

  const onStatusRef = useRef(onStatus);
  const onLogRef = useRef(onLog);
  const onUpdateRef = useRef(onUpdate);
  const onAppearanceRef = useRef(onAppearance);
  const onStrmSyncRef = useRef(onStrmSync);
  onAppearanceRef.current = onAppearance;
  onStatusRef.current = onStatus;
  onLogRef.current = onLog;
  onUpdateRef.current = onUpdate;
  onStrmSyncRef.current = onStrmSync;

  useEffect(() => {
    if (!enabled) {
      setConnected(false);
      return;
    }

    let cancelled = false;
    let es: EventSource | null = null;
    let reconnectTimer: number | null = null;
    let retryMs = 1500;
    let logTimer: number | undefined;
    let logs: LogEntry[] = [];
    let lastStatus = 0;
    const controller = new AbortController();
    let polling = false;

    const connect = () => {
      if (cancelled) return;
      try {
        es = new EventSource('/api/events', { withCredentials: true });
      } catch {
        setConnected(false);
        scheduleReconnect();
        return;
      }

      es.onopen = () => {
        if (cancelled) return;
        retryMs = 1500;
        setConnected(true);
        onAppearanceRef.current?.();
      };

      es.addEventListener('appearance', (ev) => {
        if (cancelled) return;
        try {
          onAppearanceRef.current?.(JSON.parse((ev as MessageEvent).data) as AppearanceProfile);
        } catch { /* Refresh the snapshot on reconnect. */ }
      });

      es.addEventListener('status', (ev) => {
        if (cancelled) return;
        try {
          const parsed = JSON.parse((ev as MessageEvent).data) as SystemStatus;
          lastStatus = Date.now();
          onStatusRef.current?.(parsed);
        } catch {
          // ignore malformed payload
        }
      });

      es.addEventListener('log', (ev) => {
        if (cancelled) return;
        try {
          const parsed = JSON.parse((ev as MessageEvent).data) as LogEntry;
          logs.push(parsed);
          if (logs.length > 500) logs.shift();
          if (logTimer === undefined) {
            logTimer = window.setTimeout(() => {
              logTimer = undefined;
              onLogRef.current?.(logs);
              logs = [];
            }, 100);
          }
        } catch {
          // ignore malformed payload
        }
      });

      es.addEventListener('update', (ev) => {
        if (cancelled) return;
        try {
          const parsed = JSON.parse((ev as MessageEvent).data) as UpdateState;
          onUpdateRef.current?.(parsed);
        } catch {
          // ignore malformed payload
        }
      });

      es.addEventListener('strm_sync', (ev) => {
        if (cancelled) return;
        try {
          const parsed = JSON.parse((ev as MessageEvent).data) as StrmSyncProgress;
          onStrmSyncRef.current?.(parsed);
        } catch {
          // ignore malformed payload
        }
      });

      es.onerror = () => {
        if (cancelled) return;
        setConnected(false);
        es?.close();
        es = null;
        scheduleReconnect();
      };
    };

    const scheduleReconnect = () => {
      if (cancelled || reconnectTimer !== null) return;
      const delay = retryMs;
      retryMs = Math.min(retryMs * 2, 15000);
      reconnectTimer = window.setTimeout(() => {
        reconnectTimer = null;
        connect();
      }, delay);
    };

    connect();

    // SSE sends a snapshot on connect. Poll only to recover from missed events.
    const sync = async (onResume = false) => {
      if (cancelled || document.hidden || polling) return;
      if (!onResume && es?.readyState === EventSource.OPEN && Date.now() - lastStatus < 60_000) return;
      polling = true;
      try {
        if (await syncStatus(controller.signal)) lastStatus = Date.now();
      } finally {
        polling = false;
      }
    };
    const pollTimer = window.setInterval(() => void sync(), 8000);
    const onVisibilityChange = () => void sync(true);
    document.addEventListener('visibilitychange', onVisibilityChange);

    return () => {
      cancelled = true;
      controller.abort();
      setConnected(false);
      es?.close();
      if (reconnectTimer !== null) {
        window.clearTimeout(reconnectTimer);
      }
      window.clearInterval(pollTimer);
      window.clearTimeout(logTimer);
      document.removeEventListener('visibilitychange', onVisibilityChange);
    };
  }, [enabled, syncStatus]);

  return { connected };
}
