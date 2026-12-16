import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from 'react';
import { api } from './api';
import type { DiagnosticsResult } from '../types/api';

interface DiagnosticsContextValue {
  diagnostics: DiagnosticsResult | null;
  loading: boolean;
  error: string;
  refreshCached: () => Promise<void>;
  runCheck: (probeScraper?: boolean) => Promise<void>;
}

const DiagnosticsContext = createContext<DiagnosticsContextValue | null>(null);

export function DiagnosticsProvider({ children }: { children: ReactNode }) {
  const [diagnostics, setDiagnostics] = useState<DiagnosticsResult | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const revision = useRef(0);
  const checking = useRef(false);

  // Navigation and config changes only read the server's local snapshot.
  const refreshCached = useCallback(async () => {
    const request = ++revision.current;
    try {
      const snapshot = await api.getDiagnostics();
      if (request === revision.current) {
        setDiagnostics(snapshot.checked_at > 0 ? snapshot : null);
        setError('');
      }
    } catch {
      if (request === revision.current) setDiagnostics(null);
    }
  }, []);

  useEffect(() => { void refreshCached(); }, [refreshCached]);

  const runCheck = useCallback(async (probeScraper = false) => {
    if (checking.current) return;
    checking.current = true;
    const request = ++revision.current;
    setLoading(true);
    setError('');
    try {
      const result = await api.runDiagnostics(true, probeScraper);
      if (request === revision.current) setDiagnostics(result);
    } catch (err) {
      if (request === revision.current) setError(err instanceof Error ? err.message : '检查失败');
    } finally {
      checking.current = false;
      setLoading(false);
    }
  }, []);

  return (
    <DiagnosticsContext.Provider value={{ diagnostics, loading, error, refreshCached, runCheck }}>
      {children}
    </DiagnosticsContext.Provider>
  );
}

export function useDiagnostics(): DiagnosticsContextValue {
  const context = useContext(DiagnosticsContext);
  if (!context) throw new Error('Missing DiagnosticsProvider');
  return context;
}
