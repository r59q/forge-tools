import type { Point } from "../model/types.js";

/** Build a smooth horizontal cubic Bezier SVG path between two canvas points. */
export function bezierPath(start: Point, end: Point): string {
  const delta = Math.abs(end.x - start.x);
  const offset = Math.max(48, Math.min(180, delta * 0.5));
  const c1x = Math.round(start.x + offset);
  const c1y = Math.round(start.y);
  const c2x = Math.round(end.x - offset);
  const c2y = Math.round(end.y);
  return `M ${Math.round(start.x)} ${Math.round(start.y)} C ${c1x} ${c1y}, ${c2x} ${c2y}, ${Math.round(end.x)} ${Math.round(end.y)}`;
}

/** Compute the center of a port socket element in canvas surface coordinates. */
export function socketCenter(socket: Element, surface: HTMLElement): Point {
  const socketRect = socket.getBoundingClientRect();
  const surfaceRect = surface.getBoundingClientRect();
  return {
    x: socketRect.left - surfaceRect.left + socketRect.width / 2 + surface.scrollLeft,
    y: socketRect.top - surfaceRect.top + socketRect.height / 2 + surface.scrollTop,
  };
}

/** Convert client pointer coordinates to canvas surface coordinates. */
export function clientToSurface(clientX: number, clientY: number, surface: HTMLElement): Point {
  const rect = surface.getBoundingClientRect();
  return {
    x: clientX - rect.left + surface.scrollLeft,
    y: clientY - rect.top + surface.scrollTop,
  };
}
