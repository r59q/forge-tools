import { Alert, Button, Card, CopyField, SelectField, Separator, StatusBadge, TextField } from "@r59q/sinterguild-ui/source";
import { useState } from "react";
import type { FormEvent } from "react";
import type { AuthProvider, UserRole } from "./auth-api.js";
import type { AllowlistEntry, CreatedInvite, UserInvite } from "./auth-admin-api.js";
import { inviteState } from "./auth-state.js";
import type { UsersAdminSession } from "./users-admin.js";

const inviteTones = {
  active: ["success", "Active"],
  used: ["neutral", "Used"],
  revoked: ["neutral", "Revoked"],
  expired: ["error", "Expired"],
} as const;

interface InvitesPanelProps {
  invites: readonly UserInvite[];
  createdInvite?: CreatedInvite;
  busy: boolean;
  session: UsersAdminSession;
}

/** Render single-use invite creation, one-time copyable code, and invite revocation list. */
export function InvitesPanel({ invites, createdInvite, busy, session }: InvitesPanelProps) {
  const [role, setRole] = useState<UserRole>("member");
  const [note, setNote] = useState("");
  const [ttlHours, setTtlHours] = useState("24");

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    const hours = Number(ttlHours);
    const ttlSeconds = Number.isFinite(hours) && hours > 0 ? Math.round(hours * 3600) : undefined;
    const created = await session.createInvite({ role, note, ttlSeconds });
    if (created) setNote("");
  }

  return (
    <Card role="region" aria-labelledby="invites-heading">
      <h2 id="invites-heading" className="text-lg font-semibold tracking-tight">Single-use invites</h2>
      <form className="setup-fields" autoComplete="off" onSubmit={event => void submit(event)}>
        <SelectField
          label="Invite role"
          value={role}
          disabled={busy}
          onChange={event => setRole(event.target.value as UserRole)}
        >
          <option value="member">Member</option>
          <option value="admin">Admin</option>
        </SelectField>
        <TextField
          label="Expires in (hours)"
          type="number"
          min="1"
          max="720"
          value={ttlHours}
          readOnly={busy}
          onChange={event => setTtlHours(event.target.value)}
        />
        <TextField
          label="Invite note (optional)"
          value={note}
          readOnly={busy}
          onChange={event => setNote(event.target.value)}
        />
        <div className="setup-actions">
          <Button type="submit" disabled={busy}>Create invite</Button>
        </div>
      </form>
      <Separator />
      {createdInvite && (
        <div className="provisioned-subscriber">
          <CopyField label="Invite code" value={createdInvite.token} copyLabel="Copy invite code" />
          <div className="setup-actions">
            <Button variant="secondary" onClick={() => session.clearCreatedInvite()}>Dismiss code</Button>
          </div>
        </div>
      )}
      {!invites.length && <Alert title="No invites have been created." />}
      {invites.map(invite => {
        const status = inviteState(invite);
        const [tone, label] = inviteTones[status];
        return (
          <div key={invite.id} className="admin-item-row">
            <div className="setup-card-header">
              <strong>{invite.note || invite.id}</strong>
              <StatusBadge tone={tone}>{label}</StatusBadge>
            </div>
            <p className="setup-hint">Role: {invite.role} · ID: {invite.id}</p>
            {status === "active" && (
              <div className="setup-actions">
                <Button variant="secondary" disabled={busy} onClick={() => void session.revokeInvite(invite.id)}>
                  Revoke invite
                </Button>
              </div>
            )}
          </div>
        );
      })}
    </Card>
  );
}

interface AllowlistPanelProps {
  entries: readonly AllowlistEntry[];
  providers: readonly AuthProvider[];
  busy: boolean;
  session: UsersAdminSession;
}

/** Render allowlist pre-approval creation and removal controls. */
export function AllowlistPanel({ entries, providers, busy, session }: AllowlistPanelProps) {
  return (
    <Card role="region" aria-labelledby="allowlist-heading">
      <h2 id="allowlist-heading" className="text-lg font-semibold tracking-tight">Allowlist</h2>
      <p className="setup-hint">Pre-approve an external provider subject so that user can sign in without an invite code.</p>
      <AllowlistForm providers={providers} busy={busy} session={session} />
      <Separator />
      {!entries.length && <Alert title="No allowlist entries configured." />}
      {entries.map(entry => (
        <div key={entry.id} className="admin-item-row">
          <div className="setup-card-header">
            <strong>{entry.providerId} · {entry.subject}</strong>
            <StatusBadge tone="neutral">{entry.role}</StatusBadge>
          </div>
          {entry.note && <p className="setup-hint">{entry.note}</p>}
          <div className="setup-actions">
            <Button variant="secondary" disabled={busy} onClick={() => void session.removeAllowlist(entry.id)}>
              Remove entry
            </Button>
          </div>
        </div>
      ))}
    </Card>
  );
}

function AllowlistForm({
  providers,
  busy,
  session,
}: Pick<AllowlistPanelProps, "providers" | "busy" | "session">) {
  const [providerId, setProviderId] = useState(providers[0]?.id ?? "");
  const [subject, setSubject] = useState("");
  const [role, setRole] = useState<UserRole>("member");
  const [note, setNote] = useState("");
  const [validationError, setValidationError] = useState("");

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    const chosenProvider = providerId.trim() || providers[0]?.id || "";
    const trimmedSubject = subject.trim();
    if (!chosenProvider || !trimmedSubject) {
      setValidationError("Enter both a provider and subject.");
      return;
    }
    setValidationError("");
    const added = await session.addAllowlist({ providerId: chosenProvider, subject: trimmedSubject, role, note });
    if (added) {
      setSubject("");
      setNote("");
    }
  }

  return (
    <form className="setup-fields" autoComplete="off" onSubmit={event => void submit(event)}>
      <AllowlistProviderField providers={providers} value={providerId} busy={busy} onChange={setProviderId} />
      <TextField
        label="Provider subject"
        hint="Stable OIDC subject claim or numeric GitHub user ID."
        value={subject}
        required
        readOnly={busy}
        autoCapitalize="none"
        spellCheck={false}
        error={validationError || undefined}
        onChange={event => {
          setSubject(event.target.value);
          setValidationError("");
        }}
      />
      <SelectField
        label="Allowlist role"
        value={role}
        disabled={busy}
        onChange={event => setRole(event.target.value as UserRole)}
      >
        <option value="member">Member</option>
        <option value="admin">Admin</option>
      </SelectField>
      <TextField
        label="Allowlist note (optional)"
        value={note}
        readOnly={busy}
        onChange={event => setNote(event.target.value)}
      />
      <div className="setup-actions">
        <Button type="submit" disabled={busy}>Add to allowlist</Button>
      </div>
    </form>
  );
}

function AllowlistProviderField({
  providers,
  value,
  busy,
  onChange,
}: {
  providers: readonly AuthProvider[];
  value: string;
  busy: boolean;
  onChange: (value: string) => void;
}) {
  if (providers.length > 0) {
    return (
      <SelectField
        label="Allowlist provider"
        value={value || providers[0]!.id}
        disabled={busy}
        onChange={event => onChange(event.target.value)}
      >
        {providers.map(provider => (
          <option key={provider.id} value={provider.id}>{provider.displayName}</option>
        ))}
      </SelectField>
    );
  }
  return (
    <TextField
      label="Allowlist provider"
      value={value}
      required
      readOnly={busy}
      autoCapitalize="none"
      spellCheck={false}
      onChange={event => onChange(event.target.value)}
    />
  );
}
