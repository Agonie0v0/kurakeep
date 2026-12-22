import { useEffect, useMemo, useState } from 'react';
import { CheckCircle2, FolderOpen, Play, Sparkles } from 'lucide-react';
import { DirPickerDialog } from '../../components/DirPickerDialog';
import { useToast } from '../../components/Toast';
import {
  Button,
  Cluster,
  ConfirmDialog,
  EmptyState,
  Panel,
  Stack,
  TableWrap,
} from '../../components/ui';
import { api } from '../../lib/api';
import { useCategories } from '../../lib/categories';
import type {
  PublicAppConfig,
  RewashExecuteResponse,
  RewashPreviewItem,
  RewashPreviewResponse,
} from '../../types/api';
import { getErrorMessage } from './shared';

const isActionableRewash = (item: RewashPreviewItem) =>
  !item.conflict &&
  (item.old_dir !== item.new_dir || (item.inner_video_changes ?? 0) > 0);

export function RewashTab() {
  const toast = useToast();
  const { categories } = useCategories();
  const [config, setConfig] = useState<PublicAppConfig | null>(null);
  const [dirRef, setDirRef] = useState('');
  const [pickerOpen, setPickerOpen] = useState(false);
  const [previewing, setPreviewing] = useState(false);
  const [preview, setPreview] = useState<RewashPreviewResponse | null>(null);
  const [selectedIds, setSelectedIds] = useState<Set<number>>(new Set());
  const [confirmOpen, setConfirmOpen] = useState(false);
  const [executing, setExecuting] = useState(false);
  const [execResult, setExecResult] = useState<RewashExecuteResponse | null>(null);

  useEffect(() => {
    void api
      .getConfig()
      .then((cfg) => {
        setConfig(cfg);
        const firstConfigured =
          cfg.categories?.find((c) => c.enabled && c.pipeline !== 'scrape' && c.library_dir)
            ?.library_dir ||
          cfg.categories?.find((c) => c.enabled && c.library_dir)?.library_dir ||
          cfg.cn_library ||
          cfg.jav_library ||
          '';
        setDirRef((prev) => prev || firstConfigured);
      })
      .catch(() => {});
  }, []);

  const actionableItems = useMemo<RewashPreviewItem[]>(
    () => (preview?.items ?? []).filter(isActionableRewash),
    [preview],
  );

  const selectedItems = useMemo(
    () => actionableItems.filter((it) => selectedIds.has(it.history_id)),
    [actionableItems, selectedIds],
  );

  const changeDirectory = (dir: string) => {
    setDirRef(dir);
    setPreview(null);
    setExecResult(null);
  };

  const handlePreview = async () => {
    setPreview(null);
    setPreviewing(true);
    setExecResult(null);
    try {
      const res = await api.previewRewash(dirRef.trim() || undefined);
      setPreview(res);
      const defaultIds = (res.items ?? [])
        .filter(isActionableRewash)
        .map((it) => it.history_id);
      setSelectedIds(new Set(defaultIds));

    } catch (err) {
      toast.error('批量重命名预览失败', getErrorMessage(err));
    } finally {
      setPreviewing(false);
    }
  };

  const handleExecute = async () => {
    if (selectedItems.length === 0) return;
    setExecuting(true);
    try {
      const res = await api.executeRewash({
        dir_ref: preview?.dir_ref || dirRef.trim() || undefined,
        items: selectedItems.map((it) => ({
          history_id: it.history_id,
          dir_id: it.dir_id,
          old_dir: it.old_dir,
          new_dir: it.new_dir,
        })),
      });
      setExecResult(res);
      setConfirmOpen(false);
      if (res.errors?.length > 0) {
        toast.warning(
          `批量重命名部分完成：重命名 ${res.renamed}，跳过 ${res.skipped}`,
          res.errors.slice(0, 2).join('；'),
        );
      } else {
        toast.success('批量重命名完成', `成功重命名 ${res.renamed} 项`);
      }
      setPreview(null);
    } catch (err) {
      toast.error('执行批量重命名失败', getErrorMessage(err));
    } finally {
      setExecuting(false);
    }
  };

  const toggleItem = (id: number) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const allSelected =
    actionableItems.length > 0 &&
    actionableItems.every((it) => selectedIds.has(it.history_id));

  return (
    <div className="stack" data-testid="gov-rewash-page">
      <Panel title="目标目录">
        <Cluster gap="2">
          <input
            type="text"
            className="input mono u-flex-wrap-item"
            value={dirRef}
            disabled={previewing || executing}
            onChange={(e) => changeDirectory(e.target.value)}
            placeholder="目录路径或 ID"
            aria-label="目标目录"
          />
          {(() => {
            const cfgCats = config?.categories ?? [];
            const quickLibs =
              cfgCats.length > 0
                ? cfgCats
                    .filter((c) => Boolean(c.library_dir))
                    .map((c) => ({
                      key: c.id,
                      label: `${c.name}库`,
                      dir: c.library_dir,
                    }))
                : [
                    config?.cn_library
                      ? { key: 'cn', label: `${categories.find((c) => c.id === 'cn')?.name || '国产'}库`, dir: config.cn_library }
                      : null,
                    config?.jav_library
                      ? { key: 'jav', label: `${categories.find((c) => c.id === 'jav')?.name || '日区'}库`, dir: config.jav_library }
                      : null,
                  ].filter((x): x is { key: string; label: string; dir: string } => Boolean(x));
            return quickLibs.map((lib) => (
              <Button key={lib.key} size="sm" disabled={previewing || executing} onClick={() => changeDirectory(lib.dir)}>
                {lib.label}
              </Button>
            ));
          })()}
          {config ? (
            <Button size="sm" disabled={previewing || executing} onClick={() => setPickerOpen(true)}>
              <FolderOpen size={14} aria-hidden="true" />
              选择目录
            </Button>
          ) : null}
          <Button
            variant="primary"
            loading={previewing}
            disabled={executing || !dirRef.trim()}
            onClick={() => void handlePreview()}
          >
            <Sparkles size={14} aria-hidden="true" />
            预览重命名
          </Button>
        </Cluster>

        {execResult ? (
          <div className={`notice-bar ${execResult.errors?.length ? '' : 'is-ok'}`}>
            <span>
              已重命名 {execResult.renamed} 项 · 跳过 {execResult.skipped} 项
              {execResult.errors?.length ? ` · 失败 ${execResult.errors.length} 项` : ''}
            </span>
          </div>
        ) : null}

        {preview ? (
          <>
            <Cluster gap="2">
              <span className="badge mono">{preview.dir_ref || '默认库'}</span>
              <span className="badge">共 {preview.total} 项</span>
              {actionableItems.length > 0 && (
                <Button variant="primary" disabled={selectedItems.length === 0 || executing} onClick={() => setConfirmOpen(true)}>
                  <Play size={14} />重命名所选 ({selectedItems.length})
                </Button>
              )}
              {preview.conflicts > 0 ? (
                <span className="badge b-warn">冲突跳过 {preview.conflicts} 项</span>
              ) : null}
            </Cluster>

            {preview.items.length === 0 ? (
              <EmptyState
                compact
                icon={<CheckCircle2 size={20} />}
                title="无需重命名"
              />
            ) : (
              <TableWrap>
                <table className="tbl">
                  <thead>
                    <tr>
                      <th className="u-col-check">
                        <input
                          type="checkbox"
                          checked={allSelected}
                          disabled={actionableItems.length === 0}
                          onChange={() =>
                            setSelectedIds(
                              allSelected
                                ? new Set()
                                : new Set(actionableItems.map((it) => it.history_id)),
                            )
                          }
                          aria-label="全选可重命名项"
                        />
                      </th>
                      <th>原目录 / 主视频</th>
                      <th>新清洗目录 / 主视频</th>
                      <th>状态与说明</th>
                    </tr>
                  </thead>
                  <tbody>
                    {preview.items.map((item) => {
                      const actionable = isActionableRewash(item);
                      const dirChanged = item.old_dir !== item.new_dir;
                      const innerChanges = item.inner_video_changes ?? 0;
                      const innerOnly = !dirChanged && innerChanges > 0;
                      return (
                        <tr key={`${item.history_id}-${item.dir_id}`}>
                          <td>
                            <input
                              type="checkbox"
                              checked={selectedIds.has(item.history_id)}
                              disabled={!actionable}
                              onChange={() => toggleItem(item.history_id)}
                              aria-label={`选择 ${item.old_dir}`}
                            />
                          </td>
                          <td>
                            <div className="mono t-meta u-break-all">
                              {item.old_dir}
                            </div>
                            {item.old_video ? (
                              <div className="t-meta mono">{item.old_video}</div>
                            ) : null}
                          </td>
                          <td>
                            <div
                              className={`mono t-item u-break-all ${
                                item.conflict
                                  ? 'u-warn'
                                  : dirChanged && actionable
                                    ? 'u-accent'
                                    : 'u-ink'
                              }`}
                            >
                              {item.new_dir}
                              {innerOnly ? (
                                <span className="t-meta">（目录名不变）</span>
                              ) : null}
                            </div>
                            {item.new_video ? (
                              <div
                                className={`t-meta mono ${
                                  actionable && item.new_video !== item.old_video
                                    ? 'u-accent'
                                    : ''
                                }`}
                              >
                                {item.new_video}
                              </div>
                            ) : null}
                          </td>
                          <td>
                            {item.conflict ? (
                              <Stack gap="1">
                                <span className="badge b-warn">冲突跳过</span>
                                {item.reason ? <span className="t-meta">{item.reason}</span> : null}
                              </Stack>
                            ) : actionable ? (
                              innerOnly ? (
                                <span className="badge b-accent">
                                  将重洗 {innerChanges} 个内嵌视频
                                </span>
                              ) : innerChanges > 0 ? (
                                <span className="badge b-accent">
                                  目录 + {innerChanges} 个视频
                                </span>
                              ) : (
                                <span className="badge b-accent">将重命名</span>
                              )
                            ) : (
                              <span className="badge">无变化</span>
                            )}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </TableWrap>
            )}
          </>
        ) : null}
      </Panel>

      {config ? (
        <DirPickerDialog
          open={pickerOpen}
          title="选择目标目录"
          initialRef={dirRef}
          backend={config.backend}
          onClose={() => setPickerOpen(false)}
          onSelect={changeDirectory}
        />
      ) : null}

      <ConfirmDialog
        open={confirmOpen}
        title="确认批量重命名"
        tone="warning"
        confirmLabel={`确认重命名 (${selectedItems.length})`}
        busyLabel="正在重命名…"
        busy={executing}
        description={`将同步重命名所选的 ${selectedItems.length} 项目录及其内部可清洗的视频、同干侧车、本地 STRM 与 NFO 标题，并更新入库索引。`}
        onCancel={() => {
          if (!executing) setConfirmOpen(false);
        }}
        onConfirm={() => void handleExecute()}
      />
    </div>
  );
}
