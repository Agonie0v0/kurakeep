import { useEffect, useState } from 'react';
import { AlertTriangle, Film, Play, RotateCw } from 'lucide-react';
import { Button, Callout, InlineRow, Modal, Segmented } from '../../components/ui';
import { buildMediaStreamUrl } from '../../lib/api';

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

  useEffect(() => {
    if (!open) return;
    setKind(initialKind);
    setTranscode(false);
    setSeekInput('0');
    setAppliedSeek(0);
    setStreamError('');
  }, [open, itemId, initialKind]);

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
          />
        ) : null}

        <div className="t-meta mono u-break-all">{src}</div>
      </div>
    </Modal>
  );
}
