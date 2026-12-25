import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type DragEvent,
} from 'react';
import { FileUp, FolderOpen, FolderSearch, Upload, X } from 'lucide-react';
import { ApiError, api } from '../lib/api';
import { notifyConfigUpdated } from '../lib/configSync';
import { formatBytes } from '../lib/format';
import '../styles/stitch-ingest.css';
import type {
  ExplorerRootsResponse,
  NavPage,
  OfflineSubmitResponse,
  OfflineTargetOption,
} from '../types/api';
import { DirPickerDialog } from './DirPickerDialog';
import { useToast } from './Toast';
import { Button, Callout, Modal, Stack, Toggle } from './ui';

export { normalizeOfflineStatus, isOfflineTaskActive, taskProgressPct, type OfflineTaskStatus } from '../lib/offline';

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

const OFFLINE_URL_SCHEMES = [
  'ed2k://',
  'magnet:?',
  'https://',
  'http://',
  'ftp://',
  'thunder://',
] as const;

type OfflineURLScheme = (typeof OFFLINE_URL_SCHEMES)[number];

function isAsciiSchemePrefixChar(ch: string): boolean {
  if (!ch) return false;
  const code = ch.charCodeAt(0);
  return (
    (code >= 48 && code <= 57) ||
    (code >= 65 && code <= 90) ||
    (code >= 97 && code <= 122) ||
    ch === '+' ||
    ch === '-' ||
    ch === '.'
  );
}

function asciiLowerString(input: string): string {
  return input.replace(/[A-Z]/g, (c) => c.toLowerCase());
}

function findNextOfflineScheme(
  lower: string,
  from: number,
): { idx: number; scheme: OfflineURLScheme } | null {
  let bestIdx = -1;
  let bestScheme: OfflineURLScheme | null = null;
  for (const scheme of OFFLINE_URL_SCHEMES) {
    let searchPos = from;
    while (searchPos < lower.length) {
      const cand = lower.indexOf(scheme, searchPos);
      if (cand < 0) break;
      if (cand > 0 && isAsciiSchemePrefixChar(lower[cand - 1] ?? '')) {
        searchPos = cand + 1;
        continue;
      }
      if (bestIdx < 0 || cand < bestIdx) {
        bestIdx = cand;
        bestScheme = scheme;
      }
      break;
    }
  }
  return bestIdx >= 0 && bestScheme ? { idx: bestIdx, scheme: bestScheme } : null;
}

const TRAILING_CJK_PUNCT_RE = /[，。；、！？）】》」』]+$/;

function isValidExtractedOfflineUrl(
  scheme: OfflineURLScheme,
  candidate: string,
): boolean {
  if (candidate.length <= scheme.length) return false;
  const body = candidate.slice(scheme.length).trim();
  if (!body) return false;
  if (scheme === 'ed2k://') {
    return body !== '|/' && body !== '/';
  }
  if (scheme === 'http://' || scheme === 'https://' || scheme === 'ftp://') {
    return !body.startsWith('/');
  }
  return true;
}

function extractOfflineUrlsFromLine(line: string): string[] {
  if (!line.trim()) return [];
  const lower = asciiLowerString(line);
  const out: string[] = [];
  let pos = 0;

  while (pos < line.length) {
    const found = findNextOfflineScheme(lower, pos);
    if (!found) break;
    const { idx, scheme } = found;
    const afterScheme = idx + scheme.length;

    if (scheme === 'ed2k://') {
      const termIdx = line.indexOf('|/', afterScheme);
      let cand: string;
      if (termIdx >= 0) {
        const end = termIdx + 2;
        cand = line.slice(idx, end).trim();
        pos = end;
      } else {
        const nextFound = findNextOfflineScheme(lower, afterScheme);
        const end = nextFound ? nextFound.idx : line.length;
        cand = line
          .slice(idx, end)
          .trim()
          .replace(/["'<>]+$/, '')
          .replace(TRAILING_CJK_PUNCT_RE, '');
        pos = end;
      }
      if (isValidExtractedOfflineUrl(scheme, cand)) {
        out.push(cand);
      }
      continue;
    }

    let end = afterScheme;
    while (end < line.length) {
      const ch = line[end] ?? '';
      if (/[\s\u3000<>"']/.test(ch)) break;
      end += 1;
    }
    const cand = line.slice(idx, end).replace(TRAILING_CJK_PUNCT_RE, '');
    if (isValidExtractedOfflineUrl(scheme, cand)) {
      out.push(cand);
    }
    pos = end;
  }

  return out;
}

export interface OfflineUrlParseResult {
  urls: string[];
  ignoredLines: number;
}

export function analyzeOfflineUrls(raw: string): OfflineUrlParseResult {
  const seen = new Set<string>();
  const urls: string[] = [];
  let ignoredLines = 0;

  for (const line of raw.split(/\r?\n/)) {
    if (!line.trim()) continue;
    const extracted = extractOfflineUrlsFromLine(line);
    if (extracted.length === 0) {
      ignoredLines += 1;
      continue;
    }
    for (const url of extracted) {
      if (seen.has(url)) continue;
      seen.add(url);
      urls.push(url);
    }
  }

  return { urls, ignoredLines };
}

export function parseOfflineUrls(raw: string): string[] {
  return analyzeOfflineUrls(raw).urls;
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

export function extractInboxTargetsFromRoots(
  roots: ExplorerRootsResponse | null | undefined,
): OfflineTargetOption[] {
  if (!roots || !Array.isArray(roots.items)) return [];
  return roots.items
    // Article scans works below two routing levels, never directly under its root.
    .filter((r) => r.key !== 'article_inbox' && (r.tag === 'inbox' || r.key.endsWith('_inbox')))
    .map((r) => ({
      key: r.key,
      label: r.label,
      ref: r.ref,
      configured: r.configured,
    }));
}

export function hasConfiguredOfflineTarget(
  targets: OfflineTargetOption[] | null | undefined,
): boolean {
  return Boolean(
    targets?.some((t) => Boolean(t.ref?.trim()) && t.configured !== false),
  );
}

function normalizeOfflineTargets(raw: unknown): OfflineTargetOption[] {
  if (!Array.isArray(raw)) return [];
  return raw
    .filter((item): item is Record<string, unknown> => Boolean(item && typeof item === 'object'))
    .map((item) => ({
      key: typeof item.key === 'string' ? item.key : String(item.ref ?? ''),
      label: typeof item.label === 'string' ? item.label : String(item.key ?? item.ref ?? ''),
      ref: typeof item.ref === 'string' ? item.ref : '',
      ...(typeof item.resolved_ref === 'string' && item.resolved_ref.trim()
        ? { resolved_ref: item.resolved_ref }
        : {}),
      configured: typeof item.configured === 'boolean' ? item.configured : Boolean(item.ref),
    }));
}

export interface OfflineFallbackContext {
  targets: OfflineTargetOption[];
  backend: string;
  configured: boolean;
  supported: boolean;
}

/** 从失败响应（如 502）读取 targets，缺失时降级调用 getExplorerRoots 提取已配置收件箱目录 */
export async function resolveOfflineFallback(
  err?: unknown,
): Promise<OfflineFallbackContext> {
  const errObj =
    err instanceof ApiError && err.data && typeof err.data === 'object'
      ? (err.data as Record<string, unknown>)
      : null;

  let targets = normalizeOfflineTargets(errObj?.targets);
  let backend = typeof errObj?.backend === 'string' ? errObj.backend : '';
  let configured =
    typeof errObj?.configured === 'boolean'
      ? errObj.configured
      : err instanceof ApiError && err.status === 400
        ? false
        : true;
  const supported =
    typeof errObj?.supported === 'boolean' ? errObj.supported : true;

  if (!hasConfiguredOfflineTarget(targets)) {
    try {
      const roots = await api.getExplorerRoots();
      const inboxTargets = extractInboxTargetsFromRoots(roots);
      if (
        hasConfiguredOfflineTarget(inboxTargets) ||
        (targets.length === 0 && inboxTargets.length > 0)
      ) {
        targets = inboxTargets;
      }
      if (!backend && roots.backend) {
        backend = String(roots.backend);
      }
      if (typeof errObj?.configured !== 'boolean') {
        configured = roots.items.some((r) => r.configured);
      }
    } catch {
      // keep existing extracted targets if roots lookup also fails
    }
  }

  return { targets, backend, configured, supported };
}

function normalizeDirRef(raw: string | undefined | null): string {
  const s = (raw ?? '').trim();
  if (!s) return '';
  if (s.startsWith('/')) {
    const collapsed = s.replace(/\/+/g, '/');
    return collapsed.length > 1 ? collapsed.replace(/\/+$/, '') : '/';
  }
  return s;
}

function isUsableTargetRef(raw: string | undefined | null): boolean {
  const norm = normalizeDirRef(raw);
  return Boolean(norm && norm !== '/' && norm !== '0');
}

function shortDirName(ref: string): string {
  const norm = normalizeDirRef(ref);
  const parts = norm.split('/').filter(Boolean);
  return parts[parts.length - 1] || norm;
}

export interface OfflineComposerProps {
  targets: OfflineTargetOption[];
  configured?: boolean;
  supported?: boolean;
  loadingTargets?: boolean;
  defaultTargetDir?: string;
  backend?: string;
  autoOrganize?: boolean;
  onAutoOrganizeChange?: (next: boolean) => void;
  configUpdateSource?: string;
  onSubmitted?: (res: OfflineSubmitResponse) => void | Promise<void>;
  onNavigate?: (page: NavPage, subTab?: string) => void;
  submitLabel?: string;
}

export function OfflineComposer({
  targets,
  configured = true,
  supported = true,
  loadingTargets = false,
  defaultTargetDir,
  backend,
  autoOrganize: autoOrganizeProp,
  onAutoOrganizeChange,
  configUpdateSource = 'offline-modal',
  onSubmitted,
  onNavigate,
  submitLabel = '提交任务',
}: OfflineComposerProps) {
  const toast = useToast();
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const dragDepthRef = useRef(0);
  const prevDefaultRef = useRef<string | undefined>(defaultTargetDir);
  const userSelectedDirRef = useRef(false);

  const [urlsText, setUrlsText] = useState('');
  const [torrents, setTorrents] = useState<File[]>([]);
  const [targetDir, setTargetDir] = useState('');
  const [customPickedDir, setCustomPickedDir] = useState('');
  const [dirPickerOpen, setDirPickerOpen] = useState(false);
  const [localAutoOrganize, setLocalAutoOrganize] = useState(readOfflineAutoOrganize);
  const [savingAutoOrganize, setSavingAutoOrganize] = useState(false);
  const [dragActive, setDragActive] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [errorMsg, setErrorMsg] = useState('');

  useEffect(() => {
    if (autoOrganizeProp !== undefined) return;
    let cancelled = false;
    void api
      .getConfig()
      .then((cfg) => {
        if (cancelled) return;
        const val = Boolean(cfg.engine?.auto_organize_offline);
        setLocalAutoOrganize(val);
        writeOfflineAutoOrganize(val);
      })
      .catch(() => {
        // fallback to cached preference
      });
    return () => {
      cancelled = true;
    };
  }, [autoOrganizeProp]);

  const autoOrganize = autoOrganizeProp ?? localAutoOrganize;
  const handleToggleAutoOrganize = (next: boolean) => {
    const prev = autoOrganize;
    setLocalAutoOrganize(next);
    writeOfflineAutoOrganize(next);
    onAutoOrganizeChange?.(next);
    setSavingAutoOrganize(true);
    void api
      .updateConfig({ engine: { auto_organize_offline: next } })
      .then(() => {
        notifyConfigUpdated(configUpdateSource);
      })
      .catch((err) => {
        setLocalAutoOrganize(prev);
        writeOfflineAutoOrganize(prev);
        onAutoOrganizeChange?.(prev);
        toast.error(
          '更新自动整理开关失败',
          err instanceof Error ? err.message : undefined,
        );
      })
      .finally(() => {
        setSavingAutoOrganize(false);
      });
  };

  const displayTargets = useMemo(() => {
    const out = [...targets];
    if (isUsableTargetRef(defaultTargetDir)) {
      const normDefault = normalizeDirRef(defaultTargetDir);
      if (!out.some((t) => normalizeDirRef(t.ref) === normDefault)) {
        out.unshift({
          key: 'current_dir',
          label: `当前目录 (${shortDirName(normDefault)})`,
          ref: defaultTargetDir!.trim(),
          configured: true,
        });
      }
    }
    if (isUsableTargetRef(customPickedDir)) {
      const normCustom = normalizeDirRef(customPickedDir);
      if (!out.some((t) => normalizeDirRef(t.ref) === normCustom)) {
        out.push({
          key: 'custom_dir',
          label: `自选 (${shortDirName(normCustom)})`,
          ref: customPickedDir.trim(),
          configured: true,
        });
      }
    }
    return out;
  }, [targets, defaultTargetDir, customPickedDir]);

  const configuredTargets = useMemo(
    () =>
      displayTargets.filter(
        (t) => isUsableTargetRef(t.ref) && t.configured !== false,
      ),
    [displayTargets],
  );

  // 初始化或根据 defaultTargetDir 自动预选匹配目录（尊重用户手动切换）
  useEffect(() => {
    if (prevDefaultRef.current !== defaultTargetDir) {
      prevDefaultRef.current = defaultTargetDir;
      userSelectedDirRef.current = false;
    }

    if (userSelectedDirRef.current && isUsableTargetRef(targetDir)) {
      return;
    }

    if (isUsableTargetRef(defaultTargetDir)) {
      const normDefault = normalizeDirRef(defaultTargetDir);
      const matched = displayTargets.find(
        (t) => normalizeDirRef(t.ref) === normDefault && t.configured !== false,
      );
      setTargetDir(matched ? matched.ref : defaultTargetDir!.trim());
      return;
    }

    if (
      isUsableTargetRef(targetDir) &&
      displayTargets.some(
        (t) =>
          normalizeDirRef(t.ref) === normalizeDirRef(targetDir) &&
          t.configured !== false,
      )
    ) {
      return;
    }
    const first = configuredTargets[0];
    if (first?.ref) {
      setTargetDir(first.ref);
    }
  }, [configuredTargets, defaultTargetDir, displayTargets, targetDir]);

  const { urls: parsedUrls, ignoredLines } = useMemo(
    () => analyzeOfflineUrls(urlsText),
    [urlsText],
  );
  const hasRawUrlsText = urlsText.trim().length > 0;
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
    const cleanDir = targetDir.trim();
    if (!isUsableTargetRef(cleanDir)) {
      const msg = '请先选择有效的保存目录（不能保存到根目录 /）';
      setErrorMsg(msg);
      toast.warning(msg);
      return;
    }
    setSubmitting(true);
    setErrorMsg('');
    try {
      const res = await api.addOfflineTasks({
        urls: parsedUrls,
        torrents,
        target_dir: cleanDir,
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
              <Button size="sm" onClick={() => onNavigate('settings', 'storage')}>
                连接云盘
              </Button>
            ) : undefined
          }
        >
          请先连接云盘
        </Callout>
      ) : !loadingTargets && !supported ? (
        <Callout
          tone="info"
          actions={
            backend === 'local' && onNavigate ? (
              <Button size="sm" onClick={() => onNavigate('settings', 'storage')}>
                存储设置
              </Button>
            ) : undefined
          }
        >
          {backend === 'local'
            ? '本地存储不支持 115 / 云盘离线下载，请在系统设置切换为 115 或 CloudDrive2。'
            : '当前云盘不支持离线下载'}
        </Callout>
      ) : null}

      <textarea
        value={urlsText}
        onChange={(e) => {
          setUrlsText(e.target.value);
          if (errorMsg) setErrorMsg('');
        }}
        rows={4}
        placeholder="粘贴 magnet、ed2k、http/https、ftp 或 thunder 链接，自动忽略备注文本"
        aria-label="下载链接"
        data-testid="offline-urls-input"
        className="stitch-offline-textarea"
        disabled={blocked || submitting}
      />

      {parsedUrls.length > 0 && ignoredLines > 0 ? (
        <div
          className="t-meta"
          data-testid="offline-url-parse-hint"
          aria-live="polite"
        >
          已识别 {parsedUrls.length} 条下载链接，自动忽略 {ignoredLines} 行非链接文本
        </div>
      ) : parsedUrls.length === 0 && hasRawUrlsText ? (
        <div
          className="t-meta"
          style={{ color: 'var(--warn)' }}
          data-testid="offline-url-parse-hint"
          role="status"
        >
          未识别到有效的下载链接（支持 magnet、ed2k、http/https、ftp、thunder）
        </div>
      ) : null}

      <div className="stitch-offline-dropbar">
        <div className="u-flex u-items-center u-gap-2 u-min-w-0">
          <FileUp size={15} aria-hidden="true" className="u-shrink-0" />
          <span className="trunc">
            {torrents.length > 0
              ? `已附加 ${torrents.length} 个种子文件`
              : '选择或拖入 .torrent 文件'}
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
          <div
            className="u-flex u-items-center u-gap-1 u-wrap"
            role="group"
            aria-label="目标目录"
            data-testid="offline-target-chips"
          >
            <span className="t-label u-inline-flex u-items-center u-gap-1 u-mr-1">
              <FolderOpen size={13} aria-hidden="true" />
              保存目录
            </span>
            {displayTargets.map((opt) => {
              const active =
                isUsableTargetRef(opt.ref) &&
                normalizeDirRef(targetDir) === normalizeDirRef(opt.ref);
              const disabled =
                !isUsableTargetRef(opt.ref) ||
                opt.configured === false ||
                blocked ||
                submitting;
              return (
                <button
                  key={opt.key}
                  type="button"
                  className={`chip${active ? ' on' : ''}`}
                  aria-pressed={active}
                  disabled={disabled}
                  title={opt.ref || '未配置目录'}
                  data-testid={`offline-target-${opt.key}`}
                  onClick={() => {
                    userSelectedDirRef.current = true;
                    setTargetDir(opt.ref);
                    if (errorMsg) setErrorMsg('');
                  }}
                >
                  {opt.label}
                </button>
              );
            })}

            {configuredTargets.length === 0 && !loadingTargets ? (
              <input
                type="text"
                className="input is-sm u-ctl-md mono"
                value={targetDir}
                disabled={blocked || submitting}
                placeholder="输入保存目录，如 /downloads"
                aria-label="保存目录路径"
                data-testid="offline-target-custom-input"
                onChange={(e) => {
                  userSelectedDirRef.current = true;
                  setTargetDir(e.target.value);
                  if (errorMsg) setErrorMsg('');
                }}
              />
            ) : null}

            <Button
              size="sm"
              variant="ghost"
              disabled={blocked || submitting}
              data-testid="offline-target-browse"
              onClick={() => setDirPickerOpen(true)}
            >
              <FolderSearch size={13} aria-hidden="true" />
              浏览…
            </Button>
          </div>

          <div className="stitch-auto-switch">
            <Toggle
              checked={autoOrganize}
              disabled={blocked || submitting || savingAutoOrganize}
              label="完成后自动整理"
              onChange={handleToggleAutoOrganize}
            />
          </div>
        </div>

        <Button
          variant="primary"
          size="sm"
          className="prism-btn is-prism"
          loading={submitting}
          disabled={!canSubmit}
          data-testid="offline-submit"
          onClick={() => void handleSubmit()}
        >
          {itemCount > 0 ? `${submitLabel} (${itemCount})` : submitLabel}
        </Button>
      </div>

      <DirPickerDialog
        open={dirPickerOpen}
        title="选择离线保存目录"
        initialRef={isUsableTargetRef(targetDir) ? targetDir : ''}
        backend={backend || 'cd2'}
        onClose={() => setDirPickerOpen(false)}
        onSelect={(picked) => {
          const clean = picked.trim();
          if (!isUsableTargetRef(clean)) {
            toast.warning('不能保存到根目录 /，请选择具体子目录');
            return;
          }
          userSelectedDirRef.current = true;
          setCustomPickedDir(clean);
          setTargetDir(clean);
          if (errorMsg) setErrorMsg('');
        }}
      />
    </div>
  );
}

export interface OfflineAddModalProps {
  open: boolean;
  onClose: () => void;
  defaultTargetDir?: string;
  backend?: string;
  onSubmitted?: (res: OfflineSubmitResponse) => void | Promise<void>;
  onNavigate?: (page: NavPage, subTab?: string) => void;
}

export function OfflineAddModal({
  open,
  onClose,
  defaultTargetDir,
  backend: backendProp,
  onSubmitted,
  onNavigate,
}: OfflineAddModalProps) {
  const [targets, setTargets] = useState<OfflineTargetOption[]>([]);
  const [configured, setConfigured] = useState(true);
  const [supported, setSupported] = useState(true);
  const [backend, setBackend] = useState(backendProp ?? '');
  const [loadingTargets, setLoadingTargets] = useState(false);
  const [autoOrganize, setAutoOrganize] = useState(readOfflineAutoOrganize);

  useEffect(() => {
    if (!open) return;
    let cancelled = false;
    setLoadingTargets(true);

    void (async () => {
      const [rootsRes, cfgRes] = await Promise.allSettled([
        api.getExplorerRoots(),
        api.getConfig(),
      ]);
      if (cancelled) return;
      if (cfgRes.status === 'fulfilled') {
        const val = Boolean(cfgRes.value.engine?.auto_organize_offline);
        setAutoOrganize(val);
        writeOfflineAutoOrganize(val);
      }
      if (rootsRes.status === 'fulfilled') {
        const roots = rootsRes.value;
        const resolvedBackend = roots.backend ? String(roots.backend) : backendProp ?? '';
        setTargets(extractInboxTargetsFromRoots(roots));
        setConfigured(roots.items.some((r) => r.configured) || resolvedBackend === 'local');
        setSupported(resolvedBackend !== 'local');
        setBackend(resolvedBackend);
      } else {
        const fallbackBackend =
          (cfgRes.status === 'fulfilled' ? cfgRes.value.backend : '') || backendProp || '';
        setTargets([]);
        setConfigured(true);
        setSupported(fallbackBackend !== 'local');
        setBackend(fallbackBackend);
      }
      setLoadingTargets(false);
    })();

    return () => {
      cancelled = true;
    };
  }, [open, backendProp]);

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
          defaultTargetDir={defaultTargetDir}
          backend={backend}
          autoOrganize={autoOrganize}
          onAutoOrganizeChange={setAutoOrganize}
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
