/** Stage category of a workflow node. */
export type NodeKind = "trigger" | "sandbox" | "prompt" | "create_pr" | "custom";

/** Payload category carried across a node port. */
export type PortKind = "trigger" | "sandbox" | "fix" | "proposal" | "log" | "evidence";

/** Direction of a port on a node. */
export type PortDirection = "input" | "output";

/** 2D canvas coordinate in CSS pixels. */
export interface Point {
  x: number;
  y: number;
}

/** Named, typed input or output slot on a node. */
export interface PortSpec {
  name: string;
  kind: PortKind;
  required?: boolean;
  description?: string;
}

/** Settings for a filtered forge event trigger node. */
export interface TriggerSettings {
  event: string;
  repositories: string[];
  branches: string[];
  defaultBranchOnly: boolean;
  pipelines: string[];
  results: string[];
  origins: string[];
  collectPipelineLogs: boolean;
  collectJobsOverview: boolean;
}

/** Settings for a compute sandbox provisioning node. */
export interface SandboxSettings {
  vendor: string;
  segment: "on_demand" | "stable";
  image: string;
  profile: string;
  region: string;
  checkout: boolean;
  ttlMinutes: number;
  labels?: Record<string, string>;
}

/** Settings for an agent prompt node. */
export interface PromptSettings {
  prompt: string;
  client: string;
  model: string;
  effort: string;
  policyMode: "read_only" | "edit" | "full";
  inheritTriggerContext: boolean;
  waitForSubagents: boolean;
  timeoutMinutes: number;
  maxSubagents: number;
}

/** Settings for a pull request creation node. */
export interface CreatePRSettings {
  title: string;
  description: string;
  branchPrefix: string;
  targetBranch: string;
  draft: boolean;
  includeEvidence: boolean;
}

/** Settings for an extensible custom node with explicit ports. */
export interface CustomSettings {
  type: string;
  capability: string;
}

/** One stage node placed on the workflow canvas. */
export interface FlowNode {
  id: string;
  name: string;
  kind: NodeKind;
  position: Point;
  inputs: PortSpec[];
  outputs: PortSpec[];
  trigger?: TriggerSettings;
  sandbox?: SandboxSettings;
  prompt?: PromptSettings;
  createPR?: CreatePRSettings;
  custom?: CustomSettings;
}

/** Endpoint referencing a named port on a node. */
export interface PortEndpoint {
  nodeId: string;
  portName: string;
}

/** Directed connection from an output port to an input port. */
export interface FlowConnection {
  id: string;
  from: PortEndpoint;
  to: PortEndpoint;
}

/** Complete in-memory workflow graph, suitable for inspection or replacement. */
export interface FlowGraph {
  id: string;
  name: string;
  description: string;
  nodes: FlowNode[];
  connections: FlowConnection[];
}

/** Specific port selected by the user. */
export interface SelectedPort {
  nodeId: string;
  portName: string;
  direction: PortDirection;
}

/** Current editor selection. */
export type Selection =
  | { kind: "none" }
  | { kind: "node"; nodeId: string }
  | { kind: "connection"; connectionId: string }
  | { kind: "port"; port: SelectedPort };

/** Outcome of attempting to connect two ports. */
export type ConnectResult =
  | { ok: true; connection: FlowConnection }
  | { ok: false; reason: string };

/** Metadata fields on a workflow graph. */
export interface GraphMetadataPatch {
  id?: string;
  name?: string;
  description?: string;
}

/** Optional overrides when creating a new node. */
export interface NodeOverrides {
  id?: string;
  name?: string;
  inputs?: PortSpec[];
  outputs?: PortSpec[];
  trigger?: Partial<TriggerSettings>;
  sandbox?: Partial<SandboxSettings>;
  prompt?: Partial<PromptSettings>;
  createPR?: Partial<CreatePRSettings>;
  custom?: Partial<CustomSettings>;
}
