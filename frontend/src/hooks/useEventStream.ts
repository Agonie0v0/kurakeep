import { useEffect, useRef, useState } from 'react';
import { api } from '../lib/api';
import type { LogEntry, SystemStatus, UpdateState } from '../types/api';

interface UseEventStreamOptions {
  enabled: boolean;
  onStatus?: (status: SystemStatus) => void;
  onLog?: (log: LogEntry) => void;
  onUpdate?: (state: UpdateState) => void;
}

export function useEventStream({ enabled, onStatus, onLog, onUpdate }: UseEventStreamOptions) {
  const [connected, setConnected] = useState(false);
  const [lastPingAt, setLastPingAt] = useState<number | null>(null);

  const onStatusRef = useRef(onStatus);
  const onLogRef = useRef(onLog);
  const onUpdateRef = useRef(onUpdate);
  onStatusRef.current = onStatus;
  onLogRef.current = onLog;
  onUpdateRef.current = onUpdate;

  useEffect(() => {
    if (!enabled) {
      setConnected(false);
      return;
    }

    let cancelled = false;
    let es: EventSource | null = null;
    let reconnectTimer: number | null = null;
    let retryMs = 1500;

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
      };

      es.addEventListener('status', (ev) => {
        if (cancelled) return;
        try {
          const parsed = JSON.parse((ev as MessageEvent).data) as SystemStatus;
          onStatusRef.current?.(parsed);
          setLastPingAt(Date.now());
        } catch {
          // ignore malformed payload
        }
      });

      es.addEventListener('log', (ev) => {
        if (cancelled) return;
        try {
          const parsed = JSON.parse((ev as MessageEvent).data) as LogEntry;
          onLogRef.current?.(parsed);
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

      es.addEventListener('ping', () => {
        if (cancelled) return;
        setLastPingAt(Date.now());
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

    // Fallback polling via /api/status when SSE is down or as periodic sync
    const pollTimer = window.setInterval(async () => {
      if (cancelled) return;
      try {
        const status = await api.getStatus();
        if (!cancelled) {
          onStatusRef.current?.(status);
        }
      } catch {
        // handled globally by api client on 401
      }
    }, 8000);

    return () => {
      cancelled = true;
      setConnected(false);
      es?.close();
      if (reconnectTimer !== null) {
        window.clearTimeout(reconnectTimer);
      }
      window.clearInterval(pollTimer);
    };
  }, [enabled]);

  return { connected, lastPingAt };
}
