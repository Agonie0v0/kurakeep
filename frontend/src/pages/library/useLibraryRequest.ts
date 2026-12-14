import { useCallback, useEffect, useState } from 'react';

type Loader<T> = (signal: AbortSignal) => Promise<T>;

interface Result<T> {
  load: Loader<T>;
  revision: number;
  data?: T;
  error?: string;
}

/** 仅保留当前页面最近一次查询。切换展示方式可复用结果，改条件或刷新后立即隐藏旧数据。 */
export function useLibraryRequest<T>(load: Loader<T>, enabled = true) {
  const [revision, setRevision] = useState(0);
  const [result, setResult] = useState<Result<T>>();
  const current = result?.load === load && result.revision === revision ? result : undefined;
  const reload = useCallback(() => setRevision((value) => value + 1), []);
  const update = useCallback((patch: (data: T) => T) => {
    setResult((prev) => {
      if (prev?.load !== load || prev.revision !== revision || prev.data === undefined) return prev;
      return { ...prev, data: patch(prev.data) };
    });
  }, [load, revision]);

  useEffect(() => {
    if (!enabled || current) return;
    const controller = new AbortController();
    const { signal } = controller;
    // 合并同一轮中被立即清理的 effect（包括 StrictMode 的额外挂载）。
    queueMicrotask(async () => {
      if (signal.aborted) return;
      try {
        const data = await load(signal);
        if (!signal.aborted) setResult({ load, revision, data });
      } catch (err) {
        const error = err instanceof Error && err.message ? err.message : '请求失败，请重试';
        if (!signal.aborted) setResult({ load, revision, error });
      }
    });
    return () => controller.abort();
  }, [enabled, current, load, revision]);

  return { data: current?.data, error: current?.error, loading: enabled && !current, reload, update };
}
