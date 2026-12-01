import type { CredentialSource } from "./types.js";

/** Describe the billing method associated with a credential source. */
export function billingMethod(source: CredentialSource): string {
  const methods = {
    environment: "Deployment API key",
    saved: "Saved API key",
    account: "Provider account",
  };
  return methods[source];
}
