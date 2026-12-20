import {
  KNOWN_ORIGINS,
  KNOWN_POLICY_MODES,
  KNOWN_RESULTS,
  KNOWN_SEGMENTS,
  checkOptionalString,
  checkUnknownFields,
  isPrintable,
  isRecord,
  isValidBranchName,
  isValidBranchPrefix,
  isValidCapability,
  isValidEventType,
  isValidLabelKey,
  isValidModelName,
} from "./validate-helpers.js";

const TRIGGER_FIELDS = new Set(["event", "filter", "collect"]);
const FILTER_FIELDS = new Set([
  "repositories",
  "branches",
  "default_branch_only",
  "pipelines",
  "results",
  "origins",
]);
const COLLECT_FIELDS = new Set(["pipeline_logs", "jobs_overview"]);
const SANDBOX_FIELDS = new Set([
  "vendor",
  "segment",
  "image",
  "profile",
  "region",
  "checkout",
  "ttl_minutes",
  "labels",
]);
const PROMPT_FIELDS = new Set([
  "prompt",
  "client",
  "model",
  "effort",
  "policy_mode",
  "inherit_trigger_context",
  "wait_for_subagents",
  "timeout_minutes",
  "max_subagents",
]);
const CREATE_PR_FIELDS = new Set([
  "title",
  "description",
  "branch_prefix",
  "target_branch",
  "draft",
  "include_evidence",
]);
const CUSTOM_FIELDS = new Set(["type", "capability"]);

export type AddProblem = (path: string, message: string) => void;

function checkStringList(
  value: unknown,
  path: string,
  add: AddProblem,
  check?: (item: string, itemPath: string) => void,
): string[] {
  if (value === undefined) return [];
  if (!Array.isArray(value)) {
    add(path, "must be an array of strings");
    return [];
  }
  const out: string[] = [];
  for (let i = 0; i < value.length; i += 1) {
    const itemPath = `${path}[${i}]`;
    const item = value[i];
    if (typeof item !== "string") {
      add(itemPath, "must be a string");
      continue;
    }
    if (check) check(item, itemPath);
    out.push(item);
  }
  return out;
}

function nonEmptyTrimmed(item: string, itemPath: string, add: AddProblem): void {
  if (!item.trim() || item.trim() !== item || !isPrintable(item)) {
    add(itemPath, "must be non-empty trimmed text");
  }
}

function optionalToken(obj: Record<string, unknown>, key: string, path: string, add: AddProblem): void {
  const val = obj[key];
  if (val === undefined || val === "") return;
  if (typeof val !== "string" || !isValidEventType(val)) {
    add(`${path}.${key}`, `invalid identifier "${String(val)}"`);
  }
}

function optionalPrintable(obj: Record<string, unknown>, key: string, path: string, add: AddProblem): void {
  const val = obj[key];
  if (val === undefined || val === "") return;
  if (typeof val !== "string" || val.trim() !== val || !isPrintable(val)) {
    add(`${path}.${key}`, "must be trimmed printable text");
  }
}

function optionalNonNegativeInt(obj: Record<string, unknown>, key: string, path: string, add: AddProblem): number {
  const val = obj[key];
  if (val === undefined) return 0;
  if (typeof val !== "number" || !Number.isInteger(val)) {
    add(`${path}.${key}`, "must be an integer");
    return 0;
  }
  if (val < 0) {
    add(`${path}.${key}`, "must not be negative");
    return 0;
  }
  return val;
}

function optionalBool(obj: Record<string, unknown>, key: string, path: string, add: AddProblem): boolean {
  const val = obj[key];
  if (val === undefined) return false;
  if (typeof val !== "boolean") {
    add(`${path}.${key}`, "must be a boolean");
    return false;
  }
  return val;
}

export function validateTriggerConfig(raw: unknown, path: string, add: AddProblem): void {
  if (!isRecord(raw)) {
    add(path, "must be an object");
    return;
  }
  checkUnknownFields(raw, TRIGGER_FIELDS, path, add);
  const event = raw.event;
  if (typeof event !== "string" || !isValidEventType(event)) {
    add(`${path}.event`, `invalid event type "${String(event ?? "")}"`);
  }
  if (raw.filter !== undefined) validateTriggerFilter(raw.filter, `${path}.filter`, add);
  if (raw.collect !== undefined) validateTriggerCollect(raw.collect, `${path}.collect`, add);
}

function validateTriggerFilter(raw: unknown, path: string, add: AddProblem): void {
  if (!isRecord(raw)) {
    add(path, "must be an object");
    return;
  }
  checkUnknownFields(raw, FILTER_FIELDS, path, add);
  const defaultBranchOnly = optionalBool(raw, "default_branch_only", path, add);
  checkStringList(raw.repositories, `${path}.repositories`, add, (s, p) => nonEmptyTrimmed(s, p, add));
  const branches = checkStringList(raw.branches, `${path}.branches`, add, (s, p) => nonEmptyTrimmed(s, p, add));
  checkStringList(raw.pipelines, `${path}.pipelines`, add, (s, p) => nonEmptyTrimmed(s, p, add));
  checkStringList(raw.results, `${path}.results`, add, (s, p) => {
    if (!KNOWN_RESULTS.has(s)) add(p, `unknown pipeline result "${s}"`);
  });
  checkStringList(raw.origins, `${path}.origins`, add, (s, p) => {
    if (!KNOWN_ORIGINS.has(s)) add(p, `unknown event origin "${s}"`);
  });
  if (defaultBranchOnly && branches.length > 0) {
    add(`${path}.branches`, "cannot be combined with default_branch_only");
  }
}

function validateTriggerCollect(raw: unknown, path: string, add: AddProblem): void {
  if (!isRecord(raw)) {
    add(path, "must be an object");
    return;
  }
  checkUnknownFields(raw, COLLECT_FIELDS, path, add);
  optionalBool(raw, "pipeline_logs", path, add);
  optionalBool(raw, "jobs_overview", path, add);
}

export function validateSandboxConfig(raw: unknown, path: string, add: AddProblem): void {
  if (!isRecord(raw)) {
    add(path, "must be an object");
    return;
  }
  checkUnknownFields(raw, SANDBOX_FIELDS, path, add);
  const segment = typeof raw.segment === "string" ? raw.segment : "";
  if (raw.segment !== undefined && raw.segment !== "" && !KNOWN_SEGMENTS.has(segment)) {
    add(`${path}.segment`, `must be "on_demand" or "stable", got "${String(raw.segment)}"`);
  }
  const ttl = optionalNonNegativeInt(raw, "ttl_minutes", path, add);
  if (segment === "stable" && ttl > 0) {
    add(`${path}.ttl_minutes`, "is forbidden for stable sandboxes");
  }
  const image = typeof raw.image === "string" ? raw.image : "";
  const profile = typeof raw.profile === "string" ? raw.profile : "";
  if (!image.trim() && !profile.trim()) {
    add(path, "must set image or profile");
  }
  optionalToken(raw, "vendor", path, add);
  optionalPrintable(raw, "image", path, add);
  optionalPrintable(raw, "profile", path, add);
  optionalPrintable(raw, "region", path, add);
  optionalBool(raw, "checkout", path, add);
  if (raw.labels !== undefined) validateLabels(raw.labels, `${path}.labels`, add);
}

function validateLabels(raw: unknown, path: string, add: AddProblem): void {
  if (!isRecord(raw)) {
    add(path, "must be an object mapping strings to strings");
    return;
  }
  for (const [key, val] of Object.entries(raw)) {
    if (!isValidLabelKey(key)) add(path, `invalid label key "${key}"`);
    if (typeof val !== "string" || !isPrintable(val)) {
      add(`${path}.${key}`, "label value must be printable");
    }
  }
}

export function validatePromptConfig(raw: unknown, path: string, add: AddProblem): void {
  if (!isRecord(raw)) {
    add(path, "must be an object");
    return;
  }
  checkUnknownFields(raw, PROMPT_FIELDS, path, add);
  if (typeof raw.prompt !== "string" || !raw.prompt.trim()) {
    add(`${path}.prompt`, "is required");
  }
  if (raw.policy_mode !== undefined && raw.policy_mode !== "") {
    if (typeof raw.policy_mode !== "string" || !KNOWN_POLICY_MODES.has(raw.policy_mode)) {
      add(`${path}.policy_mode`, `must be "read_only", "edit" or "full", got "${String(raw.policy_mode)}"`);
    }
  }
  if (raw.model !== undefined && raw.model !== "") {
    if (typeof raw.model !== "string" || !isValidModelName(raw.model)) {
      add(`${path}.model`, `invalid model name "${String(raw.model)}"`);
    }
  }
  optionalToken(raw, "client", path, add);
  optionalToken(raw, "effort", path, add);
  optionalBool(raw, "inherit_trigger_context", path, add);
  optionalBool(raw, "wait_for_subagents", path, add);
  optionalNonNegativeInt(raw, "timeout_minutes", path, add);
  optionalNonNegativeInt(raw, "max_subagents", path, add);
}

export function validateCreatePRConfig(raw: unknown, path: string, add: AddProblem): void {
  if (!isRecord(raw)) {
    add(path, "must be an object");
    return;
  }
  checkUnknownFields(raw, CREATE_PR_FIELDS, path, add);
  checkOptionalString(raw, "title", path, add);
  checkOptionalString(raw, "description", path, add);
  if (raw.branch_prefix !== undefined && raw.branch_prefix !== "") {
    if (typeof raw.branch_prefix !== "string" || !isValidBranchPrefix(raw.branch_prefix)) {
      add(`${path}.branch_prefix`, `invalid git branch prefix "${String(raw.branch_prefix)}"`);
    }
  }
  if (raw.target_branch !== undefined && raw.target_branch !== "") {
    if (typeof raw.target_branch !== "string" || !isValidBranchName(raw.target_branch)) {
      add(`${path}.target_branch`, `invalid git branch name "${String(raw.target_branch)}"`);
    }
  }
  optionalBool(raw, "draft", path, add);
  optionalBool(raw, "include_evidence", path, add);
}

export function validateCustomConfig(raw: unknown, path: string, add: AddProblem): void {
  if (!isRecord(raw)) {
    add(path, "must be an object");
    return;
  }
  checkUnknownFields(raw, CUSTOM_FIELDS, path, add);
  if (typeof raw.type !== "string" || !isValidEventType(raw.type)) {
    add(`${path}.type`, `invalid custom node type "${String(raw.type ?? "")}"`);
  }
  if (raw.capability !== undefined && raw.capability !== "") {
    if (typeof raw.capability !== "string" || !isValidCapability(raw.capability)) {
      add(`${path}.capability`, `invalid capability reference "${String(raw.capability)}"`);
    }
  }
}
