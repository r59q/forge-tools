import { defaultAutoSelectInstructions } from "./machine-specs.js";

/** Configuration sections available inside the Settings page. */
export type SettingsSection = "general" | "account" | "forges" | "machines" | "providers" | "users";

/** Metadata for one entry in the Settings navigation sidebar. */
export interface SettingsNavItem {
  id: SettingsSection;
  label: string;
  description: string;
  adminOnly: boolean;
}

/** Named group of Settings navigation items. */
export interface SettingsNavGroup {
  id: "personal" | "workspace";
  label: string;
  items: readonly SettingsNavItem[];
}

/** Non-secret chat and machine-routing preferences persisted per browser. */
export interface ChatPreferences {
  autoSelectMachine: boolean;
  autoSelectInstructions: string;
}

const maxInstructionsLength = 2000;

const personalItems: readonly SettingsNavItem[] = [
  { id: "general", label: "General", description: "Chat & machine routing defaults", adminOnly: false },
  { id: "account", label: "Account", description: "Profile & sign-in methods", adminOnly: false },
];

const workspaceItems: readonly SettingsNavItem[] = [
  { id: "forges", label: "Forge connections", description: "GitHub, GitLab & Forgejo hosts", adminOnly: true },
  { id: "machines", label: "Machines", description: "Built-in & paired agent hosts", adminOnly: true },
  { id: "providers", label: "AI providers", description: "Subscriptions & API keys per host", adminOnly: true },
  { id: "users", label: "Users & access", description: "Roles, sessions, invites & allowlist", adminOnly: true },
];

/** Default chat and machine-routing preferences when none are stored. */
export const defaultChatPreferences: ChatPreferences = {
  autoSelectMachine: false,
  autoSelectInstructions: defaultAutoSelectInstructions,
};

/** Return the localStorage key storing non-secret chat preferences. */
export function chatPreferencesKey(deploymentId = "sinterguild"): string {
  return `sinterguild.chat-preferences:${deploymentId}`;
}

/** Return the role-filtered sidebar groups for the Settings page. */
export function settingsNavGroups(isAdmin: boolean): readonly SettingsNavGroup[] {
  const groups: SettingsNavGroup[] = [{ id: "personal", label: "Personal", items: personalItems }];
  if (isAdmin) groups.push({ id: "workspace", label: "Workspace", items: workspaceItems });
  return groups;
}

/** Clamp a requested settings section to one the user's role is allowed to access. */
export function resolveSettingsSection(requested: SettingsSection | undefined, isAdmin: boolean): SettingsSection {
  if (!requested) return "general";
  const all = isAdmin ? [...personalItems, ...workspaceItems] : personalItems;
  return all.some(item => item.id === requested) ? requested : "general";
}

/** Load persisted chat preferences safely, falling back to defaults when unavailable or malformed. */
export function loadChatPreferences(deploymentId = "sinterguild"): ChatPreferences {
  try {
    const raw = localStorage.getItem(chatPreferencesKey(deploymentId));
    if (!raw) return { ...defaultChatPreferences };
    return sanitizeChatPreferences(JSON.parse(raw));
  } catch {
    return { ...defaultChatPreferences };
  }
}

/** Save non-secret chat preferences to localStorage and return the normalized values. */
export function saveChatPreferences(next: Partial<ChatPreferences>, deploymentId = "sinterguild"): ChatPreferences {
  const normalized = sanitizeChatPreferences(next);
  try {
    localStorage.setItem(chatPreferencesKey(deploymentId), JSON.stringify(normalized));
  } catch {
    // Unavailable storage keeps preferences active for the current render only.
  }
  return normalized;
}

/** Normalize raw preference input to bounded, safe values. */
export function sanitizeChatPreferences(raw: unknown): ChatPreferences {
  if (!raw || typeof raw !== "object") return { ...defaultChatPreferences };
  const record = raw as Record<string, unknown>;
  const autoSelectMachine = record.autoSelectMachine === true;
  const rawInstructions = typeof record.autoSelectInstructions === "string"
    ? record.autoSelectInstructions.trim().slice(0, maxInstructionsLength)
    : "";
  return {
    autoSelectMachine,
    autoSelectInstructions: rawInstructions || defaultAutoSelectInstructions,
  };
}
