import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
  type RefObject,
} from 'react';

export interface UsePointerReorderOptions<T> {
  items: readonly T[];
  getKey: (item: T) => string;
  onChange: (next: T[]) => void;
  axis?: 'y' | 'x' | 'grid';
  itemSelector?: string; // default '[data-reorder-key]'
  keyAttr?: string;      // default 'data-reorder-key'
}

export interface UsePointerReorderResult {
  listRef: RefObject<HTMLOListElement | null>;
  draggingKey: string | null;
  startDrag: (key: string, event: ReactPointerEvent<HTMLElement>) => void;
  moveByDelta: (key: string, delta: -1 | 1) => void;
}

function findGridTargetIndex(
  rows: HTMLElement[],
  listRect: DOMRect,
  indexByKey: Map<string, number>,
  keyAttr: string,
  fromIndex: number,
  clientX: number,
  clientY: number,
): number {
  let nearestIndex = fromIndex;
  let nearestDist = Number.POSITIVE_INFINITY;

  for (const row of rows) {
    const rowKey = row.getAttribute(keyAttr);
    if (!rowKey) continue;
    const rowIndex = indexByKey.get(rowKey);
    if (rowIndex === undefined) continue;

    const rect = row.getBoundingClientRect();
    const insetX = rect.width * 0.1;
    const insetY = rect.height * 0.1;

    if (
      clientX >= rect.left + insetX &&
      clientX <= rect.right - insetX &&
      clientY >= rect.top + insetY &&
      clientY <= rect.bottom - insetY
    ) {
      return rowIndex;
    }

    const cx = rect.left + rect.width / 2;
    const cy = rect.top + rect.height / 2;
    const dist = Math.hypot(clientX - cx, clientY - cy);
    if (dist < nearestDist) {
      nearestDist = dist;
      nearestIndex = rowIndex;
    }
  }

  const inContainer =
    clientX >= listRect.left &&
    clientX <= listRect.right &&
    clientY >= listRect.top &&
    clientY <= listRect.bottom;

  return inContainer ? nearestIndex : fromIndex;
}

function findLinearTargetIndex(
  rows: HTMLElement[],
  indexByKey: Map<string, number>,
  keyAttr: string,
  fromIndex: number,
  axis: 'x' | 'y',
  pos: number,
): number {
  let toIndex = fromIndex;
  for (const row of rows) {
    const rowKey = row.getAttribute(keyAttr);
    if (!rowKey) continue;
    const rowIndex = indexByKey.get(rowKey);
    if (rowIndex === undefined || rowIndex === fromIndex) continue;
    const rect = row.getBoundingClientRect();
    const midpoint =
      axis === 'x' ? rect.left + rect.width / 2 : rect.top + rect.height / 2;

    if (rowIndex < fromIndex && pos < midpoint) {
      return rowIndex;
    }
    if (rowIndex > fromIndex && pos > midpoint) {
      toIndex = rowIndex;
    }
  }
  return toIndex;
}

export function usePointerReorder<T>(
  options: UsePointerReorderOptions<T>,
): UsePointerReorderResult {
  const {
    items,
    getKey,
    onChange,
    axis = 'y',
    itemSelector = '[data-reorder-key]',
    keyAttr = 'data-reorder-key',
  } = options;

  const listRef = useRef<HTMLOListElement | null>(null);
  const [draggingKey, setDraggingKey] = useState<string | null>(null);

  const itemsRef = useRef(items);
  itemsRef.current = items;
  const getKeyRef = useRef(getKey);
  getKeyRef.current = getKey;
  const onChangeRef = useRef(onChange);
  onChangeRef.current = onChange;
  const axisRef = useRef(axis);
  axisRef.current = axis;
  const itemSelectorRef = useRef(itemSelector);
  itemSelectorRef.current = itemSelector;
  const keyAttrRef = useRef(keyAttr);
  keyAttrRef.current = keyAttr;

  const cleanupRef = useRef<(() => void) | null>(null);

  useEffect(() => {
    return () => {
      cleanupRef.current?.();
    };
  }, []);

  const startDrag = useCallback(
    (key: string, event: ReactPointerEvent<HTMLElement>) => {
      if (event.button !== 0 || event.isPrimary === false) return;
      cleanupRef.current?.();

      const startX = event.clientX;
      const startY = event.clientY;
      let activeDrag = false;
      let prevUserSelect = '';

      const onMove = (moveEvent: PointerEvent) => {
        const currentAxis = axisRef.current;

        if (!activeDrag) {
          const moved =
            currentAxis === 'grid'
              ? Math.hypot(moveEvent.clientX - startX, moveEvent.clientY - startY)
              : Math.abs(
                  (currentAxis === 'x' ? moveEvent.clientX : moveEvent.clientY) -
                    (currentAxis === 'x' ? startX : startY),
                );
          if (moved < 4) return;
          activeDrag = true;
          prevUserSelect = document.body.style.userSelect;
          document.body.style.userSelect = 'none';
          setDraggingKey(key);
        }

        const list = listRef.current;
        if (!list) return;

        const rows = Array.from(
          list.querySelectorAll<HTMLElement>(itemSelectorRef.current),
        );
        const current = itemsRef.current;
        const fromIndex = current.findIndex(
          (item) => getKeyRef.current(item) === key,
        );
        if (fromIndex < 0) return;

        const indexByKey = new Map<string, number>();
        for (let i = 0; i < current.length; i += 1) {
          indexByKey.set(getKeyRef.current(current[i]!), i);
        }

        const toIndex =
          currentAxis === 'grid'
            ? findGridTargetIndex(
                rows,
                list.getBoundingClientRect(),
                indexByKey,
                keyAttrRef.current,
                fromIndex,
                moveEvent.clientX,
                moveEvent.clientY,
              )
            : findLinearTargetIndex(
                rows,
                indexByKey,
                keyAttrRef.current,
                fromIndex,
                currentAxis,
                currentAxis === 'x' ? moveEvent.clientX : moveEvent.clientY,
              );

        if (toIndex !== fromIndex) {
          const next = [...current];
          const [moved] = next.splice(fromIndex, 1);
          if (moved !== undefined) {
            next.splice(toIndex, 0, moved);
            itemsRef.current = next;
            onChangeRef.current(next);
          }
        }
      };

      const cleanup = () => {
        window.removeEventListener('pointermove', onMove);
        window.removeEventListener('pointerup', cleanup);
        window.removeEventListener('pointercancel', cleanup);
        cleanupRef.current = null;
        if (activeDrag) {
          document.body.style.userSelect = prevUserSelect;
          setDraggingKey(null);
          activeDrag = false;
        }
      };

      cleanupRef.current = cleanup;
      window.addEventListener('pointermove', onMove);
      window.addEventListener('pointerup', cleanup);
      window.addEventListener('pointercancel', cleanup);
    },
    [],
  );

  const moveByDelta = useCallback((key: string, delta: -1 | 1) => {
    const current = itemsRef.current;
    const fromIndex = current.findIndex(
      (item) => getKeyRef.current(item) === key,
    );
    if (fromIndex < 0) return;
    const toIndex = fromIndex + delta;
    if (toIndex < 0 || toIndex >= current.length) return;
    const next = [...current];
    const [moved] = next.splice(fromIndex, 1);
    if (moved === undefined) return;
    next.splice(toIndex, 0, moved);
    itemsRef.current = next;
    onChangeRef.current(next);
  }, []);

  return {
    listRef,
    draggingKey,
    startDrag,
    moveByDelta,
  };
}
