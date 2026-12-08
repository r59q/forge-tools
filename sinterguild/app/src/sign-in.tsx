import { AccessForm } from "./access-form.js";
import type { AccessAction } from "./access-form.js";

/** Configure the access check and destinations for a token prompt. */
export interface SignInOptions {
  label: string;
  action: string;
  open: (token: string, signal: AbortSignal) => Promise<boolean>;
  heading?: string;
  description?: string;
  alternates?: readonly AccessAction[];
}

/** Prompt for a token and leave the form in place when authentication fails. */
export function SignIn({ heading = "SinterGuild", open, ...options }: SignInOptions) {
  return (
    <AccessForm
      {...options}
      heading={heading}
      pendingLabel="Checking access…"
      failure="Could not reach the service. Try again."
      submit={async (token, signal) => {
        if (!await open(token, signal)) return "The service did not accept this token.";
      }}
    />
  );
}
