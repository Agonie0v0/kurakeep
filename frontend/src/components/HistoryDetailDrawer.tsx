import { useEffect, useRef, useState } from 'react';
import {
  Camera, CheckCircle2, Film, Image as ImageIcon, Link2, Sparkles, Trash2, Upload,
} from 'lucide-react';
import { api, buildCnCoverUrl } from '../lib/api';
import {
  actionLabel, coverSourceLabel, formatTimestamp, isTruthyFlag, safeParseJsonArray,
} from '../lib/format';
import type { HistoryItem } from '../types/api';
import { CoverThumb } from './CoverThumb';
import { Drawer } from './Drawer';
import { useToast } from './Toast';
import { Badge, Button, IconChip } from './ui';

export interface HistoryDetailContentProps {
  item: HistoryItem;
  onItemUpdated?: (updated: HistoryItem) => void;
  testId?: string;
  inInspector?: boolean;
}

export interface HistoryDetailDrawerProps {
  item: HistoryItem | null;
  onClose: () => void;
  onItemUpdated?: (updated: HistoryItem) => void;
}

function actionBadgeVariant(action: string): 'ok' | 'danger' | 'warn' | 'neutral' {
  if (action === 'ingested') return 'ok';
  if (action === 'error') return 'danger';
  if (action === 'review') return 'warn';
  return 'neutral';
}

export function HistoryDetailContent({
  item,
  onItemUpdated,
  testId,
  inInspector = false,
}: HistoryDetailContentProps) {
  const toast = useToast();
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const activeItemIdRef = useRef(item.id);
  activeItemIdRef.current = item.id;

  const [timestampInput, setTimestampInput] = useState('');
  const [imageUrlInput, setImageUrlInput] = useState('');
  const [busy, setBusy] = useState<'capture' | 'upload' | 'url' | null>(null);
  const [coverBust, setCoverBust] = useState(0);

  useEffect(() => {
    setTimestampInput('');
    setImageUrlInput('');
    setBusy(null);
    setCoverBust(0);
  }, [item.id]);

  const isDry = isTruthyFlag(item.dry_run);
  const aiUsed = isTruthyFlag(item.ai_used);
  const actors = safeParseJsonArray<string>(item.jav_actors);
  const keptFiles = safeParseJsonArray<string>(item.kept_files);
  const deletedFiles = safeParseJsonArray<string>(item.deleted_files);

  const handleCapture = async () => {
    const targetId = item.id;
    const rawSec = timestampInput.trim();
    let sec: number | undefined;
    if (rawSec !== '') {
      const parsed = Number(rawSec);
      if (Number.isNaN(parsed) || parsed < 0) {
        toast.warning('请输入有效秒数（≥ 0）');
        return;
      }
      sec = parsed;
    }
    setBusy('capture');
    try {
      const res = await api.captureHistoryCover(targetId, sec);
      if (activeItemIdRef.current === targetId) setCoverBust(Date.now());
      onItemUpdated?.(res.item);
      toast.success('封面抽帧完成');
    } catch (err) {
      toast.error('抽帧失败', err instanceof Error ? err.message : undefined);
    } finally {
      if (activeItemIdRef.current === targetId) setBusy(null);
    }
  };

  const handleFileSelected = async (file: File | undefined) => {
    if (!file) return;
    const targetId = item.id;
    setBusy('upload');
    try {
      const res = await api.uploadHistoryCoverFile(targetId, file);
      if (activeItemIdRef.current === targetId) setCoverBust(Date.now());
      onItemUpdated?.(res.item);
      toast.success('封面已替换');
    } catch (err) {
      toast.error('上传失败', err instanceof Error ? err.message : undefined);
    } finally {
      if (activeItemIdRef.current === targetId) setBusy(null);
      if (fileInputRef.current) fileInputRef.current.value = '';
    }
  };

  const handleUploadUrl = async () => {
    const targetId = item.id;
    const u = imageUrlInput.trim();
    if (!u) {
      toast.warning('请输入 http/https 图片链接');
      return;
    }
    setBusy('url');
    try {
      const res = await api.uploadHistoryCoverUrl(targetId, u);
      if (activeItemIdRef.current === targetId) {
        setImageUrlInput('');
        setCoverBust(Date.now());
      }
      onItemUpdated?.(res.item);
      toast.success('封面已替换');
    } catch (err) {
      toast.error('拉取图片失败', err instanceof Error ? err.message : undefined);
    } finally {
      if (activeItemIdRef.current === targetId) setBusy(null);
    }
  };

  const fileSections = [
    { title: '保留与输出', Icon: CheckCircle2, tone: 'ok' as const, files: keptFiles, testId: 'drawer-kept-files', isDel: false },
    { title: '清理文件', Icon: Trash2, tone: 'coral' as const, files: deletedFiles, testId: 'drawer-deleted-files', isDel: true },
  ];

  return (
    <div className="kk-stack" data-testid={testId}>
      <div className="kk-bar-group">
        <span className="kk-bar-meta tabular-nums">
          {inInspector ? formatTimestamp(item.ts) : `#${item.id} · ${formatTimestamp(item.ts)}`}
        </span>
        {!inInspector ? (
          <>
            <Badge variant={item.media_type === 'jav' ? 'coral-solid' : 'brand-solid'}>
              {item.media_type === 'jav' ? '日区' : '国产'}
            </Badge>
            <Badge variant={actionBadgeVariant(item.action)}>{actionLabel(item.action)}</Badge>
          </>
        ) : null}
        <Badge variant={isDry ? 'warn' : 'ok'}>{isDry ? '干跑' : '正式'}</Badge>
        {item.jav_number ? <Badge variant="coral">{item.jav_number}</Badge> : null}
        {item.jav_suffix ? <Badge variant="neutral">{item.jav_suffix}</Badge> : null}
        {aiUsed ? (
          <Badge variant="info"><Sparkles size={11} aria-hidden="true" />AI</Badge>
        ) : null}
      </div>

      {item.media_type === 'jav' && (item.jav_title || item.jav_provider) ? (
        <div className="kk-card-subtle detail-hero-card">
          <div className="detail-hero-media">
            <CoverThumb
              provider={item.jav_provider}
              movieId={item.jav_id}
              kind="thumb"
              alt={item.jav_title || item.original_name}
              fallbackLabel={item.jav_number || 'JAV'}
            />
          </div>
          <div className="kk-list-main" style={{ gap: 6 }}>
            <strong style={{ overflowWrap: 'anywhere' }}>{item.jav_title || item.original_name}</strong>
            {actors.length > 0 ? <span className="muted">演员：{actors.join('、')}</span> : null}
            {item.jav_provider ? (
              <div className="kk-bar-group">
                <Film size={13} className="muted" aria-hidden="true" />
                <code className="kk-mono muted">{item.jav_provider} / {item.jav_id || '—'}</code>
              </div>
            ) : null}
          </div>
        </div>
      ) : null}

      {item.media_type === 'cn' ? (
        <div className="kk-card-subtle kk-section-body kk-stack" data-testid="cn-cover-panel">
          <div className="kk-bar">
            <span className="kk-bar-group">
              <IconChip icon={<ImageIcon size={14} />} tone="brand" size="sm" />
              <strong>国产封面</strong>
            </span>
            <Badge variant={item.cover_file ? 'ok' : 'neutral'}>{coverSourceLabel(item.cover_source)}</Badge>
          </div>

          <div className="detail-hero-card" style={{ padding: 0, border: 0, background: 'transparent' }}>
            <div className="detail-hero-media">
              <CoverThumb
                src={item.cover_file ? buildCnCoverUrl(item.id, coverBust ? `${item.cover_file}-${coverBust}` : item.cover_file) : null}
                alt={item.jav_title || item.original_name}
                fallbackLabel={item.jav_number || 'CN'}
              />
            </div>
            <div className="kk-list-main kk-stack">
              <strong className="kk-truncate" title={item.jav_title || item.original_name}>
                {item.jav_title || item.original_name}
              </strong>

              {isDry ? (
                <Badge variant="warn">干跑无实片，仅支持本地/URL</Badge>
              ) : (
                <div className="kk-input-row">
                  <input
                    type="number"
                    min={0}
                    step={1}
                    value={timestampInput}
                    onChange={(e) => setTimestampInput(e.target.value)}
                    placeholder="留空自动择优 / 秒数"
                    aria-label="抽帧时间点（秒）"
                    className="kk-input tabular-nums"
                  />
                  <Button size="xs" variant="secondary" loading={busy === 'capture'} disabled={busy !== null} onClick={() => void handleCapture()}>
                    <Camera size={13} aria-hidden="true" />重新抽帧
                  </Button>
                </div>
              )}

              <div className="kk-bar-group">
                <input ref={fileInputRef} type="file" accept="image/*" hidden onChange={(e) => void handleFileSelected(e.target.files?.[0])} />
                <Button size="xs" variant="secondary" loading={busy === 'upload'} disabled={busy !== null} onClick={() => fileInputRef.current?.click()}>
                  <Upload size={13} aria-hidden="true" />本地上传
                </Button>
              </div>

              <div className="kk-input-row">
                <input
                  type="url"
                  value={imageUrlInput}
                  onChange={(e) => setImageUrlInput(e.target.value)}
                  onKeyDown={(e) => { if (e.key === 'Enter') void handleUploadUrl(); }}
                  placeholder="http(s) 图片链接..."
                  aria-label="远程封面图片链接"
                  className="kk-input kk-mono"
                />
                <Button size="xs" variant="secondary" loading={busy === 'url'} disabled={busy !== null} onClick={() => void handleUploadUrl()}>
                  <Link2 size={13} aria-hidden="true" />URL 替换
                </Button>
              </div>
            </div>
          </div>
        </div>
      ) : null}

      <dl className="kk-stack">
        <div className="kk-detail-kv">
          <dt>源路径</dt>
          <dd className="kk-mono">{item.source_path || item.original_name || '—'}</dd>
        </div>
        <div className="kk-detail-kv">
          <dt>目标目录</dt>
          <dd className="kk-mono">{item.target_dir || '—'}</dd>
        </div>
        {item.message ? (
          <div className="kk-detail-kv">
            <dt>处理说明</dt>
            <dd className="muted">{item.message}</dd>
          </div>
        ) : null}
      </dl>

      <div className="detail-files-grid">
        {fileSections.map(({ title, Icon, tone, files, testId: secTestId, isDel }) => (
          <div key={secTestId} className="kk-stack" style={{ minWidth: 0 }}>
            <div className="kk-bar">
              <span className="kk-bar-group">
                <IconChip icon={<Icon size={14} />} tone={tone} size="sm" />
                <strong>{title}</strong>
              </span>
              <Badge variant={isDel && files.length > 0 ? 'danger' : 'neutral'} className="tabular-nums">
                {files.length}
              </Badge>
            </div>
            {files.length === 0 ? (
              <p className="muted">无记录</p>
            ) : (
              <div className="kk-file-list" data-testid={secTestId}>
                {files.map((f, idx) => (
                  <div key={`${f}-${idx}`} className="kk-file-pill">
                    {isDel ? <Badge variant="danger">清理</Badge> : null} {f}
                  </div>
                ))}
              </div>
            )}
          </div>
        ))}
      </div>
    </div>
  );
}

export function HistoryDetailDrawer({ item, onClose, onItemUpdated }: HistoryDetailDrawerProps) {
  return (
    <Drawer open={item !== null} onClose={onClose} title={item ? item.original_name : ''}>
      {item ? (
        <HistoryDetailContent
          item={item}
          onItemUpdated={onItemUpdated}
          testId="history-detail-drawer"
        />
      ) : null}
    </Drawer>
  );
}
