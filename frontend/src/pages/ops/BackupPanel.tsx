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
  ConfirmDialog,
  EmptyState,
  PageHeader,
  Panel,
  Segmented,
  Skeleton,
} from '../../components/ui';
import { api } from '../../lib/api';
import { formatBytes, formatTimestamp } from '../../lib/format';
import type { BackupItem, BackupsListResponse } from '../../types/api';

export interface BackupPanelProps {
  embedded?: boolean;
  onRefreshAll?: () => Promise<void>;
}

export function BackupPanel({ embedded = false, onRefreshAll }: BackupPanelProps) {
  const toast = useToast();
  const fileRef = useRef<HTMLInputElement>(null);

  const [data, setData] = useState<BackupsListResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [autoEnabled, setAutoEnabled] = useState(false);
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

  const loadBackups = useCallback(async () => {
    setLoading(true);
    try {
      const res = await api.listBackups();
      setData({
        ...res,
        items: Array.isArray(res.items) ? res.items : [],
      });
      setAutoEnabled(Boolean(res.enabled));
      setBackupHour(Number.isFinite(res.hour) ? res.hour : 3);
      setKeepCount(Number.isFinite(res.keep_count) && res.keep_count > 0 ? res.keep_count : 7);
    } catch (err) {
      toast.error('加载备份列表失败', err instanceof Error ? err.message : undefined);
    } finally {
      setLoading(false);
    }
  }, [toast]);

  useEffect(() => {
    void loadBackups();
  }, [loadBackups]);

  const handleSavePolicy = async () => {
    setSavingPolicy(true);
    try {
      await api.updateConfig({
        backup: {
          enabled: autoEnabled,
          hour: Math.min(23, Math.max(0, Math.floor(backupHour))),
          keep_count: Math.min(60, Math.max(1, Math.floor(keepCount))),
        },
      });
      toast.success('自动备份策略已保存');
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
      toast.success('一致性快照已创建', res.item?.name);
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
          ? `已留存保底备份：${res.pre_restore_backup}`
          : res.message,
      );
      setRestoreTarget(null);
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
        importMode === 'words_only' ? '词表已导入生效' : '全量配置已导入生效',
        res.pre_import_backup ? `已自动留存备份：${res.pre_import_backup}` : undefined,
      );
      setConfirmImport(false);
      setImportData(null);
      setImportFileName('');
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
    <div className="stack" data-testid="ops-backup-page">
      {!embedded ? (
        <PageHeader
          title="备份与配置迁移"
          meta={data?.backup_dir ? `备份目录：${data.backup_dir}` : undefined}
          actions={
            <Button variant="primary" loading={creating} onClick={() => void handleCreateBackup()}>
              <HardDriveDownload size={14} aria-hidden="true" />
              立即创建备份
            </Button>
          }
        />
      ) : (
        <div className="kk-bar">
          <span className="t-meta mono">
            {data?.backup_dir ? `备份目录：${data.backup_dir}` : 'SQLite 一致性快照与 JSON 配置迁移'}
          </span>
          <Button variant="primary" loading={creating} onClick={() => void handleCreateBackup()}>
            <HardDriveDownload size={14} aria-hidden="true" />
            立即创建备份
          </Button>
        </div>
      )}

      {/* 自动备份策略 */}
      <Panel
        title="SQLite 一致性自动备份策略"
        actions={
          <Button size="sm" variant="primary" loading={savingPolicy} onClick={() => void handleSavePolicy()}>
            <Save size={13} aria-hidden="true" />
            保存策略
          </Button>
        }
      >
        <div className="set-row" style={{ paddingTop: 0 }}>
          <div style={{ minWidth: 0 }}>
            <div className="t-item">启用每日定时一致性备份</div>
            <div className="t-meta">通过 VACUUM INTO 创建无锁一致快照，并按保留份数自动轮换旧快照</div>
          </div>
          <button
            type="button"
            role="switch"
            className="switch"
            aria-checked={autoEnabled}
            aria-label="启用每日定时一致性备份"
            onClick={() => setAutoEnabled((v) => !v)}
          >
            <i />
          </button>
        </div>

        <div className="field-grid">
          <label className="stack-sm" style={{ gap: '0.25rem' }}>
            <span className="t-label">每日执行时间（0–23 点）</span>
            <div style={{ display: 'flex', alignItems: 'center', gap: '0.5rem' }}>
              <input
                type="number"
                min={0}
                max={23}
                className="input tnum"
                style={{ width: '100%' }}
                value={backupHour}
                onChange={(e) => setBackupHour(Math.min(23, Math.max(0, Number(e.target.value) || 0)))}
              />
              <span className="t-meta" style={{ flexShrink: 0 }}>点</span>
            </div>
          </label>
          <label className="stack-sm" style={{ gap: '0.25rem' }}>
            <span className="t-label">最多保留份数</span>
            <div style={{ display: 'flex', alignItems: 'center', gap: '0.5rem' }}>
              <input
                type="number"
                min={1}
                max={60}
                className="input tnum"
                style={{ width: '100%' }}
                value={keepCount}
                onChange={(e) => setKeepCount(Math.min(60, Math.max(1, Number(e.target.value) || 7)))}
              />
              <span className="t-meta" style={{ flexShrink: 0 }}>份</span>
            </div>
          </label>
        </div>
      </Panel>

      {/* 快照列表 */}
      <Panel
        title="本地数据库快照"
        badge={<span className="badge tnum">{items.length} 份</span>}
        flush
      >
        {loading ? (
          <div className="panel-body">
            <Skeleton style={{ height: '3rem' }} />
            <Skeleton style={{ height: '3rem' }} />
          </div>
        ) : items.length === 0 ? (
          <div className="panel-body">
            <EmptyState
              compact
              icon={<Archive size={20} />}
              title="暂无本地备份快照"
              description="点击右上角「立即创建备份」，可在升级或批量操作前留存当前数据库的一致性副本。"
            />
          </div>
        ) : (
          <div className="list">
            {items.map((item) => (
              <div className="row" key={item.name}>
                <div className="row-main">
                  <div className="row-title" style={{ flexWrap: 'wrap' }}>
                    <span className="mono t-item">{item.name}</span>
                    <span className="badge mono tnum">{formatBytes(item.size)}</span>
                  </div>
                  <div className="t-meta mono tnum">创建时间：{formatTimestamp(item.created_at)}</div>
                </div>
                <div className="row-act">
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
      <Panel title="配置与词表 JSON 迁移">
        <div className="kv" style={{ gap: '0.625rem' }}>
          <div className="opt-row">
            <div>
              <div className="t-item">导出 JSON</div>
              <div className="t-meta">默认自动脱敏全部 Token、Cookie 与 API Key；也可仅导出三词表与黑名单用于分享</div>
            </div>
            <div className="row-act" style={{ flexWrap: 'wrap' }}>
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
                导出脱敏配置
              </a>
              <Button
                size="sm"
                className="btn-danger"
                onClick={() => setConfirmSecretExport(true)}
              >
                <ShieldAlert size={13} aria-hidden="true" />
                导出含凭据配置
              </Button>
            </div>
          </div>
        </div>

        <div className="kv" style={{ gap: '0.625rem' }}>
          <div className="opt-row">
            <div>
              <div className="t-item">导入 JSON</div>
              <div className="t-meta">导入前系统会自动创建一份 pre-import 保底备份，支持随时回退</div>
            </div>
            <Segmented<'words_only' | 'full'>
              ariaLabel="配置导入模式"
              value={importMode}
              onChange={setImportMode}
              options={[
                { value: 'words_only', label: '仅导入词表' },
                { value: 'full', label: '导入全量配置' },
              ]}
            />
          </div>

          <div style={{ display: 'flex', gap: '0.5rem', flexWrap: 'wrap', alignItems: 'center' }}>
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
                  确认导入 ({importMode === 'words_only' ? '仅词表' : '全量配置'})
                </Button>
              </>
            ) : (
              <span className="t-meta">未选择文件</span>
            )}
          </div>
          {importError ? (
            <div className="t-meta" style={{ color: 'var(--danger)' }} role="alert">
              {importError}
            </div>
          ) : null}
        </div>
      </Panel>

      <ConfirmDialog
        open={restoreTarget !== null}
        title="确认从快照恢复数据库"
        tone="danger"
        confirmLabel="确认安全恢复"
        busyLabel="正在恢复数据库…"
        busy={restoring}
        description={
          restoreTarget
            ? `将从「${restoreTarget.name}」恢复数据库。系统会先暂停整理引擎、校验快照完整性，并自动保留当前库为 pre-restore 备份后再原子替换。`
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
        description={`确定永久删除本地备份快照「${deleteTarget?.name ?? ''}」吗？`}
        onCancel={() => {
          if (!deleting) setDeleteTarget(null);
        }}
        onConfirm={() => void handleConfirmDelete()}
      />

      <ConfirmDialog
        open={confirmSecretExport}
        title="确认导出含明文凭据的配置"
        tone="warning"
        confirmLabel="我了解风险，继续下载"
        description={
          <span style={{ display: 'inline-flex', alignItems: 'flex-start', gap: '0.375rem' }}>
            <AlertTriangle size={16} aria-hidden="true" style={{ flexShrink: 0, marginTop: '0.125rem' }} />
            导出的 JSON 将包含 CD2 Token、115 Cookie、MetaTube Token、Telegram Bot Token、Emby API Key 等明文敏感凭据，仅用于私密迁移，切勿分享给他人。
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
            ? `将从「${importFileName}」导入三词表与来源黑名单（不会改动存储与凭据），导入前自动创建 pre-import 备份。`
            : `将从「${importFileName}」导入全量配置（脱敏字段保持原值），导入前自动创建 pre-import 备份。`
        }
        onCancel={() => {
          if (!importing) setConfirmImport(false);
        }}
        onConfirm={() => void handleConfirmImport()}
      />
    </div>
  );
}
