import {
  Alert, Avatar, AvatarFallback, Button, IconSettings, IconSparkles, initialsFor, StatusBadge,
} from "@r59q/sinterguild-ui/source";
import { useState } from "react";
import type { ReactNode } from "react";
import { authErrorMessage, logoutSession } from "./auth-api.js";
import { canAccessAdmin, userDisplayLabel } from "./auth-state.js";
import type { AuthSession } from "./auth-state.js";

/** Navigation targets exposed by the authenticated session bar. */
export type SessionSection = "chats" | "settings";

interface SessionBarProps {
  session: AuthSession;
  activeSection?: SessionSection;
  onNavigate: (section: SessionSection) => void;
  onSignedOut: () => void;
}

/** Render the frosted top navigation bar with user avatar, role badge, Chats/Settings tabs, and sign-out. */
export function SessionBar({ session, activeSection, onNavigate, onSignedOut }: SessionBarProps) {
  const [signingOut, setSigningOut] = useState(false);
  const [error, setError] = useState("");
  const admin = canAccessAdmin(session);
  const label = userDisplayLabel(session.user);

  async function signOut() {
    if (signingOut) return;
    setSigningOut(true);
    setError("");
    try {
      await logoutSession();
      onSignedOut();
    } catch (failure) {
      setSigningOut(false);
      setError(authErrorMessage(failure));
    }
  }

  return (
    <header className="session-bar">
      <div className="session-bar-inner">
        <div className="session-identity">
          <span className="session-brand-mark" aria-hidden="true">
            <IconSparkles className="h-4 w-4 text-primary" />
          </span>
          <Avatar className="h-8 w-8">
            <AvatarFallback>{initialsFor(label)}</AvatarFallback>
          </Avatar>
          <strong>{label}</strong>
          <StatusBadge tone={admin ? "success" : "neutral"}>{admin ? "Admin" : "Member"}</StatusBadge>
        </div>
        <nav className="setup-actions" aria-label="SinterGuild navigation">
          <NavButton label="Chats" active={activeSection === "chats"} onClick={() => onNavigate("chats")} />
          <NavButton
            label="Settings"
            icon={<IconSettings className="h-4 w-4 shrink-0" />}
            active={activeSection === "settings"}
            onClick={() => onNavigate("settings")}
          />
          <Button variant="secondary" pending={signingOut} pendingLabel="Signing out…" onClick={() => void signOut()}>
            Sign out
          </Button>
        </nav>
      </div>
      {error && <Alert tone="error" title={error} />}
    </header>
  );
}

function NavButton({
  label, icon, active, onClick,
}: {
  label: string;
  icon?: ReactNode;
  active: boolean;
  onClick: () => void;
}) {
  return (
    <Button variant={active ? "primary" : "secondary"} aria-current={active ? "page" : undefined} onClick={onClick}>
      {icon}
      <span>{label}</span>
    </Button>
  );
}
