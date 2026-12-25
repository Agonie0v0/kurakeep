import { useCallback, useEffect, useRef, useState } from 'react';
import {
  AlertTriangle,
  CloudDownload,
  Eye,
  EyeOff,
  FileArchive,
  FolderOpen,
  HardDrive,
  RefreshCw,
  Zap,
} from 'lucide-react';
import { DirPickerDialog } from './DirPickerDialog';
import { useToast } from './Toast';
import {
  Badge,
  Button,
  Callout,
  Cluster,
  InlineRow,
  Modal,
  Skeleton,
  Stack,
  Toggle,
} from './ui';
import { api } from '../lib/api';
import { formatBytes } from '../lib/format';
import type {
  ArchiveExtractCapabilities,
  ArchiveExtractInspectResponse,
  BgTaskSnapshot,
} from '../types/api';

export interface ArchiveExtractTarget {
  parentRef: string;
  itemId: string;
  itemName: string;
  isDir?: boolean;
  forceArchive?: boolean;
}

export interface ArchiveExtractModalProps {
  open: boolean;
  target: ArchiveExtractTarget | null;
  backend?: string;
  onClose: () => void;
  onStarted: (snap: BgTaskSnapshot) => void;
}

export function ArchiveExtractModal({
  open,
  target,
  backend = 'cd2',
  onClose,
  onStarted,
}: ArchiveExtractModalProps) {
  const toast = useToast();
  const reqSeqRef = useRef(0);

  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [caps, setCaps] = useState<ArchiveExtractCapabilities | null>(null);
  const [inspect, setInspect] = useState<ArchiveExtractInspectResponse | null>(null);

  const [destDir, setDestDir] = useState('');
  const [password, setPassword] = useState('');
  const [showPassword, setShowPassword] = useState(false);
  const [onlyMedia, setOnlyMedia] = useState(true);
  const [extractNested, setExtractNested] = useState(true);
  const [deleteSource, setDeleteSource] = useState(false);
  const [dirPickerOpen, setDirPickerOpen] = useState(false);
  const [submitting, setSubmitting] = useState(false);

  const loadInfo = useCallback(async (nextTarget: ArchiveExtractTarget) => {
    const seq = ++reqSeqRef.current;
    setLoading(true);
    setLoadError('');
    try {
      const [capsRes, inspectRes] = await Promise.allSettled([
        api.getExtractCapabilities(),
        api.inspectExplorerExtract({
          parent_ref: nextTarget.parentRef,
          item_id: nextTarget.itemId,
          item_name: nextTarget.itemName,
          is_dir: nextTarget.isDir,
        }),
      ]);
      if (seq !== reqSeqRef.current) return;

      const nextCaps = capsRes.status === 'fulfilled' ? capsRes.value : null;
      const nextInspect = inspectRes.status === 'fulfilled' ? inspectRes.value : null;
      setCaps(nextCaps);
      setInspect(nextInspect);

      if (nextInspect) {
        setDestDir(nextInspect.default_dest_dir || nextTarget.parentRef || '');
      } else {
        setDestDir(nextTarget.parentRef || '');
      }

      const errors: string[] = [];
      if (capsRes.status === 'rejected') {
        errors.push(
          capsRes.reason instanceof Error
            ? capsRes.reason.message
            : '检测解压环境失败',
        );
      }
      if (inspectRes.status === 'rejected' && (!nextCaps || nextCaps.available)) {
        errors.push(
          inspectRes.reason instanceof Error
            ? inspectRes.reason.message
            : '分析压缩包信息失败',
        );
      }
      setLoadError(errors.join('；'));
    } finally {
      if (seq === reqSeqRef.current) {
        setLoading(false);
      }
    }
  }, []);

  useEffect(() => {
    if (!open || !target) return;
    setCaps(null);
    setInspect(null);
    setDestDir(target.parentRef || '');
    setPassword('');
    setShowPassword(false);
    setOnlyMedia(true);
    setExtractNested(true);
    setDeleteSource(false);
    setDirPickerOpen(false);
    setSubmitting(false);
    void loadInfo(target);
    return () => {
      reqSeqRef.current += 1;
    };
  }, [open, target, loadInfo]);

  const handleClose = () => {
    if (submitting) return;
    setDirPickerOpen(false);
    onClose();
  };

  const handleStart = async () => {
    if (!target || submitting || loading || !caps?.available) return;
    setSubmitting(true);
    try {
      const snap = await api.startExplorerExtract({
        parent_ref: target.parentRef,
        item_id: target.itemId,
        item_name: target.itemName,
        is_dir: target.isDir,
        dest_dir: destDir.trim() || undefined,
        password: password || undefined,
        only_media: onlyMedia,
        extract_nested: extractNested,
        delete_source: deleteSource,
        force_archive: target.forceArchive,
      });
      toast.success('已在后台启动解压任务', target.itemName);
      onStarted(snap);
      onClose();
    } catch (err) {
      toast.error(
        '启动解压任务失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setSubmitting(false);
    }
  };

  const visible = open && target !== null;
  const volumes = inspect?.volumes ?? [];
  const freeBytes = inspect?.free_bytes ?? caps?.free_bytes ?? 0;
  const estimatedTempBytes = inspect?.estimated_temp_bytes ?? 0;
  const tempSpaceInsufficient =
    estimatedTempBytes > freeBytes && freeBytes > 0;
  const maxNestedDepth = caps?.max_nested_depth ?? 2;
  const passwordsCount = caps?.passwords_count ?? 0;
  const canSubmit =
    !loading &&
    !submitting &&
    Boolean(caps?.available) &&
    Boolean(target) &&
    !(Boolean(loadError) && !inspect);

  return (
    <>
      <Modal
        open={visible}
        title="解压压缩包"
        onClose={handleClose}
        heading={
          <InlineRow gap="2">
            <FileArchive size={17} className="u-accent" aria-hidden="true" />
            <h2>{target?.isDir ? '解压目录内压缩包' : '解压压缩包'}</h2>
          </InlineRow>
        }
        footer={
          <>
            <Button variant="ghost" disabled={submitting} onClick={handleClose}>
              取消
            </Button>
            <Button
              variant="primary"
              loading={submitting}
              disabled={!canSubmit}
              data-testid="archive-extract-start-btn"
              onClick={() => void handleStart()}
            >
              开始解压
            </Button>
          </>
        }
      >
        {target ? (
          <Stack gap="3" data-testid="archive-extract-modal">
            {loading ? (
              <Stack gap="2">
                <Skeleton size="row" width="full" />
                <Skeleton size="row" width="full" />
                <Skeleton size="row" width="80" />
              </Stack>
            ) : null}

            {!loading && caps && !caps.available ? (
              <Callout
                tone="danger"
                icon={<AlertTriangle size={15} />}
                title="未检测到 7-Zip 解压程序"
              >
                {caps.error ||
                  '当前运行环境缺少 7z / 7zz 命令行工具，无法执行压缩包解压，请先安装后重试。'}
              </Callout>
            ) : null}

            {!loading && loadError ? (
              <Callout
                tone="danger"
                icon={<AlertTriangle size={15} />}
                title="获取压缩包信息失败"
                actions={
                  <Button
                    size="sm"
                    onClick={() => void loadInfo(target)}
                  >
                    <RefreshCw size={13} aria-hidden="true" />
                    重试
                  </Button>
                }
              >
                {loadError}
              </Callout>
            ) : null}

            {/* 目标信息 */}
            <div
              style={{
                padding: '0.75rem 0.875rem',
                borderRadius: '0.875rem',
                background: 'var(--prism-lens-soft, var(--surface-2))',
                border: '1px solid var(--prism-hairline, var(--line-soft))',
              }}
            >
              <Stack gap="2">
                <InlineRow justify="between" align="start" gap="2" wrap>
                  <div className="u-min-w-0 u-flex-1">
                    <div className="t-label">解压目标</div>
                    <div
                      className="t-item mono u-break-all"
                      style={{ marginTop: 2 }}
                    >
                      {inspect?.entry_name || target.itemName}
                    </div>
                  </div>
                  <Cluster gap="1">
                    {target.isDir ? <Badge variant="info">目录模式</Badge> : null}
                    {target.forceArchive ? (
                      <Badge variant="warn">强制作为压缩包</Badge>
                    ) : null}
                    {inspect ? (
                      inspect.is_local_direct ? (
                        <Badge variant="ok">
                          <Zap
                            size={11}
                            aria-hidden="true"
                            style={{ marginRight: 3, verticalAlign: '-1px' }}
                          />
                          本地直读加速
                        </Badge>
                      ) : (
                        <Badge variant="info">
                          <CloudDownload
                            size={11}
                            aria-hidden="true"
                            style={{ marginRight: 3, verticalAlign: '-1px' }}
                          />
                          CD2 / 云端流式下载
                        </Badge>
                      )
                    ) : null}
                  </Cluster>
                </InlineRow>

                {inspect ? (
                  <InlineRow gap="2" wrap className="t-meta">
                    {volumes.length > 1 ? (
                      <Badge variant="brand">
                        已自动识别 {volumes.length} 个分卷
                      </Badge>
                    ) : null}
                    {inspect.total_bytes > 0 ? (
                      <span className="mono tnum">
                        总体积 {formatBytes(inspect.total_bytes)}
                      </span>
                    ) : null}
                    <span>
                      {inspect.is_local_direct
                        ? '本地存储可直读源文件并直接落盘，跳过上传回传。'
                        : '将先流式拉取至本地临时目录解压，再回传至云端目标目录。'}
                    </span>
                  </InlineRow>
                ) : null}

                {volumes.length > 1 ? (
                  <div
                    className="mono t-meta"
                    style={{
                      maxHeight: 120,
                      overflowY: 'auto',
                      padding: '0.5rem 0.625rem',
                      borderRadius: '0.5rem',
                      background: 'var(--surface-solid, rgba(0,0,0,0.04))',
                      border: '1px solid var(--prism-hairline, var(--line-soft))',
                    }}
                  >
                    {volumes.map((v) => (
                      <InlineRow
                        key={v.id || v.name}
                        justify="between"
                        gap="2"
                        style={{ padding: '2px 0' }}
                      >
                        <span className="trunc" title={v.name}>
                          {v.name}
                        </span>
                        <span className="tnum u-shrink-0">
                          {formatBytes(v.size)}
                        </span>
                      </InlineRow>
                    ))}
                  </div>
                ) : null}
              </Stack>
            </div>

            {/* 临时空间检查 */}
            {!loading && (caps || inspect) ? (
              <Stack gap="2">
                <InlineRow
                  justify="between"
                  gap="2"
                  wrap
                  className="t-meta"
                  style={{
                    padding: '0.5rem 0.75rem',
                    borderRadius: '0.75rem',
                    background: 'var(--prism-lens-soft, var(--surface-2))',
                    border: '1px solid var(--prism-hairline, var(--line-soft))',
                  }}
                >
                  <InlineRow gap="2" className="u-min-w-0">
                    <HardDrive size={14} className="u-shrink-0" aria-hidden="true" />
                    <span className="u-shrink-0">临时目录：</span>
                    <code className="mono u-break-all">
                      {caps?.temp_dir || '默认临时目录'}
                    </code>
                  </InlineRow>
                  <InlineRow gap="2" className="mono tnum u-shrink-0">
                    {estimatedTempBytes > 0 ? (
                      <span>预计需 {formatBytes(estimatedTempBytes)}</span>
                    ) : null}
                    <span className={tempSpaceInsufficient ? 'u-danger' : ''}>
                      剩余 {freeBytes > 0 ? formatBytes(freeBytes) : '未知'}
                    </span>
                  </InlineRow>
                </InlineRow>

                {tempSpaceInsufficient ? (
                  <Callout
                    tone="danger"
                    icon={<AlertTriangle size={15} />}
                    title="临时解压目录剩余空间不足"
                    data-testid="archive-extract-space-warning"
                  >
                    预计需要约 {formatBytes(estimatedTempBytes)} 临时空间，当前剩余仅{' '}
                    {formatBytes(freeBytes)}。建议前往「整理 → 自动整理 → 压缩包手动解压设置」修改临时解压目录到大容量硬盘后再执行。
                  </Callout>
                ) : null}
              </Stack>
            ) : null}

            {/* 表单配置 */}
            <Stack gap="3">
              <div className="kk-field">
                <label className="kk-field-label" htmlFor="archive-extract-dest">
                  解压目标目录
                </label>
                <InlineRow gap="2" className="u-w-full">
                  <input
                    id="archive-extract-dest"
                    type="text"
                    className="input mono u-flex-1"
                    value={destDir}
                    disabled={submitting}
                    placeholder="留空默认解压到当前目录"
                    onChange={(e) => setDestDir(e.target.value)}
                  />
                  <Button
                    size="sm"
                    disabled={submitting}
                    onClick={() => setDirPickerOpen(true)}
                  >
                    <FolderOpen size={14} aria-hidden="true" />
                    选择云端目录
                  </Button>
                </InlineRow>
              </div>

              <div className="kk-field">
                <label className="kk-field-label" htmlFor="archive-extract-password">
                  解压密码（可选）
                </label>
                <InlineRow gap="2" className="u-w-full">
                  <input
                    id="archive-extract-password"
                    type={showPassword ? 'text' : 'password'}
                    autoComplete="new-password"
                    className="input u-flex-1"
                    value={password}
                    disabled={submitting}
                    placeholder={`留空将尝试无密码及设置中的常用密码本（当前共 ${passwordsCount} 条）`}
                    onChange={(e) => setPassword(e.target.value)}
                  />
                  <Button
                    size="sm"
                    variant="ghost"
                    disabled={submitting}
                    aria-label={showPassword ? '隐藏密码' : '显示密码'}
                    title={showPassword ? '隐藏密码' : '显示密码'}
                    onClick={() => setShowPassword((v) => !v)}
                  >
                    {showPassword ? (
                      <EyeOff size={15} aria-hidden="true" />
                    ) : (
                      <Eye size={15} aria-hidden="true" />
                    )}
                  </Button>
                </InlineRow>
              </div>

              <Stack gap="2">
                <Toggle
                  checked={onlyMedia}
                  disabled={submitting}
                  onChange={setOnlyMedia}
                  label="仅回传合格视频与字幕"
                  description="本地先按最小视频大小过滤广告与小附件，大幅减少上传流量。"
                  ariaLabel="仅回传合格视频与字幕"
                />

                <Toggle
                  checked={extractNested}
                  disabled={submitting}
                  onChange={setExtractNested}
                  label="自动解压内层嵌套压缩包"
                  description={
                    maxNestedDepth > 0
                      ? `最多递归 ${maxNestedDepth} 层。`
                      : '当前设置为 0 层（已禁用套娃解压），可在「整理 → 自动整理 → 压缩包手动解压设置」中调整。'
                  }
                  ariaLabel="自动解压内层嵌套压缩包"
                />

                <Toggle
                  checked={deleteSource}
                  disabled={submitting}
                  onChange={setDeleteSource}
                  label="全部解压并回传成功后删除云端原压缩包"
                  description="包含关联分卷；任何步骤失败均不会删除原压缩包。"
                  ariaLabel="全部解压并回传成功后删除云端原压缩包"
                />
              </Stack>
            </Stack>
          </Stack>
        ) : null}
      </Modal>

      <DirPickerDialog
        open={dirPickerOpen}
        title="选择解压目标目录"
        initialRef={destDir || target?.parentRef || ''}
        backend={backend}
        onClose={() => setDirPickerOpen(false)}
        onSelect={(ref) => {
          setDestDir(ref);
          setDirPickerOpen(false);
        }}
      />
    </>
  );
}
