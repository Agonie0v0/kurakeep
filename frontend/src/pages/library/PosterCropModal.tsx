import { useEffect, useRef, useState, type PointerEvent as ReactPointerEvent } from 'react';
import { AlertTriangle, Crop } from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Button, Callout, InlineRow, Modal, Segmented } from '../../components/ui';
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

type CropKey = keyof CropRect;
type CropDraft = Record<CropKey, string>;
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
  const [imgError, setImgError] = useState(false);
  const [lockRatio, setLockRatio] = useState(true);
  const [crop, setCrop] = useState<CropRect>({ x: 0, y: 0, w: 400, h: 600 });
  const [draft, setDraft] = useState<CropDraft>({ x: '0', y: '0', w: '400', h: '600' });
  const [saving, setSaving] = useState(false);

  const syncCrop = (next: CropRect) => {
    setCrop(next);
    setDraft({
      x: String(next.x),
      y: String(next.y),
      w: String(next.w),
      h: String(next.h),
    });
  };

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
    setImgError(false);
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
    syncCrop({ x, y, w, h });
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

  const computeCommittedRect = (
    nextDraft: CropDraft,
    changedKey?: CropKey,
  ): CropRect => {
    const parseCoord = (raw: string, fallback: number): number => {
      const t = raw.trim();
      if (!t) return fallback;
      const n = Number(t);
      return Number.isFinite(n) ? Math.round(n) : fallback;
    };
    let next: CropRect = {
      x: parseCoord(nextDraft.x, crop.x),
      y: parseCoord(nextDraft.y, crop.y),
      w: parseCoord(nextDraft.w, crop.w),
      h: parseCoord(nextDraft.h, crop.h),
    };
    if (lockRatio && natSize.w > 0 && natSize.h > 0) {
      if (changedKey === 'w') {
        let w = Math.max(32, Math.min(natSize.w, next.w));
        let h = Math.round((w * 3) / 2);
        if (h > natSize.h) {
          h = natSize.h;
          w = Math.max(32, Math.round((h * 2) / 3));
        }
        next = { ...next, w, h };
      } else if (changedKey === 'h') {
        let h = Math.max(32, Math.min(natSize.h, next.h));
        let w = Math.max(32, Math.round((h * 2) / 3));
        if (w > natSize.w) {
          w = natSize.w;
          h = Math.max(32, Math.round((w * 3) / 2));
        }
        next = { ...next, w, h };
      }
    }
    return clampRect(next, natSize.w, natSize.h);
  };

  const commitDraftKey = (key: CropKey) => {
    if (natSize.w <= 0 || natSize.h <= 0) return;
    syncCrop(computeCommittedRect(draft, key));
  };

  const handleImageLoad = () => {
    const img = imgRef.current;
    if (!img) return;
    setImgError(false);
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
      syncCrop(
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
      syncCrop(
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
    const changedKey: CropKey | undefined =
      draft.w.trim() !== String(crop.w)
        ? 'w'
        : draft.h.trim() !== String(crop.h)
          ? 'h'
          : undefined;
    const finalCrop = computeCommittedRect(draft, changedKey);
    syncCrop(finalCrop);
    if (finalCrop.w <= 0 || finalCrop.h <= 0) {
      toast.warning('请先设置有效的裁切区域');
      return;
    }
    setSaving(true);
    try {
      const res = await api.cropMediaArtwork(itemId, {
        ...finalCrop,
        source: sourceKind,
      });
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
                onChange={(k) => {
                  if (k === sourceKind) return;
                  setSourceKind(k);
                  setNatSize({ w: 0, h: 0 });
                  setImgError(false);
                }}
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

        {imgError ? (
          <Callout
            tone="danger"
            icon={<AlertTriangle size={15} />}
            title="预览图加载失败"
            data-testid="media-crop-error"
          >
            无法加载当前选择的 {sourceKind === 'fanart' ? 'Fanart 剧照' : 'Poster 海报'} 原图，请检查图片是否存在或切换裁切来源。
          </Callout>
        ) : null}

        <div className="u-flex u-justify-center">
          <div className="media-crop-stage">
            {srcUrl && !imgError ? (
              <img
                key={srcUrl}
                ref={imgRef}
                src={srcUrl}
                alt={title}
                onLoad={handleImageLoad}
                onError={() => {
                  setNatSize({ w: 0, h: 0 });
                  setImgError(true);
                }}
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
            原图尺寸：
            {imgError
              ? '加载失败'
              : natSize.w > 0
                ? `${natSize.w} × ${natSize.h}`
                : '加载中…'}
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
                value={draft[key]}
                onChange={(e) => {
                  const val = e.target.value;
                  setDraft((prev) => ({ ...prev, [key]: val }));
                }}
                onBlur={() => commitDraftKey(key)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') {
                    e.preventDefault();
                    commitDraftKey(key);
                  }
                }}
              />
            </InlineRow>
          ))}
        </InlineRow>
      </div>
    </Modal>
  );
}
