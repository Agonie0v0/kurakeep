import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertTriangle,
  ArrowLeft,
  ArrowRight,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  FolderOpen,
  History,
  Plus,
  RefreshCw,
  RotateCcw,
  Save,
  Search,
  SlidersHorizontal,
  Sparkles,
  Trash2,
} from 'lucide-react';
import { OpticVeil } from '../../components/OpticVeil';
import { TagListInput } from '../../components/TagListInput';
import { useToast } from '../../components/Toast';
import {
  Badge,
  Button,
  Callout,
  Cluster,
  ConfirmDialog,
  EmptyState,
  InlineRow,
  Modal,
  Panel,
  SearchInput,
  Segmented,
  Skeleton,
  Stack,
  TableWrap,
  Toggle,
} from '../../components/ui';
import { api, buildMediaArtworkUrl } from '../../lib/api';
import { notifyConfigUpdated, onConfigUpdated } from '../../lib/configSync';
import { formatBytes, formatShortTime, formatTimestamp } from '../../lib/format';
import { spawnSparkles } from '../../lib/prism-bus';
import type {
  ExplorerEntry,
  ExplorerRootItem,
  MediaDetail,
  MediaItem,
  NavPage,
  RegisterDirtyGuard,
  ReplacementConfig,
  ReplacementMoveEntry,
  ReplacementPlan,
  ReplacementRecord,
  ReplacementVersion,
  ReplacementVideoFile,
} from '../../types/api';
import { DEFAULT_REPLACEMENT_CONFIG } from '../settings/EngineSection';
import { getErrorMessage } from './shared';

export interface ReplacementTabProps {
  onNavigate?: (page: NavPage, subTab?: string) => void;
  registerDirtyGuard?: RegisterDirtyGuard;
}

type RecordStatusFilter = 'all' | 'replaced' | 'restored' | 'purged';
type ExistingSourceMode = 'library' | 'manual';

interface ReplacementManifest {
  version?: number;
  number?: string;
  summary?: string;
  recycle_dir?: string;
  target_dir?: string;
  reasons?: string[];
  warnings?: string[];
  moves?: ReplacementMoveEntry[];
  kept_assets?: string[];
}

const QUALITY_OPTIONS = ['', '8K', '4K', '2K', '1080P', '720P', 'SD'] as const;

function emptyVideoFile(): ReplacementVideoFile {
  return {
    path: '',
    file_id: '',
    size: 0,
    quality: '',
    has_subtitle: false,
    part: 0,
  };
}

function splitAssetLines(raw: string): string[] {
  return raw
    .split(/[\n,]+/)
    .map((s) => s.trim())
    .filter(Boolean);
}

function guessNumberFromText(text: string): string {
  const m = text.toUpperCase().match(/\b([A-Z]{2,8}-\d{2,6})\b/);
  return m?.[1] ?? '';
}

function guessQualityFromName(name: string): string {
  const upper = name.toUpperCase();
  if (upper.includes('8K') || upper.includes('4320P')) return '8K';
  if (upper.includes('4K') || upper.includes('2160P') || upper.includes('UHD')) return '4K';
  if (upper.includes('2K') || upper.includes('1440P')) return '2K';
  if (upper.includes('1080P') || upper.includes('FHD')) return '1080P';
  if (upper.includes('720P')) return '720P';
  if (upper.includes('480P')) return 'SD';
  return '';
}

function parseReplacementManifest(raw: string): ReplacementManifest | null {
  const trimmed = (raw || '').trim();
  if (!trimmed || !trimmed.startsWith('{')) return null;
  try {
    const parsed = JSON.parse(trimmed) as ReplacementManifest;
    return parsed && typeof parsed === 'object' ? parsed : null;
  } catch {
    return null;
  }
}

function formatSizeGain(oldSize: number, newSize: number): string {
  if (!oldSize || oldSize <= 0) return '—';
  const pct = ((newSize - oldSize) * 100) / oldSize;
  const sign = pct > 0 ? '+' : '';
  return `${sign}${pct.toFixed(1)}%`;
}

function formatRetention(expiresAt: number): {
  text: string;
  variant: 'neutral' | 'warn' | 'danger';
} {
  if (!expiresAt || expiresAt <= 0) {
    return { text: '长期保留', variant: 'neutral' };
  }
  const diffSec = expiresAt - Math.floor(Date.now() / 1000);
  const ts = formatTimestamp(expiresAt);
  if (diffSec <= 0) {
    return { text: `已到期 (${ts})`, variant: 'danger' };
  }
  const days = Math.floor(diffSec / 86400);
  const hours = Math.floor((diffSec % 86400) / 3600);
  if (days >= 1) {
    return { text: `剩余 ${days} 天 (${ts})`, variant: days <= 3 ? 'warn' : 'neutral' };
  }
  return { text: `剩余 ${Math.max(1, hours)} 小时 (${ts})`, variant: 'warn' };
}

function decisionMeta(decision: string): {
  tone: 'ok' | 'warn' | 'danger';
  title: string;
  badge: string;
} {
  switch (decision) {
    case 'replace':
      return { tone: 'ok', title: '建议洗版替换', badge: 'replace · 可替换' };
    case 'keep':
      return { tone: 'warn', title: '建议保留现有版本', badge: 'keep · 保留旧版' };
    default:
      return { tone: 'danger', title: '校验拒绝替换', badge: 'reject · 已拒绝' };
  }
}

function stepActionMeta(action: string): {
  label: string;
  variant: 'warn' | 'ok' | 'neutral';
} {
  switch (action) {
    case 'recycle':
      return { label: '移入回收站', variant: 'warn' };
    case 'install':
      return { label: '移入媒体库', variant: 'ok' };
    default:
      return { label: '共用保留', variant: 'neutral' };
  }
}

function recordStatusBadge(status: string): {
  label: string;
  variant: 'warn' | 'ok' | 'neutral';
} {
  switch (status) {
    case 'replaced':
      return { label: '已洗版（可恢复）', variant: 'warn' };
    case 'restored':
      return { label: '已恢复旧版', variant: 'ok' };
    case 'purged':
      return { label: '已清理回收站', variant: 'neutral' };
    default:
      return { label: status || '未知', variant: 'neutral' };
  }
}

function joinDirPath(dir: string, name: string): string {
  const cleanDir = dir.replace(/\/+$/, '');
  if (!cleanDir) return `/${name}`;
  return `${cleanDir}/${name}`;
}

interface StorageVersionPickerProps {
  open: boolean;
  title: string;
  onClose: () => void;
  onPick: (version: Partial<ReplacementVersion>) => void;
}

function computeParentDirRef(ref: string): string {
  const clean = ref.trim();
  if (!clean || clean === '/') return '';
  const winDrive = clean.match(/^([a-zA-Z]:)[\\/](.*)$/);
  if (winDrive) {
    const drive = winDrive[1]!;
    const rest = winDrive[2]!.replace(/[\\/]+$/, '');
    if (!rest) return '';
    const parts = rest.split(/[\\/]+/).filter(Boolean);
    parts.pop();
    return parts.length > 0 ? `${drive}/${parts.join('/')}` : `${drive}/`;
  }
  if (clean.startsWith('/')) {
    const parts = clean.split('/').filter(Boolean);
    if (parts.length === 0) return '';
    parts.pop();
    return parts.length > 0 ? `/${parts.join('/')}` : '/';
  }
  return '';
}

function StorageVersionPickerModal({
  open,
  title,
  onClose,
  onPick,
}: StorageVersionPickerProps) {
  const [roots, setRoots] = useState<ExplorerRootItem[]>([]);
  const [currentRef, setCurrentRef] = useState('');
  const [parentRef, setParentRef] = useState('');
  const [historyStack, setHistoryStack] = useState<string[]>([]);
  const [pathInput, setPathInput] = useState('');
  const [items, setItems] = useState<ExplorerEntry[]>([]);
  const [selectedIds, setSelectedIds] = useState<Set<string>>(new Set());
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const loadDirSeqRef = useRef(0);
  const currentRefRef = useRef(currentRef);
  currentRefRef.current = currentRef;

  const loadDir = useCallback(async (ref: string, nextStack?: string[]) => {
    const clean = ref.trim();
    if (!clean) return;
    const seq = ++loadDirSeqRef.current;
    setLoading(true);
    setError('');
    setSelectedIds(new Set());
    try {
      const res = await api.listExplorer(clean, false);
      if (seq !== loadDirSeqRef.current) return;
      const resolved = res.current || res.ref || clean;
      setCurrentRef(resolved);
      setParentRef(res.parent_ref || res.parent || '');
      if (nextStack !== undefined) {
        setHistoryStack(nextStack);
      }
      setPathInput(resolved);
      setItems(Array.isArray(res.items) ? res.items : []);
    } catch (err) {
      if (seq !== loadDirSeqRef.current) return;
      setError(getErrorMessage(err) ?? '读取目录失败');
    } finally {
      if (seq === loadDirSeqRef.current) {
        setLoading(false);
      }
    }
  }, []);

  useEffect(() => {
    if (!open) {
      loadDirSeqRef.current += 1;
      setLoading(false);
      return;
    }
    let cancelled = false;
    setSelectedIds(new Set());
    setError('');
    void api
      .getExplorerRoots()
      .then((res) => {
        if (cancelled) return;
        const configured = (res.items ?? []).filter((r) => r.configured && r.ref);
        setRoots(configured);
        if (configured[0]?.ref && !currentRefRef.current) {
          void loadDir(configured[0].ref, []);
        }
      })
      .catch(() => {});
    return () => {
      cancelled = true;
      loadDirSeqRef.current += 1;
    };
  }, [open, loadDir]);

  if (!open) return null;

  const fallbackParent = computeParentDirRef(currentRef);
  const canGoUp =
    historyStack.length > 0 ||
    (Boolean(parentRef) && parentRef !== currentRef) ||
    (Boolean(fallbackParent) && fallbackParent !== currentRef);

  const handleGoUp = () => {
    if (historyStack.length > 0) {
      const prev = historyStack[historyStack.length - 1]!;
      void loadDir(prev, historyStack.slice(0, -1));
      return;
    }
    if (parentRef && parentRef !== currentRef) {
      void loadDir(parentRef, []);
      return;
    }
    if (fallbackParent && fallbackParent !== currentRef) {
      void loadDir(fallbackParent, []);
    }
  };

  const filesInDir = items.filter((it) => !it.is_dir);
  const selectedFiles = filesInDir.filter((it) => selectedIds.has(it.id));

  const buildPickedVersion = (chosen: ExplorerEntry[]): Partial<ReplacementVersion> => {
    const videos: ReplacementVideoFile[] = [];
    const assets: string[] = [];
    const assetIds: Record<string, string> = {};
    let guessedNumber = '';
    const looksLikePath = currentRef.startsWith('/') || /^[a-zA-Z]:[\\/]/.test(currentRef);
    const normalizedDir = looksLikePath ? currentRef.replace(/\\/g, '/') : '';
    for (const entry of chosen) {
      const fullPath =
        entry.full_path ||
        (normalizedDir ? joinDirPath(normalizedDir, entry.name) : entry.name);
      if (!guessedNumber) {
        guessedNumber = guessNumberFromText(entry.name) || guessNumberFromText(currentRef);
      }
      if (entry.kind === 'video') {
        videos.push({
          path: fullPath,
          file_id: entry.id || fullPath,
          size: entry.size || 0,
          quality: guessQualityFromName(entry.name),
          has_subtitle: /(?:^|[-_.])(?:C|UC|CH|CHS|CHT|中字)(?:[-_.]|$)/i.test(entry.name),
          part: 0,
        });
      } else if (entry.kind === 'subtitle' || entry.kind === 'image' || /\.nfo$/i.test(entry.name)) {
        assets.push(fullPath);
        if (entry.id) assetIds[fullPath] = entry.id;
      }
    }
    return {
      number: guessedNumber,
      dir: normalizedDir,
      files: videos,
      assets,
      asset_ids: Object.keys(assetIds).length > 0 ? assetIds : undefined,
    };
  };

  return (
    <Modal
      open={open}
      title={title}
      onClose={onClose}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            取消
          </Button>
          <Button
            disabled={filesInDir.length === 0}
            onClick={() => {
              onPick(buildPickedVersion(filesInDir));
              onClose();
            }}
          >
            导入当前目录全部媒体
          </Button>
          <Button
            variant="primary"
            disabled={selectedFiles.length === 0}
            onClick={() => {
              onPick(buildPickedVersion(selectedFiles));
              onClose();
            }}
          >
            导入所选 ({selectedFiles.length})
          </Button>
        </>
      }
    >
      <Stack gap="3">
        {roots.length > 0 ? (
          <Cluster gap="1">
            {roots.map((r) => (
              <button
                key={r.key}
                type="button"
                className={`chip${currentRef === r.ref ? ' on' : ''}`}
                onClick={() => void loadDir(r.ref, [])}
              >
                {r.label}
              </button>
            ))}
          </Cluster>
        ) : null}

        <div className="u-flex u-items-center u-gap-2">
          <Button
            size="sm"
            variant="secondary"
            disabled={!canGoUp || loading}
            onClick={handleGoUp}
            data-testid="replacement-picker-up"
          >
            <ArrowLeft size={13} aria-hidden="true" />
            返回上一级
          </Button>
          <input
            type="text"
            className="input is-sm mono u-flex-1"
            value={pathInput}
            placeholder="输入目录路径或 ID"
            onChange={(e) => setPathInput(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') void loadDir(pathInput, []);
            }}
          />
          <Button size="sm" loading={loading} onClick={() => void loadDir(pathInput, [])}>
            打开
          </Button>
        </div>

        {error ? <Callout tone="danger">{error}</Callout> : null}

        <div className="list" style={{ maxHeight: '18rem', overflowY: 'auto' }}>
          {loading ? (
            <div className="u-p-3">
              <Skeleton size="row" width="full" />
              <Skeleton size="row" width="80" />
            </div>
          ) : items.length === 0 ? (
            <div className="t-meta u-p-4 u-center-text">当前目录为空</div>
          ) : (
            items.map((entry) =>
              entry.is_dir ? (
                <button
                  key={entry.id || entry.name}
                  type="button"
                  className="row u-w-full"
                  onClick={() =>
                    void loadDir(
                      entry.full_path || entry.id,
                      currentRef ? [...historyStack, currentRef] : historyStack,
                    )
                  }
                >
                  <span className="row-lead u-gap-2 u-min-w-0">
                    <FolderOpen size={14} className="u-accent" aria-hidden="true" />
                    <span className="t-item trunc">{entry.name}</span>
                  </span>
                  <span className="t-meta">进入</span>
                </button>
              ) : (
                <label key={entry.id || entry.name} className="row u-pointer">
                  <span className="row-lead u-gap-2 u-min-w-0 u-flex-1">
                    <input
                      type="checkbox"
                      checked={selectedIds.has(entry.id)}
                      onChange={() =>
                        setSelectedIds((prev) => {
                          const next = new Set(prev);
                          if (next.has(entry.id)) next.delete(entry.id);
                          else next.add(entry.id);
                          return next;
                        })
                      }
                    />
                    <span className="badge">{entry.kind}</span>
                    <span className="t-item mono trunc" title={entry.full_path || entry.name}>
                      {entry.name}
                    </span>
                  </span>
                  <span className="t-meta mono tnum u-shrink-0">
                    {formatBytes(entry.size)}
                  </span>
                </label>
              ),
            )
          )}
        </div>
      </Stack>
    </Modal>
  );
}

export function ReplacementTab({ onNavigate, registerDirtyGuard }: ReplacementTabProps) {
  const toast = useToast();

  // Existing version state
  const [existingMode, setExistingMode] = useState<ExistingSourceMode>('library');
  const [mediaQuery, setMediaQuery] = useState('');
  const [mediaResults, setMediaResults] = useState<MediaItem[]>([]);
  const [mediaSearching, setMediaSearching] = useState(false);
  const [selectedMediaId, setSelectedMediaId] = useState<number>(0);
  const [selectedMediaDetail, setSelectedMediaDetail] = useState<MediaDetail | null>(null);
  const [loadingDetail, setLoadingDetail] = useState(false);

  const [existingNumber, setExistingNumber] = useState('');
  const [existingProductId, setExistingProductId] = useState('');
  const [existingDir, setExistingDir] = useState('');
  const [existingFiles, setExistingFiles] = useState<ReplacementVideoFile[]>([emptyVideoFile()]);
  const [existingAssetsRaw, setExistingAssetsRaw] = useState('');
  const [existingAssetIds, setExistingAssetIds] = useState<Record<string, string>>({});
  const [existingStrmPath, setExistingStrmPath] = useState('');
  const [strmOriginalPath, setStrmOriginalPath] = useState('');

  // Incoming version state
  const [incomingNumber, setIncomingNumber] = useState('');
  const [incomingProductId, setIncomingProductId] = useState('');
  const [incomingDir, setIncomingDir] = useState('');
  const [incomingFiles, setIncomingFiles] = useState<ReplacementVideoFile[]>([emptyVideoFile()]);
  const [incomingAssetsRaw, setIncomingAssetsRaw] = useState('');
  const [incomingAssetIds, setIncomingAssetIds] = useState<Record<string, string>>({});

  // Global preview/execute options
  const [libraryRoot, setLibraryRoot] = useState('');
  const [forceReplace, setForceReplace] = useState(false);
  const [pickerTarget, setPickerTarget] = useState<'existing' | 'incoming' | null>(null);

  const [previewing, setPreviewing] = useState(false);
  const [plan, setPlan] = useState<ReplacementPlan | null>(null);
  const [confirmExecuteOpen, setConfirmExecuteOpen] = useState(false);
  const [executing, setExecuting] = useState(false);

  // Replacement records state
  const [recordFilter, setRecordFilter] = useState<RecordStatusFilter>('all');
  const [recordQuery, setRecordQuery] = useState('');
  const [records, setRecords] = useState<ReplacementRecord[]>([]);
  const [recordsLoading, setRecordsLoading] = useState(true);
  const [expandedManifestIds, setExpandedManifestIds] = useState<Set<number>>(new Set());
  const [restoreTarget, setRestoreTarget] = useState<ReplacementRecord | null>(null);
  const [restoring, setRestoring] = useState(false);
  const recordsReqSeq = useRef(0);
  const mediaDetailReqSeq = useRef(0);

  // 内联洗版与画质策略配置
  const [policyOpen, setPolicyOpen] = useState(false);
  const [policyLoading, setPolicyLoading] = useState(false);
  const [policyError, setPolicyError] = useState('');
  const [policySaving, setPolicySaving] = useState(false);
  const [policyBaseline, setPolicyBaseline] = useState<ReplacementConfig | null>(null);
  const [policyDraft, setPolicyDraft] = useState<ReplacementConfig | null>(null);
  const [gainPctInput, setGainPctInput] = useState('');
  const [retentionDaysInput, setRetentionDaysInput] = useState('');

  const syncPolicyNumbers = useCallback((cfg: ReplacementConfig) => {
    setGainPctInput(String(cfg.min_size_gain_pct));
    setRetentionDaysInput(String(cfg.retention_days));
  }, []);

  const parseGainPct = (raw: string, fallback: number): number => {
    const trimmed = raw.trim();
    if (!trimmed) return fallback;
    const n = Number(trimmed);
    if (!Number.isFinite(n) || n < 0) return fallback;
    return Math.min(500, Math.max(0, Math.round(n)));
  };

  const parseRetentionDays = (raw: string, fallback: number): number => {
    const trimmed = raw.trim();
    if (!trimmed) return fallback;
    const n = Number(trimmed);
    if (!Number.isFinite(n) || n < 1) return fallback;
    return Math.min(365, Math.max(1, Math.round(n)));
  };

  const effectivePolicyDraft = useMemo<ReplacementConfig | null>(() => {
    if (!policyDraft) return null;
    return {
      ...policyDraft,
      min_size_gain_pct: parseGainPct(gainPctInput, policyDraft.min_size_gain_pct),
      retention_days: parseRetentionDays(retentionDaysInput, policyDraft.retention_days),
    };
  }, [policyDraft, gainPctInput, retentionDaysInput]);

  const policyDirty = Boolean(
    policyBaseline &&
      effectivePolicyDraft &&
      JSON.stringify(policyBaseline) !== JSON.stringify(effectivePolicyDraft),
  );
  const policyDirtyRef = useRef(false);
  policyDirtyRef.current = policyDirty;

  const loadPolicy = useCallback(async () => {
    setPolicyLoading(true);
    setPolicyError('');
    try {
      const cfg = await api.getConfig();
      const merged: ReplacementConfig = {
        ...DEFAULT_REPLACEMENT_CONFIG,
        ...(cfg.replacement ?? {}),
      };
      setPolicyBaseline(merged);
      setPolicyDraft(merged);
      syncPolicyNumbers(merged);
    } catch (err) {
      const msg = getErrorMessage(err) ?? '读取洗版策略失败';
      setPolicyError(msg);
      toast.error('读取洗版策略失败', msg);
    } finally {
      setPolicyLoading(false);
    }
  }, [syncPolicyNumbers, toast]);

  useEffect(() => {
    if (policyOpen && !policyBaseline && !policyLoading && !policyError) {
      void loadPolicy();
    }
  }, [policyOpen, policyBaseline, policyLoading, policyError, loadPolicy]);

  useEffect(() => {
    return onConfigUpdated((source) => {
      if (source === 'replacement-policy') return;
      setPlan(null);
      if (!policyDirtyRef.current && (policyOpen || policyBaseline !== null)) {
        void loadPolicy();
      }
    });
  }, [loadPolicy, policyOpen, policyBaseline]);

  useEffect(() => {
    if (!registerDirtyGuard) return;
    return registerDirtyGuard('maintenance:replacement', () => policyDirtyRef.current);
  }, [registerDirtyGuard]);

  useEffect(() => {
    if (registerDirtyGuard || !policyDirty) return;
    const onBeforeUnload = (e: BeforeUnloadEvent) => {
      e.preventDefault();
      e.returnValue = '';
    };
    window.addEventListener('beforeunload', onBeforeUnload);
    return () => window.removeEventListener('beforeunload', onBeforeUnload);
  }, [registerDirtyGuard, policyDirty]);

  const handleSavePolicy = async () => {
    if (!effectivePolicyDraft || policySaving) return;
    setPolicySaving(true);
    try {
      const updated = await api.updateConfig({ replacement: effectivePolicyDraft });
      const merged: ReplacementConfig = {
        ...DEFAULT_REPLACEMENT_CONFIG,
        ...(updated.replacement ?? effectivePolicyDraft),
      };
      setPolicyBaseline(merged);
      setPolicyDraft(merged);
      syncPolicyNumbers(merged);
      setPlan(null);
      notifyConfigUpdated('replacement-policy');
      toast.success('洗版与画质策略已保存');
    } catch (err) {
      toast.error('保存洗版策略失败', getErrorMessage(err));
    } finally {
      setPolicySaving(false);
    }
  };

  const searchMediaItems = useCallback(
    async (qText = mediaQuery) => {
      setMediaSearching(true);
      try {
        const res = await api.listMediaItems({ q: qText.trim() || undefined, page: 1, page_size: 20 });
        setMediaResults(Array.isArray(res.items) ? res.items : []);
      } catch {
        setMediaResults([]);
      } finally {
        setMediaSearching(false);
      }
    },
    [mediaQuery],
  );

  const loadRecords = useCallback(
    async (status: RecordStatusFilter = recordFilter) => {
      const seq = ++recordsReqSeq.current;
      setRecordsLoading(true);
      try {
        const res = await api.listReplacementRecords({
          status: status === 'all' ? undefined : status,
          limit: 100,
        });
        if (seq !== recordsReqSeq.current) return;
        setRecords(Array.isArray(res.items) ? res.items : []);
      } catch (err) {
        if (seq !== recordsReqSeq.current) return;
        toast.error('加载洗版记录失败', getErrorMessage(err));
      } finally {
        if (seq === recordsReqSeq.current) {
          setRecordsLoading(false);
        }
      }
    },
    [recordFilter, toast],
  );

  useEffect(() => {
    void searchMediaItems('');
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    void loadRecords(recordFilter);
  }, [loadRecords, recordFilter]);

  const handleSelectMediaItem = async (itemId: number) => {
    const seq = ++mediaDetailReqSeq.current;
    setSelectedMediaId(itemId);
    setPlan(null);
    if (itemId <= 0) {
      setSelectedMediaDetail(null);
      setExistingStrmPath('');
      setStrmOriginalPath('');
      setLoadingDetail(false);
      return;
    }
    setLoadingDetail(true);
    try {
      const detail = await api.getMediaItem(itemId);
      if (seq !== mediaDetailReqSeq.current) return;
      setSelectedMediaDetail(detail);
      if (!incomingNumber.trim() && detail.item.number) {
        setIncomingNumber(detail.item.number);
      }
      const strmFile = detail.files.find((f) => f.kind === 'strm' || /\.strm$/i.test(f.file_path));
      if (strmFile) {
        setExistingStrmPath(strmFile.file_path);
      } else {
        setExistingStrmPath('');
        setStrmOriginalPath('');
      }
    } catch (err) {
      if (seq !== mediaDetailReqSeq.current) return;
      toast.error('加载媒体库条目详情失败', getErrorMessage(err));
      setSelectedMediaDetail(null);
    } finally {
      if (seq === mediaDetailReqSeq.current) {
        setLoadingDetail(false);
      }
    }
  };

  const applyStoragePick = (target: 'existing' | 'incoming', picked: Partial<ReplacementVersion>) => {
    setPlan(null);
    const nextDir = (picked.dir ?? '').trim();
    const nextFiles =
      picked.files && picked.files.length > 0 ? picked.files : [emptyVideoFile()];
    const nextAssetsRaw = (picked.assets ?? []).join('\n');
    const nextAssetIds = picked.asset_ids ? { ...picked.asset_ids } : {};

    if (target === 'existing') {
      const dirChanged = nextDir !== existingDir.trim();
      if (picked.number) {
        setExistingNumber(picked.number);
      } else if (dirChanged) {
        setExistingNumber('');
      }
      if (dirChanged) {
        setExistingProductId('');
        setExistingStrmPath('');
        setStrmOriginalPath('');
      }
      setExistingDir(nextDir);
      setExistingFiles(nextFiles);
      setExistingAssetsRaw(nextAssetsRaw);
      setExistingAssetIds(nextAssetIds);
    } else {
      const dirChanged = nextDir !== incomingDir.trim();
      if (picked.number) {
        setIncomingNumber(picked.number);
      } else if (dirChanged) {
        setIncomingNumber('');
      }
      if (dirChanged) {
        setIncomingProductId('');
      }
      setIncomingDir(nextDir);
      setIncomingFiles(nextFiles);
      setIncomingAssetsRaw(nextAssetsRaw);
      setIncomingAssetIds(nextAssetIds);
    }
  };

  const updateExistingFiles = (next: ReplacementVideoFile[]) => {
    setExistingFiles(next);
    setPlan(null);
  };

  const updateIncomingFiles = (next: ReplacementVideoFile[]) => {
    setIncomingFiles(next);
    setPlan(null);
  };

  const handlePreview = async () => {
    const cleanIncomingFiles = incomingFiles
      .map((f) => ({ ...f, path: f.path.trim(), file_id: (f.file_id || '').trim() || undefined }))
      .filter((f) => f.path !== '');

    if (cleanIncomingFiles.length === 0) {
      toast.warning('请填写或选择待替换新版本的视频文件');
      return;
    }

    const incoming: ReplacementVersion = {
      number: incomingNumber.trim() || selectedMediaDetail?.item.number || existingNumber.trim(),
      product_id: incomingProductId.trim() || undefined,
      dir: incomingDir.trim(),
      files: cleanIncomingFiles,
      assets: splitAssetLines(incomingAssetsRaw),
      asset_ids: Object.keys(incomingAssetIds).length > 0 ? incomingAssetIds : undefined,
    };

    const strmOriginals: Record<string, string> = {};
    if (existingStrmPath.trim() && strmOriginalPath.trim()) {
      strmOriginals[existingStrmPath.trim()] = strmOriginalPath.trim();
    }

    let existingPayload: ReplacementVersion | undefined;
    let mediaItemId = 0;

    if (existingMode === 'library') {
      if (selectedMediaId <= 0) {
        toast.warning('请先从媒体库选择现有版本，或切换到手动输入');
        return;
      }
      mediaItemId = selectedMediaId;
      if (existingStrmPath.trim()) {
        existingPayload = {
          number: selectedMediaDetail?.item.number ?? '',
          dir: selectedMediaDetail?.item.target_dir ?? '',
          files: [],
          strm_path: existingStrmPath.trim(),
        };
      }
    } else {
      const cleanExistingFiles = existingFiles
        .map((f) => ({ ...f, path: f.path.trim(), file_id: (f.file_id || '').trim() || undefined }))
        .filter((f) => f.path !== '');
      if (cleanExistingFiles.length === 0) {
        toast.warning('请填写或选择现有版本的视频文件');
        return;
      }
      existingPayload = {
        number: existingNumber.trim(),
        product_id: existingProductId.trim() || undefined,
        dir: existingDir.trim(),
        files: cleanExistingFiles,
        assets: splitAssetLines(existingAssetsRaw),
        asset_ids: Object.keys(existingAssetIds).length > 0 ? existingAssetIds : undefined,
        strm_path: existingStrmPath.trim() || undefined,
      };
    }

    setPreviewing(true);
    try {
      const res = await api.previewReplacement({
        media_item_id: mediaItemId || undefined,
        existing: existingPayload,
        incoming,
        force: forceReplace,
        strm_originals: Object.keys(strmOriginals).length > 0 ? strmOriginals : undefined,
        library_root: libraryRoot.trim() || undefined,
      });
      setPlan(res);
    } catch (err) {
      toast.error('洗版预览失败', getErrorMessage(err));
    } finally {
      setPreviewing(false);
    }
  };

  const handleExecute = async () => {
    if (!plan || plan.decision !== 'replace') return;
    setExecuting(true);
    try {
      const res = await api.executeReplacement({
        plan,
        media_item_id: existingMode === 'library' ? selectedMediaId : 0,
      });
      setConfirmExecuteOpen(false);
      if (res.media_synced === false || Boolean(res.media_sync_error)) {
        toast.warning(
          '洗版完成，媒体库索引同步失败',
          res.media_sync_error || '媒体库索引未同步，请在媒体库中核对或重新扫描',
        );
      } else {
        if (typeof window !== 'undefined') {
          spawnSparkles(window.innerWidth / 2, window.innerHeight / 2);
        }
        toast.success(
          '洗版执行完成',
          res.recycle_dir
            ? `旧版已安全移入回收目录：${res.recycle_dir}`
            : `记录 #${res.record_id} 已创建`,
        );
      }
      setPlan(null);
      await loadRecords(recordFilter);
    } catch (err) {
      toast.error('执行洗版失败', getErrorMessage(err));
    } finally {
      setExecuting(false);
    }
  };

  const handleRestore = async () => {
    if (!restoreTarget) return;
    setRestoring(true);
    try {
      const res = await api.restoreReplacement(restoreTarget.id);
      setRestoreTarget(null);
      if (res.media_synced === false || Boolean(res.media_sync_error)) {
        toast.warning(
          '旧版已恢复，媒体库索引同步失败',
          res.media_sync_error || '媒体库索引未同步，请在媒体库中核对或重新扫描',
        );
      } else toast.success(
        '已一键恢复旧版',
        `恢复文件 ${res.restored_moves?.length ?? 0} 项${
          res.moved_aside_to_recycle?.length
            ? `，原新版已移至回收暂存 (${res.moved_aside_to_recycle.length} 项)`
            : ''
        }`,
      );
      await loadRecords(recordFilter);
    } catch (err) {
      toast.error('恢复旧版失败', getErrorMessage(err));
    } finally {
      setRestoring(false);
    }
  };

  const filteredRecords = useMemo(() => {
    const q = recordQuery.trim().toLowerCase();
    if (!q) return records;
    return records.filter(
      (r) =>
        r.number.toLowerCase().includes(q) ||
        r.old_path.toLowerCase().includes(q) ||
        r.new_path.toLowerCase().includes(q) ||
        r.recycle_path.toLowerCase().includes(q),
    );
  }, [records, recordQuery]);

  const toggleManifest = (id: number) => {
    setExpandedManifestIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const renderVideoFilesEditor = (
    files: ReplacementVideoFile[],
    setFiles: (next: ReplacementVideoFile[]) => void,
    placeholderPrefix: string,
  ) => (
    <Stack gap="2">
      <div className="u-flex u-items-center u-between u-gap-2">
        <span className="t-label">视频文件列表</span>
        <Button
          size="xs"
          variant="ghost"
          onClick={() => setFiles([...files, emptyVideoFile()])}
        >
          <Plus size={12} aria-hidden="true" />
          添加分段/文件
        </Button>
      </div>
      {files.map((f, idx) => (
        <div key={idx} className="gov-replace-file-row">
          <input
            type="text"
            className="input is-sm mono"
            value={f.path}
            placeholder={`${placeholderPrefix}/ABC-123.mp4`}
            aria-label={`视频路径 ${idx + 1}`}
            onChange={(e) => {
              const next = [...files];
              next[idx] = { ...f, path: e.target.value };
              setFiles(next);
            }}
          />
          <input
            type="number"
            min={0}
            className="input is-sm mono tnum"
            value={f.size || ''}
            placeholder="字节大小"
            title={f.size > 0 ? formatBytes(f.size) : '文件字节数'}
            aria-label={`文件大小（字节） ${idx + 1}`}
            onChange={(e) => {
              const next = [...files];
              next[idx] = { ...f, size: Number(e.target.value) || 0 };
              setFiles(next);
            }}
          />
          <select
            className="input is-sm"
            value={f.quality || ''}
            aria-label={`画质档位 ${idx + 1}`}
            onChange={(e) => {
              const next = [...files];
              next[idx] = { ...f, quality: e.target.value };
              setFiles(next);
            }}
          >
            {QUALITY_OPTIONS.map((q) => (
              <option key={q || 'auto'} value={q}>
                {q || '自动识别'}
              </option>
            ))}
          </select>
          <label className="u-inline-flex u-items-center u-gap-1 t-meta u-nowrap u-pointer">
            <input
              type="checkbox"
              checked={f.has_subtitle}
              onChange={(e) => {
                const next = [...files];
                next[idx] = { ...f, has_subtitle: e.target.checked };
                setFiles(next);
              }}
            />
            中字
          </label>
          <Button
            size="xs"
            variant="ghost"
            disabled={files.length <= 1}
            aria-label="移除该文件"
            onClick={() => setFiles(files.filter((_, i) => i !== idx))}
          >
            <Trash2 size={12} aria-hidden="true" />
          </Button>
        </div>
      ))}
    </Stack>
  );

  return (
    <div className="stack" data-testid="gov-replacement-page">
      {/* 1. 洗版对比预览与执行 */}
      <Panel
        title="洗版对比预览"
        className="crystal-lens"
        actions={
          <Cluster gap="2">
            {onNavigate ? (
              <Button size="sm" variant="ghost" onClick={() => onNavigate('rules', 'words')}>
                输出与命名规则
              </Button>
            ) : null}
            <Button
              size="sm"
              variant={policyOpen ? 'primary' : 'ghost'}
              aria-expanded={policyOpen}
              data-testid="replacement-policy-toggle"
              onClick={() => setPolicyOpen((v) => !v)}
            >
              <SlidersHorizontal size={13} aria-hidden="true" />
              洗版与画质策略
              {policyDirty ? <Badge variant="warn">未保存</Badge> : null}
              {policyOpen ? (
                <ChevronUp size={13} aria-hidden="true" />
              ) : (
                <ChevronDown size={13} aria-hidden="true" />
              )}
            </Button>
          </Cluster>
        }
      >
        {policyOpen ? (
          <div className="media-surface-box u-mb-3" data-testid="replacement-policy-drawer">
            <InlineRow justify="between" wrap gap="2">
              <Stack gap="0">
                <strong className="t-section">洗版与画质策略</strong>
                <span className="t-meta">高画质或带中字版本入库时，将旧版安全移入回收站并支持一键恢复。</span>
              </Stack>
              <Cluster gap="2">
                {policyBaseline && policyDraft ? (
                  <>
                    <Button
                      size="sm"
                      variant="ghost"
                      disabled={policySaving || !policyDirty}
                      onClick={() => {
                        setPolicyDraft(policyBaseline);
                        syncPolicyNumbers(policyBaseline);
                      }}
                    >
                      重置
                    </Button>
                    <Button
                      size="sm"
                      variant="primary"
                      loading={policySaving}
                      disabled={!policyDirty}
                      data-testid="replacement-policy-save"
                      onClick={() => void handleSavePolicy()}
                    >
                      <Save size={13} aria-hidden="true" />
                      保存策略
                    </Button>
                  </>
                ) : null}
              </Cluster>
            </InlineRow>

            {policyError ? (
              <Callout
                tone="danger"
                role="alert"
                actions={
                  <Button size="sm" onClick={() => void loadPolicy()}>
                    重试
                  </Button>
                }
              >
                {policyError}
              </Callout>
            ) : policyLoading || !policyDraft ? (
              <Stack gap="2">
                <Skeleton size="row" width="full" />
                <Skeleton size="row" width="80" />
              </Stack>
            ) : (
              <Stack gap="3">
                <div className="switch-grid-2">
                  <Toggle
                    checked={policyDraft.enabled}
                    onChange={(v) => setPolicyDraft({ ...policyDraft, enabled: v })}
                    label="启用智能洗版"
                    ariaLabel="启用智能洗版"
                  />
                  <Toggle
                    checked={policyDraft.auto_replace}
                    onChange={(v) => setPolicyDraft({ ...policyDraft, auto_replace: v })}
                    label="符合规则自动替换"
                    description="关闭时仅生成对比计划，需人工确认执行"
                    ariaLabel="符合规则自动替换"
                  />
                  <Toggle
                    checked={policyDraft.prefer_subtitle}
                    onChange={(v) => setPolicyDraft({ ...policyDraft, prefer_subtitle: v })}
                    label="中字优先"
                    description="同分辨率或高权重场景下优先保留中字版本"
                    ariaLabel="中字优先"
                  />
                  <Toggle
                    checked={policyDraft.link_strm_original}
                    onChange={(v) => setPolicyDraft({ ...policyDraft, link_strm_original: v })}
                    label="STRM 关联原文件保护"
                    description="防止替换 STRM 时误移底层源视频"
                    ariaLabel="STRM 关联原文件保护"
                  />
                </div>

                <div className="stitch-review-form-2">
                  <div className="kk-field">
                    <label className="t-label" htmlFor="replacement-quality-order">
                      画质优先级（高到低，逗号分隔）
                    </label>
                    <TagListInput
                      id="replacement-quality-order"
                      className="is-sm"
                      mono
                      uppercase
                      value={policyDraft.quality_order ?? []}
                      placeholder="8K, 4K, 2K, 1080P, 720P, SD"
                      onChange={(next) =>
                        setPolicyDraft({
                          ...policyDraft,
                          quality_order: next,
                        })
                      }
                    />
                  </div>
                  <label className="kk-field">
                    <span className="t-label">同画质体积增益阈值 (%)</span>
                    <input
                      type="number"
                      min={0}
                      max={500}
                      className="input is-sm mono tnum"
                      value={gainPctInput}
                      onChange={(e) => setGainPctInput(e.target.value)}
                      onBlur={() => {
                        const nextVal = parseGainPct(gainPctInput, policyDraft.min_size_gain_pct);
                        setGainPctInput(String(nextVal));
                        setPolicyDraft({ ...policyDraft, min_size_gain_pct: nextVal });
                      }}
                    />
                  </label>
                  <label className="kk-field">
                    <span className="t-label">洗版回收站目录</span>
                    <input
                      type="text"
                      className="input is-sm mono"
                      value={policyDraft.recycle_dir}
                      placeholder=".kurakeep_recycle"
                      onChange={(e) => setPolicyDraft({ ...policyDraft, recycle_dir: e.target.value })}
                    />
                  </label>
                  <label className="kk-field">
                    <span className="t-label">回收站保留天数</span>
                    <input
                      type="number"
                      min={1}
                      max={365}
                      className="input is-sm mono tnum"
                      value={retentionDaysInput}
                      onChange={(e) => setRetentionDaysInput(e.target.value)}
                      onBlur={() => {
                        const nextVal = parseRetentionDays(
                          retentionDaysInput,
                          policyDraft.retention_days,
                        );
                        setRetentionDaysInput(String(nextVal));
                        setPolicyDraft({ ...policyDraft, retention_days: nextVal });
                      }}
                    />
                  </label>
                </div>

                <div className="kk-field">
                  <label className="t-label" htmlFor="replacement-whitelist-numbers">
                    免洗版白名单番号（逗号分隔，命中后不自动替换）
                  </label>
                  <TagListInput
                    id="replacement-whitelist-numbers"
                    className="is-sm"
                    mono
                    uppercase
                    value={policyDraft.whitelist_numbers ?? []}
                    placeholder="SSIS-001, IPZZ-100"
                    onChange={(next) =>
                      setPolicyDraft({
                        ...policyDraft,
                        whitelist_numbers: next,
                      })
                    }
                  />
                </div>
              </Stack>
            )}
          </div>
        ) : null}

        <div className="gov-replace-grid">
          {/* 现有库内版本 */}
          <div className="gov-replace-col">
            <div className="u-flex u-items-center u-between u-gap-2 u-wrap">
              <strong className="t-section">现有版本（库内旧版）</strong>
              <Segmented<ExistingSourceMode>
                ariaLabel="现有版本来源"
                className="prism-seg-glass"
                value={existingMode}
                onChange={(m) => {
                  setExistingMode(m);
                  setPlan(null);
                }}
                options={[
                  { value: 'library', label: '媒体库条目' },
                  { value: 'manual', label: '手动 / 目录' },
                ]}
              />
            </div>

            {existingMode === 'library' ? (
              <Stack gap="2">
                <div className="u-flex u-items-center u-gap-2">
                  <SearchInput
                    size="sm"
                    className="u-flex-1"
                    inputClassName="u-w-full"
                    value={mediaQuery}
                    onChange={setMediaQuery}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
                        e.preventDefault();
                        void searchMediaItems(mediaQuery);
                      }
                    }}
                    onClear={() => {
                      setMediaQuery('');
                      void searchMediaItems('');
                    }}
                    placeholder="搜索媒体库番号或标题…"
                    aria-label="搜索媒体库现有版本"
                  />
                  <Button
                    size="sm"
                    loading={mediaSearching}
                    onClick={() => void searchMediaItems(mediaQuery)}
                  >
                    <Search size={13} aria-hidden="true" />
                    查找
                  </Button>
                </div>

                <label className="kk-field">
                  <span className="t-label">选择库内条目</span>
                  <select
                    className="input"
                    value={selectedMediaId}
                    aria-label="选择库内现有条目"
                    onChange={(e) => void handleSelectMediaItem(Number(e.target.value))}
                  >
                    <option value={0}>— 请选择媒体库条目 —</option>
                    {mediaResults.map((item) => (
                      <option key={item.id} value={item.id}>
                        #{item.id} · {item.number || '无番号'} · {item.quality_tier || '未知画质'}
                        {item.has_subtitle ? ' [中字]' : ''} · {item.title}
                      </option>
                    ))}
                  </select>
                </label>

                {loadingDetail ? (
                  <Skeleton size="row-lg" width="full" />
                ) : selectedMediaDetail ? (
                  <div className="kv u-gap-2 prism-wash-old">
                    <div className="u-flex u-items-start u-gap-3">
                      {(() => {
                        const artAsset =
                          selectedMediaDetail.assets.find(
                            (a) => a.kind === 'poster' && a.status === 'present',
                          ) ??
                          selectedMediaDetail.assets.find(
                            (a) => a.kind === 'thumb' && a.status === 'present',
                          );
                        if (!artAsset) return null;
                        return (
                          <OpticVeil mini className="prism-thumb-wrap">
                            <img
                              src={buildMediaArtworkUrl(
                                selectedMediaDetail.item.id,
                                artAsset.kind,
                                artAsset.updated_at,
                              )}
                              alt={selectedMediaDetail.item.title || selectedMediaDetail.item.number}
                              loading="lazy"
                            />
                          </OpticVeil>
                        );
                      })()}
                      <div className="u-flex-1 u-min-w-0 u-grid u-gap-2">
                        <InlineRow justify="between" wrap gap="2">
                          <Cluster gap="1">
                            <Badge variant="brand" className="mono">
                              {selectedMediaDetail.item.number || `#${selectedMediaDetail.item.id}`}
                            </Badge>
                            {selectedMediaDetail.item.quality_tier ? (
                              <Badge variant="ok">{selectedMediaDetail.item.quality_tier}</Badge>
                            ) : null}
                            {selectedMediaDetail.item.has_subtitle ? (
                              <Badge variant="ok">带字幕</Badge>
                            ) : null}
                          </Cluster>
                          <span className="t-meta mono tnum">
                            {formatBytes(selectedMediaDetail.item.file_size)}
                          </span>
                        </InlineRow>
                        <div className="t-item u-break-word">{selectedMediaDetail.item.title}</div>
                        <div className="t-meta mono u-break-all">
                          {selectedMediaDetail.item.target_dir || '—'}
                        </div>
                        <div className="t-meta">
                          已索引文件：{selectedMediaDetail.files.length} 个 · 附属资产：
                          {selectedMediaDetail.assets.filter((a) => a.status === 'present').length} 个
                        </div>
                      </div>
                    </div>
                  </div>
                ) : null}
              </Stack>
            ) : (
              <Stack gap="2">
                <div className="u-flex u-justify-end">
                  <Button size="sm" onClick={() => setPickerTarget('existing')}>
                    <FolderOpen size={13} aria-hidden="true" />
                    从存储目录导入
                  </Button>
                </div>
                <div className="stitch-review-form-2">
                  <label className="kk-field">
                    <span className="t-label">番号</span>
                    <input
                      type="text"
                      className="input mono"
                      value={existingNumber}
                      placeholder="如 SSIS-001"
                      onChange={(e) => {
                        setExistingNumber(e.target.value);
                        setPlan(null);
                      }}
                    />
                  </label>
                  <label className="kk-field">
                    <span className="t-label">产品 ID（选填）</span>
                    <input
                      type="text"
                      className="input mono"
                      value={existingProductId}
                      placeholder="可选"
                      onChange={(e) => {
                        setExistingProductId(e.target.value);
                        setPlan(null);
                      }}
                    />
                  </label>
                </div>
                <label className="kk-field">
                  <span className="t-label">现有所在目录</span>
                  <input
                    type="text"
                    className="input mono"
                    value={existingDir}
                    placeholder="/library/SSIS-001"
                    onChange={(e) => {
                      setExistingDir(e.target.value);
                      setPlan(null);
                    }}
                  />
                </label>
                {renderVideoFilesEditor(existingFiles, updateExistingFiles, '/library/SSIS-001')}
                <label className="kk-field">
                  <span className="t-label">附属资产路径（可选，每行一个 NFO/海报/字幕）</span>
                  <textarea
                    rows={2}
                    className="input mono"
                    value={existingAssetsRaw}
                    placeholder="/library/SSIS-001/poster.jpg"
                    onChange={(e) => {
                      setExistingAssetsRaw(e.target.value);
                      setPlan(null);
                    }}
                  />
                </label>
              </Stack>
            )}

            {/* STRM 原片安全校验参数 */}
            <div className="stitch-review-form-2">
              <label className="kk-field">
                <span className="t-label">STRM 文件路径（若涉及 STRM）</span>
                <input
                  type="text"
                  className="input mono"
                  value={existingStrmPath}
                  placeholder="/strm/SSIS-001/SSIS-001.strm"
                  onChange={(e) => {
                    setExistingStrmPath(e.target.value);
                    setPlan(null);
                  }}
                />
              </label>
              <label className="kk-field">
                <span className="t-label">STRM 指向的原片路径</span>
                <input
                  type="text"
                  className="input mono"
                  value={strmOriginalPath}
                  placeholder="/library/SSIS-001/SSIS-001-1080p.mp4"
                  onChange={(e) => {
                    setStrmOriginalPath(e.target.value);
                    setPlan(null);
                  }}
                />
              </label>
            </div>
          </div>

          {/* 待替换新版 */}
          <div className="gov-replace-col">
            <div className="u-flex u-items-center u-between u-gap-2 u-wrap">
              <strong className="t-section">新版本（待洗版候选）</strong>
              <Button size="sm" onClick={() => setPickerTarget('incoming')}>
                <FolderOpen size={13} aria-hidden="true" />
                从存储目录选取
              </Button>
            </div>

            <div className="stitch-review-form-2">
              <label className="kk-field">
                <span className="t-label">番号</span>
                <input
                  type="text"
                  className="input mono"
                  value={incomingNumber}
                  placeholder="如 SSIS-001"
                  onChange={(e) => {
                    setIncomingNumber(e.target.value);
                    setPlan(null);
                  }}
                />
              </label>
              <label className="kk-field">
                <span className="t-label">产品 ID（选填）</span>
                <input
                  type="text"
                  className="input mono"
                  value={incomingProductId}
                  placeholder="可选"
                  onChange={(e) => {
                    setIncomingProductId(e.target.value);
                    setPlan(null);
                  }}
                />
              </label>
            </div>

            <label className="kk-field">
              <span className="t-label">新版所在目录（选填）</span>
              <input
                type="text"
                className="input mono"
                value={incomingDir}
                placeholder="/inbox/SSIS-001-4K"
                onChange={(e) => {
                  setIncomingDir(e.target.value);
                  setPlan(null);
                }}
              />
            </label>

            {renderVideoFilesEditor(incomingFiles, updateIncomingFiles, '/inbox/SSIS-001-4K')}

            <label className="kk-field">
              <span className="t-label">新版附属资产路径（可选，每行一个）</span>
              <textarea
                rows={2}
                className="input mono"
                value={incomingAssetsRaw}
                placeholder="/inbox/SSIS-001-4K/SSIS-001.zh.srt"
                onChange={(e) => {
                  setIncomingAssetsRaw(e.target.value);
                  setPlan(null);
                }}
              />
            </label>

            <label className="kk-field">
              <span className="t-label">回收站基准目录（library_root，留空自动取现有目录上级）</span>
              <input
                type="text"
                className="input mono"
                value={libraryRoot}
                placeholder="/library"
                onChange={(e) => {
                  setLibraryRoot(e.target.value);
                  setPlan(null);
                }}
              />
            </label>
          </div>
        </div>

        <InlineRow justify="between" wrap gap="3" className="u-pt-3">
          <Toggle
            checked={forceReplace}
            onChange={(v) => {
              setForceReplace(v);
              setPlan(null);
            }}
            label="强制洗版 (force)"
            description="忽略画质、字幕、体积阈值与白名单比较（仍校验作品番号、分段完整性与 STRM 安全）"
            ariaLabel="强制洗版"
          />

          <Cluster gap="2">
            <Button
              variant="primary"
              loading={previewing}
              disabled={executing}
              data-testid="replacement-preview-btn"
              onClick={() => void handlePreview()}
            >
              <Sparkles size={14} aria-hidden="true" />
              洗版对比预览
            </Button>
            {plan?.decision === 'replace' ? (
              <Button
                variant="coral"
                loading={executing}
                data-testid="replacement-execute-btn"
                onClick={() => setConfirmExecuteOpen(true)}
              >
                <CheckCircle2 size={14} aria-hidden="true" />
                执行洗版（旧版移入回收站）
              </Button>
            ) : null}
          </Cluster>
        </InlineRow>

        {/* 预览决策结果 */}
        {plan ? (
          <Stack gap="3" className="u-pt-3 u-border-t" data-testid="replacement-plan-result">
            {(() => {
              const meta = decisionMeta(plan.decision);
              const sizeGain = formatSizeGain(plan.existing_score.size, plan.incoming_score.size);
              return (
                <>
                  <Callout
                    tone={meta.tone}
                    title={
                      <span className="u-inline-flex u-items-center u-gap-2 u-wrap">
                        <span>{meta.title}</span>
                        <span className="badge mono">{plan.number || '—'}</span>
                        <span className="badge mono">{meta.badge}</span>
                        {plan.forced ? <Badge variant="warn">已强制替换</Badge> : null}
                      </span>
                    }
                  >
                    <Stack gap="1">
                      {plan.reasons.map((r, i) => (
                        <div key={`${i}-${r}`}>{r}</div>
                      ))}
                      {plan.decision === 'keep' && !forceReplace ? (
                        <div className="t-meta">
                          提示：若确认要降级或覆盖，可开启「强制洗版」后重新预览。
                        </div>
                      ) : null}
                    </Stack>
                  </Callout>

                  {plan.warnings.length > 0 ? (
                    <Callout tone="warn" title="洗版注意事项">
                      <ul className="u-m-0 u-grid u-gap-1" style={{ paddingLeft: '1rem' }}>
                        {plan.warnings.map((w, i) => (
                          <li key={`${i}-${w}`}>{w}</li>
                        ))}
                      </ul>
                    </Callout>
                  ) : null}

                  <div className="gov-replace-score-grid">
                    <div className="kv u-gap-2 prism-wash-old">
                      <div className="u-flex u-items-center u-between">
                        <span className="t-label">OLD · 现有版本评分</span>
                        <Badge variant={plan.existing_score.has_subtitle ? 'ok' : 'neutral'}>
                          {plan.existing_score.has_subtitle ? '带字幕' : '无字幕'}
                        </Badge>
                      </div>
                      <Cluster gap="2">
                        <Badge variant="neutral" className="mono">
                          画质：{plan.existing_score.quality || '未知'} (Rank {plan.existing_score.rank})
                        </Badge>
                        <Badge variant="neutral" className="mono tnum">
                          体积：{formatBytes(plan.existing_score.size)}
                        </Badge>
                        <Badge variant="neutral" className="mono">
                          分段：{plan.existing_score.parts.join(', ') || '0'}
                        </Badge>
                      </Cluster>
                      <div className="t-meta mono u-break-all">
                        目录：{plan.existing.dir || '—'}
                      </div>
                    </div>

                    <div className="kv u-gap-2 prism-wash-new">
                      <div className="u-flex u-items-center u-between">
                        <span className="t-label">NEW · 新版本评分</span>
                        <Badge variant={plan.incoming_score.has_subtitle ? 'ok' : 'neutral'}>
                          {plan.incoming_score.has_subtitle ? '带字幕' : '无字幕'}
                        </Badge>
                      </div>
                      <Cluster gap="2">
                        <Badge variant="brand" className="mono">
                          画质：{plan.incoming_score.quality || '未知'} (Rank {plan.incoming_score.rank})
                        </Badge>
                        <Badge variant="ok" className="mono tnum">
                          体积：{formatBytes(plan.incoming_score.size)}（增益 {sizeGain}）
                        </Badge>
                        <Badge variant="neutral" className="mono">
                          分段：{plan.incoming_score.parts.join(', ') || '0'}
                        </Badge>
                      </Cluster>
                      <div className="t-meta mono u-break-all">
                        回收基准：{plan.recycle_root || '（未计划替换）'}
                      </div>
                    </div>
                  </div>

                  {/* STRM 检查 */}
                  <div className="notice-bar is-info">
                    <span>
                      STRM 原片校验：
                      {plan.strm_original
                        ? `已校验 STRM 原片 (${plan.strm_original})`
                        : plan.existing.strm_path
                          ? `已配置 STRM 路径 (${plan.existing.strm_path})`
                          : '无 STRM 关联文件'}
                    </span>
                  </div>

                  {/* Planned file steps */}
                  {plan.steps.length > 0 ? (
                    <Stack gap="2">
                      <span className="t-label">计划文件操作步骤 ({plan.steps.length})</span>
                      <TableWrap>
                        <table className="tbl">
                          <thead>
                            <tr>
                              <th>动作</th>
                              <th>类型</th>
                              <th>文件名</th>
                              <th>来源路径</th>
                              <th>目标 / 说明</th>
                            </tr>
                          </thead>
                          <tbody>
                            {plan.steps.map((st, idx) => {
                              const act = stepActionMeta(st.action);
                              return (
                                <tr key={`${st.action}-${st.from_path}-${idx}`}>
                                  <td>
                                    <Badge variant={act.variant}>{act.label}</Badge>
                                  </td>
                                  <td className="mono t-meta">
                                    {st.kind === 'video' ? '视频' : '资产'}
                                  </td>
                                  <td className="mono t-item">{st.name}</td>
                                  <td className="mono t-meta u-break-all">{st.from_path}</td>
                                  <td className="mono t-meta u-break-all">
                                    {st.to_dir || st.note || (st.action === 'recycle' ? plan.recycle_root : '—')}
                                  </td>
                                </tr>
                              );
                            })}
                          </tbody>
                        </table>
                      </TableWrap>
                    </Stack>
                  ) : null}
                </>
              );
            })()}
          </Stack>
        ) : null}
      </Panel>

      {/* 2. 洗版回收记录与一键恢复 */}
      <Panel
        title="洗版回收记录与一键恢复"
        className="crystal-lens"
        badge={<span className="badge tnum">{filteredRecords.length} 条</span>}
        actions={
          <Cluster gap="2">
            <Segmented<RecordStatusFilter>
              ariaLabel="按洗版状态筛选"
              className="prism-seg-glass"
              value={recordFilter}
              onChange={setRecordFilter}
              options={[
                { value: 'all', label: '全部' },
                { value: 'replaced', label: '可恢复' },
                { value: 'restored', label: '已恢复' },
                { value: 'purged', label: '已清理' },
              ]}
            />
            <SearchInput
              size="sm"
              className="u-ctl-md"
              inputClassName="u-w-full"
              value={recordQuery}
              onChange={setRecordQuery}
              placeholder="筛选番号或路径…"
              aria-label="筛选洗版记录"
            />
            <Button size="sm" loading={recordsLoading} onClick={() => void loadRecords(recordFilter)}>
              <RefreshCw size={13} aria-hidden="true" />
              刷新
            </Button>
          </Cluster>
        }
      >
        {recordsLoading && records.length === 0 ? (
          <Stack gap="2">
            <Skeleton size="lg" />
            <Skeleton size="lg" />
          </Stack>
        ) : filteredRecords.length === 0 ? (
          <EmptyState
            compact
            icon={<History size={20} />}
            title="暂无洗版记录"
            description="执行洗版后，旧版文件会安全移入回收目录并在此保留恢复清单。"
          />
        ) : (
          <Stack gap="3">
            {filteredRecords.map((rec) => {
              const st = recordStatusBadge(rec.status);
              const retention = formatRetention(rec.expires_at);
              const manifest = parseReplacementManifest(rec.reason);
              const isExpanded = expandedManifestIds.has(rec.id);
              const canRestore = rec.status === 'replaced';

              return (
                <div key={rec.id} className="kv u-gap-3" data-testid={`replacement-record-${rec.id}`}>
                  <InlineRow justify="between" wrap gap="2">
                    <Cluster gap="2">
                      <span className="badge mono tnum">#{rec.id}</span>
                      <span className="stitch-pill is-brand mono">{rec.number || '—'}</span>
                      <Badge variant={st.variant}>{st.label}</Badge>
                      {rec.status === 'replaced' ? (
                        <Badge variant={retention.variant}>{retention.text}</Badge>
                      ) : null}
                      {rec.restored_at > 0 ? (
                        <Badge variant="ok">恢复于 {formatShortTime(rec.restored_at)}</Badge>
                      ) : null}
                    </Cluster>

                    <Cluster gap="2">
                      <span className="t-meta mono tnum">{formatTimestamp(rec.created_at)}</span>
                      {canRestore ? (
                        <Button
                          size="sm"
                          variant="primary"
                          disabled={restoring}
                          data-testid={`replacement-restore-${rec.id}`}
                          onClick={() => setRestoreTarget(rec)}
                        >
                          <RotateCcw size={13} aria-hidden="true" />
                          一键恢复旧版
                        </Button>
                      ) : null}
                    </Cluster>
                  </InlineRow>

                  <div className="gov-replace-score-grid">
                    <div className="u-grid u-gap-1 prism-wash-old">
                      <span className="t-label">被替换旧版</span>
                      <Cluster gap="1">
                        <Badge variant="neutral">{rec.old_quality || '未知画质'}</Badge>
                        <Badge variant="neutral" className="mono tnum">
                          {formatBytes(rec.old_size)}
                        </Badge>
                      </Cluster>
                      <div className="t-meta mono u-break-all">{rec.old_path || '—'}</div>
                    </div>

                    <div className="u-grid u-gap-1 prism-wash-new">
                      <span className="t-label">当前新版</span>
                      <Cluster gap="1">
                        <Badge variant="brand">{rec.new_quality || '未知画质'}</Badge>
                        <Badge variant="ok" className="mono tnum">
                          {formatBytes(rec.new_size)}
                        </Badge>
                      </Cluster>
                      <div className="t-meta mono u-break-all">{rec.new_path || '—'}</div>
                    </div>
                  </div>

                  <div className="u-flex u-items-center u-between u-gap-2 u-wrap">
                    <span className="t-meta mono u-break-all">
                      回收目录：{rec.recycle_path || manifest?.recycle_dir || '—'}
                    </span>
                    <button
                      type="button"
                      className="stitch-link-btn"
                      onClick={() => toggleManifest(rec.id)}
                    >
                      {isExpanded ? <ChevronUp size={13} /> : <ChevronDown size={13} />}
                      {manifest
                        ? `回收清单 (${manifest.moves?.length ?? 0} 次移动)`
                        : '查看详情'}
                    </button>
                  </div>

                  {isExpanded ? (
                    <div className="stitch-rescrape-advanced">
                      {manifest ? (
                        <Stack gap="2">
                          {manifest.summary ? (
                            <div className="t-meta">摘要：{manifest.summary}</div>
                          ) : null}
                          {manifest.warnings && manifest.warnings.length > 0 ? (
                            <div className="t-meta u-warn">
                              <AlertTriangle size={12} aria-hidden="true" />{' '}
                              {manifest.warnings.join('；')}
                            </div>
                          ) : null}
                          {manifest.kept_assets && manifest.kept_assets.length > 0 ? (
                            <div className="t-meta mono u-break-all">
                              共用保留资产：{manifest.kept_assets.join('、')}
                            </div>
                          ) : null}
                          {manifest.moves && manifest.moves.length > 0 ? (
                            <div className="gov-replace-steps">
                              {manifest.moves.map((mv, i) => (
                                <div key={`${mv.orig_path}-${i}`} className="gov-replace-step-row">
                                  <Cluster gap="2">
                                    <Badge variant={mv.action === 'recycle' ? 'warn' : 'ok'}>
                                      {mv.action}
                                    </Badge>
                                    <span className="mono">{mv.name}</span>
                                  </Cluster>
                                  <span className="t-meta mono u-inline-flex u-items-center u-gap-1 u-break-all">
                                    {mv.orig_path}
                                    <ArrowRight size={12} aria-hidden="true" />
                                    {mv.dest_path}
                                  </span>
                                </div>
                              ))}
                            </div>
                          ) : null}
                        </Stack>
                      ) : (
                        <div className="t-meta mono u-break-all">{rec.reason || '无详细清单'}</div>
                      )}
                    </div>
                  ) : null}
                </div>
              );
            })}
          </Stack>
        )}
      </Panel>

      <StorageVersionPickerModal
        open={pickerTarget !== null}
        title={pickerTarget === 'existing' ? '从存储导入现有版本' : '从存储选择新版本文件'}
        onClose={() => setPickerTarget(null)}
        onPick={(picked) => {
          if (pickerTarget) applyStoragePick(pickerTarget, picked);
        }}
      />

      <ConfirmDialog
        open={confirmExecuteOpen}
        title="确认执行洗版替换"
        tone="warning"
        confirmLabel="确认洗版"
        busyLabel="正在执行洗版…"
        busy={executing}
        description={
          plan
            ? `将把「${plan.number}」的现有旧版安全移入回收目录 ${plan.recycle_root}（不删除文件），并将新版本移入 ${plan.existing.dir}。`
            : ''
        }
        onCancel={() => {
          if (!executing) setConfirmExecuteOpen(false);
        }}
        onConfirm={() => void handleExecute()}
      />

      <ConfirmDialog
        open={restoreTarget !== null}
        title="确认一键恢复旧版"
        tone="warning"
        confirmLabel="确认恢复旧版"
        busyLabel="正在恢复旧版…"
        busy={restoring}
        description={
          restoreTarget
            ? `将把当前已安装的「${restoreTarget.number}」新版文件移至回收暂存目录，并从 ${restoreTarget.recycle_path} 将原旧版文件完整还原回原路径。`
            : ''
        }
        onCancel={() => {
          if (!restoring) setRestoreTarget(null);
        }}
        onConfirm={() => void handleRestore()}
      />
    </div>
  );
}
