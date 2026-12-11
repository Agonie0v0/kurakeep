import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type DragEvent,
} from 'react';
import { FileUp, FolderOpen, Upload, X } from 'lucide-react';
import { api } from '../lib/api';
import { formatBytes } from '../lib/format';
import '../styles/stitch-ingest.css';
import type {
  NavPage,
  OfflineSubmitResponse,
  OfflineTargetOption,
  OfflineTask,
} from '../types/api';
import { useToast } from './Toast';
import { Button, Callout, Modal, Stack, Toggle } from './ui';

export type OfflineTaskStatus = 'running' | 'done' | 'failed';

const AUTO_ORGANIZE_KEY = 'kurakeep.offline.auto_organize';

export function readOfflineAutoOrganize(): boolean {
  try {
    return window.localStorage.getItem(AUTO_ORGANIZE_KEY) === '1';
  } catch {
    return false;
  }
}

export function writeOfflineAutoOrganize(next: boolean): void {
  try {
    window.localStorage.setItem(AUTO_ORGANIZE_KEY, next ? '1' : '0');
  } catch {
    // ignore storage quota / privacy mode errors
  }
}

export function normalizeOfflineStatus(task: OfflineTask): OfflineTaskStatus {
  const raw = (task.status_text || '').trim().toLowerCase();
  if (raw === 'done' || raw === 'completed' || raw === 'success') return 'done';
  if (raw === 'failed' || raw === 'error') return 'failed';
  if (raw === 'running') return 'running';
  if (task.status === 2) return 'done';
  if (task.status === -1) return 'failed';
  return 'running';
}

export function isOfflineTaskActive(task: OfflineTask): boolean {
  return normalizeOfflineStatus(task) === 'running';
}

export function taskProgressPct(task: OfflineTask): number {
  const st = normalizeOfflineStatus(task);
  if (st === 'done') {
    if (typeof task.percent === 'number' && Number.isFinite(task.percent) && task.percent > 0) {
      return Math.min(100, Math.round(task.percent));
    }
    return 100;
  }
  if (typeof task.percent !== 'number' || !Number.isFinite(task.percent)) return 0;
  return Math.max(0, Math.min(100, Math.round(task.percent)));
}

export function parseOfflineUrls(raw: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const line of raw.split(/\r?\n/)) {
    const trimmed = line.trim();
    if (!trimmed || seen.has(trimmed)) continue;
    seen.add(trimmed);
    out.push(trimmed);
  }
  return out;
}

function fileIdentity(file: File): string {
  return `${file.name}:${file.size}:${file.lastModified}`;
}

export function mergeTorrentFiles(
  existing: File[],
  incoming: FileList | File[],
): { files: File[]; rejected: number } {
  const seen = new Set(existing.map(fileIdentity));
  const next = [...existing];
  let rejected = 0;
  for (const file of Array.from(incoming)) {
    if (!file.name.toLowerCase().endsWith('.torrent')) {
      rejected += 1;
      continue;
    }
    const id = fileIdentity(file);
    if (seen.has(id)) continue;
    seen.add(id);
    next.push(file);
  }
  return { files: next, rejected };
}

export interface OfflineComposerProps {
  targets: OfflineTargetOption[];
  configured?: boolean;
  supported?: boolean;
  loadingTargets?: boolean;
  autoOrganize?: boolean;
  onAutoOrganizeChange?: (next: boolean) => void;
  onSubmitted?: (res: OfflineSubmitResponse) => void | Promise<void>;
  onNavigate?: (page: NavPage, subTab?: string) => void;
  submitLabel?: string;
}

export function OfflineComposer({
  targets,
  configured = true,
  supported = true,
  loadingTargets = false,
  autoOrganize: autoOrganizeProp,
  onAutoOrganizeChange,
  onSubmitted,
  onNavigate,
  submitLabel = '提交任务',
}: OfflineComposerProps) {
  const toast = useToast();
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const dragDepthRef = useRef(0);

  const [urlsText, setUrlsText] = useState('');
  const [torrents, setTorrents] = useState<File[]>([]);
  const [targetDir, setTargetDir] = useState('');
  const [localAutoOrganize, setLocalAutoOrganize] = useState(readOfflineAutoOrganize);
  const [dragActive, setDragActive] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [errorMsg, setErrorMsg] = useState('');

  const autoOrganize = autoOrganizeProp ?? localAutoOrganize;
  const handleToggleAutoOrganize = (next: boolean) => {
    setLocalAutoOrganize(next);
    writeOfflineAutoOrganize(next);
    onAutoOrganizeChange?.(next);
  };

  const configuredTargets = useMemo(
    () => targets.filter((t) => Boolean(t.ref) && t.configured !== false),
    [targets],
  );

  useEffect(() => {
    if (targetDir && targets.some((t) => t.ref === targetDir)) return;
    const first = configuredTargets[0] ?? targets.find((t) => Boolean(t.ref));
    if (first?.ref) {
      setTargetDir(first.ref);
    }
  }, [configuredTargets, targetDir, targets]);

  const parsedUrls = useMemo(() => parseOfflineUrls(urlsText), [urlsText]);
  const itemCount = parsedUrls.length + torrents.length;
  const blocked = !configured || !supported;
  const canSubmit = !loadingTargets && !blocked && itemCount > 0 && !submitting;

  const appendFiles = useCallback(
    (incoming: FileList | File[] | null | undefined) => {
      if (!incoming || incoming.length === 0) return;
      setTorrents((prev) => {
        const { files, rejected } = mergeTorrentFiles(prev, incoming);
        if (rejected > 0) {
          toast.warning('仅支持 .torrent 种子文件', `已忽略 ${rejected} 个非种子文件`);
        }
        return files;
      });
      setErrorMsg('');
    },
    [toast],
  );

  const handleDragEnter = (e: DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    e.stopPropagation();
    dragDepthRef.current += 1;
    if (e.dataTransfer?.types?.includes('Files')) {
      setDragActive(true);
    }
  };

  const handleDragOver = (e: DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    e.stopPropagation();
    if (e.dataTransfer) {
      e.dataTransfer.dropEffect = 'copy';
    }
  };

  const handleDragLeave = (e: DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    e.stopPropagation();
    dragDepthRef.current = Math.max(0, dragDepthRef.current - 1);
    if (dragDepthRef.current === 0) {
      setDragActive(false);
    }
  };

  const handleDrop = (e: DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    e.stopPropagation();
    dragDepthRef.current = 0;
    setDragActive(false);
    appendFiles(e.dataTransfer?.files);
  };

  const handleSubmit = async () => {
    if (!canSubmit) return;
    setSubmitting(true);
    setErrorMsg('');
    try {
      const res = await api.addOfflineTasks({
        urls: parsedUrls,
        torrents,
        target_dir: targetDir || undefined,
      });
      setUrlsText('');
      setTorrents([]);
      toast.success(
        '离线任务已提交',
        `已加入 ${res.submitted ?? itemCount} 项`,
      );
      await onSubmitted?.(res);
    } catch (err) {
      const msg = err instanceof Error ? err.message : '提交离线任务失败';
      setErrorMsg(msg);
      toast.error('提交离线任务失败', msg);
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div
      className={`stitch-offline-composer${dragActive ? ' is-dragover' : ''}`}
      data-testid="offline-composer"
      onDragEnter={handleDragEnter}
      onDragOver={handleDragOver}
      onDragLeave={handleDragLeave}
      onDrop={handleDrop}
    >
      {!loadingTargets && !configured ? (
        <Callout
          tone="warn"
          actions={
            onNavigate ? (
              <Button
                size="sm"
                onClick={() => onNavigate('settings', 'storage')}
              >
                存储设置
              </Button>
            ) : undefined
          }
        >
          尚未配置云盘存储，无法提交离线任务
        </Callout>
      ) : !loadingTargets && !supported ? (
        <Callout tone="info">当前存储后端不支持离线下载</Callout>
      ) : null}

      <textarea
        value={urlsText}
        onChange={(e) => {
          setUrlsText(e.target.value);
          if (errorMsg) setErrorMsg('');
        }}
        rows={4}
        placeholder="magnet:?xt=... / ed2k://... / https://...（每行一条，或直接拖入 .torrent 文件）"
        aria-label="下载链接"
        data-testid="offline-urls-input"
        className="stitch-offline-textarea"
        disabled={blocked || submitting}
      />

      <div className="stitch-offline-dropbar">
        <div className="u-flex u-items-center u-gap-2 u-min-w-0">
          <FileUp size={15} aria-hidden="true" className="u-shrink-0" />
          <span className="trunc">
            {torrents.length > 0
              ? `已附加 ${torrents.length} 个 .torrent 种子文件`
              : '拖放 .torrent 文件到此处，或从本地选择种子'}
          </span>
        </div>
        <input
          ref={fileInputRef}
          type="file"
          accept=".torrent,application/x-bittorrent"
          multiple
          hidden
          data-testid="offline-torrent-file-input"
          onChange={(e) => {
            appendFiles(e.target.files);
            e.target.value = '';
          }}
        />
        <Button
          size="sm"
          data-testid="offline-torrent-pick"
          disabled={blocked || submitting}
          onClick={() => fileInputRef.current?.click()}
        >
          <Upload size={13} aria-hidden="true" />
          选择 .torrent
        </Button>
      </div>

      {torrents.length > 0 ? (
        <div
          className="offline-torrent-chips"
          data-testid="offline-torrent-chips"
          aria-label="已附加种子文件"
        >
          {torrents.map((file) => {
            const id = fileIdentity(file);
            return (
              <span key={id} className="badge badge-tag offline-torrent-chip">
                <FileUp size={12} aria-hidden="true" />
                <span className="trunc">{file.name}</span>
                <span className="t-meta tnum">{formatBytes(file.size)}</span>
                <button
                  type="button"
                  className="badge-tag-close"
                  aria-label={`移除 ${file.name}`}
                  disabled={submitting}
                  onClick={() =>
                    setTorrents((prev) => prev.filter((f) => fileIdentity(f) !== id))
                  }
                >
                  <X size={12} aria-hidden="true" />
                </button>
              </span>
            );
          })}
        </div>
      ) : null}

      {errorMsg ? (
        <Callout tone="danger" role="alert">
          {errorMsg}
        </Callout>
      ) : null}

      <div className="stitch-offline-bar">
        <div className="stitch-offline-controls">
          {targets.length > 0 ? (
            <div
              className="u-flex u-items-center u-gap-1 u-wrap"
              role="group"
              aria-label="目标目录"
              data-testid="offline-target-chips"
            >
              <span className="t-label u-inline-flex u-items-center u-gap-1 u-mr-1">
                <FolderOpen size={13} aria-hidden="true" />
                目录
              </span>
              {targets.map((opt) => {
                const active = Boolean(opt.ref) && targetDir === opt.ref;
                const disabled = !opt.ref || opt.configured === false || blocked || submitting;
                return (
                  <button
                    key={opt.key}
                    type="button"
                    className={`chip${active ? ' on' : ''}`}
                    aria-pressed={active}
                    disabled={disabled}
                    title={opt.ref || '未配置目录'}
                    data-testid={`offline-target-${opt.key}`}
                    onClick={() => setTargetDir(opt.ref)}
                  >
                    {opt.label}
                  </button>
                );
              })}
            </div>
          ) : null}

          <div className="stitch-auto-switch">
            <Toggle
              checked={autoOrganize}
              disabled={blocked || submitting}
              ariaLabel="完成后自动整理"
              onChange={handleToggleAutoOrganize}
            />
            <span>完成后自动整理</span>
          </div>
        </div>

        <Button
          variant="primary"
          size="sm"
          loading={submitting}
          disabled={!canSubmit}
          data-testid="offline-submit"
          onClick={() => void handleSubmit()}
        >
          {itemCount > 0 ? `${submitLabel} (${itemCount})` : submitLabel}
        </Button>
      </div>
    </div>
  );
}

export interface OfflineAddModalProps {
  open: boolean;
  onClose: () => void;
  onSubmitted?: (res: OfflineSubmitResponse) => void | Promise<void>;
  onNavigate?: (page: NavPage, subTab?: string) => void;
}

export function OfflineAddModal({
  open,
  onClose,
  onSubmitted,
  onNavigate,
}: OfflineAddModalProps) {
  const [targets, setTargets] = useState<OfflineTargetOption[]>([]);
  const [configured, setConfigured] = useState(true);
  const [supported, setSupported] = useState(true);
  const [loadingTargets, setLoadingTargets] = useState(false);

  useEffect(() => {
    if (!open) return;
    let cancelled = false;
    setLoadingTargets(true);
    void api
      .listOfflineTasks()
      .then((res) => {
        if (cancelled) return;
        setTargets(Array.isArray(res.targets) ? res.targets : []);
        setConfigured(res.configured);
        setSupported(res.supported);
      })
      .catch(() => {
        if (cancelled) return;
        setTargets([]);
      })
      .finally(() => {
        if (!cancelled) setLoadingTargets(false);
      });
    return () => {
      cancelled = true;
    };
  }, [open]);

  return (
    <Modal
      open={open}
      title="新建离线任务"
      onClose={onClose}
      className="offline-add-modal"
    >
      <Stack gap="3" data-testid="offline-add-modal">
        <OfflineComposer
          targets={targets}
          configured={configured}
          supported={supported}
          loadingTargets={loadingTargets}
          onNavigate={(page, tab) => {
            onClose();
            onNavigate?.(page, tab);
          }}
          onSubmitted={async (res) => {
            await onSubmitted?.(res);
            onClose();
          }}
        />
      </Stack>
    </Modal>
  );
}
