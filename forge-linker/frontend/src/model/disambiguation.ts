import type { Annotation, ResolvedTarget } from "./types.js";
import { annotationKey } from "./segments.js";

/** Immutable snapshot of linked-text interaction and disambiguation state. */
export interface DisambiguationSnapshot {
  readonly selections: ReadonlyMap<string, ResolvedTarget>;
  readonly activePopoverKey: string | null;
  readonly hoveredKey: string | null;
}

/** Listener notified whenever disambiguation or hover state changes. */
export type DisambiguationListener = (snapshot: DisambiguationSnapshot) => void;

/** Host callback invoked when a user resolves an ambiguous annotation. */
export type ResolveCallback = (annotation: Annotation, target: ResolvedTarget) => void;

/**
 * Pure, DOM-free store tracking user disambiguation selections, open candidate
 * popover state, and active hover previews.
 */
export class DisambiguationStore {
  private readonly selections = new Map<string, ResolvedTarget>();
  private readonly listeners = new Set<DisambiguationListener>();
  private activePopoverKey: string | null = null;
  private hoveredKey: string | null = null;
  private readonly onResolve?: ResolveCallback;

  constructor(options?: {
    initialSelections?: ReadonlyMap<string, ResolvedTarget>;
    onResolve?: ResolveCallback;
  }) {
    this.onResolve = options?.onResolve;
    if (options?.initialSelections) {
      for (const [k, v] of options.initialSelections) {
        this.selections.set(k, v);
      }
    }
  }

  /** Return an immutable snapshot of current state. */
  snapshot(): DisambiguationSnapshot {
    return {
      selections: new Map(this.selections),
      activePopoverKey: this.activePopoverKey,
      hoveredKey: this.hoveredKey,
    };
  }

  /** Subscribe to state updates; returns an unsubscribe callback. */
  subscribe(listener: DisambiguationListener): () => void {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  }

  /** Open or toggle the disambiguation popover for an annotation key. */
  togglePopover(key: string): void {
    this.activePopoverKey = this.activePopoverKey === key ? null : key;
    if (this.activePopoverKey !== null) {
      this.hoveredKey = null;
    }
    this.emit();
  }

  /** Close any open disambiguation popover. */
  closePopover(): void {
    if (this.activePopoverKey === null) return;
    this.activePopoverKey = null;
    this.emit();
  }

  /** Set or clear the hovered annotation key for preview cards. */
  setHovered(key: string | null): void {
    if (this.hoveredKey === key) return;
    this.hoveredKey = key;
    this.emit();
  }

  /** Choose a candidate target for an ambiguous annotation and notify host callbacks. */
  selectCandidate(annotation: Annotation, target: ResolvedTarget): void {
    const key = annotationKey(annotation);
    this.selections.set(key, target);
    this.activePopoverKey = null;
    this.emit();
    this.onResolve?.(annotation, target);
  }

  /** Clear a user's manual selection for an annotation key. */
  clearSelection(key: string): void {
    if (!this.selections.delete(key)) return;
    this.emit();
  }

  private emit(): void {
    const snap = this.snapshot();
    for (const listener of this.listeners) {
      listener(snap);
    }
  }
}
