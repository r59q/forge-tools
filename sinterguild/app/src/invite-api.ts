const invites = "/v1/subscriber-invites";

/** Reserve a stable subscriber ID and return its single-use invite code. */
export function createSubscriberInvite(bearer: string, subscriberId: string, signal: AbortSignal): Promise<string> {
  return postInvite(`/api/setup${invites}`, bearer, { subscriberId }, "inviteCode", signal);
}

/** Redeem an invite with the bearer for the screen where enrollment started. */
export function redeemSubscriberInvite(
  bearer: string, origin: "chat" | "setup", inviteCode: string, signal: AbortSignal,
): Promise<string> {
  return postInvite(`/api/${origin}${invites}/redeem`, bearer, { inviteCode }, "subscriberToken", signal);
}

async function postInvite(
  path: string, bearer: string, body: { subscriberId: string } | { inviteCode: string },
  field: "inviteCode" | "subscriberToken", signal: AbortSignal,
): Promise<string> {
  const response = await fetch(path, {
    method: "POST",
    headers: { Authorization: `Bearer ${bearer}`, "Content-Type": "application/json" },
    body: JSON.stringify(body), signal: AbortSignal.any([signal, AbortSignal.timeout(10_000)]),
    cache: "no-store", credentials: "omit", redirect: "error",
  });
  if (!response.ok) {
    await response.body?.cancel();
    throw new Error("Subscriber invite request failed");
  }
  const data = await response.json().catch(() => undefined) as Partial<Record<typeof field, unknown>> | null | undefined;
  const secret = data?.[field];
  if (typeof secret !== "string" || !secret.trim()) throw new Error("Invalid subscriber invite response");
  return secret;
}
