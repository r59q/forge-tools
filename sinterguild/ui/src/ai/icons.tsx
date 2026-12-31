import type { ReactNode } from "react";

/** Shared props for inline vector icons. */
export interface IconProps {
  className?: string;
}

function Icon({ className = "h-4 w-4 shrink-0", children }: IconProps & { children: ReactNode }) {
  return (
    <svg
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.75}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      className={className}
    >
      {children}
    </svg>
  );
}

/** Plus icon for starting a new conversation. */
export function IconPlus({ className }: IconProps) {
  return <Icon className={className}><path d="M12 5v14" /><path d="M5 12h14" /></Icon>;
}

/** Upward arrow icon for sending a prompt. */
export function IconArrowUp({ className }: IconProps) {
  return <Icon className={className}><path d="M12 19V5" /><path d="m5 12 7-7 7 7" /></Icon>;
}

/** Downward arrow icon for jumping to the latest message. */
export function IconArrowDown({ className }: IconProps) {
  return <Icon className={className}><path d="M12 5v14" /><path d="m19 12-7 7-7-7" /></Icon>;
}

/** Stop square icon for halting an active agent turn. */
export function IconSquare({ className }: IconProps) {
  return <Icon className={className}><rect x="6" y="6" width="12" height="12" rx="2" fill="currentColor" /></Icon>;
}

/** Right chevron icon for collapsible traces. */
export function IconChevronRight({ className }: IconProps) {
  return <Icon className={className}><path d="m9 18 6-6-6-6" /></Icon>;
}

/** Down chevron icon for selectors and pickers. */
export function IconChevronDown({ className }: IconProps) {
  return <Icon className={className}><path d="m6 9 6 6 6-6" /></Icon>;
}

/** Check icon for completed steps and copied confirmation. */
export function IconCheck({ className }: IconProps) {
  return <Icon className={className}><path d="M20 6 9 17l-5-5" /></Icon>;
}

/** Copy icon for code blocks and assistant replies. */
export function IconCopy({ className }: IconProps) {
  return (
    <Icon className={className}>
      <rect width="14" height="14" x="8" y="8" rx="2" />
      <path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2" />
    </Icon>
  );
}

/** Alert circle icon for errors and confirmations. */
export function IconAlertCircle({ className }: IconProps) {
  return (
    <Icon className={className}>
      <circle cx="12" cy="12" r="10" />
      <path d="M12 8v4" />
      <path d="M12 16h.01" />
    </Icon>
  );
}

/** Sparkles icon for AI prompts and empty conversation states. */
export function IconSparkles({ className }: IconProps) {
  return (
    <Icon className={className}>
      <path d="M12 3l1.9 5.1L19 10l-5.1 1.9L12 17l-1.9-5.1L5 10l5.1-1.9z" />
      <path d="M19 3v4" />
      <path d="M21 5h-4" />
    </Icon>
  );
}

/** Wrench icon for tool calls. */
export function IconWrench({ className }: IconProps) {
  return (
    <Icon className={className}>
      <path d="M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.1-3.1a6 6 0 0 1-7.9 7.9l-6.9 6.9a2.1 2.1 0 0 1-3-3l6.9-6.9a6 6 0 0 1 7.9-7.9z" />
    </Icon>
  );
}

/** Thought bubble icon for reasoning traces. */
export function IconBrain({ className }: IconProps) {
  return (
    <Icon className={className}>
      <path d="M9.5 2A5.5 5.5 0 0 0 4 7.5c0 1.5.6 2.8 1.6 3.8A4.5 4.5 0 0 0 7 20h10a4.5 4.5 0 0 0 1.4-8.7A5.5 5.5 0 0 0 14.5 2a5.5 5.5 0 0 0-5 0z" />
    </Icon>
  );
}

/** Repository folder icon. */
export function IconFolderGit({ className }: IconProps) {
  return (
    <Icon className={className}>
      <path d="M4 20h16a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.7-.9l-.8-1.2A2 2 0 0 0 7.9 3H4a2 2 0 0 0-2 2v13c0 1.1.9 2 2 2Z" />
      <circle cx="12" cy="13" r="2" />
      <path d="M14 13h3" />
      <path d="M7 13h3" />
    </Icon>
  );
}

/** Server icon for machine selection. */
export function IconServer({ className }: IconProps) {
  return (
    <Icon className={className}>
      <rect width="20" height="8" x="2" y="3" rx="2" />
      <rect width="20" height="8" x="2" y="13" rx="2" />
      <path d="M6 7h.01" />
      <path d="M6 17h.01" />
    </Icon>
  );
}

/** Sliders icon for agent options. */
export function IconSliders({ className }: IconProps) {
  return (
    <Icon className={className}>
      <path d="M21 4h-7" /><path d="M10 4H3" />
      <path d="M21 12h-9" /><path d="M8 12H3" />
      <path d="M21 20h-5" /><path d="M12 20H3" />
      <path d="M14 2v4" /><path d="M8 10v4" /><path d="M16 18v4" />
    </Icon>
  );
}

/** Sidebar toggle icon. */
export function IconPanelLeft({ className }: IconProps) {
  return (
    <Icon className={className}>
      <rect width="18" height="18" x="3" y="3" rx="2" />
      <path d="M9 3v18" />
    </Icon>
  );
}

/** Link icon for linked sessions. */
export function IconLink({ className }: IconProps) {
  return (
    <Icon className={className}>
      <path d="M10 13a5 5 0 0 0 7.5.5l3-3a5 5 0 0 0-7-7l-1.7 1.7" />
      <path d="M14 11a5 5 0 0 0-7.5-.5l-3 3a5 5 0 0 0 7 7l1.7-1.7" />
    </Icon>
  );
}

/** Refresh icon for reloading readiness or repositories. */
export function IconRefresh({ className }: IconProps) {
  return (
    <Icon className={className}>
      <path d="M21 12a9 9 0 0 0-9-9 9.75 9.75 0 0 0-6.7 2.7L3 8" />
      <path d="M3 3v5h5" />
      <path d="M3 12a9 9 0 0 0 9 9 9.75 9.75 0 0 0 6.7-2.7L21 16" />
      <path d="M16 16h5v5" />
    </Icon>
  );
}

/** Close X icon. */
export function IconX({ className }: IconProps) {
  return <Icon className={className}><path d="M18 6 6 18" /><path d="m6 6 12 12" /></Icon>;
}

/** Spinning loader icon for running tools and pending states. */
export function IconLoader({ className = "h-4 w-4 shrink-0 animate-spin" }: IconProps) {
  return <Icon className={className}><path d="M21 12a9 9 0 1 1-6.2-8.6" /></Icon>;
}

/** Gear icon for the Settings tab. */
export function IconSettings({ className }: IconProps) {
  return (
    <Icon className={className}>
      <circle cx="12" cy="12" r="3" />
      <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1Z" />
    </Icon>
  );
}

/** Single user icon for Account settings. */
export function IconUser({ className }: IconProps) {
  return (
    <Icon className={className}>
      <path d="M19 21v-2a4 4 0 0 0-4-4H9a4 4 0 0 0-4 4v2" />
      <circle cx="12" cy="7" r="4" />
    </Icon>
  );
}

/** Search magnifying glass icon for command pickers and filters. */
export function IconSearch({ className }: IconProps) {
  return (
    <Icon className={className}>
      <circle cx="11" cy="11" r="8" />
      <path d="m21 21-4.3-4.3" />
    </Icon>
  );
}

/** Multiple users icon for Users & access settings. */
export function IconUsers({ className }: IconProps) {
  return (
    <Icon className={className}>
      <path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2" />
      <circle cx="9" cy="7" r="4" />
      <path d="M22 21v-2a4 4 0 0 0-3-3.87" />
      <path d="M16 3.13a4 4 0 0 1 0 7.75" />
    </Icon>
  );
}
