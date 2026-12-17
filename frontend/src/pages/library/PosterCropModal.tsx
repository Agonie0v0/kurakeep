import { useEffect, useRef, useState, type PointerEvent as ReactPointerEvent } from 'react';
import { Crop } from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Button, InlineRow, Modal, Segmented } from '../../components/ui';
import { api, buildMediaArtworkUrl } from '../../lib/api';
import type { ArtworkActionResult } from '../../types/api';

export interface PosterCropModalProps {
  open: boolean;
  itemId: number;
  title: string;
  hasPoster: boolean;
  hasFanart: boolean;
  bust?: number;
  onClose: () => void;
  onCropped: (result: ArtworkActionResult) => void;
}

interface CropRect {
  x: number;
  y: number;
  w: number;
  h: number;
}

type DragMode = 'move' | 'resize' | null;

export function PosterCropModal({
  open,
  itemId,
  title,
  hasPoster,
  hasFanart,
  bust,
  onClose,
  onCropped,
}: PosterCropModalProps) {
  const toast = useToast();
  const imgRef = useRef<HTMLImageElement | null>(null);
  const [sourceKind, setSourceKind] = useState<'fanart' | 'poster'>(
    hasFanart ? 'fanart' : 'poster',
  );
  const [natSize, setNatSize] = useState<{ w: number; h: number }>({ w: 0, h: 0 });
  const [dispSize, setDispSize] = useState<{ w: number; h: number }>({ w: 1, h: 1 });
  const [lockRatio, setLockRatio] = useState(true);
  const [crop, setCrop] = useState<CropRect>({ x: 0, y: 0, w: 400, h: 600 });
  const [saving, setSaving] = useState(false);

  const dragRef = useRef<{
    mode: DragMode;
    startX: number;
    startY: number;
    orig: CropRect;
  } | null>(null);

  useEffect(() => {
    if (!open) return;
    setSourceKind(hasFanart ? 'fanart' : 'poster');
    setNatSize({ w: 0, h: 0 });
  }, [open, itemId, hasFanart]);

  const applyPreset = (preset: 'right' | 'center' | 'left', nw: number, nh: number) => {
    if (nw <= 0 || nh <= 0) return;
    let h = nh;
    let w = Math.round((h * 2) / 3);
    if (w > nw) {
      w = nw;
      h = Math.round((w * 3) / 2);
    }
    const y = Math.max(0, Math.round((nh - h) / 2));
    const x =
      preset === 'right'
        ? Math.max(0, nw - w)
        : preset === 'left'
          ? 0
          : Math.max(0, Math.round((nw - w) / 2));
    setCrop({ x, y, w, h });
  };

  const clampRect = (next: CropRect, nw: number, nh: number): CropRect => {
    if (nw <= 0 || nh <= 0) return next;
    const minDim = 32;
    const w = Math.max(minDim, Math.min(nw, Math.round(next.w)));
    const h = Math.max(minDim, Math.min(nh, Math.round(next.h)));
    const x = Math.max(0, Math.min(nw - w, Math.round(next.x)));
    const y = Math.max(0, Math.min(nh - h, Math.round(next.y)));
    return { x, y, w, h };
  };

  const handleImageLoad = () => {
    const img = imgRef.current;
    if (!img) return;
    const nw = img.naturalWidth;
    const nh = img.naturalHeight;
    const rect = img.getBoundingClientRect();
    setNatSize({ w: nw, h: nh });
    setDispSize({ w: Math.max(1, rect.width), h: Math.max(1, rect.height) });
    applyPreset(sourceKind === 'fanart' ? 'right' : 'center', nw, nh);
  };

  useEffect(() => {
    if (!open) return;
    const onResize = () => {
      const img = imgRef.current;
      if (!img) return;
      const rect = img.getBoundingClientRect();
      if (rect.width > 0 && rect.height > 0) {
        setDispSize({ w: rect.width, h: rect.height });
      }
    };
    window.addEventListener('resize', onResize);
    return () => window.removeEventListener('resize', onResize);
  }, [open]);

  const scaleX = natSize.w > 0 ? dispSize.w / natSize.w : 1;
  const scaleY = natSize.h > 0 ? dispSize.h / natSize.h : 1;

  const startDrag = (mode: DragMode, e: ReactPointerEvent<HTMLElement>) => {
    e.preventDefault();
    e.stopPropagation();
    e.currentTarget.setPointerCapture(e.pointerId);
    const img = imgRef.current;
    if (img) {
      const rect = img.getBoundingClientRect();
      if (rect.width > 0 && rect.height > 0) {
        setDispSize({ w: rect.width, h: rect.height });
      }
    }
    dragRef.current = {
      mode,
      startX: e.clientX,
      startY: e.clientY,
      orig: crop,
    };
  };

  const moveDrag = (e: ReactPointerEvent<HTMLElement>) => {
    const st = dragRef.current;
    if (!st || !st.mode || natSize.w <= 0 || natSize.h <= 0) return;
    const dx = Math.round((e.clientX - st.startX) / scaleX);
    const dy = Math.round((e.clientY - st.startY) / scaleY);
    if (st.mode === 'move') {
      setCrop(
        clampRect(
          {
            ...st.orig,
            x: st.orig.x + dx,
            y: st.orig.y + dy,
          },
          natSize.w,
          natSize.h,
        ),
      );
    } else {
      let nextW = Math.max(32, st.orig.w + dx);
      let nextH = lockRatio ? Math.round((nextW * 3) / 2) : Math.max(32, st.orig.h + dy);
      if (st.orig.x + nextW > natSize.w) {
        nextW = natSize.w - st.orig.x;
        if (lockRatio) nextH = Math.round((nextW * 3) / 2);
      }
      if (st.orig.y + nextH > natSize.h) {
        nextH = natSize.h - st.orig.y;
        if (lockRatio) nextW = Math.round((nextH * 2) / 3);
      }
      setCrop(
        clampRect(
          {
            x: st.orig.x,
            y: st.orig.y,
            w: nextW,
            h: nextH,
          },
          natSize.w,
          natSize.h,
        ),
      );
    }
  };

  const endDrag = () => {
    dragRef.current = null;
  };

  const handleSubmit = async () => {
    if (crop.w <= 0 || crop.h <= 0) {
      toast.warning('请先设置有效的裁切区域');
      return;
    }
    setSaving(true);
    try {
      const res = await api.cropMediaArtwork(itemId, crop);
      toast.success('海报裁切已保存');
      onCropped(res);
      onClose();
    } catch (err) {
      toast.error('海报裁切失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSaving(false);
    }
  };

  const srcUrl = open ? buildMediaArtworkUrl(itemId, sourceKind, bust) : '';

  return (
    <Modal
      open={open}
      onClose={saving ? undefined : onClose}
      title={`手动裁切海报 · ${title}`}
      className="media-modal-wide"
      heading={
        <InlineRow gap="2" className="u-min-w-0">
          <Crop size={17} className="u-accent" aria-hidden="true" />
          <h2 className="trunc">手动裁切海报 · {title}</h2>
        </InlineRow>
      }
      footer={
        <>
          <Button variant="secondary" onClick={onClose} disabled={saving}>
            取消
          </Button>
          <Button
            variant="primary"
            loading={saving}
            disabled={natSize.w <= 0}
            onClick={() => void handleSubmit()}
            data-testid="media-crop-submit"
          >
            应用裁切并生成 Poster / Thumb
          </Button>
        </>
      }
    >
      <div className="u-grid u-gap-3">
        <InlineRow justify="between" wrap gap="2">
          <InlineRow gap="2" wrap>
            {hasFanart && hasPoster ? (
              <Segmented
                ariaLabel="裁切原图"
                value={sourceKind}
                onChange={(k) => setSourceKind(k)}
                options={[
                  { value: 'fanart', label: '使用 Fanart 裁切' },
                  { value: 'poster', label: '使用 Poster 裁切' },
                ]}
              />
            ) : null}
            <Button
              size="sm"
              onClick={() => applyPreset('right', natSize.w, natSize.h)}
              disabled={natSize.w <= 0}
            >
              右侧 2:3
            </Button>
            <Button
              size="sm"
              onClick={() => applyPreset('center', natSize.w, natSize.h)}
              disabled={natSize.w <= 0}
            >
              居中 2:3
            </Button>
            <Button
              size="sm"
              onClick={() => applyPreset('left', natSize.w, natSize.h)}
              disabled={natSize.w <= 0}
            >
              左侧 2:3
            </Button>
          </InlineRow>

          <label className="media-check-label">
            <input
              type="checkbox"
              checked={lockRatio}
              onChange={(e) => setLockRatio(e.target.checked)}
            />
            锁定 2:3 比例
          </label>
        </InlineRow>

        <div className="u-flex u-justify-center">
          <div className="media-crop-stage">
            {srcUrl ? (
              <img
                ref={imgRef}
                src={srcUrl}
                alt={title}
                onLoad={handleImageLoad}
                draggable={false}
              />
            ) : null}
            {natSize.w > 0 ? (
              <div
                className="media-crop-box"
                style={{
                  left: `${crop.x * scaleX}px`,
                  top: `${crop.y * scaleY}px`,
                  width: `${crop.w * scaleX}px`,
                  height: `${crop.h * scaleY}px`,
                }}
                onPointerDown={(e) => startDrag('move', e)}
                onPointerMove={moveDrag}
                onPointerUp={endDrag}
                onPointerCancel={endDrag}
              >
                <div
                  className="media-crop-handle"
                  aria-label="调整裁切大小"
                  onPointerDown={(e) => startDrag('resize', e)}
                  onPointerMove={moveDrag}
                  onPointerUp={endDrag}
                  onPointerCancel={endDrag}
                />
              </div>
            ) : null}
          </div>
        </div>

        <InlineRow gap="3" wrap>
          <span className="t-meta tnum">
            原图尺寸：{natSize.w > 0 ? `${natSize.w} × ${natSize.h}` : '加载中…'}
          </span>
          {(
            [
              ['x', 'X'],
              ['y', 'Y'],
              ['w', '宽 W'],
              ['h', '高 H'],
            ] as const
          ).map(([key, label]) => (
            <InlineRow key={key} gap="1">
              <label className="t-meta" htmlFor={`crop-coord-${key}`}>
                {label}
              </label>
              <input
                id={`crop-coord-${key}`}
                type="number"
                min={0}
                className="input is-sm tnum"
                style={{ width: '4.75rem' }}
                value={crop[key]}
                onChange={(e) => {
                  const v = Number(e.target.value) || 0;
                  setCrop((prev) => clampRect({ ...prev, [key]: v }, natSize.w, natSize.h));
                }}
              />
            </InlineRow>
          ))}
        </InlineRow>
      </div>
    </Modal>
  );
}
