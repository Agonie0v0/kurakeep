export type SpringPaintCallback = (value: number, velocity: number) => void;

export interface LiquidSpring {
  set: (target: number, instant?: boolean, velocity?: number) => void;
  tune: (stiffness: number, damping: number) => void;
  paint: () => void;
  stop: () => void;
  getValue: () => number;
  getVelocity: () => number;
}

interface SpringRunner {
  step: (dt: number) => boolean;
  snapToTarget: () => void;
}

const EPS_VALUE = 1e-4;
const EPS_VELOCITY = 1e-3;
const CRIT_EPS = 1e-4;

const moving = new Set<SpringRunner>();
let rafId: number | null = null;
let lastTimestamp: number | null = null;

export function prefersReducedMotion(): boolean {
  try {
    return (
      typeof globalThis.window?.matchMedia === 'function' &&
      globalThis.window.matchMedia('(prefers-reduced-motion: reduce)').matches
    );
  } catch {
    return false;
  }
}

function isDocumentHidden(): boolean {
  try {
    return typeof document !== 'undefined' && Boolean(document.hidden);
  } catch {
    return false;
  }
}

function scheduleTick() {
  if (rafId !== null || moving.size === 0) return;
  if (typeof globalThis.requestAnimationFrame !== 'function') {
    for (const runner of Array.from(moving)) {
      runner.snapToTarget();
    }
    moving.clear();
    lastTimestamp = null;
    return;
  }
  rafId = globalThis.requestAnimationFrame(tick);
}

function stopLoopIfIdle() {
  if (moving.size > 0) return;
  if (rafId !== null && typeof globalThis.cancelAnimationFrame === 'function') {
    globalThis.cancelAnimationFrame(rafId);
  }
  rafId = null;
  lastTimestamp = null;
}

function tick(time: number) {
  rafId = null;
  if (moving.size === 0) {
    lastTimestamp = null;
    return;
  }

  if (isDocumentHidden() || prefersReducedMotion()) {
    for (const runner of Array.from(moving)) {
      runner.snapToTarget();
    }
    moving.clear();
    lastTimestamp = null;
    return;
  }

  const prev = lastTimestamp === null ? time - 1000 / 60 : lastTimestamp;
  lastTimestamp = time;
  const dt = Math.min(0.1, Math.max(0, (time - prev) / 1000));

  for (const runner of Array.from(moving)) {
    const active = runner.step(dt);
    if (!active) {
      moving.delete(runner);
    }
  }

  if (moving.size > 0) {
    scheduleTick();
  } else {
    lastTimestamp = null;
  }
}

function advanceAnalytical(
  displacement: number,
  velocity: number,
  stiffness: number,
  damping: number,
  dt: number,
): [number, number] {
  if (dt <= 0) return [displacement, velocity];
  const omega0 = Math.sqrt(stiffness);
  const zeta = damping / (2 * omega0);

  if (Math.abs(zeta - 1) < CRIT_EPS) {
    const exp = Math.exp(-omega0 * dt);
    const c1 = displacement;
    const c2 = velocity + omega0 * displacement;
    const nextX = exp * (c1 + c2 * dt);
    const nextV = exp * (velocity - omega0 * c2 * dt);
    return [nextX, nextV];
  }

  if (zeta < 1) {
    const omegaD = omega0 * Math.sqrt(1 - zeta * zeta);
    const exp = Math.exp(-zeta * omega0 * dt);
    const a = displacement;
    const b = (velocity + zeta * omega0 * displacement) / omegaD;
    const cos = Math.cos(omegaD * dt);
    const sin = Math.sin(omegaD * dt);
    const nextX = exp * (a * cos + b * sin);
    const nextV =
      exp *
      ((b * omegaD - a * zeta * omega0) * cos -
        (a * omegaD + b * zeta * omega0) * sin);
    return [nextX, nextV];
  }

  const root = Math.sqrt(zeta * zeta - 1);
  const r1 = -omega0 * (zeta - root);
  const r2 = -omega0 * (zeta + root);
  const denom = r2 - r1;
  const c2 = (velocity - r1 * displacement) / denom;
  const c1 = displacement - c2;
  const e1 = Math.exp(r1 * dt);
  const e2 = Math.exp(r2 * dt);
  const nextX = c1 * e1 + c2 * e2;
  const nextV = c1 * r1 * e1 + c2 * r2 * e2;
  return [nextX, nextV];
}

export function createSpring(
  initialValue: number,
  initialStiffness: number,
  initialDamping: number,
  onPaint: SpringPaintCallback,
): LiquidSpring {
  let value = initialValue;
  let target = initialValue;
  let velocity = 0;
  let stiffness = initialStiffness;
  let damping = Math.max(0, initialDamping);

  const settleAt = (nextValue: number) => {
    value = nextValue;
    target = nextValue;
    velocity = 0;
    moving.delete(runner);
    stopLoopIfIdle();
    onPaint(value, 0);
  };

  const runner: SpringRunner = {
    step(dt: number) {
      if (stiffness <= 0) {
        value = target;
        velocity = 0;
        onPaint(value, 0);
        return false;
      }

      const [nextDisp, nextVel] = advanceAnalytical(
        value - target,
        velocity,
        stiffness,
        damping,
        dt,
      );

      if (Math.abs(nextDisp) < EPS_VALUE && Math.abs(nextVel) < EPS_VELOCITY) {
        value = target;
        velocity = 0;
        onPaint(value, 0);
        return false;
      }

      value = target + nextDisp;
      velocity = nextVel;
      onPaint(value, velocity);
      return true;
    },
    snapToTarget() {
      value = target;
      velocity = 0;
      onPaint(value, 0);
    },
  };

  return {
    set(nextTarget: number, instant?: boolean, nextVelocity?: number) {
      target = nextTarget;
      if (nextVelocity !== undefined) {
        velocity = nextVelocity;
      }

      if (
        instant ||
        stiffness <= 0 ||
        isDocumentHidden() ||
        prefersReducedMotion()
      ) {
        settleAt(nextTarget);
        return;
      }

      if (
        Math.abs(value - target) < EPS_VALUE &&
        Math.abs(velocity) < EPS_VELOCITY
      ) {
        settleAt(nextTarget);
        return;
      }

      moving.add(runner);
      scheduleTick();
    },

    tune(nextStiffness: number, nextDamping: number) {
      stiffness = nextStiffness;
      damping = Math.max(0, nextDamping);
    },

    paint() {
      onPaint(value, velocity);
    },

    stop() {
      velocity = 0;
      target = value;
      moving.delete(runner);
      stopLoopIfIdle();
    },

    getValue() {
      return value;
    },

    getVelocity() {
      return velocity;
    },
  };
}

const INTERACTIVE_SELECTOR = [
  '.primary',
  '.secondary',
  '.kk-btn',
  '.sidebar .nav-item',
  '.sidebar .icon-button',
  '.engine-status-pill',
  '.theme-swatch-card',
  '.appearance-mode-card',
  '.appearance-theme-card',
  '.library-tabs:not(.library-tabs-vertical) button',
  '.kk-pill-group button',
  '.theme-mode-group button',
  '.theme-density-switch button',
  '.theme-toggle-pill',
  '.theme-picker-more',
  '.theme-glass-preset-btn',
].join(', ');

const WIDE_CARD_SELECTOR =
  '.appearance-mode-card, .appearance-theme-card, .theme-swatch-card';

const PRESS_STIFFNESS = 417.6;
const PRESS_DAMPING = 29.2;
const RELEASE_STIFFNESS = 230;
const RELEASE_DAMPING = 23.7;

let activeInstallCount = 0;
let teardownActive: (() => void) | null = null;

function isLiquidActive(): boolean {
  if (typeof document === 'undefined') return false;
  const preset = document.documentElement.dataset.preset || '';
  return preset === 'liquid-glass' || preset === 'liquid-dark';
}

function isDisabledTarget(el: HTMLElement): boolean {
  if (el.getAttribute('aria-disabled') === 'true') return true;
  if ('disabled' in el && Boolean((el as HTMLButtonElement).disabled)) {
    return true;
  }
  return false;
}

function matchInteractiveTarget(rawTarget: EventTarget | null): HTMLElement | null {
  if (!(rawTarget instanceof Element)) return null;
  const matched = rawTarget.closest<HTMLElement>(INTERACTIVE_SELECTOR);
  if (!matched || isDisabledTarget(matched)) return null;
  if (matched.id === 'toast' || matched.classList.contains('selection-bar')) {
    return null;
  }
  return matched;
}

function writePointerOrigin(el: HTMLElement, clientX: number, clientY: number) {
  const rect = el.getBoundingClientRect();
  const x = Math.max(0, Math.min(rect.width, clientX - rect.left));
  const y = Math.max(0, Math.min(rect.height, clientY - rect.top));
  el.style.setProperty('--lg-x', `${x.toFixed(1)}px`);
  el.style.setProperty('--lg-y', `${y.toFixed(1)}px`);
}

function computePressScale(el: HTMLElement, pointerType: string): number {
  if (pointerType === 'touch') return 1.04;
  if (el.matches(WIDE_CARD_SELECTOR)) return 1.014;
  return 1.028;
}

function attachLiquidListeners(): () => void {
  const springs = new WeakMap<HTMLElement, LiquidSpring>();
  const pressedSet = new Set<HTMLElement>();
  let pressedEl: HTMLElement | null = null;
  let hoveredEl: HTMLElement | null = null;

  const clearElementAttrs = (el: HTMLElement) => {
    el.style.removeProperty('--lg-press-scale');
    el.removeAttribute('data-lg-pressed');
    if (hoveredEl !== el) {
      el.style.removeProperty('--lg-x');
      el.style.removeProperty('--lg-y');
    }
  };

  const getOrCreateSpring = (el: HTMLElement): LiquidSpring => {
    const existing = springs.get(el);
    if (existing) return existing;
    const spring = createSpring(1, PRESS_STIFFNESS, PRESS_DAMPING, (val, vel) => {
      if (!el.isConnected) {
        spring.stop();
        pressedSet.delete(el);
        return;
      }
      if (!pressedSet.has(el) && Math.abs(val - 1) <= 1e-4 && vel === 0) {
        clearElementAttrs(el);
        return;
      }
      el.style.setProperty('--lg-press-scale', val.toFixed(4));
    });
    springs.set(el, spring);
    return spring;
  };

  const releasePressed = (instant = false) => {
    if (!pressedEl) return;
    const el = pressedEl;
    pressedEl = null;
    pressedSet.delete(el);
    el.removeAttribute('data-lg-pressed');

    const spring = springs.get(el);
    if (!spring) {
      clearElementAttrs(el);
      return;
    }
    spring.tune(RELEASE_STIFFNESS, RELEASE_DAMPING);
    spring.set(1, instant);
  };

  const clearHover = (el: HTMLElement | null) => {
    if (!el || pressedSet.has(el)) return;
    el.style.removeProperty('--lg-x');
    el.style.removeProperty('--lg-y');
  };

  const onPointerDown = (event: PointerEvent) => {
    if (!isLiquidActive()) return;
    if (event.pointerType === 'mouse' && event.button !== 0) return;

    const target = matchInteractiveTarget(event.target);
    if (!target) return;

    if (pressedEl && pressedEl !== target) {
      releasePressed();
    }

    pressedEl = target;
    pressedSet.add(target);
    writePointerOrigin(target, event.clientX, event.clientY);
    target.setAttribute('data-lg-pressed', '');

    if (prefersReducedMotion()) return;

    const spring = getOrCreateSpring(target);
    spring.tune(PRESS_STIFFNESS, PRESS_DAMPING);
    spring.set(computePressScale(target, event.pointerType));
  };

  const onPointerMove = (event: PointerEvent) => {
    if (!isLiquidActive()) return;

    if (pressedEl) {
      writePointerOrigin(pressedEl, event.clientX, event.clientY);
      return;
    }

    if (event.pointerType === 'touch') return;

    const nextHover = matchInteractiveTarget(event.target);
    if (hoveredEl && hoveredEl !== nextHover) {
      const prevHover = hoveredEl;
      hoveredEl = null;
      clearHover(prevHover);
    }
    if (nextHover) {
      hoveredEl = nextHover;
      writePointerOrigin(nextHover, event.clientX, event.clientY);
    }
  };

  const onPointerUp = () => {
    if (pressedEl) releasePressed();
  };

  const onPointerCancel = () => {
    if (pressedEl) releasePressed();
  };

  const onPointerOut = (event: PointerEvent) => {
    if (
      hoveredEl &&
      event.target instanceof Node &&
      hoveredEl.contains(event.target) &&
      (!(event.relatedTarget instanceof Node) ||
        !hoveredEl.contains(event.relatedTarget))
    ) {
      const prev = hoveredEl;
      hoveredEl = null;
      clearHover(prev);
    }
    if (
      pressedEl &&
      event.target instanceof Node &&
      pressedEl.contains(event.target) &&
      (!(event.relatedTarget instanceof Node) ||
        !pressedEl.contains(event.relatedTarget))
    ) {
      releasePressed();
    }
  };

  const onWindowBlur = () => {
    const prevHover = hoveredEl;
    hoveredEl = null;
    clearHover(prevHover);
    releasePressed(true);
  };

  const onVisibilityChange = () => {
    if (document.hidden) onWindowBlur();
  };

  document.addEventListener('pointerdown', onPointerDown, { passive: true });
  document.addEventListener('pointermove', onPointerMove, { passive: true });
  document.addEventListener('pointerup', onPointerUp, { passive: true });
  document.addEventListener('pointercancel', onPointerCancel, { passive: true });
  document.addEventListener('pointerout', onPointerOut, { passive: true });
  window.addEventListener('blur', onWindowBlur, { passive: true });
  document.addEventListener('visibilitychange', onVisibilityChange, {
    passive: true,
  });

  return () => {
    onWindowBlur();
    document.removeEventListener('pointerdown', onPointerDown);
    document.removeEventListener('pointermove', onPointerMove);
    document.removeEventListener('pointerup', onPointerUp);
    document.removeEventListener('pointercancel', onPointerCancel);
    document.removeEventListener('pointerout', onPointerOut);
    window.removeEventListener('blur', onWindowBlur);
    document.removeEventListener('visibilitychange', onVisibilityChange);
  };
}

/** 安装 Liquid Glass 全局光标追光与弹性按压交互（支持引用计数自动清理） */
export function installLiquidInteractions(): () => void {
  if (typeof document === 'undefined') return () => {};
  activeInstallCount += 1;
  if (!teardownActive) {
    teardownActive = attachLiquidListeners();
  }
  let released = false;
  return () => {
    if (released) return;
    released = true;
    activeInstallCount = Math.max(0, activeInstallCount - 1);
    if (activeInstallCount === 0 && teardownActive) {
      teardownActive();
      teardownActive = null;
    }
  };
}
