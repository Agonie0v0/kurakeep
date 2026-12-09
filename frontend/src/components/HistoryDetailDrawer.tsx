import { useEffect, useMemo, useRef, useState, type CSSProperties, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { AlertTriangle, Camera, Link2, Sparkles, Upload, X } from 'lucide-react';
import { api, buildCnCoverUrl, buildMetaTubeImageUrl } from '../lib/api';
import {
  actionLabel, coverSourceLabel, formatBytes, formatTimestamp, isTruthyFlag, safeParseJsonArray,
} from '../lib/format';
import type { HistoryItem } from '../types/api';
import { useToast } from './Toast';
import { Badge, Button, artIndexFor } from './ui';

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

/** 按优先级给出封面候选地址：日区走 MetaTube 代理，国产走本地封面缓存。 */
export function coverSources(
  item: HistoryItem,
  variant: 'poster' | 'backdrop',
  bust?: number,
): string[] {
  const out: string[] = [];
  if (item.media_type === 'jav') {
    const kinds: Array<'primary' | 'thumb'> = variant === 'poster' ? ['primary', 'thumb'] : ['thumb', 'primary'];
    for (const kind of kinds) {
      const url = buildMetaTubeImageUrl(item.jav_provider, item.jav_id, kind);
      if (url) out.push(url);
    }
  }
  if (item.cover_file) {
    out.push(buildCnCoverUrl(item.id, bust ? `${item.cover_file}-${bust}` : item.cover_file));
  }
  return out;
}

/**
 * 影片封面：有真实封面时盖在渐变占位之上，全部加载失败则保留渐变占位（带番号）。
 * 渲染 .art 容器，children 放在封面上层（如 .art-top 徽标）。
 */
export function MediaCover({
  item,
  variant,
  bust,
  codeSize,
  style,
  children,
}: {
  item: HistoryItem;
  variant: 'poster' | 'backdrop';
  bust?: number;
  codeSize?: string;
  style?: CSSProperties;
  children?: ReactNode;
}) {
  const sources = useMemo(() => coverSources(item, variant, bust), [item, variant, bust]);
  const sourceKey = sources.join('|');
  const [idx, setIdx] = useState(0);
  const [loaded, setLoaded] = useState(false);
  useEffect(() => {
    setIdx(0);
    setLoaded(false);
  }, [sourceKey]);

  const code = item.jav_number || (item.media_type === 'jav' ? 'JAV' : 'CN');
  const seed = item.jav_number || item.original_name || String(item.id);
  const src = sources[idx];

  return (
    <div className={`art art-${artIndexFor(seed)} ${variant}`} style={style}>
      {src ? (
        <img
          key={src}
          src={src}
          alt={item.jav_title || item.original_name}
          loading="lazy"
          referrerPolicy="no-referrer"
          onLoad={() => setLoaded(true)}
          onError={() => { setLoaded(false); setIdx((n) => n + 1); }}
          style={{
            position: 'absolute', inset: 0, width: '100%', height: '100%',
            objectFit: 'cover', zIndex: 0, opacity: loaded ? 1 : 0, transition: 'opacity 200ms',
          }}
        />
      ) : null}
      {children}
      <div className="art-code" style={codeSize ? { fontSize: codeSize } : undefined}>{code}</div>
    </div>
  );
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

  const isJav = item.media_type === 'jav';
  const isDry = isTruthyFlag(item.dry_run);
  const aiUsed = isTruthyFlag(item.ai_used);
  const actors = safeParseJsonArray<string>(item.jav_actors);
  const keptFiles = safeParseJsonArray<string>(item.kept_files);
  const deletedFiles = safeParseJsonArray<string>(item.deleted_files);
  const title = item.jav_title || item.original_name;

  const qualityDetail = useMemo<Record<string, unknown> | null>(() => {
    if (!item.quality_json || !item.quality_json.trim()) return null;
    try {
      const parsed = JSON.parse(item.quality_json);
      return parsed && typeof parsed === 'object' && !Array.isArray(parsed)
        ? (parsed as Record<string, unknown>)
        : null;
    } catch {
      return null;
    }
  }, [item.quality_json]);

  const qualityEntries = useMemo<Array<{ label: string; value: string }>>(() => {
    if (!qualityDetail) return [];
    const out: Array<{ label: string; value: string }> = [];
    const w = qualityDetail.width;
    const h = qualityDetail.height;
    if (typeof w === 'number' && typeof h === 'number' && w > 0 && h > 0) {
      out.push({ label: '分辨率', value: `${w} × ${h}` });
    }
    const labelMap: Record<string, string> = {
      video_codec: '视频编码',
      codec: '视频编码',
      audio_codec: '音频编码',
      bitrate: '码率',
      bit_rate: '码率',
      duration: '时长',
      duration_sec: '时长',
      fps: '帧率',
      container: '容器',
      tier: '画质分级',
    };
    const seen = new Set<string>();
    for (const [k, v] of Object.entries(qualityDetail)) {
      if (k === 'width' || k === 'height' || v === null || v === undefined || v === '') continue;
      const lbl = labelMap[k] ?? k;
      if (seen.has(lbl)) continue;
      seen.add(lbl);
      let formatted = String(v);
      if ((k === 'duration' || k === 'duration_sec') && typeof v === 'number' && v > 0) {
        const mins = Math.floor(v / 60);
        const secs = Math.round(v % 60);
        formatted = mins > 0 ? `${mins} 分 ${secs} 秒` : `${secs} 秒`;
      } else if ((k === 'bitrate' || k === 'bit_rate') && typeof v === 'number' && v > 1000) {
        formatted = `${(v / 1_000_000).toFixed(2)} Mbps`;
      }
      out.push({ label: lbl, value: formatted });
    }
    return out;
  }, [qualityDetail]);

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

  const fileGroups = [
    { key: 'kept', label: '保留文件', files: keptFiles, testId: 'drawer-kept-files', del: false },
    { key: 'deleted', label: '已清理垃圾', files: deletedFiles, testId: 'drawer-deleted-files', del: true },
  ];

  return (
    <div style={{ display: 'grid', gap: '1rem' }} data-testid={testId}>
      <MediaCover
        item={item}
        variant="backdrop"
        bust={coverBust}
        codeSize="1.5rem"
        style={{ borderRadius: '0.75rem' }}
      >
        <div className="art-top">
          <span className="chip-on-art">{isJav ? '日区' : '国产'}{item.jav_provider ? ` · ${item.jav_provider}` : ''}</span>
          {item.jav_suffix ? <span className="chip-on-art">{item.jav_suffix}</span> : null}
        </div>
      </MediaCover>

      <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.375rem' }}>
        {actors.map((a) => <span key={a} className="badge b-jav">{a}</span>)}
        {item.jav_provider ? (
          <span className="badge mono">{item.jav_provider}{item.jav_id ? ` / ${item.jav_id}` : ''}</span>
        ) : null}
        {item.action === 'ingested' && !isDry ? (
          <span className="badge b-ok">已入库 · {formatTimestamp(item.ts)}</span>
        ) : (
          <>
            <span className={`badge ${item.action === 'error' ? 'b-danger' : 'b-warn'}`}>{actionLabel(item.action)}</span>
            {isDry ? <span className="badge b-warn">干跑</span> : null}
            <span className="badge mono">{formatTimestamp(item.ts)}</span>
          </>
        )}
        {aiUsed ? <Badge variant="info"><Sparkles size={11} aria-hidden="true" />AI</Badge> : null}
        {item.quality_tier ? <span className="badge b-accent mono">{item.quality_tier}</span> : null}
        {item.file_size ? <span className="badge mono tnum">{formatBytes(item.file_size)}</span> : null}
        {item.emby_status === 'synced' ? <span className="badge b-ok">Emby 已同步</span> : null}
        {item.emby_status === 'missing' ? <span className="badge b-danger">Emby 未匹配</span> : null}
        {item.emby_status === 'pending' ? <span className="badge b-warn">Emby 待同步</span> : null}
        {item.link_status === 'missing' ? <span className="badge b-danger">死链</span> : null}
        {item.link_status === 'ok' ? <span className="badge b-ok">云端链接正常</span> : null}
        {!inInspector ? <span className="badge mono">#{item.id}</span> : null}
      </div>

      {item.suspect_reason ? (
        <div className="notice-bar" role="status">
          <span style={{ display: 'inline-flex', alignItems: 'center', gap: '0.375rem' }}>
            <AlertTriangle size={14} aria-hidden="true" />
            疑似假片告警：{item.suspect_reason}
          </span>
        </div>
      ) : null}

      <div className="kv">
        <span className="t-label">片名</span>
        <span className="kv-v">{title}</span>
      </div>
      <div className="kv">
        <span className="t-label">源路径</span>
        <span className="kv-v mono">{item.source_path || item.original_name || '—'}</span>
      </div>
      <div className="kv">
        <span className="t-label">目标目录</span>
        <span className="kv-v mono">{item.target_dir || '—'}</span>
      </div>
      {qualityEntries.length > 0 || item.fingerprint || item.last_checked_at ? (
        <div className="kv" style={{ gap: '0.375rem' }}>
          <span className="t-label">媒体质量与巡检指纹</span>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.375rem' }}>
            {qualityEntries.map((entry) => (
              <span key={entry.label} className="badge mono">
                {entry.label}: {entry.value}
              </span>
            ))}
            {item.fingerprint ? (
              <span className="badge b-violet mono">指纹: {item.fingerprint}</span>
            ) : null}
            {item.last_checked_at ? (
              <span className="badge mono">巡检: {formatTimestamp(item.last_checked_at)}</span>
            ) : null}
          </div>
        </div>
      ) : null}
      {item.message ? (
        <div className="kv">
          <span className="t-label">处理说明</span>
          <span className="kv-v">{item.message}</span>
        </div>
      ) : null}

      {!isJav ? (
        <div className="kv" data-testid="cn-cover-panel" style={{ gap: '0.5rem' }}>
          <span className="t-label">封面工坊 · {coverSourceLabel(item.cover_source)}</span>
          <div style={{ display: 'flex', gap: '0.5rem', flexWrap: 'wrap', alignItems: 'center' }}>
            {isDry ? (
              <span className="badge b-warn">干跑无实片，仅支持本地 / URL</span>
            ) : (
              <>
                <input
                  type="number"
                  min={0}
                  step={1}
                  value={timestampInput}
                  onChange={(e) => setTimestampInput(e.target.value)}
                  placeholder="留空自动择优 / 秒数"
                  aria-label="抽帧时间点（秒）"
                  className="input tnum"
                  style={{ width: '11rem' }}
                />
                <Button size="sm" variant="primary" loading={busy === 'capture'} disabled={busy !== null} onClick={() => void handleCapture()}>
                  <Camera size={13} aria-hidden="true" />FFmpeg 重新截图
                </Button>
              </>
            )}
            <input ref={fileInputRef} type="file" accept="image/*" hidden onChange={(e) => void handleFileSelected(e.target.files?.[0])} />
            <Button size="sm" loading={busy === 'upload'} disabled={busy !== null} onClick={() => fileInputRef.current?.click()}>
              <Upload size={13} aria-hidden="true" />上传本地封面
            </Button>
          </div>
          <div style={{ display: 'flex', gap: '0.5rem' }}>
            <input
              type="url"
              value={imageUrlInput}
              onChange={(e) => setImageUrlInput(e.target.value)}
              onKeyDown={(e) => { if (e.key === 'Enter') void handleUploadUrl(); }}
              placeholder="http(s) 图片链接..."
              aria-label="远程封面图片链接"
              className="input mono"
              style={{ flex: 1 }}
            />
            <Button size="sm" loading={busy === 'url'} disabled={busy !== null} onClick={() => void handleUploadUrl()}>
              <Link2 size={13} aria-hidden="true" />URL 替换
            </Button>
          </div>
        </div>
      ) : null}

      {fileGroups.map((g) => (
        g.del && g.files.length === 0 ? null : (
          <div className="kv" key={g.key}>
            <span className="t-label">{g.label} ({g.files.length})</span>
            {g.files.length === 0 ? (
              <span className="t-meta">无记录</span>
            ) : (
              <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.375rem' }} data-testid={g.testId}>
                {g.files.map((f, idx) => (
                  <span key={`${f}-${idx}`} className={`badge mono${g.del ? ' b-danger' : ''}`} style={{ height: 'auto', minHeight: '1.25rem', whiteSpace: 'normal', wordBreak: 'break-all' }}>
                    {f}
                  </span>
                ))}
              </div>
            )}
          </div>
        )
      ))}
    </div>
  );
}

export function HistoryDetailDrawer({ item, onClose, onItemUpdated }: HistoryDetailDrawerProps) {
  const open = item !== null;
  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, onClose]);

  if (!item) return null;
  const heading = item.jav_number
    ? `${item.jav_number} · ${item.jav_title || item.original_name}`
    : item.jav_title || item.original_name;

  return createPortal(
    <div className="overlay" onClick={onClose} role="dialog" aria-modal="true" aria-label={heading}>
      <aside className="drawer" onClick={(e) => e.stopPropagation()}>
        <div className="panel-head">
          <h3 className="t-section trunc" style={{ minWidth: 0 }}>{heading}</h3>
          <button type="button" className="btn btn-sm btn-ghost btn-icon" onClick={onClose} aria-label="关闭详情">
            <X size={16} aria-hidden="true" />
          </button>
        </div>
        <div className="drawer-body">
          <HistoryDetailContent item={item} onItemUpdated={onItemUpdated} testId="history-detail-drawer" />
        </div>
      </aside>
    </div>,
    document.body,
  );
}
