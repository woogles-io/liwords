import React, { useCallback, useEffect, useRef } from "react";

// How a press on a blank on the rack steps its letter (see isRackBlank):
// - a tap (a click) steps it on one letter; a tap with two fingers (a
//   right-click, or two fingers on a trackpad) steps it back one;
// - held still, it keeps stepping, on with one finger (the left button),
//   back with two (the right button), until let go. A second finger put down
//   or lifted while holding turns it round.
// A press that moves is a drag, which moves the tile and steps nothing.
export const HOLD_MS = 400;
export const REPEAT_MS = 150;
// as far as a press may move and still be a tap or a hold: the drag's own
// slop (dnd-backend.ts)
const SLOP_PX = 8;

type Press = {
  idx: number;
  // the first pointer's id and where it went down
  first: number;
  x: number;
  y: number;
  // the right button steps back
  back: boolean;
  pointers: Set<number>;
  // it has stepped by itself, so letting go steps no more
  held: boolean;
  timer?: ReturnType<typeof setTimeout>;
};

export const useBlankStepper = (
  onBlankStep: ((idx: number, delta: number) => void) | undefined,
  onStepped?: (idx: number, held: boolean) => void,
) => {
  // the latest handlers, as a held press calls them over time
  const stepRef = useRef(onBlankStep);
  stepRef.current = onBlankStep;
  const steppedRef = useRef(onStepped);
  steppedRef.current = onStepped;
  const pressRef = useRef<Press | null>(null);
  const unlistenRef = useRef<(() => void) | null>(null);

  const delta = (p: Press) => (p.back || p.pointers.size > 1 ? -1 : 1);

  const step = useCallback((p: Press) => {
    stepRef.current?.(p.idx, delta(p));
    steppedRef.current?.(p.idx, p.held);
  }, []);

  const end = useCallback(() => {
    const p = pressRef.current;
    if (p?.timer !== undefined) clearTimeout(p.timer);
    pressRef.current = null;
    unlistenRef.current?.();
    unlistenRef.current = null;
  }, []);

  useEffect(() => end, [end]);

  const onPointerDown = useCallback(
    (idx: number, e: React.PointerEvent) => {
      if (!stepRef.current || pressRef.current) return;
      if (e.button !== 0 && e.button !== 2) return;
      const p: Press = {
        idx,
        first: e.pointerId,
        x: e.clientX,
        y: e.clientY,
        back: e.button === 2,
        pointers: new Set([e.pointerId]),
        held: false,
      };
      const repeat = () => {
        p.held = true;
        step(p);
        p.timer = setTimeout(repeat, REPEAT_MS);
      };
      p.timer = setTimeout(repeat, HOLD_MS);
      pressRef.current = p;

      // the other fingers may land anywhere, so the window hears them
      const down = (ev: PointerEvent) => {
        if (ev.pointerId !== p.first) p.pointers.add(ev.pointerId);
      };
      const move = (ev: PointerEvent) => {
        if (
          ev.pointerId === p.first &&
          Math.hypot(ev.clientX - p.x, ev.clientY - p.y) > SLOP_PX
        ) {
          end();
        }
      };
      const up = (ev: PointerEvent) => {
        if (!p.pointers.has(ev.pointerId)) return;
        p.pointers.delete(ev.pointerId);
        if (p.pointers.size > 0) {
          // a tap with two fingers steps back once the last is up
          if (!p.held) p.back = true;
          return;
        }
        const tapped = !p.held;
        end();
        if (tapped) step(p);
      };
      const cancel = (ev: PointerEvent) => {
        if (p.pointers.has(ev.pointerId)) end();
      };
      window.addEventListener("pointerdown", down);
      window.addEventListener("pointermove", move);
      window.addEventListener("pointerup", up);
      window.addEventListener("pointercancel", cancel);
      unlistenRef.current = () => {
        window.removeEventListener("pointerdown", down);
        window.removeEventListener("pointermove", move);
        window.removeEventListener("pointerup", up);
        window.removeEventListener("pointercancel", cancel);
      };
    },
    [end, step],
  );

  // the page's menu (a right-click, a long press) stays shut on a blank
  const onContextMenu = useCallback((e: React.MouseEvent) => {
    if (stepRef.current) e.preventDefault();
  }, []);

  return { onPointerDown, onContextMenu };
};
