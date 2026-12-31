import { Button, Card, CopyField } from "@r59q/sinterguild-ui/source";
import { useEffect, useRef, useState } from "react";
import { AccessForm } from "./access-form.js";
import { createSubscriberInvite, redeemSubscriberInvite } from "./invite-api.js";

interface InviteFormProps {
  heading: string;
  label: string;
  hint?: string;
  pattern?: string;
  action: string;
  pendingLabel: string;
  back: { label: string; open: () => void };
  failure: string;
  send: (value: string, signal: AbortSignal) => Promise<string>;
  result: InviteResult;
}

interface InviteResult {
  heading: string;
  hint: string;
  label: string;
  copy: string;
  action: string;
  finish: (secret: string) => void;
}

/** Prompt for a subscriber ID and display the invite code for private delivery. */
export function InviteCreation({ operator, back }: { operator: string; back: () => void }) {
  return (
    <InviteForm
      heading="Invite a Forge subscriber"
      label="Stable subscriber ID"
      hint="Use 1–64 letters, numbers, underscores, or hyphens."
      pattern={"[A-Za-z0-9_\\-]{1,64}"}
      action="Create invite"
      pendingLabel="Creating invite…"
      back={{ label: "Back to client setup", open: back }}
      failure="Could not create the invite. Check operator access and whether the subscriber ID is available."
      send={(id, signal) => createSubscriberInvite(operator, id, signal)}
      result={{
        heading: "Subscriber invite created",
        hint: "Share this code privately with the subscriber. It expires in 10 minutes and can be used once.",
        label: "Invite code",
        copy: "Copy invite code",
        action: "Back to client setup",
        finish: back,
      }}
    />
  );
}

/** Configure redemption with the bearer and return destination for the originating view. */
export interface InviteRedemptionOptions {
  bearer: string;
  origin: "chat" | "setup";
  connect: (token: string) => void;
  back: () => void;
}

/** Redeem an invite and let the recipient save their token before connecting. */
export function InviteRedemption({ bearer, origin, connect, back }: InviteRedemptionOptions) {
  return (
    <InviteForm
      heading="Redeem Forge subscriber invite"
      label="Invite code"
      action="Redeem invite"
      pendingLabel="Redeeming invite…"
      back={{ label: "Back to subscriber connection", open: back }}
      failure="Could not redeem the invite. Check your access and the code, or ask your operator for a new invite."
      send={(code, signal) => redeemSubscriberInvite(bearer, origin, code, signal)}
      result={{
        heading: "Save your Forge subscriber token",
        hint: "Save this token privately so you can reconnect later. It is shown only once.",
        label: "Forge subscriber token",
        copy: "Copy subscriber token",
        action: origin === "chat" ? "Continue to chats" : "Continue to client setup",
        finish: connect,
      }}
    />
  );
}

function InviteForm({ back, send, result, ...form }: InviteFormProps) {
  const [secret, reveal] = useState<string>();
  if (secret) return <SecretResult secret={secret} {...result} />;
  return (
    <AccessForm
      {...form}
      alternates={[back]}
      submit={async (value, signal) => {
        const issued = await send(value, signal);
        if (!signal.aborted) reveal(issued);
      }}
    />
  );
}

function SecretResult({ secret, heading, hint, label, copy, action, finish }: InviteResult & { secret: string }) {
  const title = useRef<HTMLHeadingElement>(null);
  useEffect(() => title.current?.focus(), []);

  return (
    <div className="access-stage">
      <Card className="access-card">
        <h1 ref={title} tabIndex={-1} className="sg-focus text-2xl font-bold tracking-tight">{heading}</h1>
        <p className="text-sm text-muted-foreground">{hint}</p>
        <CopyField label={label} value={secret} copyLabel={copy} />
        <Button onClick={() => finish(secret)}>{action}</Button>
      </Card>
    </div>
  );
}
