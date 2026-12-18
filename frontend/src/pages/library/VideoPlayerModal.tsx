import { useEffect, useRef, useState } from 'react';
import { AlertTriangle, Film, Play, RotateCw } from 'lucide-react';
import { Button, Callout, InlineRow, Modal, Segmented } from '../../components/ui';
import { api, buildMediaStreamUrl } from '../../lib/api';

interface LoadedSubtitleTrack {
  id: number;
  label: string;
  srcLang: string;
  url: string;
  isDefault: boolean;
}

function normalizeAssTime(raw: string): string {
  const m = raw.trim().match(/^(\d+):(\d{2}):(\d{2})\.(\d{1,3})$/);
  if (!m) return raw.trim();
  const hh = m[1]!.padStart(2, '0');
  const mm = m[2]!;
  const ss = m[3]!;
  const ms = (m[4]! + '000').slice(0, 3);
  return `${hh}:${mm}:${ss}.${ms}`;
}

function convertSubtitleToWebVTT(rawText: string, format?: string): string {
  const clean = rawText.replace(/^\uFEFF/, '').replace(/\r\n/g, '\n').replace(/\r/g, '\n');
  const trimmed = clean.trim();
  if (!trimmed) return 'WEBVTT\n\n';
  const fmt = (format || '').toLowerCase();
  if (fmt === 'vtt' || /^WEBVTT\b/i.test(trimmed)) {
    return /^WEBVTT\b/i.test(trimmed) ? clean : `WEBVTT\n\n${clean}`;
  }
  if (fmt === 'ass' || fmt === 'ssa' || /\[Events\]/i.test(clean) || /^Dialogue:/m.test(clean)) {
    const cues: string[] = [];
    let textIdx = 9;
    for (const line of clean.split('\n')) {
      if (/^Format:/i.test(line)) {
        const cols = line.slice(7).split(',').map((c) => c.trim().toLowerCase());
        const found = cols.indexOf('text');
        if (found >= 0) textIdx = found;
        continue;
      }
      if (!/^Dialogue:/i.test(line)) continue;
      const body = line.slice(9);
      const parts = body.split(',');
      if (parts.length <= textIdx) continue;
      const start = normalizeAssTime(parts[1] ?? '');
      const end = normalizeAssTime(parts[2] ?? '');
      const dialogue = parts
        .slice(textIdx)
        .join(',')
        .replace(/\{[^}]*\}/g, '')
        .replace(/\\N/g, '\n')
        .replace(/\\n/g, '\n')
        .replace(/\\h/g, ' ')
        .trim();
      if (start && end && dialogue) {
        cues.push(`${start} --> ${end}\n${dialogue}`);
      }
    }
    return `WEBVTT\n\n${cues.join('\n\n')}\n`;
  }
  const vttBody = clean.replace(
    /^(\s*)(\d{1,2}):(\d{2}):(\d{2}),(\d{1,3})\s*-->\s*(\d{1,2}):(\d{2}):(\d{2}),(\d{1,3})(.*)$/gm,
    (_m, indent, h1, m1, s1, ms1, h2, m2, s2, ms2, rest) =>
      `${indent}${String(h1).padStart(2, '0')}:${m1}:${s1}.${String(ms1).padEnd(3, '0')} --> ${String(h2).padStart(2, '0')}:${m2}:${s2}.${String(ms2).padEnd(3, '0')}${rest}`,
  );
  return `WEBVTT\n\n${vttBody}\n`;
}

function isPreferredZhSubtitle(lang?: string, fileName?: string): boolean {
  const l = (lang || '').trim().toLowerCase();
  const n = (fileName || '').trim().toLowerCase();
  return /^(zh|chi|chs|cht|cmn)/.test(l) || /(?:^|[-_.])(zh|chs|cht|chinese|中字)(?:[-_.]|$)/.test(n);
}

export interface VideoPlayerModalProps {
  open: boolean;
  itemId: number;
  title: string;
  initialKind?: 'feature' | 'trailer';
  hasTrailer?: boolean;
  onClose: () => void;
}

export function VideoPlayerModal({
  open,
  itemId,
  title,
  initialKind = 'feature',
  hasTrailer = false,
  onClose,
}: VideoPlayerModalProps) {
  const [kind, setKind] = useState<'feature' | 'trailer'>(initialKind);
  const [transcode, setTranscode] = useState(false);
  const [seekInput, setSeekInput] = useState('0');
  const [appliedSeek, setAppliedSeek] = useState(0);
  const [streamError, setStreamError] = useState('');
  const [tracks, setTracks] = useState<LoadedSubtitleTrack[]>([]);
  const trackUrlsRef = useRef<string[]>([]);

  useEffect(() => {
    if (!open) return;
    setKind(initialKind);
    setTranscode(false);
    setSeekInput('0');
    setAppliedSeek(0);
    setStreamError('');
  }, [open, itemId, initialKind]);

  useEffect(() => {
    const revokeTracks = (urls: string[]) => {
      for (const u of urls) {
        try {
          URL.revokeObjectURL(u);
        } catch {
          // ignore revoke failures
        }
      }
    };

    if (!open || !itemId) {
      revokeTracks(trackUrlsRef.current);
      trackUrlsRef.current = [];
      setTracks([]);
      return;
    }

    let cancelled = false;
    void (async () => {
      try {
        const listRes = await api.listMediaSubtitles(itemId);
        if (cancelled) return;
        const candidates = (listRes.items ?? []).slice(0, 6);
        if (candidates.length === 0) {
          setTracks([]);
          return;
        }
        const loaded = await Promise.all(
          candidates.map(async (sub) => {
            try {
              const prev = await api.getMediaSubtitle(itemId, sub.id, 10000);
              const rawText =
                prev.text || (Array.isArray(prev.lines) ? prev.lines.join('\n') : '');
              if (!rawText.trim()) return null;
              const vtt = convertSubtitleToWebVTT(rawText, prev.format || sub.format);
              const url = URL.createObjectURL(
                new Blob([vtt], { type: 'text/vtt;charset=utf-8' }),
              );
              return {
                id: sub.id,
                label: sub.lang ? `${sub.lang} (${sub.file_name})` : sub.file_name,
                srcLang: sub.lang || 'zh',
                url,
                preferredZh: isPreferredZhSubtitle(sub.lang, sub.file_name),
              };
            } catch {
              return null;
            }
          }),
        );
        const valid = loaded.filter((t): t is NonNullable<typeof t> => t !== null);
        if (cancelled) {
          revokeTracks(valid.map((t) => t.url));
          return;
        }
        const defaultIdx = Math.max(
          0,
          valid.findIndex((t) => t.preferredZh),
        );
        const finalTracks: LoadedSubtitleTrack[] = valid.map((t, idx) => ({
          id: t.id,
          label: t.label,
          srcLang: t.srcLang,
          url: t.url,
          isDefault: idx === defaultIdx,
        }));
        revokeTracks(trackUrlsRef.current);
        trackUrlsRef.current = finalTracks.map((t) => t.url);
        setTracks(finalTracks);
      } catch {
        if (!cancelled) setTracks([]);
      }
    })();

    return () => {
      cancelled = true;
      revokeTracks(trackUrlsRef.current);
      trackUrlsRef.current = [];
    };
  }, [open, itemId]);

  const src = open
    ? buildMediaStreamUrl(itemId, {
        kind,
        transcode,
        seek: transcode && appliedSeek > 0 ? appliedSeek : undefined,
      })
    : '';

  const applySeek = () => {
    const val = Number(seekInput.trim() || '0');
    if (Number.isNaN(val) || val < 0) return;
    setStreamError('');
    setAppliedSeek(val);
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={`在线播放 · ${title}`}
      className="media-modal-wide"
      heading={
        <InlineRow gap="2" className="u-min-w-0">
          <Film size={17} className="u-accent" aria-hidden="true" />
          <h2 className="trunc">{title}</h2>
        </InlineRow>
      }
    >
      <div className="u-grid u-gap-3">
        <InlineRow justify="between" wrap gap="2">
          <InlineRow gap="2" wrap>
            {hasTrailer ? (
              <Segmented
                ariaLabel="播放源类型"
                value={kind}
                onChange={(next) => {
                  setKind(next);
                  setStreamError('');
                  setAppliedSeek(0);
                }}
                options={[
                  { value: 'feature', label: '正片' },
                  { value: 'trailer', label: '预告片' },
                ]}
              />
            ) : (
              <span className="badge b-accent">正片播放</span>
            )}

            <Segmented
              ariaLabel="流媒体传输模式"
              value={transcode ? 'transcode' : 'native'}
              onChange={(mode) => {
                setTranscode(mode === 'transcode');
                setStreamError('');
                if (mode === 'native') setAppliedSeek(0);
              }}
              options={[
                { value: 'native', label: '原生直连 (Range)' },
                { value: 'transcode', label: 'FFmpeg 兼容转码' },
              ]}
            />
          </InlineRow>

          {transcode ? (
            <InlineRow gap="2">
              <label className="t-meta" htmlFor="media-player-seek">
                起始秒数
              </label>
              <input
                id="media-player-seek"
                type="number"
                min={0}
                step={10}
                className="input is-sm tnum"
                style={{ width: '5.5rem' }}
                value={seekInput}
                onChange={(e) => setSeekInput(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') applySeek();
                }}
              />
              <Button size="sm" onClick={applySeek}>
                <Play size={13} aria-hidden="true" />
                跳转
              </Button>
            </InlineRow>
          ) : null}
        </InlineRow>

        {streamError ? (
          <Callout
            tone="warn"
            icon={<AlertTriangle size={16} />}
            title="浏览器无法直接解码或读取当前流"
            actions={
              !transcode ? (
                <Button
                  size="sm"
                  variant="primary"
                  onClick={() => {
                    setStreamError('');
                    setTranscode(true);
                  }}
                >
                  <RotateCw size={13} aria-hidden="true" />
                  切换为 FFmpeg 兼容转码
                </Button>
              ) : undefined
            }
          >
            {streamError}
          </Callout>
        ) : null}

        {src ? (
          <video
            key={src}
            src={src}
            controls
            autoPlay
            playsInline
            className="media-video-box"
            data-testid="media-video-player"
            onError={() => {
              setStreamError(
                transcode
                  ? 'FFmpeg 转码流播放失败，请检查服务端 ffmpeg 与存储连接状态。'
                  : '可能由于封装/编码不被当前浏览器支持（如 MKV/HEVC），建议切换为「FFmpeg 兼容转码」。',
              );
            }}
          >
            {kind === 'feature'
              ? tracks.map((t) => (
                  <track
                    key={t.id}
                    kind="subtitles"
                    src={t.url}
                    srcLang={t.srcLang}
                    label={t.label}
                    default={t.isDefault}
                  />
                ))
              : null}
          </video>
        ) : null}

        <InlineRow justify="between" wrap gap="2" className="t-meta">
          <span>
            播放模式：{kind === 'trailer' ? '预告片' : '正片'} ·{' '}
            {transcode ? 'FFmpeg 兼容转码流' : '原生直连流 (Range)'}
          </span>
          {kind === 'feature' ? (
            <span data-testid="media-player-subtitles-status">
              {tracks.length > 0
                ? `已挂载外挂字幕 ${tracks.length} 条（可在播放器字幕菜单切换）`
                : '暂无可用外挂字幕'}
            </span>
          ) : null}
        </InlineRow>
      </div>
    </Modal>
  );
}
