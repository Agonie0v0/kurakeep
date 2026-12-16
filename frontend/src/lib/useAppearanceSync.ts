import { useCallback, useEffect, useRef, useState, type Dispatch, type SetStateAction } from 'react';
import { api } from './api';
import { DEFAULT_APPEARANCE, type AppearanceProfile, type AppearanceState, type SharedAppearance } from './theme-presets';

type Changes = Partial<SharedAppearance>;
type SyncStatus = 'reading' | 'saving' | 'synced' | 'error';

function sharedFields({ privacyMode: _local, ...shared }: AppearanceState): SharedAppearance {
  return shared;
}

// Only explicit user edits enter the write queue. Receiving a server snapshot
// or changing the OS color scheme must never write anything back.
export function useAppearanceSync(
  enabled: boolean,
  appearance: AppearanceState,
  setAppearance: Dispatch<SetStateAction<AppearanceState>>,
) {
  const [syncStatus, setStatus] = useState<SyncStatus>('reading');
  const initial = useRef(sharedFields(appearance));
  const session = useRef<{
    edit: (changes: Changes, delay: boolean) => void;
    receive: (profile?: AppearanceProfile) => void;
  } | null>(null);

  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    const { signal } = controller;
    let latest: AppearanceProfile | undefined;
    let pending: Changes | undefined;
    let sending: Changes | undefined;
    let reading = false;
    let timer: number | undefined;

    function apply(profile: AppearanceProfile) {
      if (signal.aborted) return;
      if (!latest || profile.revision > latest.revision) latest = profile;
      if (latest.revision > 0) {
        const merged = { ...latest.appearance, ...sending, ...pending };
        setAppearance(prev => ({ ...merged, privacyMode: prev.privacyMode }));
      }
      if (!sending && !pending) setStatus('synced');
    }

    async function flush() {
      if (!pending || sending || signal.aborted) return;
      window.clearTimeout(timer);
      sending = pending;
      pending = undefined;
      setStatus('saving');
      try {
        const seed = latest?.revision ? undefined : initial.current;
        const profile = await api.updateAppearance(seed, sending);
        sending = undefined;
        apply(profile);
        if (pending) void flush();
      } catch {
        if (signal.aborted) return;
        pending = Object.assign({}, sending, pending);
        sending = undefined;
        setStatus('error');
      }
    }

    async function refresh() {
      if (pending) return flush();
      if (reading || sending || signal.aborted) return;
      reading = true;
      try {
        const profile = await api.getAppearance(signal);
        if (signal.aborted) return;
        apply(profile);
        // A fresh device with defaults must leave the profile open for migration.
        if (!latest?.revision && !pending && !sending &&
            JSON.stringify(initial.current) !== JSON.stringify(sharedFields(DEFAULT_APPEARANCE))) {
          pending = {};
          void flush();
        }
      } catch {
        if (!signal.aborted && !sending && !pending) setStatus('error');
      } finally {
        reading = false;
      }
    }

    function onVisibilityChange() {
      if (document.hidden) void flush();
      else void refresh();
    }
    session.current = {
      edit(changes, delay) {
        pending = { ...pending, ...changes };
        setStatus('saving');
        window.clearTimeout(timer);
        if (delay) timer = window.setTimeout(flush, 160);
        else void flush();
      },
      receive(profile) {
        if (profile) apply(profile);
        else void refresh();
      },
    };
    setStatus('reading');
    void refresh();
    window.addEventListener('online', refresh);
    window.addEventListener('pagehide', flush);
    document.addEventListener('visibilitychange', onVisibilityChange);
    return () => {
      session.current = null;
      controller.abort();
      window.clearTimeout(timer);
      window.removeEventListener('online', refresh);
      window.removeEventListener('pagehide', flush);
      document.removeEventListener('visibilitychange', onVisibilityChange);
    };
  }, [enabled, setAppearance]);

  const edit = useCallback((changes: Changes, delay = false) => {
    setAppearance(prev => ({ ...prev, ...changes }));
    session.current?.edit(changes, delay);
  }, [setAppearance]);
  const receiveProfile = useCallback((profile?: AppearanceProfile) => session.current?.receive(profile), []);
  const resetAppearance = useCallback(() => edit(sharedFields(DEFAULT_APPEARANCE)), [edit]);
  return { edit, receiveProfile, syncStatus, resetAppearance };
}
