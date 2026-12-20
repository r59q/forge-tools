import type { ValidationProblem } from "./blueprint-types.js";
import type { NodeKind, PortKind } from "./types.js";

const MAX_ID_LEN = 64;
const MAX_EVENT_TYPE_LEN = 128;
const MAX_MODEL_LEN = 128;

export const KNOWN_NODE_KINDS = new Set<string>(["trigger", "sandbox", "prompt", "create_pr", "custom"]);
export const KNOWN_PORT_KINDS = new Set<string>(["trigger", "sandbox", "fix", "proposal", "log", "evidence"]);
export const KNOWN_RESULTS = new Set<string>(["success", "failure", "cancelled", "skipped", "neutral"]);
export const KNOWN_ORIGINS = new Set<string>(["webhook", "poll", "published"]);
export const KNOWN_SEGMENTS = new Set<string>(["on_demand", "stable"]);
export const KNOWN_POLICY_MODES = new Set<string>(["read_only", "edit", "full"]);

/** Type guard for plain JSON objects (not null or arrays). */
export function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

/** Record an error when an optional string field is present with a non-string value. */
export function checkOptionalString(
  obj: Record<string, unknown>,
  key: string,
  prefix: string,
  add: (path: string, message: string) => void,
): void {
  const val = obj[key];
  if (val !== undefined && typeof val !== "string") {
    add(prefix ? `${prefix}.${key}` : key, "must be a string");
  }
}

/** Record an error for every key not present in allowed. */
export function checkUnknownFields(
  obj: Record<string, unknown>,
  allowed: ReadonlySet<string>,
  prefix: string,
  add: (path: string, message: string) => void,
): void {
  for (const key of Object.keys(obj)) {
    if (!allowed.has(key)) {
      const path = prefix ? `${prefix}.${key}` : key;
      add(path, `unknown field "${key}"`);
    }
  }
}

export function isValidID(value: string): boolean {
  if (value.length === 0 || value.length > MAX_ID_LEN) return false;
  return /^[a-z0-9][a-z0-9_-]*$/.test(value);
}

export function isValidEventType(value: string): boolean {
  if (value.length === 0 || value.length > MAX_EVENT_TYPE_LEN) return false;
  return /^[a-z0-9][a-z0-9._-]*$/.test(value);
}

export function isValidCapability(value: string): boolean {
  const dot = value.indexOf(".");
  if (dot <= 0) return false;
  const tool = value.slice(0, dot);
  const cap = value.slice(dot + 1);
  return isValidID(tool) && isValidEventType(cap);
}

export function isValidLabelKey(value: string): boolean {
  if (value.length === 0 || value.length > MAX_ID_LEN) return false;
  return /^[a-zA-Z0-9][a-zA-Z0-9._/-]*$/.test(value);
}

export function isPrintable(value: string): boolean {
  return !/[\u0000-\u001f\u007f-\u009f]/.test(value);
}

export function isValidModelName(value: string): boolean {
  if (value.length > MAX_MODEL_LEN || value.startsWith("-")) return false;
  return !/[\u0000-\u0020\u007f]/.test(value);
}

export function isValidBranchPrefix(value: string): boolean {
  if (!value || value.startsWith("/") || value.startsWith("-")) return false;
  if (value.includes("..") || value.includes("//")) return false;
  return !/[\u0000-\u0020\u007f~^:?*[\\]/.test(value);
}

export function isValidBranchName(value: string): boolean {
  if (!isValidBranchPrefix(value)) return false;
  return !value.endsWith("/") && !value.endsWith(".") && !value.endsWith(".lock");
}

export function isNodeKind(value: unknown): value is NodeKind {
  return typeof value === "string" && KNOWN_NODE_KINDS.has(value);
}

export function isPortKind(value: unknown): value is PortKind {
  return typeof value === "string" && KNOWN_PORT_KINDS.has(value);
}

/** Format validation problems into a multi-line message. */
export function formatProblems(problems: readonly ValidationProblem[]): string {
  return problems
    .map(problem => (problem.path ? `${problem.path}: ${problem.message}` : problem.message))
    .join("\n");
}
