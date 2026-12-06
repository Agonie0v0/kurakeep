import { useRef, useState } from 'react';
import {
  Camera,
  CheckCircle2,
  Image as ImageIcon,
  Link2,
  Sparkles,
  Trash2,
  Upload,
} from 'lucide-react';
import { api, buildCnCoverUrl } from '../lib/api';
import {
  actionLabel,
  formatTimestamp,
  isTruthyFlag,
  safeParseJsonArray,
} from '../lib/format';
import type { HistoryItem } from '../types/api';
import { CoverThumb } from './CoverThumb';
import { Drawer } from './Drawer';
import { useToast } from './Toast';
import { Badge, Button } from './ui';

interface HistoryDetailDrawerProps {
  item: HistoryItem | null;
  onClose: () => void;
  onItemUpdated?: (updated: HistoryItem) => void;
}

function coverSourceLabel(src?: string): string {
  switch (src) {
    case 'bundled':
      return '包内原图';
    case 'ffmpeg':
      return '视频抽帧';
    case 'manual':
      return '手动上传';
    default:
      return '未生成';
  }
}

export function HistoryDetailDrawer({
  item,
  onClose,
  onItemUpdated,
}: HistoryDetailDrawerProps) {
  const toast = useToast();
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const [timestampInput, setTimestampInput] = useState('');
  const [imageUrlInput, setImageUrlInput] = useState('');
  const [busyAction, setBusyAction] = useState<'capture' | 'upload' | 'url' | null>(null);
  const [coverBust, setCoverBust] = useState<number>(0);

  const isDry = item ? isTruthyFlag(item.dry_run) : false;
  const aiUsed = item ? isTruthyFlag(item.ai_used) : false;
  const actors = item ? safeParseJsonArray<string>(item.jav_actors) : [];
  const keptFiles = item ? safeParseJsonArray<string>(item.kept_files) : [];
  const deletedFiles = item ? safeParseJsonArray<string>(item.deleted_files) : [];

  const handleCapture = async () => {
    if (!item) return;
    const rawSec = timestampInput.trim();
    let sec: number | undefined;
    if (rawSec !== '') {
      const parsed = Number(rawSec);
      if (Number.isNaN(parsed) || parsed < 0) {
        toast.warning('请输入有效秒数（大于等于 0）');
        return;
      }
      sec = parsed;
    }
    setBusyAction('capture');
    try {
      const res = await api.captureHistoryCover(item.id, sec);
      setCoverBust(Date.now());
      onItemUpdated?.(res.item);
      toast.success('国产封面重新抽帧完成');
    } catch (err) {
      toast.error('重新抽帧失败', err instanceof Error ? err.message : undefined);
    } finally {
      setBusyAction(null);
    }
  };

  const handleFileSelected = async (file: File | undefined) => {
    if (!item || !file) return;
    setBusyAction('upload');
    try {
      const res = await api.uploadHistoryCoverFile(item.id, file);
      setCoverBust(Date.now());
      onItemUpdated?.(res.item);
      toast.success('封面文件已替换并同步输出');
    } catch (err) {
      toast.error('上传封面失败', err instanceof Error ? err.message : undefined);
    } finally {
      setBusyAction(null);
      if (fileInputRef.current) fileInputRef.current.value = '';
    }
  };

  const handleUploadUrl = async () => {
    if (!item) return;
    const u = imageUrlInput.trim();
    if (!u) {
      toast.warning('请输入 http/https 图片地址');
      return;
    }
    setBusyAction('url');
    try {
      const res = await api.uploadHistoryCoverUrl(item.id, u);
      setImageUrlInput('');
      setCoverBust(Date.now());
      onItemUpdated?.(res.item);
      toast.success('远程图片已设为封面');
    } catch (err) {
      toast.error('拉取远程图片失败', err instanceof Error ? err.message : undefined);
    } finally {
      setBusyAction(null);
    }
  };

  return (
    <Drawer
      open={item !== null}
      onClose={onClose}
      title={item ? item.original_name : ''}
      subtitle={item ? `记录 #${item.id} · ${formatTimestamp(item.ts)}` : ''}
    >
      {item ? (
        <div className="space-y-5">
          <div className="flex flex-wrap items-center gap-2">
            <Badge variant={item.media_type === 'jav' ? 'coral-solid' : 'brand-solid'}>
              {item.media_type === 'jav' ? '日区 JAV' : '国产洗名'}
            </Badge>
            <Badge
              variant={
                item.action === 'ingested'
                  ? 'ok'
                  : item.action === 'error'
                    ? 'danger'
                    : item.action === 'review'
                      ? 'warn'
                      : 'neutral'
              }
            >
              {actionLabel(item.action)}
            </Badge>
            <Badge variant={isDry ? 'warn' : 'ok'}>
              {isDry ? '预演 Dry-Run' : '正式执行'}
            </Badge>
            {item.jav_number ? (
              <Badge variant="coral">{item.jav_number}</Badge>
            ) : null}
            {item.jav_suffix ? (
              <Badge variant="neutral">{item.jav_suffix}</Badge>
            ) : null}
            {aiUsed ? (
              <Badge variant="info">
                <Sparkles className="h-3 w-3" />
                AI 辅助
              </Badge>
            ) : null}
          </div>

          {item.media_type === 'jav' && (item.jav_title || item.jav_provider) ? (
            <div className="kk-card-subtle flex gap-3.5 p-3.5">
              <CoverThumb
                provider={item.jav_provider}
                movieId={item.jav_id}
                kind="thumb"
                className="h-24 w-36"
              />
              <div className="min-w-0 flex-1 space-y-1.5">
                <p className="text-sm font-semibold text-[var(--text-primary)]">
                  {item.jav_title || item.original_name}
                </p>
                {actors.length > 0 ? (
                  <p className="text-xs text-[var(--text-secondary)]">
                    演员：{actors.join('、')}
                  </p>
                ) : null}
                {item.jav_provider ? (
                  <p className="font-mono text-[11px] text-[var(--text-muted)]">
                    数据源：{item.jav_provider} / {item.jav_id || '—'}
                  </p>
                ) : null}
              </div>
            </div>
          ) : null}

          {item.media_type === 'cn' ? (
            <div className="kk-card-subtle space-y-3 p-3.5">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="flex items-center gap-1.5 text-xs font-semibold text-[var(--text-primary)]">
                  <ImageIcon className="h-3.5 w-3.5 text-[var(--brand)]" />
                  国产封面预览与替换
                </span>
                <Badge variant={item.cover_file ? 'ok' : 'neutral'}>
                  {coverSourceLabel(item.cover_source)}
                </Badge>
              </div>

              <div className="flex flex-col gap-3 sm:flex-row sm:items-start">
                <CoverThumb
                  src={
                    item.cover_file
                      ? buildCnCoverUrl(item.id, `${item.cover_file}-${coverBust}`)
                      : null
                  }
                  alt={item.jav_title || item.original_name}
                  className="h-36 w-24"
                />
                <div className="min-w-0 flex-1 space-y-2.5 text-xs">
                  <p className="font-medium text-[var(--text-primary)]">
                    {item.jav_title || item.original_name}
                  </p>
                  {isDry ? (
                    <p className="text-[11px] text-[var(--text-muted)]">
                      预演记录无真实归档视频，仅正式入库条目支持视频抽帧；仍可上传本地图片调试预览。
                    </p>
                  ) : (
                    <div className="flex flex-wrap items-center gap-2">
                      <input
                        type="number"
                        min={0}
                        step={1}
                        value={timestampInput}
                        onChange={(e) => setTimestampInput(e.target.value)}
                        placeholder="留空自动择优 / 填秒数"
                        className="kk-input h-8 w-40 px-2.5 tabular-nums text-xs"
                      />
                      <Button
                        size="xs"
                        variant="secondary"
                        loading={busyAction === 'capture'}
                        disabled={busyAction !== null}
                        onClick={() => void handleCapture()}
                      >
                        <Camera className="h-3.5 w-3.5 text-[var(--brand)]" />
                        重新抽帧
                      </Button>
                    </div>
                  )}

                  <div className="flex flex-wrap items-center gap-2">
                    <input
                      ref={fileInputRef}
                      type="file"
                      accept="image/*"
                      className="hidden"
                      onChange={(e) => void handleFileSelected(e.target.files?.[0])}
                    />
                    <Button
                      size="xs"
                      variant="secondary"
                      loading={busyAction === 'upload'}
                      disabled={busyAction !== null}
                      onClick={() => fileInputRef.current?.click()}
                    >
                      <Upload className="h-3.5 w-3.5" />
                      本地上传封面
                    </Button>
                  </div>

                  <div className="flex flex-wrap items-center gap-2">
                    <input
                      type="url"
                      value={imageUrlInput}
                      onChange={(e) => setImageUrlInput(e.target.value)}
                      placeholder="粘贴 http(s) 图片链接替换..."
                      className="kk-input h-8 min-w-0 flex-1 px-2.5 font-mono text-xs"
                    />
                    <Button
                      size="xs"
                      variant="secondary"
                      loading={busyAction === 'url'}
                      disabled={busyAction !== null}
                      onClick={() => void handleUploadUrl()}
                    >
                      <Link2 className="h-3.5 w-3.5" />
                      URL 替换
                    </Button>
                  </div>
                </div>
              </div>
            </div>
          ) : null}

          <div className="space-y-3 text-xs">
            <div className="kk-card-subtle p-3">
              <p className="text-[11px] font-medium text-[var(--text-muted)]">源路径</p>
              <p className="mt-1 break-all font-mono text-[var(--text-primary)]">
                {item.source_path || item.original_name || '—'}
              </p>
            </div>
            <div className="kk-card-subtle p-3">
              <p className="text-[11px] font-medium text-[var(--text-muted)]">目标目录</p>
              <p className="mt-1 break-all font-mono text-[var(--brand)]">
                {item.target_dir || '—'}
              </p>
            </div>
            {item.message ? (
              <div className="kk-card-subtle p-3">
                <p className="text-[11px] font-medium text-[var(--text-muted)]">处理说明</p>
                <p className="mt-1 break-words text-[var(--text-secondary)]">
                  {item.message}
                </p>
              </div>
            ) : null}
          </div>

          <div>
            <h3 className="mb-2 flex items-center gap-1.5 text-xs font-semibold text-[var(--text-primary)]">
              <CheckCircle2 className="h-3.5 w-3.5 text-[var(--ok)]" />
              保留与输出文件
              <span className="tabular-nums text-[var(--text-muted)]">
                ({keptFiles.length})
              </span>
            </h3>
            {keptFiles.length === 0 ? (
              <p className="text-xs text-[var(--text-muted)]">无记录</p>
            ) : (
              <ul className="space-y-1 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-subtle)] p-2.5 font-mono text-xs text-[var(--text-primary)]">
                {keptFiles.map((f, idx) => (
                  <li key={`${f}-${idx}`} className="break-all">
                    {f}
                  </li>
                ))}
              </ul>
            )}
          </div>

          <div>
            <h3 className="mb-2 flex items-center gap-1.5 text-xs font-semibold text-[var(--text-primary)]">
              <Trash2 className="h-3.5 w-3.5 text-[var(--danger)]" />
              清理垃圾文件
              <span className="tabular-nums text-[var(--text-muted)]">
                ({deletedFiles.length})
              </span>
            </h3>
            {deletedFiles.length === 0 ? (
              <p className="text-xs text-[var(--text-muted)]">无清理文件</p>
            ) : (
              <ul className="space-y-1 rounded-lg border border-[var(--danger-soft-border)] bg-[var(--danger-soft)] p-2.5 font-mono text-xs text-[var(--danger)]">
                {deletedFiles.map((f, idx) => (
                  <li key={`${f}-${idx}`} className="break-all">
                    {f}
                  </li>
                ))}
              </ul>
            )}
          </div>
        </div>
      ) : null}
    </Drawer>
  );
}
