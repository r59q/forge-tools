import type { NodeKind, PortKind } from "./types.js";

/** Blueprint schema version supported by the editor and Go library. */
export const BLUEPRINT_VERSION = "v1";

/** Optional 2D editor canvas position stored on a blueprint node. */
export interface BlueprintPosition {
  x: number;
  y: number;
}

/** Named, typed input or output port in a blueprint document. */
export interface BlueprintPort {
  name: string;
  kind: PortKind;
  required?: boolean;
  description?: string;
}

/** Event filter configuration in a blueprint trigger node. */
export interface BlueprintEventFilter {
  repositories?: string[];
  branches?: string[];
  default_branch_only?: boolean;
  pipelines?: string[];
  results?: string[];
  origins?: string[];
}

/** Context collection flags in a blueprint trigger node. */
export interface BlueprintTriggerCollect {
  pipeline_logs?: boolean;
  jobs_overview?: boolean;
}

/** Trigger stage configuration in a blueprint document. */
export interface BlueprintTriggerConfig {
  event: string;
  filter?: BlueprintEventFilter;
  collect?: BlueprintTriggerCollect;
}

/** Sandbox stage configuration in a blueprint document. */
export interface BlueprintSandboxConfig {
  vendor?: string;
  segment?: string;
  image?: string;
  profile?: string;
  region?: string;
  checkout?: boolean;
  ttl_minutes?: number;
  labels?: Record<string, string>;
}

/** Prompt stage configuration in a blueprint document. */
export interface BlueprintPromptConfig {
  prompt: string;
  client?: string;
  model?: string;
  effort?: string;
  policy_mode?: string;
  inherit_trigger_context?: boolean;
  wait_for_subagents?: boolean;
  timeout_minutes?: number;
  max_subagents?: number;
}

/** Create-PR stage configuration in a blueprint document. */
export interface BlueprintCreatePRConfig {
  title?: string;
  description?: string;
  branch_prefix?: string;
  target_branch?: string;
  draft?: boolean;
  include_evidence?: boolean;
}

/** Custom stage configuration in a blueprint document. */
export interface BlueprintCustomConfig {
  type: string;
  capability?: string;
}

/** One node in a serialized blueprint document. */
export interface BlueprintNode {
  id: string;
  name?: string;
  kind: NodeKind;
  position?: BlueprintPosition;
  inputs?: BlueprintPort[];
  outputs?: BlueprintPort[];
  trigger?: BlueprintTriggerConfig;
  sandbox?: BlueprintSandboxConfig;
  prompt?: BlueprintPromptConfig;
  create_pr?: BlueprintCreatePRConfig;
  custom?: BlueprintCustomConfig;
}

/** Endpoint referencing a node and port name in a blueprint document. */
export interface BlueprintEndpoint {
  node: string;
  port: string;
}

/** Directed connection in a serialized blueprint document. */
export interface BlueprintConnection {
  id?: string;
  from: BlueprintEndpoint;
  to: BlueprintEndpoint;
}

/** Serialized v1 blueprint matching the Go library YAML/JSON schema. */
export interface BlueprintDoc {
  version: string;
  id: string;
  name?: string;
  description?: string;
  nodes: BlueprintNode[];
  connections?: BlueprintConnection[];
}

/** Structured validation failure matching blueprint.Problem in Go. */
export interface ValidationProblem {
  path: string;
  message: string;
}
