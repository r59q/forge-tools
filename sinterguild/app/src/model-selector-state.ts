import { clientEfforts } from "../../../forge-chat/frontend/src/format.js";
import type { ChatClientChoice, ClientModelInfo, CredentialSource } from "../../../forge-chat/frontend/src/types.js";

/** One selectable model across all ready providers, automatically bound to its client and credential source. */
export interface ModelOption {
  key: string;
  client: string;
  clientLabel: string;
  credentialSource: CredentialSource;
  /** Wire model ID sent to forge-agents (default variant when effortModels is present). */
  model: string;
  /** Clean display ID shown in the model selector badge (omits variant effort suffix when grouped). */
  displayId?: string;
  displayName: string;
  description: string;
  efforts: readonly string[];
  defaultEffort: string;
  /** Per-effort wire model IDs when a provider (such as Antigravity) exposes reasoning levels as separate IDs. */
  effortModels?: Readonly<Record<string, string>>;
  isFallback: boolean;
}

/** Models grouped under one provider heading in the selector. */
export interface ModelGroup {
  client: string;
  label: string;
  models: readonly ModelOption[];
}

const sourcePriority: Record<CredentialSource, number> = {
  account: 0,
  saved: 1,
  environment: 2,
};

const effortOrder = ["none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"] as const;
const displayEffortPattern = /^(.*?)\s*\((none|minimal|low|medium|high|xhigh|max|ultra)\)\s*$/i;
const idEffortPattern = /^(.*?)-(none|minimal|low|medium|high|xhigh|max|ultra)$/i;
const embeddedEffortSuffix = /(?:\s*\((?:none|minimal|low|medium|high|xhigh|max|ultra)\)\s*|-(?:none|minimal|low|medium|high|xhigh|max|ultra))$/i;

const effortLabels: Record<string, string> = {
  none: "None",
  minimal: "Minimal",
  low: "Low",
  medium: "Medium",
  high: "High",
  xhigh: "XHigh",
  max: "Max",
  ultra: "Ultra",
};

/** Build a deduplicated, provider-ordered list of selectable models from all ready client choices. */
export function buildModelOptions(clients: readonly ChatClientChoice[]): ModelOption[] {
  const byClient = groupClientsByOrder(clients);
  const options: ModelOption[] = [];
  for (const [, choices] of byClient) {
    const ordered = [...choices].sort((a, b) => sourcePriority[a.credentialSource] - sourcePriority[b.credentialSource]);
    const concrete = collectConcreteModels(ordered);
    if (concrete.length) {
      options.push(...concrete);
      continue;
    }
    const primary = ordered[0]!;
    options.push({
      key: `${primary.client}:`,
      client: primary.client,
      clientLabel: primary.label,
      credentialSource: primary.credentialSource,
      model: "",
      displayName: primary.label,
      description: "",
      efforts: clientEfforts(primary.client),
      defaultEffort: "",
      isFallback: true,
    });
  }
  return options;
}

/** Resolve the wire model ID and effort argument sent to forge-agents for the chosen model and effort level. */
export function resolveAgentModelAndEffort(selected: ModelOption, effort: string): { model: string; effort: string } {
  const validEffort = selected.efforts.includes(effort) ? effort : "";
  if (selected.effortModels) {
    const targetEffort = validEffort || selected.defaultEffort;
    return {
      model: selected.effortModels[targetEffort] ?? selected.model,
      effort: "",
    };
  }
  return { model: selected.model, effort: validEffort };
}

function groupClientsByOrder(clients: readonly ChatClientChoice[]): Map<string, ChatClientChoice[]> {
  const map = new Map<string, ChatClientChoice[]>();
  for (const choice of clients) {
    const list = map.get(choice.client);
    if (list) list.push(choice);
    else map.set(choice.client, [choice]);
  }
  return map;
}

interface RawConcreteModel {
  choice: ChatClientChoice;
  info: ClientModelInfo;
  id: string;
  displayName: string;
  variant?: { baseName: string; baseId: string; effort: string };
}

function collectConcreteModels(choices: readonly ChatClientChoice[]): ModelOption[] {
  const seen = new Set<string>();
  const raw: RawConcreteModel[] = [];
  for (const choice of choices) {
    for (const info of choice.models ?? []) {
      const id = info.id.trim();
      if (!id || seen.has(id)) continue;
      seen.add(id);
      const displayName = info.displayName.trim() || id;
      const variant = choice.client === "agy" ? parseVariantEffort(id, displayName) : undefined;
      raw.push({ choice, info, id, displayName, variant });
    }
  }
  return mergeEffortVariants(raw);
}

function parseVariantEffort(id: string, displayName: string): { baseName: string; baseId: string; effort: string } | undefined {
  const nameMatch = displayEffortPattern.exec(displayName);
  const idMatch = idEffortPattern.exec(id);
  if (nameMatch?.[1]?.trim() && nameMatch[2]) {
    const effort = nameMatch[2].toLowerCase();
    const baseId = idMatch?.[2]?.toLowerCase() === effort && idMatch[1] ? idMatch[1] : id;
    return { baseName: nameMatch[1].trim(), baseId, effort };
  }
  if (idMatch?.[1] && idMatch[2]) {
    return { baseName: displayName.replace(idEffortPattern, "$1").trim() || idMatch[1], baseId: idMatch[1], effort: idMatch[2].toLowerCase() };
  }
  return undefined;
}

function mergeEffortVariants(raw: readonly RawConcreteModel[]): ModelOption[] {
  const grouped = new Map<string, RawConcreteModel[]>();
  for (const entry of raw) {
    if (!entry.variant) continue;
    const key = `${entry.choice.client}::${entry.variant.baseName.toLowerCase()}`;
    const list = grouped.get(key);
    if (list) list.push(entry);
    else grouped.set(key, [entry]);
  }

  const emittedGroups = new Set<string>();
  const out: ModelOption[] = [];
  for (const entry of raw) {
    if (!entry.variant) {
      out.push(singleModelOption(entry));
      continue;
    }
    const groupKey = `${entry.choice.client}::${entry.variant.baseName.toLowerCase()}`;
    const members = grouped.get(groupKey) ?? [];
    const distinctEfforts = new Set(members.map(m => m.variant!.effort));
    if (distinctEfforts.size < 2) {
      out.push(singleModelOption(entry));
      continue;
    }
    if (emittedGroups.has(groupKey)) continue;
    emittedGroups.add(groupKey);
    out.push(buildGroupedVariantOption(members));
  }
  return out;
}

function buildGroupedVariantOption(members: readonly RawConcreteModel[]): ModelOption {
  const primary = members[0]!;
  const variant = primary.variant!;
  const effortModels: Record<string, string> = {};
  for (const member of members) {
    const level = member.variant!.effort;
    if (!effortModels[level]) effortModels[level] = member.id;
  }
  const efforts = Object.keys(effortModels).sort((a, b) => effortRank(a) - effortRank(b));
  const bestChoice = [...members]
    .map(m => m.choice)
    .sort((a, b) => sourcePriority[a.credentialSource] - sourcePriority[b.credentialSource])[0]!;
  const description = members.find(m => m.info.description?.trim())?.info.description?.trim() ?? "";

  return {
    key: `${primary.choice.client}:${variant.baseId}`,
    client: primary.choice.client,
    clientLabel: primary.choice.label,
    credentialSource: bestChoice.credentialSource,
    model: primary.id,
    displayId: variant.baseId,
    displayName: variant.baseName,
    description,
    efforts,
    defaultEffort: variant.effort,
    effortModels,
    isFallback: false,
  };
}

function singleModelOption({ choice, info, id, displayName }: RawConcreteModel): ModelOption {
  const efforts = resolveModelEfforts(choice.client, info);
  const defaultEffort = info.defaultEffort && efforts.includes(info.defaultEffort) ? info.defaultEffort : "";
  return {
    key: `${choice.client}:${id}`,
    client: choice.client,
    clientLabel: choice.label,
    credentialSource: choice.credentialSource,
    model: id,
    displayName,
    description: info.description?.trim() ?? "",
    efforts,
    defaultEffort,
    isFallback: false,
  };
}

function effortRank(effort: string): number {
  const idx = effortOrder.indexOf(effort as typeof effortOrder[number]);
  return idx >= 0 ? idx : effortOrder.length;
}

function resolveModelEfforts(client: string, info: ClientModelInfo): readonly string[] {
  if (info.efforts?.length) return info.efforts;
  if (client === "agy" && (embeddedEffortSuffix.test(info.displayName) || embeddedEffortSuffix.test(info.id))) {
    return [];
  }
  return clientEfforts(client);
}

/** Resolve the active model option, preserving the previous selection when still available. */
export function resolveSelectedModel(options: readonly ModelOption[], selectedKey: string): ModelOption | undefined {
  if (!options.length) return undefined;
  return options.find(option => option.key === selectedKey) ?? options[0];
}

/** Filter selectable models by whitespace-separated search terms and group them by provider. */
export function filterAndGroupModels(options: readonly ModelOption[], query: string): ModelGroup[] {
  const tokens = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
  const groups = new Map<string, { client: string; label: string; models: ModelOption[] }>();
  for (const option of options) {
    if (!matchesQuery(option, tokens)) continue;
    const existing = groups.get(option.client);
    if (existing) existing.models.push(option);
    else groups.set(option.client, { client: option.client, label: option.clientLabel, models: [option] });
  }
  return [...groups.values()];
}

function matchesQuery(option: ModelOption, tokens: readonly string[]): boolean {
  if (!tokens.length) return true;
  const variantIds = option.effortModels ? Object.values(option.effortModels).join(" ") : "";
  const haystack = `${option.displayName} ${option.model} ${option.displayId ?? ""} ${variantIds} ${option.clientLabel} ${option.client} ${option.description}`.toLowerCase();
  return tokens.every(token => haystack.includes(token));
}

/** Format a reasoning effort wire value for display in selector controls. */
export function formatEffortLabel(effort: string): string {
  return Object.hasOwn(effortLabels, effort) ? effortLabels[effort]! : effort;
}
