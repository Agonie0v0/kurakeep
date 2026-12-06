import { useCallback, useEffect, useState } from 'react';
import {
  ArrowLeft,
  Check,
  Folder,
  FolderOpen,
  RefreshCw,
  X,
} from 'lucide-react';
import { api } from '../lib/api';
import type { DirEntryItem } from '../types/api';
import { Button, Skeleton } from './ui';

interface DirPickerDialogProps {
  open: boolean;
  title?: string;
  initialRef?: string;
  backend?: string;
  onClose: () => void;
  onSelect: (ref: string) => void;
}

export function DirPickerDialog({
  open,
  title = '选择云端目录',
  initialRef = '',
  backend = 'cd2',
  onClose,
  onSelect,
}: DirPickerDialogProps) {
  const [currentRef, setCurrentRef] = useState(initialRef);
  const [manualInput, setManualInput] = useState(initialRef);
  const [historyStack, setHistoryStack] = useState<string[]>([]);
  const [items, setItems] = useState<DirEntryItem[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');

  const loadDir = useCallback(async (ref: string, pushPrev?: string) => {
    setLoading(true);
    setError('');
    try {
      const data = await api.listDirs(ref);
      const resolved = data.current || ref || '/';
      if (pushPrev !== undefined) {
        setHistoryStack((prev) => [...prev, pushPrev]);
      }
      setCurrentRef(resolved);
      setManualInput(resolved);
      setItems(Array.isArray(data.items) ? data.items : []);
    } catch (err) {
      setError(err instanceof Error ? err.message : '加载目录失败');
      setItems([]);
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (!open) return;
    setHistoryStack([]);
    const startRef = initialRef.trim() || (backend === '115' ? '0' : '/');
    void loadDir(startRef);
  }, [open, initialRef, backend, loadDir]);

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, onClose]);

  if (!open) return null;

  const canGoUp =
    historyStack.length > 0 ||
    (currentRef.startsWith('/') && currentRef !== '/');

  const handleGoUp = () => {
    if (historyStack.length > 0) {
      const prev = historyStack[historyStack.length - 1] ?? '/';
      setHistoryStack((s) => s.slice(0, -1));
      void loadDir(prev);
      return;
    }
    if (currentRef.startsWith('/') && currentRef !== '/') {
      const parts = currentRef.split('/').filter(Boolean);
      parts.pop();
      const parent = parts.length > 0 ? `/${parts.join('/')}` : '/';
      void loadDir(parent);
    }
  };

  const handleEnterDir = (entry: DirEntryItem) => {
    const nextRef =
      entry.id ||
      (currentRef === '/' ? `/${entry.name}` : `${currentRef.replace(/\/$/, '')}/${entry.name}`);
    void loadDir(nextRef, currentRef);
  };

  const handleJump = () => {
    const target = manualInput.trim() || (backend === '115' ? '0' : '/');
    setHistoryStack([]);
    void loadDir(target);
  };

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-[var(--scrim)] p-4"
      onClick={onClose}
      role="dialog"
      aria-modal="true"
    >
      <div
        className="kk-popover flex max-h-[82vh] w-full max-w-xl flex-col overflow-hidden"
        onClick={(e) => e.stopPropagation()}
      >
        <header className="flex items-center justify-between gap-3 border-b border-[var(--border-subtle)] px-5 py-3.5">
          <div className="flex items-center gap-2">
            <FolderOpen className="h-4 w-4 text-[var(--brand)]" />
            <h3 className="text-sm font-semibold text-[var(--text-primary)]">{title}</h3>
          </div>
          <button
            type="button"
            onClick={onClose}
            aria-label="关闭目录浏览器"
            className="rounded-lg p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
          >
            <X className="h-4 w-4" />
          </button>
        </header>

        <div className="flex flex-wrap items-center gap-2 border-b border-[var(--border-subtle)] bg-[var(--bg-subtle)] px-4 py-2.5">
          <Button
            size="xs"
            variant="secondary"
            onClick={handleGoUp}
            disabled={!canGoUp || loading}
          >
            <ArrowLeft className="h-3.5 w-3.5" />
            上级
          </Button>
          <div className="flex min-w-0 flex-1 items-center gap-1.5">
            <input
              type="text"
              value={manualInput}
              onChange={(e) => setManualInput(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') handleJump();
              }}
              placeholder={backend === '115' ? '输入 115 目录 ID 或 /路径' : '输入云端目录路径，如 /downloads'}
              className="kk-input h-8 min-w-0 flex-1 px-2.5 text-xs font-mono"
            />
            <Button size="xs" variant="secondary" onClick={handleJump} disabled={loading}>
              前往
            </Button>
          </div>
          <Button
            size="xs"
            variant="ghost"
            onClick={() => void loadDir(currentRef)}
            disabled={loading}
            aria-label="刷新目录"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
          </Button>
        </div>

        <div className="flex-1 overflow-y-auto p-3">
          {loading ? (
            <div className="space-y-2 p-2">
              <Skeleton className="h-9 w-full" />
              <Skeleton className="h-9 w-full" />
              <Skeleton className="h-9 w-full" />
              <Skeleton className="h-9 w-4/5" />
            </div>
          ) : error ? (
            <div className="rounded-lg border border-[var(--danger-soft-border)] bg-[var(--danger-soft)] p-4 text-xs text-[var(--danger)]">
              <p className="font-medium">无法读取目录列表</p>
              <p className="mt-1 opacity-90">{error}</p>
              <p className="mt-2 text-[var(--text-secondary)]">
                请确认已在「系统设置」中配置有效的存储后端凭据并保存。
              </p>
            </div>
          ) : items.length === 0 ? (
            <div className="py-10 text-center text-xs text-[var(--text-muted)]">
              当前目录下没有子文件夹
            </div>
          ) : (
            <ul className="divide-y divide-[var(--border-subtle)] rounded-lg border border-[var(--border-subtle)]">
              {items.map((entry) => (
                <li key={entry.id || entry.name}>
                  <button
                    type="button"
                    onClick={() => handleEnterDir(entry)}
                    className="flex w-full items-center justify-between gap-3 px-3.5 py-2.5 text-left transition-colors hover:bg-[var(--bg-hover)]"
                  >
                    <span className="flex min-w-0 items-center gap-2.5">
                      <Folder className="h-4 w-4 shrink-0 text-[var(--brand)]" />
                      <span className="truncate text-sm text-[var(--text-primary)]">
                        {entry.name}
                      </span>
                    </span>
                    <span className="shrink-0 font-mono text-[11px] text-[var(--text-muted)]">
                      {entry.id}
                    </span>
                  </button>
                </li>
              ))}
            </ul>
          )}
        </div>

        <footer className="flex flex-wrap items-center justify-between gap-3 border-t border-[var(--border-subtle)] bg-[var(--bg-subtle)] px-4 py-3">
          <div className="min-w-0 flex-1 text-xs text-[var(--text-secondary)]">
            <span className="text-[var(--text-muted)]">当前选中：</span>
            <code className="break-all font-mono text-[var(--text-primary)]">
              {currentRef || '/'}
            </code>
          </div>
          <div className="flex items-center gap-2">
            <Button size="sm" variant="secondary" onClick={onClose}>
              取消
            </Button>
            <Button
              size="sm"
              variant="primary"
              onClick={() => {
                onSelect(currentRef || manualInput.trim());
                onClose();
              }}
            >
              <Check className="h-3.5 w-3.5" />
              选择此目录
            </Button>
          </div>
        </footer>
      </div>
    </div>
  );
}
