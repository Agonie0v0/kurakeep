import { useCallback, useEffect, useRef, useState } from 'react';
import {
  AlertTriangle,
  Archive,
  Download,
  FileJson,
  HardDriveDownload,
  RotateCcw,
  Save,
  ShieldAlert,
  Trash2,
  Upload,
} from 'lucide-react';
import { useToast } from '../../components/Toast';
import {
  Button,
  Cluster,
  ConfirmDialog,
  EmptyState,
  FloatingSaveBar,
  PageHeader,
  Panel,
  Segmented,
  Skeleton,
} from '../../components/ui';
import { api } from '../../lib/api';
import { notifyConfigUpdated } from '../../lib/configSync';
import { formatBytes, formatTimestamp } from '../../lib/format';
import type { BackupItem, BackupsListResponse, RegisterDirtyGuard } from '../../types/api';
import { NumberUnit } from '../settings/fields';

export interface BackupPanelProps {
  embedded?: boolean;
  onRefreshAll?: () => Promise<void>;
  registerDirtyGuard?: RegisterDirtyGuard;
}

export function BackupPanel({ embedded = false, onRefreshAll, registerDirtyGuard }: BackupPanelProps) {
  const toast = useToast();
  const fileRef = useRef<HTMLInputElement>(null);

  const [data, setData] = useState<BackupsListResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [autoEnabled, setAutoEnabled] = useState(true);
  const [backupHour, setBackupHour] = useState(3);
  const [keepCount, setKeepCount] = useState(7);
  const [savingPolicy, setSavingPolicy] = useState(false);
  const [creating, setCreating] = useState(false);

  const [restoreTarget, setRestoreTarget] = useState<BackupItem | null>(null);
  const [restoring, setRestoring] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<BackupItem | null>(null);
  const [deleting, setDeleting] = useState(false);

  const [confirmSecretExport, setConfirmSecretExport] = useState(false);

  const [importMode, setImportMode] = useState<'words_only' | 'full'>('words_only');
  const [importFileName, setImportFileName] = useState('');
  const [importData, setImportData] = useState<unknown>(null);
  const [importError, setImportError] = useState('');
  const [confirmImport, setConfirmImport] = useState(false);
  const [importing, setImporting] = useState(false);
  const baselinePolicyRef = useRef<{ enabled: boolean; hour: number; keep_count: number } | null>(null);
  const policyDirty = Boolean(
    baselinePolicyRef.current &&
      (autoEnabled !== baselinePolicyRef.current.enabled ||
        backupHour !== baselinePolicyRef.current.hour ||
        keepCount !== baselinePolicyRef.current.keep_count),
  );
  const policyDirtyRef = useRef(policyDirty);
  policyDirtyRef.current = policyDirty;

  useEffect(() => {
    return registerDirtyGuard?.('ops:backup', () => policyDirtyRef.current);
  }, [registerDirtyGuard]);

  const loadBackups = useCallback(async () => {
    setLoading(true);
    try {
      const res = await api.listBackups();
      setData({
        ...res,
        items: Array.isArray(res.items) ? res.items : [],
      });
      const nextEnabled = typeof res.enabled === 'boolean' ? res.enabled : true;
      const nextHour = Number.isFinite(res.hour) ? res.hour : 3;
      const nextKeep = Number.isFinite(res.keep_count) && res.keep_count > 0 ? res.keep_count : 7;
      setAutoEnabled(nextEnabled);
      setBackupHour(nextHour);
      setKeepCount(nextKeep);
      baselinePolicyRef.current = {
        enabled: nextEnabled,
        hour: nextHour,
        keep_count: nextKeep,
      };
    } catch (err) {
      toast.error('加载备份列表失败', err instanceof Error ? err.message : undefined);
    } finally {
      setLoading(false);
    }
  }, [toast]);

  useEffect(() => {
    void loadBackups();
  }, [loadBackups]);

  const handleDiscardPolicy = () => {
    const base = baselinePolicyRef.current;
    if (!base) return;
    setAutoEnabled(base.enabled);
    setBackupHour(base.hour);
    setKeepCount(base.keep_count);
  };

  const handleSavePolicy = async () => {
    setSavingPolicy(true);
    const nextPolicy = {
      enabled: autoEnabled,
      hour: Math.min(23, Math.max(0, Math.floor(backupHour))),
      keep_count: Math.min(60, Math.max(1, Math.floor(keepCount))),
    };
    try {
      await api.updateConfig({
        backup: nextPolicy,
      });
      baselinePolicyRef.current = nextPolicy;
      notifyConfigUpdated('backup');
      toast.success('自动备份已保存');
      await loadBackups();
    } catch (err) {
      toast.error('保存备份策略失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSavingPolicy(false);
    }
  };

  const handleCreateBackup = async () => {
    setCreating(true);
    try {
      const res = await api.createBackup();
      toast.success('备份已创建', res.item?.name);
      await loadBackups();
    } catch (err) {
      toast.error('创建备份失败', err instanceof Error ? err.message : undefined);
    } finally {
      setCreating(false);
    }
  };

  const handleConfirmRestore = async () => {
    if (!restoreTarget) return;
    setRestoring(true);
    try {
      const res = await api.restoreBackup(restoreTarget.name);
      toast.success(
        '数据库已安全恢复',
        res.pre_restore_backup
          ? `已自动备份：${res.pre_restore_backup}`
          : res.message,
      );
      setRestoreTarget(null);
      notifyConfigUpdated('backup');
      await loadBackups();
      await onRefreshAll?.();
    } catch (err) {
      toast.error('恢复备份失败', err instanceof Error ? err.message : undefined);
    } finally {
      setRestoring(false);
    }
  };

  const handleConfirmDelete = async () => {
    if (!deleteTarget) return;
    setDeleting(true);
    try {
      await api.deleteBackup(deleteTarget.name);
      toast.success('备份文件已删除', deleteTarget.name);
      setDeleteTarget(null);
      await loadBackups();
    } catch (err) {
      toast.error('删除备份失败', err instanceof Error ? err.message : undefined);
    } finally {
      setDeleting(false);
    }
  };

  const handleTriggerSecretExport = () => {
    const link = document.createElement('a');
    link.href = api.exportConfigUrl('all', true);
    link.download = 'kurakeep-config-with-secrets.json';
    link.click();
    setConfirmSecretExport(false);
    toast.warning('已开始下载含明文凭据的配置文件', '请妥善保管，切勿上传公开仓库');
  };

  const handlePickImportFile = async (file: File | undefined) => {
    setImportError('');
    setImportData(null);
    setImportFileName('');
    if (!file) return;
    try {
      const text = await file.text();
      const parsed = JSON.parse(text);
      if (!parsed || typeof parsed !== 'object') {
        setImportError('JSON 根结构必须是对象');
        return;
      }
      setImportFileName(file.name);
      setImportData(parsed);
    } catch (err) {
      setImportError(
        err instanceof Error ? `JSON 解析失败：${err.message}` : '无法解析所选文件',
      );
    } finally {
      if (fileRef.current) fileRef.current.value = '';
    }
  };

  const handleConfirmImport = async () => {
    if (!importData) return;
    setImporting(true);
    try {
      const res = await api.importConfig(importMode, importData);
      toast.success(
        importMode === 'words_only' ? '词表已导入生效' : '全部配置已导入生效',
        res.pre_import_backup ? `已自动留存备份：${res.pre_import_backup}` : undefined,
      );
      setConfirmImport(false);
      setImportData(null);
      setImportFileName('');
      notifyConfigUpdated('backup');
      await loadBackups();
      await onRefreshAll?.();
    } catch (err) {
      toast.error('导入配置失败', err instanceof Error ? err.message : undefined);
    } finally {
      setImporting(false);
    }
  };

  const items = data?.items ?? [];

  return (
    <div
      className={`stack prism-reading-shell${policyDirty ? ' is-dirty' : ''}`}
      data-testid="ops-backup-page"
    >
      {!embedded ? (
        <PageHeader
          title="备份与恢复"
          meta={data?.backup_dir ? `备份目录：${data.backup_dir}` : undefined}
          actions={
            <Button variant="primary" loading={creating} onClick={() => void handleCreateBackup()}>
              <HardDriveDownload size={14} aria-hidden="true" />
              立即备份
            </Button>
          }
        />
      ) : (
        <div className="kk-bar">
          <span className="t-meta mono u-break-all">
            {data?.backup_dir ? `备份目录：${data.backup_dir}` : ''}
          </span>
          <Button variant="primary" loading={creating} onClick={() => void handleCreateBackup()}>
            <HardDriveDownload size={14} aria-hidden="true" />
            立即备份
          </Button>
        </div>
      )}

      {/* 自动备份 */}
      <Panel
        title="自动备份"
        className="crystal-lens"
        badge={policyDirty ? <span className="badge b-warn">未保存</span> : undefined}
      >
        <div className="set-row u-pt-0">
          <div className="u-min-w-0">
            <div className="t-item">每天备份</div>
          </div>
          <button
            type="button"
            role="switch"
            className="switch"
            aria-checked={autoEnabled}
            aria-label="每天备份"
            onClick={() => setAutoEnabled((v) => !v)}
          >
            <i />
          </button>
        </div>

        <div className="field-grid">
          <label className="stack-sm u-gap-1" htmlFor="backup-policy-hour">
            <span className="t-label">备份时间</span>
            <NumberUnit
              id="backup-policy-hour"
              min={0}
              max={23}
              fallback={3}
              value={backupHour}
              unit="点"
              onChange={(v) => setBackupHour(Math.min(23, Math.max(0, Math.floor(v))))}
            />
          </label>
          <label className="stack-sm u-gap-1" htmlFor="backup-policy-keep">
            <span className="t-label">保留份数</span>
            <NumberUnit
              id="backup-policy-keep"
              min={1}
              max={60}
              fallback={7}
              value={keepCount}
              unit="份"
              onChange={(v) => setKeepCount(Math.min(60, Math.max(1, Math.floor(v))))}
            />
          </label>
        </div>
      </Panel>

      {/* 快照列表 */}
      <Panel
        title="数据库备份"
        className="crystal-lens"
        badge={<span className="badge tnum">{items.length} 份</span>}
        flush
      >
        {loading ? (
          <div className="panel-body">
            <Skeleton size="row-lg" />
            <Skeleton size="row-lg" />
          </div>
        ) : items.length === 0 ? (
          <div className="panel-body">
            <EmptyState
              compact
              icon={<Archive size={20} />}
              title="暂无备份"
            />
          </div>
        ) : (
          <div className="list">
            {items.map((item) => (
              <div className="row" key={item.name}>
                <div className="row-main">
                  <div className="row-title u-wrap">
                    <span className="mono t-item u-break-all">{item.name}</span>
                    <span className="badge mono tnum">{formatBytes(item.size)}</span>
                  </div>
                  <div className="t-meta mono tnum">创建时间：{formatTimestamp(item.created_at)}</div>
                </div>
                <div className="row-act u-wrap">
                  <a
                    className="btn btn-sm"
                    href={api.backupDownloadUrl(item.name)}
                    download={item.name}
                  >
                    <Download size={13} aria-hidden="true" />
                    下载
                  </a>
                  <Button
                    size="sm"
                    className="btn-danger"
                    onClick={() => setRestoreTarget(item)}
                  >
                    <RotateCcw size={13} aria-hidden="true" />
                    恢复
                  </Button>
                  <Button
                    size="sm"
                    variant="ghost"
                    aria-label={`删除 ${item.name}`}
                    onClick={() => setDeleteTarget(item)}
                  >
                    <Trash2 size={13} aria-hidden="true" />
                  </Button>
                </div>
              </div>
            ))}
          </div>
        )}
      </Panel>

      {/* JSON 配置迁移 */}
      <Panel title="配置和词表" className="crystal-lens">
        <div className="kv u-gap-3">
          <div className="opt-row">
            <div>
              <div className="t-item">导出 JSON</div>
            </div>
            <div className="row-act u-wrap">
              <a
                className="btn btn-sm"
                href={api.exportConfigUrl('words', false)}
                download="kurakeep-words.json"
              >
                <FileJson size={13} aria-hidden="true" />
                仅导出词表
              </a>
              <a
                className="btn btn-sm"
                href={api.exportConfigUrl('all', false)}
                download="kurakeep-config-redacted.json"
              >
                <Download size={13} aria-hidden="true" />
                导出配置（隐藏密钥）
              </a>
              <Button
                size="sm"
                className="btn-danger"
                onClick={() => setConfirmSecretExport(true)}
              >
                <ShieldAlert size={13} aria-hidden="true" />
                导出配置（含密钥）
              </Button>
            </div>
          </div>
        </div>

        <div className="kv u-gap-3">
          <div className="opt-row">
            <div>
              <div className="t-item">导入 JSON</div>
            </div>
            <Segmented<'words_only' | 'full'>
              ariaLabel="配置导入模式"
              className="prism-seg-glass"
              value={importMode}
              onChange={setImportMode}
              options={[
                { value: 'words_only', label: '仅导入词表' },
                { value: 'full', label: '导入全部配置' },
              ]}
            />
          </div>

          <Cluster gap="2">
            <input
              ref={fileRef}
              type="file"
              accept="application/json,.json"
              hidden
              onChange={(e) => void handlePickImportFile(e.target.files?.[0])}
            />
            <Button size="sm" onClick={() => fileRef.current?.click()}>
              <Upload size={13} aria-hidden="true" />
              选择 JSON 文件
            </Button>
            {importFileName ? (
              <>
                <span className="badge b-accent mono">{importFileName}</span>
                <Button
                  size="sm"
                  variant="primary"
                  onClick={() => setConfirmImport(true)}
                >
                  确认导入 ({importMode === 'words_only' ? '仅词表' : '全部配置'})
                </Button>
              </>
            ) : (
              <span className="t-meta">未选择文件</span>
            )}
          </Cluster>
          {importError ? (
            <div className="t-meta u-danger" role="alert">
              {importError}
            </div>
          ) : null}
        </div>
      </Panel>

      <ConfirmDialog
        open={restoreTarget !== null}
        title="恢复数据库？"
        tone="danger"
        confirmLabel="确认安全恢复"
        busyLabel="正在恢复数据库…"
        busy={restoring}
        description={
          restoreTarget
            ? `将从「${restoreTarget.name}」恢复数据库。恢复前会暂停整理并备份当前数据。`
            : ''
        }
        onCancel={() => {
          if (!restoring) setRestoreTarget(null);
        }}
        onConfirm={() => void handleConfirmRestore()}
      />

      <ConfirmDialog
        open={deleteTarget !== null}
        title="确认删除备份文件"
        tone="danger"
        confirmLabel="确认删除"
        busyLabel="正在删除…"
        busy={deleting}
        description={`确定永久删除备份文件「${deleteTarget?.name ?? ''}」吗？`}
        onCancel={() => {
          if (!deleting) setDeleteTarget(null);
        }}
        onConfirm={() => void handleConfirmDelete()}
      />

      <ConfirmDialog
        open={confirmSecretExport}
        title="导出含密钥的配置？"
        tone="warning"
        confirmLabel="继续下载"
        description={
          <span className="u-inline-flex u-items-start u-gap-2">
            <span className="kk-callout-icon" aria-hidden="true">
              <AlertTriangle size={16} />
            </span>
            <span>文件含明文登录凭据和 API 密钥。请妥善保管，切勿分享。</span>
          </span>
        }
        onCancel={() => setConfirmSecretExport(false)}
        onConfirm={handleTriggerSecretExport}
      />

      <ConfirmDialog
        open={confirmImport}
        title="确认导入 JSON 配置"
        tone="warning"
        confirmLabel="确认导入"
        busyLabel="正在导入…"
        busy={importing}
        description={
          importMode === 'words_only'
            ? `将从「${importFileName}」导入词表与来源黑名单（不会改动存储与凭据），导入前会自动备份。`
            : `将从「${importFileName}」导入全部配置（脱敏字段保持原值），导入前会自动备份。`
        }
        onCancel={() => {
          if (!importing) setConfirmImport(false);
        }}
        onConfirm={() => void handleConfirmImport()}
      />
      <FloatingSaveBar
        open={policyDirty}
        label="自动备份策略有未保存更改"
        ariaLabel="自动备份策略未保存更改"
      >
        <Button
          size="sm"
          variant="secondary"
          disabled={savingPolicy}
          onClick={handleDiscardPolicy}
        >
          <RotateCcw size={14} aria-hidden="true" />
          撤销更改
        </Button>
        <Button
          size="sm"
          variant="primary"
          loading={savingPolicy}
          onClick={() => void handleSavePolicy()}
        >
          <Save size={14} aria-hidden="true" />
          保存策略
        </Button>
      </FloatingSaveBar>
    </div>
  );
}
