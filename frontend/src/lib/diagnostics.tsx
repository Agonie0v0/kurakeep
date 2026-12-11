import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { api } from './api';
import type { DiagnosticsResult } from '../types/api';

export interface DiagnosticsContextValue {
  diagnostics: DiagnosticsResult | null;
  loading: boolean;
  initialized: boolean;
  error: string;
  hasChecked: boolean;
  refreshCached: () => Promise<DiagnosticsResult | null>;
  runCheck: (force?: boolean) => Promise<DiagnosticsResult | null>;
  clearDiagnostics: () => void;
}

const DEFAULT_CTX: DiagnosticsContextValue = {
  diagnostics: null,
  loading: false,
  initialized: false,
  error: '',
  hasChecked: false,
  refreshCached: async () => null,
  runCheck: async () => null,
  clearDiagnostics: () => {},
};

const DiagnosticsContext = createContext<DiagnosticsContextValue>(DEFAULT_CTX);

export interface DiagnosticsProviderProps {
  enabled?: boolean;
  children: ReactNode;
}

export function DiagnosticsProvider({
  enabled = true,
  children,
}: DiagnosticsProviderProps) {
  const [diagnostics, setDiagnostics] = useState<DiagnosticsResult | null>(null);
  const [loading, setLoading] = useState(false);
  const [initialized, setInitialized] = useState(false);
  const [error, setError] = useState('');

  const inFlightRef = useRef<Promise<DiagnosticsResult | null> | null>(null);
  const initialLoadedRef = useRef(false);

  const refreshCached = useCallback(async (): Promise<DiagnosticsResult | null> => {
    try {
      const res = await api.getDiagnostics();
      if (res && typeof res.checked_at === 'number' && res.checked_at > 0) {
        setDiagnostics(res);
        return res;
      }
      setDiagnostics(null);
      return null;
    } catch {
      return null;
    } finally {
      setInitialized(true);
    }
  }, []);

  const runCheck = useCallback(
    async (force = true): Promise<DiagnosticsResult | null> => {
      if (inFlightRef.current && !force) {
        return inFlightRef.current;
      }
      let task: Promise<DiagnosticsResult | null> | null = null;
      task = (async () => {
        setLoading(true);
        setError('');
        try {
          const res = await api.runDiagnostics(force);
          setDiagnostics(res);
          setInitialized(true);
          return res;
        } catch (err) {
          const msg = err instanceof Error ? err.message : '体检请求失败';
          setError(msg);
          return null;
        } finally {
          setLoading(false);
          if (inFlightRef.current === task) {
            inFlightRef.current = null;
          }
        }
      })();
      inFlightRef.current = task;
      return task;
    },
    [],
  );

  const clearDiagnostics = useCallback(() => {
    setDiagnostics(null);
    setError('');
    setLoading(false);
    setInitialized(false);
    initialLoadedRef.current = false;
  }, []);

  useEffect(() => {
    if (!enabled) {
      clearDiagnostics();
      return;
    }
    if (!initialLoadedRef.current) {
      initialLoadedRef.current = true;
      void refreshCached();
    }
  }, [enabled, refreshCached, clearDiagnostics]);

  const hasChecked = Boolean(diagnostics && diagnostics.checked_at > 0);

  const value = useMemo<DiagnosticsContextValue>(
    () => ({
      diagnostics,
      loading,
      initialized,
      error,
      hasChecked,
      refreshCached,
      runCheck,
      clearDiagnostics,
    }),
    [
      diagnostics,
      loading,
      initialized,
      error,
      hasChecked,
      refreshCached,
      runCheck,
      clearDiagnostics,
    ],
  );

  return (
    <DiagnosticsContext.Provider value={value}>
      {children}
    </DiagnosticsContext.Provider>
  );
}

export function useDiagnostics(): DiagnosticsContextValue {
  return useContext(DiagnosticsContext);
}
