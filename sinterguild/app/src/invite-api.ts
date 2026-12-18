import { requestAuth } from "./request-auth.js";

const subscribers = "/v1/subscribers";
const invites = "/v1/subscriber-invites";

/** Subscriber identity and token issued by direct operator provisioning. */
export interface ProvisionedSubscriber {
  subscriberId: string;
  subscriberToken: string;
}

/** An HTTP failure from direct subscriber provisioning. Response details are kept out of the UI. */
export class SubscriberProvisionError extends Error {
  constructor(readonly status: number) {
    super(`Subscriber provisioning failed (${status})`);
  }
}

type ProvisionPayload = Partial<Record<"subscriberId" | "subscriberToken", unknown>> | null | undefined;

/** Enroll a new active subscriber in one step for the authenticated management operator. */
export async function provisionSubscriber(bearer: string | undefined, signal: AbortSignal): Promise<ProvisionedSubscriber> {
  const response = await postEnrollment(`/api/setup${subscribers}`, bearer, {}, signal);
  if (!response.ok) {
    await response.body?.cancel();
    throw new SubscriberProvisionError(response.status);
  }
  const data = await response.json().catch(() => undefined) as ProvisionPayload;
  const subscriberId = data?.subscriberId;
  const subscriberToken = data?.subscriberToken;
  if (typeof subscriberId !== "string" || !subscriberId.trim() || typeof subscriberToken !== "string" || !subscriberToken.trim()) {
    throw new Error("Invalid subscriber provisioning response");
  }
  return { subscriberId, subscriberToken };
}

/** Reserve a stable subscriber ID and return its single-use invite code. */
export function createSubscriberInvite(bearer: string | undefined, subscriberId: string, signal: AbortSignal): Promise<string> {
  return postInvite(`/api/setup${invites}`, bearer, { subscriberId }, "inviteCode", signal);
}

/** Redeem an invite with the bearer for the screen where enrollment started. */
export function redeemSubscriberInvite(
  bearer: string | undefined, origin: "chat" | "setup", inviteCode: string, signal: AbortSignal,
): Promise<string> {
  return postInvite(`/api/${origin}${invites}/redeem`, bearer, { inviteCode }, "subscriberToken", signal);
}

async function postInvite(
  path: string, bearer: string | undefined, body: { subscriberId: string } | { inviteCode: string },
  field: "inviteCode" | "subscriberToken", signal: AbortSignal,
): Promise<string> {
  const response = await postEnrollment(path, bearer, body, signal);
  if (!response.ok) {
    await response.body?.cancel();
    throw new Error("Subscriber invite request failed");
  }
  const data = await response.json().catch(() => undefined) as Partial<Record<typeof field, unknown>> | null | undefined;
  const secret = data?.[field];
  if (typeof secret !== "string" || !secret.trim()) throw new Error("Invalid subscriber invite response");
  return secret;
}

function postEnrollment(
  path: string, bearer: string | undefined, body: Record<string, string>, signal: AbortSignal,
): Promise<Response> {
  const { headers, credentials } = requestAuth(bearer);
  headers.set("Content-Type", "application/json");
  return fetch(path, {
    method: "POST",
    headers,
    body: JSON.stringify(body),
    signal: AbortSignal.any([signal, AbortSignal.timeout(10_000)]),
    cache: "no-store",
    credentials,
    redirect: "error",
  });
}
