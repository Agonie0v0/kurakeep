import { useEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { THEME_PRESETS, type AppearanceController } from '../lib/theme';

export interface ThemeCardsProps {
  controller: AppearanceController;
  /** 选中后的回调（弹层用它在切换后保持打开，设置页可忽略） */
  onSelected?: () => void;
}

/** 主题预览卡网格：点击即时切换并持久化（弹层 2 列、设置页自适应） */
export function ThemeCards({ controller, onSelected }: ThemeCardsProps) {
  const { activePreset, selectPreset } = controller;
  return (
    <div className="theme-grid" role="group" aria-label="主题">
      {THEME_PRESETS.map((preset) => {
        const selected = activePreset === preset.id;
        return (
          <button
            key={preset.id}
            type="button"
            className={`theme-card${selected ? ' on' : ''}`}
            aria-pressed={selected}
            data-testid={`theme-${preset.id}`}
            onClick={() => {
              selectPreset(preset.id);
              onSelected?.();
            }}
          >
            <div className="theme-pv" style={{ background: preset.previewBg }}>
              <i style={{ background: preset.previewAccent }} />
              <b />
              <b />
            </div>
            <div className="t-item">{preset.name}</div>
            <div className="t-meta">{preset.subtitle}</div>
          </button>
        );
      })}
    </div>
  );
}

export interface ThemePickerProps {
  controller: AppearanceController;
  /** 弹层底部「更多外观设置」入口 */
  openMore?: () => void;
}

/** 顶栏「主题」按钮 + 2 列主题预览卡弹层（点击外部 / Esc 关闭） */
export function ThemePicker({ controller, openMore }: ThemePickerProps) {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const pop = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!open) return;
    const onPointerDown = (event: MouseEvent) => {
      const target = event.target as Node | null;
      if (!target) return;
      if (pop.current?.contains(target) || trigger.current?.contains(target)) {
        return;
      }
      setOpen(false);
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setOpen(false);
        trigger.current?.focus({ preventScroll: true });
      }
    };
    document.addEventListener('mousedown', onPointerDown);
    document.addEventListener('keydown', onKeyDown);
    return () => {
      document.removeEventListener('mousedown', onPointerDown);
      document.removeEventListener('keydown', onKeyDown);
    };
  }, [open]);

  return (
    <>
      <button
        ref={trigger}
        type="button"
        className="btn"
        data-theme-btn
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-label="切换主题"
        onClick={() => setOpen((prev) => !prev)}
      >
        <i className="swatch" aria-hidden="true" />
        <span className="btn-label">主题</span>
      </button>
      {open
        ? createPortal(
            <div
              ref={pop}
              className="pop"
              role="dialog"
              aria-label="选择主题"
            >
              <h3 className="t-section">选择主题</h3>
              <ThemeCards controller={controller} />
              {openMore ? (
                <button
                  type="button"
                  className="pop-more"
                  onClick={() => {
                    setOpen(false);
                    openMore();
                  }}
                >
                  更多外观设置（强调色、玻璃透明度、密度）…
                </button>
              ) : null}
            </div>,
            document.body,
          )
        : null}
    </>
  );
}
