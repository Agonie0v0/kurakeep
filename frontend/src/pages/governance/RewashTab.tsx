import { Fragment, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Folder,
  FolderOpen,
  Play,
  Search,
  Sparkles,
  X,
} from 'lucide-react';
import { DirPickerDialog } from '../../components/DirPickerDialog';
import { InlineTaskProgress, useBgTask } from '../../components/InlineTaskProgress';
import { useToast } from '../../components/Toast';
import {
  Button,
  Cluster,
  ConfirmDialog,
  EmptyState,
  InlineRow,
  Panel,
  Stack,
  TableWrap,
} from '../../components/ui';
import { api } from '../../lib/api';
import { useCategories } from '../../lib/categories';
import type {
  PublicAppConfig,
  RewashPreviewFile,
  RewashPreviewItem,
  RewashPreviewResponse,
} from '../../types/api';
import { getErrorMessage } from './shared';

const isActionableRewash = (item: RewashPreviewItem) =>
  !item.conflict &&
  (item.old_dir !== item.new_dir || (item.inner_video_changes ?? 0) > 0);

const getRowKey = (item: RewashPreviewItem) => `${item.history_id}-${item.dir_id}`;

function RewashFilesDetail({
  files,
  dirLabel,
}: {
  files: RewashPreviewFile[];
  dirLabel: string;
}) {
  const [query, setQuery] = useState('');
  const trimmedQuery = query.trim().toLowerCase();

  const filteredFiles = useMemo(() => {
    if (!trimmedQuery) return files;
    return files.filter((f) => {
      const sub = (f.rel_sub_dir || '').trim();
      const subLabel = sub ? sub : '根目录';
      return (
        f.old_name.toLowerCase().includes(trimmedQuery) ||
        f.new_name.toLowerCase().includes(trimmedQuery) ||
        subLabel.toLowerCase().includes(trimmedQuery)
      );
    });
  }, [files, trimmedQuery]);

  const hasSubDirs = useMemo(
    () => files.some((f) => Boolean(f.rel_sub_dir?.trim())),
    [files],
  );

  const groups = useMemo(() => {
    const map = new Map<string, RewashPreviewFile[]>();
    for (const file of filteredFiles) {
      const key = (file.rel_sub_dir || '').trim();
      const list = map.get(key);
      if (list) list.push(file);
      else map.set(key, [file]);
    }
    return Array.from(map.entries());
  }, [filteredFiles]);

  const showSearch = files.length > 8;

  return (
    <Stack gap="2">
      <InlineRow justify="between" wrap gap="2">
        {showSearch ? (
          <div
            className="u-inline-flex u-items-center u-gap-2"
            style={{ flex: '1 1 260px', maxWidth: 420, position: 'relative' }}
          >
            <Search
              size={14}
              aria-hidden="true"
              style={{
                position: 'absolute',
                left: 10,
                pointerEvents: 'none',
                opacity: 0.6,
              }}
            />
            <input
              type="text"
              className="input"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={`搜索「${dirLabel}」内的原文件名、新文件名或子目录…`}
              aria-label={`搜索 ${dirLabel} 内的待重命名文件`}
              style={{
                width: '100%',
                paddingLeft: 30,
                paddingRight: query ? 28 : 10,
              }}
            />
            {query ? (
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                aria-label="清除搜索"
                onClick={() => setQuery('')}
                style={{
                  position: 'absolute',
                  right: 2,
                  padding: '2px 6px',
                  minHeight: 0,
                }}
              >
                <X size={13} aria-hidden="true" />
              </button>
            ) : null}
          </div>
        ) : (
          <span className="t-meta" style={{ fontWeight: 500 }}>
            待重命名文件明细
          </span>
        )}
        <span className="t-meta tnum">
          {trimmedQuery
            ? `显示 ${filteredFiles.length} / ${files.length} 个文件`
            : `共 ${files.length} 个文件`}
        </span>
      </InlineRow>

      {filteredFiles.length === 0 ? (
        <div
          className="t-meta"
          style={{
            padding: '14px 12px',
            textAlign: 'center',
            borderRadius: 'var(--r-sm)',
            background: 'var(--surface-1, rgba(0,0,0,0.02))',
          }}
        >
          未找到匹配「{query.trim()}」的文件
        </div>
      ) : (
        <div
          style={{
            maxHeight: 340,
            overflowY: 'auto',
            borderRadius: 'var(--r-sm)',
            border: '1px solid var(--border, rgba(128,128,128,0.18))',
            background: 'var(--surface-1, transparent)',
          }}
        >
          {groups.map(([subDir, groupFiles], groupIdx) => {
            const showGroupHeader = hasSubDirs || groups.length > 1;
            return (
              <div
                key={subDir || '__root__'}
                style={{
                  borderTop:
                    groupIdx > 0
                      ? '1px solid var(--border, rgba(128,128,128,0.16))'
                      : undefined,
                }}
              >
                {showGroupHeader ? (
                  <div
                    className="t-meta"
                    style={{
                      padding: '6px 10px',
                      fontWeight: 600,
                      background: 'var(--surface-2, rgba(128,128,128,0.06))',
                      borderBottom:
                        '1px solid var(--border, rgba(128,128,128,0.12))',
                      display: 'flex',
                      alignItems: 'center',
                      justifyContent: 'space-between',
                      gap: 8,
                    }}
                  >
                    <span className="mono u-break-all">
                      {subDir ? `📁 ${subDir}` : '根目录'}
                    </span>
                    <span className="tnum" style={{ fontWeight: 400, opacity: 0.8 }}>
                      {groupFiles.length} 个文件
                    </span>
                  </div>
                ) : null}

                <div>
                  {groupFiles.map((file, idx) => (
                    <div
                      key={`${subDir}-${file.old_name}-${file.new_name}-${idx}`}
                      style={{
                        display: 'grid',
                        gridTemplateColumns: 'minmax(0, 1fr) auto minmax(0, 1fr)',
                        alignItems: 'baseline',
                        gap: '6px 10px',
                        padding: '6px 10px',
                        borderTop:
                          idx > 0
                            ? '1px dashed var(--border, rgba(128,128,128,0.14))'
                            : undefined,
                      }}
                    >
                      <span className="mono t-meta u-break-all" title={file.old_name}>
                        {file.old_name}
                      </span>
                      <span
                        className="t-meta"
                        aria-hidden="true"
                        style={{ opacity: 0.55, userSelect: 'none' }}
                      >
                        →
                      </span>
                      <span
                        className="mono t-meta u-accent u-break-all"
                        title={file.new_name}
                      >
                        {file.new_name}
                      </span>
                    </div>
                  ))}
                </div>
              </div>
            );
          })}
        </div>
      )}
    </Stack>
  );
}

export function RewashTab() {
  const toast = useToast();
  const { categories } = useCategories();
  const [config, setConfig] = useState<PublicAppConfig | null>(null);
  const [dirRef, setDirRef] = useState('');
  const [pickerOpen, setPickerOpen] = useState(false);
  const [previewing, setPreviewing] = useState(false);
  const [preview, setPreview] = useState<RewashPreviewResponse | null>(null);
  const [selectedIds, setSelectedIds] = useState<Set<number>>(new Set());
  const [expandedKeys, setExpandedKeys] = useState<Set<string>>(new Set());
  const [confirmOpen, setConfirmOpen] = useState(false);
  const [starting, setStarting] = useState(false);

  const hasPreviewRef = useRef(false);
  hasPreviewRef.current = Boolean(preview);
  const dirRefRef = useRef('');
  dirRefRef.current = dirRef;
  const handlePreviewRef = useRef<() => Promise<void>>(async () => {});

  const bgTask = useBgTask('rewash', {
    onFinished: (snap) => {
      if (snap.status === 'failed') {
        toast.error('二次洗版失败', snap.message || snap.errors?.[0]);
      } else if (snap.status === 'cancelled') {
        toast.warning('二次洗版已停止', snap.message || `已完成 ${snap.succeeded} 项`);
      } else if (snap.failed > 0 || (snap.errors?.length ?? 0) > 0) {
        toast.warning(
          '二次洗版部分完成',
          snap.message || `成功 ${snap.succeeded}，失败 ${snap.failed}`,
        );
      } else {
        toast.success(
          '二次洗版完成',
          snap.message || `成功重命名 ${snap.succeeded} 项`,
        );
      }
      if (hasPreviewRef.current && dirRefRef.current.trim()) {
        void handlePreviewRef.current();
      } else {
        setSelectedIds(new Set());
      }
    },
  });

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

  const expandableKeys = useMemo(
    () =>
      (preview?.items ?? [])
        .filter((it) => (it.files?.length ?? 0) > 0)
        .map(getRowKey),
    [preview],
  );

  const allExpanded =
    expandableKeys.length > 0 && expandableKeys.every((k) => expandedKeys.has(k));
  const anyExpanded = expandableKeys.some((k) => expandedKeys.has(k));

  const changeDirectory = (dir: string) => {
    setDirRef(dir);
    setPreview(null);
    setExpandedKeys(new Set());
  };

  const handlePreview = useCallback(async () => {
    const target = dirRefRef.current.trim();
    setPreview(null);
    setExpandedKeys(new Set());
    setPreviewing(true);
    try {
      const res = await api.previewRewash(target || undefined);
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
  }, [toast]);

  handlePreviewRef.current = handlePreview;

  const handleExecute = async () => {
    if (selectedItems.length === 0 || starting || bgTask.running) return;
    setStarting(true);
    try {
      const snap = await api.startRewash({
        dir_ref: preview?.dir_ref || dirRef.trim() || undefined,
        items: selectedItems.map((it) => ({
          history_id: it.history_id,
          dir_id: it.dir_id,
          old_dir: it.old_dir,
          new_dir: it.new_dir,
        })),
      });
      setConfirmOpen(false);
      bgTask.adopt(snap);
      toast.info('已启动后台二次洗版', '可在当前页面查看进度，或自由切换其他页面');
    } catch (err) {
      toast.error('启动批量重命名失败', getErrorMessage(err));
    } finally {
      setStarting(false);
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

  const toggleExpanded = (key: string) => {
    setExpandedKeys((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  };

  const expandAll = () => setExpandedKeys(new Set(expandableKeys));
  const collapseAll = () => setExpandedKeys(new Set());

  const allSelected =
    actionableItems.length > 0 &&
    actionableItems.every((it) => selectedIds.has(it.history_id));

  return (
    <div className="stack" data-testid="gov-rewash-page">
      <Panel title="目标目录">
        <InlineTaskProgress
          task={bgTask.task}
          cancelling={bgTask.cancelling}
          onCancel={() => void bgTask.cancel()}
          onDismiss={() => void bgTask.dismiss()}
          unitLabel="个文件"
          subUnitLabel="个目录"
          extraActions={
            !bgTask.running ? (
              <Button
                size="sm"
                variant="secondary"
                disabled={previewing || !dirRef.trim()}
                onClick={() => void handlePreview()}
              >
                重新预览
              </Button>
            ) : null
          }
        />

        <Cluster gap="2">
          <input
            type="text"
            className="input mono u-flex-wrap-item"
            value={dirRef}
            disabled={previewing}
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
              <Button key={lib.key} size="sm" disabled={previewing} onClick={() => changeDirectory(lib.dir)}>
                {lib.label}
              </Button>
            ));
          })()}
          {config ? (
            <Button size="sm" disabled={previewing} onClick={() => setPickerOpen(true)}>
              <FolderOpen size={14} aria-hidden="true" />
              选择目录
            </Button>
          ) : null}
          <Button
            variant="primary"
            loading={previewing}
            disabled={!dirRef.trim()}
            onClick={() => void handlePreview()}
          >
            <Sparkles size={14} aria-hidden="true" />
            预览重命名
          </Button>
        </Cluster>

        {preview ? (
          <>
            <Cluster gap="2">
              <span className="badge mono">{preview.dir_ref || '默认库'}</span>
              <span className="badge">共 {preview.total} 项</span>
              {actionableItems.length > 0 && (
                <Button
                  variant="primary"
                  disabled={selectedItems.length === 0 || bgTask.running || starting}
                  onClick={() => setConfirmOpen(true)}
                >
                  <Play size={14} aria-hidden="true" />
                  重命名所选 ({selectedItems.length})
                </Button>
              )}
              {preview.conflicts > 0 ? (
                <span className="badge b-warn">冲突跳过 {preview.conflicts} 项</span>
              ) : null}
              {expandableKeys.length > 0 ? (
                <>
                  {!allExpanded ? (
                    <Button size="sm" variant="ghost" onClick={expandAll}>
                      <ChevronDown size={14} aria-hidden="true" />
                      全部展开
                    </Button>
                  ) : null}
                  {anyExpanded ? (
                    <Button size="sm" variant="ghost" onClick={collapseAll}>
                      <ChevronRight size={14} aria-hidden="true" />
                      全部收起
                    </Button>
                  ) : null}
                </>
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
                      const rowKey = getRowKey(item);
                      const actionable = isActionableRewash(item);
                      const dirChanged = item.old_dir !== item.new_dir;
                      const innerChanges = item.inner_video_changes ?? 0;
                      const innerOnly = !dirChanged && innerChanges > 0;
                      const files = item.files ?? [];
                      const hasFiles = files.length > 0;
                      const isExpanded = hasFiles && expandedKeys.has(rowKey);

                      return (
                        <Fragment key={rowKey}>
                          <tr>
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
                              <div className="u-inline-flex u-items-center u-gap-1" style={{ alignItems: 'flex-start' }}>
                                {hasFiles ? (
                                  <button
                                    type="button"
                                    className="btn btn-ghost btn-sm"
                                    aria-expanded={isExpanded}
                                    aria-label={isExpanded ? `收起 ${item.old_dir} 明细` : `展开 ${item.old_dir} 明细`}
                                    onClick={() => toggleExpanded(rowKey)}
                                    style={{
                                      padding: '2px 4px',
                                      minHeight: 0,
                                      flexShrink: 0,
                                      display: 'inline-flex',
                                      alignItems: 'center',
                                      gap: 3,
                                    }}
                                  >
                                    {isExpanded ? (
                                      <>
                                        <ChevronDown size={14} aria-hidden="true" />
                                        <FolderOpen size={14} aria-hidden="true" />
                                      </>
                                    ) : (
                                      <>
                                        <ChevronRight size={14} aria-hidden="true" />
                                        <Folder size={14} aria-hidden="true" />
                                      </>
                                    )}
                                  </button>
                                ) : null}
                                <div style={{ minWidth: 0 }}>
                                  <div className="mono t-meta u-break-all">
                                    {item.old_dir}
                                  </div>
                                  {item.old_video ? (
                                    <div className="t-meta mono u-break-all">{item.old_video}</div>
                                  ) : null}
                                </div>
                              </div>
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
                                  className={`t-meta mono u-break-all ${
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
                              <Stack gap="1">
                                <div>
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
                                </div>
                                {hasFiles ? (
                                  <div>
                                    <Button
                                      size="sm"
                                      variant="ghost"
                                      aria-expanded={isExpanded}
                                      onClick={() => toggleExpanded(rowKey)}
                                    >
                                      {isExpanded ? (
                                        <>
                                          <ChevronDown size={13} aria-hidden="true" />
                                          收起明细
                                        </>
                                      ) : (
                                        <>
                                          <ChevronRight size={13} aria-hidden="true" />
                                          查看明细 ({files.length})
                                        </>
                                      )}
                                    </Button>
                                  </div>
                                ) : null}
                              </Stack>
                            </td>
                          </tr>
                          {isExpanded ? (
                            <tr className="rewash-detail-row">
                              <td
                                colSpan={4}
                                style={{
                                  padding: '10px 14px',
                                  background: 'var(--surface-2, rgba(128,128,128,0.04))',
                                }}
                              >
                                <RewashFilesDetail files={files} dirLabel={item.old_dir} />
                              </td>
                            </tr>
                          ) : null}
                        </Fragment>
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
        busyLabel="正在启动…"
        busy={starting}
        description={`将在后台同步重命名所选的 ${selectedItems.length} 项目录及其内部可清洗的视频、同干侧车、本地 STRM 与 NFO 标题，并更新入库索引。`}
        onCancel={() => {
          if (!starting) setConfirmOpen(false);
        }}
        onConfirm={() => void handleExecute()}
      />
    </div>
  );
}
