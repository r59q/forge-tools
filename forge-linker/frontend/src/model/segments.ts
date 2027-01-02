import type { Annotation, ResolvedTarget, Span } from "./types.js";

/** Plain text slice emitted by projectAnnotations. */
export interface PlainTextSegment {
  kind: "text";
  text: string;
  start: number;
  end: number;
}

/** Annotated mention slice emitted by projectAnnotations. */
export interface AnnotationSegment {
  kind: "annotation";
  key: string;
  text: string;
  displayText: string;
  start: number;
  end: number;
  annotation: Annotation;
  effectiveTarget?: ResolvedTarget;
  resolvedByUser: boolean;
}

/** Segment produced by projecting forge-linker annotations onto a UTF-16 string. */
export type ProjectedSegment = PlainTextSegment | AnnotationSegment;

interface IndexedAnnotation {
  key: string;
  start: number;
  end: number;
  annotation: Annotation;
  order: number;
}

/** Build a stable lookup key for one annotation's position and matched text. */
export function annotationKey(ann: Annotation): string {
  const sp = ann.span;
  const pos = sp.startLine && sp.startLine > 0
    ? `${sp.startLine}:${sp.startColumn ?? 0}-${sp.endLine ?? sp.startLine}:${sp.endColumn ?? 0}`
    : `b${sp.byteStart ?? 0}-${sp.byteEnd ?? 0}`;
  return `${pos}:${ann.matchedText}`;
}

/**
 * Project annotations onto UTF-16 text slices without overlap corruption.
 * Uses 1-based line + 0-based UTF-16 column spans when present, falling back
 * to UTF-8 byte offsets decoded against the input string.
 */
export function projectAnnotations(
  text: string,
  annotations: readonly Annotation[],
  userSelections?: ReadonlyMap<string, ResolvedTarget>,
): ProjectedSegment[] {
  if (text.length === 0) return [];
  if (annotations.length === 0) {
    return [{ kind: "text", text, start: 0, end: text.length }];
  }

  const lineStarts = computeLineStarts(text);
  const byteToUtf16 = needsByteMap(annotations) ? buildUtf8ByteMap(text) : undefined;
  const indexed = collectValidSpans(text, annotations, lineStarts, byteToUtf16);
  indexed.sort((a, b) => a.start - b.start || (b.end - b.start) - (a.end - a.start) || a.order - b.order);

  const segments: ProjectedSegment[] = [];
  let cursor = 0;

  for (const item of indexed) {
    if (item.start < cursor || item.end <= item.start) continue;
    if (item.start > cursor) {
      segments.push({ kind: "text", text: text.slice(cursor, item.start), start: cursor, end: item.start });
    }
    const chosen = userSelections?.get(item.key);
    const effective = chosen ?? item.annotation.target;
    const slice = text.slice(item.start, item.end);
    segments.push({
      kind: "annotation",
      key: item.key,
      text: slice,
      displayText: item.annotation.displayText || slice,
      start: item.start,
      end: item.end,
      annotation: item.annotation,
      effectiveTarget: effective,
      resolvedByUser: chosen !== undefined,
    });
    cursor = item.end;
  }

  if (cursor < text.length) {
    segments.push({ kind: "text", text: text.slice(cursor), start: cursor, end: text.length });
  }
  return segments;
}

function collectValidSpans(
  text: string,
  annotations: readonly Annotation[],
  lineStarts: readonly number[],
  byteToUtf16: readonly number[] | undefined,
): IndexedAnnotation[] {
  const out: IndexedAnnotation[] = [];
  for (let i = 0; i < annotations.length; i++) {
    const ann = annotations[i];
    if (!ann) continue;
    const range = spanToUtf16Range(text.length, ann.span, lineStarts, byteToUtf16);
    if (!range) continue;
    out.push({
      key: annotationKey(ann),
      start: range[0],
      end: range[1],
      annotation: ann,
      order: i,
    });
  }
  return out;
}

function spanToUtf16Range(
  textLen: number,
  span: Span,
  lineStarts: readonly number[],
  byteToUtf16: readonly number[] | undefined,
): [number, number] | null {
  const fromLines = lineColToRange(textLen, span, lineStarts);
  if (fromLines) return fromLines;
  return byteSpanToRange(span, byteToUtf16);
}

function lineColToRange(textLen: number, span: Span, lineStarts: readonly number[]): [number, number] | null {
  if (!span.startLine || span.startLine < 1 || !span.endLine || span.endLine < span.startLine) {
    return null;
  }
  const startBase = lineStarts[span.startLine - 1];
  const endBase = lineStarts[span.endLine - 1];
  if (startBase === undefined || endBase === undefined) return null;
  const start = clamp(startBase + (span.startColumn ?? 0), 0, textLen);
  const end = clamp(endBase + (span.endColumn ?? 0), 0, textLen);
  return end > start ? [start, end] : null;
}

function byteSpanToRange(span: Span, byteToUtf16: readonly number[] | undefined): [number, number] | null {
  if (!byteToUtf16 || span.byteStart === undefined || span.byteEnd === undefined) return null;
  const maxByte = byteToUtf16.length - 1;
  const start = byteToUtf16[clamp(span.byteStart, 0, maxByte)] ?? 0;
  const end = byteToUtf16[clamp(span.byteEnd, 0, maxByte)] ?? 0;
  return end > start ? [start, end] : null;
}

function computeLineStarts(text: string): number[] {
  const starts = [0];
  for (let i = 0; i < text.length; i++) {
    if (text.charCodeAt(i) === 10) {
      starts.push(i + 1);
    }
  }
  return starts;
}

function needsByteMap(annotations: readonly Annotation[]): boolean {
  return annotations.some(ann => !(ann.span.startLine && ann.span.startLine >= 1 && ann.span.endLine));
}

function buildUtf8ByteMap(text: string): number[] {
  const map: number[] = [];
  let utf16 = 0;
  while (utf16 < text.length) {
    const cp = text.codePointAt(utf16) ?? 0;
    const utf16Len = cp > 0xffff ? 2 : 1;
    const byteLen = utf8Length(cp);
    for (let b = 0; b < byteLen; b++) {
      map.push(utf16);
    }
    utf16 += utf16Len;
  }
  map.push(text.length);
  return map;
}

function utf8Length(codePoint: number): number {
  if (codePoint <= 0x7f) return 1;
  if (codePoint <= 0x7ff) return 2;
  if (codePoint <= 0xffff) return 3;
  return 4;
}

function clamp(value: number, minVal: number, maxVal: number): number {
  return Math.max(minVal, Math.min(maxVal, value));
}
