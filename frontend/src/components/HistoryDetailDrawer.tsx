import { useEffect, useRef, useState } from 'react';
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
  coverSourceLabel,
  formatTimestamp,
  isTruthyFlag,
  safeParseJsonArray,
} from '../lib/format';
import type { HistoryItem } from '../types/api';
import { CoverThumb } from './CoverThumb';
import { Drawer } from './Drawer';
import { useToast } from './Toast';
import { Badge, Button } from './ui';

export interface HistoryDetailDrawerProps {
  item: HistoryItem | null;
  onClose: () => void;
  onItemUpdated?: (updated: HistoryItem) => void;
}

function historyActionBadgeVariant(action: string): 'ok' | 'danger' | 'warn' | 'neutral' {
  if (action === 'ingested') return 'ok';
  if (action === 'error') return 'danger';
  if (action === 'review') return 'warn';
  return 'neutral';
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

  useEffect(() => {
    setTimestampInput('');
    setImageUrlInput('');
    setBusyAction(null);
    setCoverBust(0);
  }, [item?.id]);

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
        <div className="kk-stack" style={{ gap: 16 }}>
          <div className="kk-toolbar-group">
            <Badge variant={item.media_type === 'jav' ? 'coral-solid' : 'brand-solid'}>
              {item.media_type === 'jav' ? '日区 JAV' : '国产洗名'}
            </Badge>
            <Badge variant={historyActionBadgeVariant(item.action)}>
              {actionLabel(item.action)}
            </Badge>
            <Badge variant={isDry ? 'warn' : 'ok'}>
              {isDry ? '预演 Dry-Run' : '正式执行'}
            </Badge>
            {item.jav_number ? <Badge variant="coral">{item.jav_number}</Badge> : null}
            {item.jav_suffix ? <Badge variant="neutral">{item.jav_suffix}</Badge> : null}
            {aiUsed ? (
              <Badge variant="info">
                <Sparkles size={11} aria-hidden="true" />
                AI 辅助
              </Badge>
            ) : null}
          </div>

          {item.media_type === 'jav' && (item.jav_title || item.jav_provider) ? (
            <div className="kk-card-subtle" style={{ padding: 14 }}>
              <div className="inbox-preview-head">
                <CoverThumb
                  provider={item.jav_provider}
                  movieId={item.jav_id}
                  kind="thumb"
                />
                <div style={{ minWidth: 0, flex: 1, display: 'grid', gap: 5 }}>
                  <p style={{ margin: 0, fontSize: 13.5, fontWeight: 600, color: 'var(--ink)' }}>
                    {item.jav_title || item.original_name}
                  </p>
                  {actors.length > 0 ? (
                    <p style={{ margin: 0, fontSize: 12, color: 'var(--muted)' }}>
                      演员：{actors.join('、')}
                    </p>
                  ) : null}
                  {item.jav_provider ? (
                    <p className="kk-mono muted" style={{ margin: 0, fontSize: 11.5 }}>
                      数据源：{item.jav_provider} / {item.jav_id || '—'}
                    </p>
                  ) : null}
                </div>
              </div>
            </div>
          ) : null}

          {item.media_type === 'cn' ? (
            <div className="kk-card-subtle kk-stack" style={{ padding: 14, gap: 12 }}>
              <div
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  gap: 8,
                  flexWrap: 'wrap',
                }}
              >
                <span
                  style={{
                    display: 'inline-flex',
                    alignItems: 'center',
                    gap: 6,
                    fontSize: 12.5,
                    fontWeight: 600,
                    color: 'var(--ink)',
                  }}
                >
                  <ImageIcon size={14} style={{ color: 'var(--accent)' }} aria-hidden="true" />
                  国产封面预览与替换
                </span>
                <Badge variant={item.cover_file ? 'ok' : 'neutral'}>
                  {coverSourceLabel(item.cover_source)}
                </Badge>
              </div>

              <div className="inbox-preview-head" style={{ flexWrap: 'wrap' }}>
                <CoverThumb
                  src={
                    item.cover_file
                      ? buildCnCoverUrl(item.id, `${item.cover_file}-${coverBust}`)
                      : null
                  }
                  alt={item.jav_title || item.original_name}
                />
                <div style={{ minWidth: 200, flex: 1, display: 'grid', gap: 10 }}>
                  <p style={{ margin: 0, fontSize: 13, fontWeight: 600, color: 'var(--ink)' }}>
                    {item.jav_title || item.original_name}
                  </p>

                  {isDry ? (
                    <p className="kk-field-help">
                      预演记录无真实归档视频，仅正式入库条目支持视频抽帧；仍可上传本地图片或通过远程链接调试预览。
                    </p>
                  ) : (
                    <div className="kk-input-row">
                      <input
                        type="number"
                        min={0}
                        step={1}
                        value={timestampInput}
                        onChange={(e) => setTimestampInput(e.target.value)}
                        placeholder="留空自动择优 / 填秒数"
                        aria-label="抽帧时间点（秒）"
                        className="kk-input tabular-nums"
                        style={{ height: 32, fontSize: 12 }}
                      />
                      <Button
                        size="xs"
                        variant="secondary"
                        loading={busyAction === 'capture'}
                        disabled={busyAction !== null}
                        onClick={() => void handleCapture()}
                      >
                        <Camera size={13} style={{ color: 'var(--accent)' }} aria-hidden="true" />
                        重新抽帧
                      </Button>
                    </div>
                  )}

                  <div className="kk-toolbar-group">
                    <input
                      ref={fileInputRef}
                      type="file"
                      accept="image/*"
                      style={{ display: 'none' }}
                      onChange={(e) => void handleFileSelected(e.target.files?.[0])}
                    />
                    <Button
                      size="xs"
                      variant="secondary"
                      loading={busyAction === 'upload'}
                      disabled={busyAction !== null}
                      onClick={() => fileInputRef.current?.click()}
                    >
                      <Upload size={13} aria-hidden="true" />
                      本地上传封面
                    </Button>
                  </div>

                  <div className="kk-input-row">
                    <input
                      type="url"
                      value={imageUrlInput}
                      onChange={(e) => setImageUrlInput(e.target.value)}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter') void handleUploadUrl();
                      }}
                      placeholder="粘贴 http(s) 图片链接替换..."
                      aria-label="远程封面图片链接"
                      className="kk-input kk-mono"
                      style={{ height: 32, fontSize: 12 }}
                    />
                    <Button
                      size="xs"
                      variant="secondary"
                      loading={busyAction === 'url'}
                      disabled={busyAction !== null}
                      onClick={() => void handleUploadUrl()}
                    >
                      <Link2 size={13} aria-hidden="true" />
                      URL 替换
                    </Button>
                  </div>
                </div>
              </div>
            </div>
          ) : null}

          <dl className="kk-detail-grid" style={{ margin: 0 }}>
            <div className="kk-detail-kv" style={{ gridColumn: '1 / -1' }}>
              <dt>源路径</dt>
              <dd className="kk-mono">{item.source_path || item.original_name || '—'}</dd>
            </div>
            <div className="kk-detail-kv" style={{ gridColumn: '1 / -1' }}>
              <dt>目标目录</dt>
              <dd className="kk-mono" style={{ color: 'var(--accent)' }}>
                {item.target_dir || '—'}
              </dd>
            </div>
            {item.message ? (
              <div className="kk-detail-kv" style={{ gridColumn: '1 / -1' }}>
                <dt>处理说明</dt>
                <dd style={{ fontWeight: 450, color: 'var(--muted)' }}>{item.message}</dd>
              </div>
            ) : null}
          </dl>

          <div>
            <h3
              style={{
                margin: '0 0 8px',
                display: 'flex',
                alignItems: 'center',
                gap: 6,
                fontSize: 12.5,
                fontWeight: 650,
                color: 'var(--ink)',
              }}
            >
              <CheckCircle2 size={14} style={{ color: 'var(--emerald)' }} aria-hidden="true" />
              保留与输出文件
              <span className="tabular-nums muted">({keptFiles.length})</span>
            </h3>
            {keptFiles.length === 0 ? (
              <p className="muted" style={{ margin: 0, fontSize: 12 }}>
                无记录
              </p>
            ) : (
              <div className="kk-file-list">
                {keptFiles.map((f, idx) => (
                  <div key={`${f}-${idx}`} className="kk-file-pill">
                    {f}
                  </div>
                ))}
              </div>
            )}
          </div>

          <div>
            <h3
              style={{
                margin: '0 0 8px',
                display: 'flex',
                alignItems: 'center',
                gap: 6,
                fontSize: 12.5,
                fontWeight: 650,
                color: 'var(--ink)',
              }}
            >
              <Trash2 size={14} style={{ color: 'var(--danger)' }} aria-hidden="true" />
              清理垃圾文件
              <span className="tabular-nums muted">({deletedFiles.length})</span>
            </h3>
            {deletedFiles.length === 0 ? (
              <p className="muted" style={{ margin: 0, fontSize: 12 }}>
                无清理文件
              </p>
            ) : (
              <div className="kk-file-list">
                {deletedFiles.map((f, idx) => (
                  <div
                    key={`${f}-${idx}`}
                    className="kk-file-pill"
                    style={{
                      background: 'var(--danger-soft)',
                      borderColor: 'var(--danger-soft-border)',
                      color: 'var(--danger)',
                    }}
                  >
                    × {f}
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>
      ) : null}
    </Drawer>
  );
}
