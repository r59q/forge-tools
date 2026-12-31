const providerIdPattern = /^(?!\.\.?$)[a-z0-9._-]{1,64}$/;
const entityIdPattern = /^[A-Za-z0-9_-]{1,64}$/;

/** User role enforced by forge-users and the stateless gateway. */
export type UserRole = "admin" | "member";

/** Account lifecycle status returned by forge-users. */
export type UserStatus = "active" | "disabled";

/** Configured browser login provider returned by /api/auth/status. */
export interface AuthProvider {
  id: string;
  kind: string;
  displayName: string;
}

/** Authenticated or managed user record from forge-users. */
export interface AuthUser {
  id: string;
  role: UserRole;
  status: UserStatus;
  displayName: string;
  login: string;
  email: string;
  createdAt: string;
  updatedAt: string;
}

/** External identity linked to a user account. */
export interface LinkedIdentity {
  id: string;
  userId: string;
  providerId: string;
  subject: string;
  issuer: string;
  displayName: string;
  login: string;
  email: string;
  linkedAt: string;
  lastLoginAt?: string;
}

/** Result of querying /api/auth/status on startup or refresh. */
export type AuthStatus =
  | { mode: "disabled" }
  | {
    mode: "enabled";
    authenticated: boolean;
    bootstrapRequired: boolean;
    bootstrapCodeRequired: boolean;
    localAuthEnabled: boolean;
    providers: AuthProvider[];
    user?: AuthUser;
  };

/** Options accepted by POST /api/auth/login/{provider}. */
export interface LoginStartInput {
  bootstrapCode?: string;
  inviteCode?: string;
  intent?: "login" | "bootstrap" | "invite" | "link";
  link?: boolean;
  redirectTo?: string;
}

/** Input for creating the initial administrator account with local credentials. */
export interface LocalBootstrapInput {
  username: string;
  password: string;
  displayName?: string;
  email?: string;
  bootstrapCode?: string;
}

/** Input for signing in with local username and password credentials. */
export interface LocalLoginInput {
  username: string;
  password: string;
}

/** Input for redeeming a single-use invite with local username and password credentials. */
export interface LocalRegisterInput {
  inviteCode: string;
  username: string;
  password: string;
  displayName?: string;
  email?: string;
}

/** Linked external identities and local password status for a user account. */
export interface UserAuthMethods {
  identities: LinkedIdentity[];
  hasLocalPassword: boolean;
}

const errorMessages: Record<string, string> = {
  invalid_credentials: "Invalid username or password.",
  invalid_bootstrap_code: "The bootstrap code was not accepted. Check the code and try again.",
  bootstrap_closed: "First-admin bootstrap is already complete. Sign in with your account.",
  bootstrap_required: "First-admin bootstrap must be completed before signing in.",
  invalid_invite: "The invite code is invalid, expired, or has already been used.",
  registration_closed: "Registration is closed. Ask an administrator for an invite or allowlist entry.",
  user_disabled: "This account is disabled. Contact an administrator.",
  unauthenticated: "Your session expired. Sign in again.",
  admin_required: "Administrator access is required for this action.",
  last_admin: "At least one active administrator account must remain.",
  last_identity: "At least one sign-in method must remain on an account.",
  conflict: "That entry already exists or is already linked to another account.",
  provider_error: "The identity provider did not complete sign-in. Try again.",
  public_url_not_configured: "Browser sign-in is not configured on this server yet.",
  invalid_request: "The request could not be processed. Check your input and try again.",
  invalid_flow: "Your sign-in session expired. Start sign-in again.",
  invalid_callback: "The sign-in callback was incomplete. Try signing in again.",
  invalid_flow_cookie: "Your browser sign-in flow could not be verified. Try signing in again.",
  not_found: "The requested item was not found.",
};

/** Known safe error codes returned by forge-users browser auth endpoints. */
export function knownAuthErrorMessage(code: string | undefined): string | undefined {
  if (!code || !Object.hasOwn(errorMessages, code)) return undefined;
  return errorMessages[code];
}

/** An HTTP failure returned by /api/auth/* with an allowlisted error code. */
export class AuthError extends Error {
  constructor(readonly status: number, readonly code?: string) {
    super(knownAuthErrorMessage(code) ?? `Authentication request failed (${status})`);
  }
}

/** Translate any auth API failure into a fixed, safe message without echoing secrets. */
export function authErrorMessage(error: unknown): string {
  if (error instanceof AuthError) {
    if (error.code && knownAuthErrorMessage(error.code)) return errorMessages[error.code]!;
    if (error.status === 401) return errorMessages.unauthenticated!;
    if (error.status === 403) return errorMessages.admin_required!;
    if (error.status === 404) return errorMessages.not_found!;
    if (error.status === 409) return errorMessages.conflict!;
  }
  return "Could not complete the request. Try again.";
}

/** Query whether browser session auth is enabled, whether bootstrap is required, and who is signed in. */
export async function fetchAuthStatus(signal?: AbortSignal): Promise<AuthStatus> {
  const response = await authFetch("/api/auth/status", { method: "GET", signal, allowNotFound: true });
  if (response.status === 404) {
    await response.body?.cancel();
    return { mode: "disabled" };
  }
  const data = await response.json() as Record<string, unknown>;
  if (typeof data?.authenticated !== "boolean" || typeof data?.bootstrapRequired !== "boolean" || !Array.isArray(data.providers)) {
    throw new Error("Invalid auth status response");
  }
  const providers = data.providers.map(parseProvider);
  const user = data.user !== undefined ? parseUser(data.user) : undefined;
  const bootstrapCodeRequired = typeof data.bootstrapCodeRequired === "boolean" ? data.bootstrapCodeRequired : true;
  const localAuthEnabled = typeof data.localAuthEnabled === "boolean" ? data.localAuthEnabled : false;
  return {
    mode: "enabled",
    authenticated: data.authenticated && Boolean(user),
    bootstrapRequired: data.bootstrapRequired,
    bootstrapCodeRequired,
    localAuthEnabled,
    providers,
    user,
  };
}

/** Create the first administrator account with local username and password credentials. */
export async function bootstrapLocalAdmin(input: LocalBootstrapInput, signal?: AbortSignal): Promise<AuthUser> {
  const body: Record<string, unknown> = { username: input.username.trim(), password: input.password };
  if (input.displayName?.trim()) body.displayName = input.displayName.trim();
  if (input.email?.trim()) body.email = input.email.trim();
  if (input.bootstrapCode?.trim()) body.bootstrapCode = input.bootstrapCode.trim();
  const response = await authFetch("/api/auth/local/bootstrap", { method: "POST", body, signal });
  const data = await response.json() as { user?: unknown };
  return parseUser(data?.user);
}

/** Sign in an existing user with local username and password credentials. */
export async function loginLocal(input: LocalLoginInput, signal?: AbortSignal): Promise<AuthUser> {
  const response = await authFetch("/api/auth/local/login", {
    method: "POST",
    body: { username: input.username.trim(), password: input.password },
    signal,
  });
  const data = await response.json() as { user?: unknown };
  return parseUser(data?.user);
}

/** Redeem a single-use invite and create an account with local username and password credentials. */
export async function registerLocalWithInvite(input: LocalRegisterInput, signal?: AbortSignal): Promise<AuthUser> {
  const body: Record<string, unknown> = {
    inviteCode: input.inviteCode.trim(),
    username: input.username.trim(),
    password: input.password,
  };
  if (input.displayName?.trim()) body.displayName = input.displayName.trim();
  if (input.email?.trim()) body.email = input.email.trim();
  const response = await authFetch("/api/auth/local/register", { method: "POST", body, signal });
  const data = await response.json() as { user?: unknown };
  return parseUser(data?.user);
}

/** Start an OIDC or GitHub browser login, bootstrap, invite, or account-linking flow. */
export async function startProviderLogin(
  providerId: string,
  input: LoginStartInput = {},
  signal?: AbortSignal,
): Promise<string> {
  assertProviderId(providerId);
  const body = buildLoginStartBody(input);
  const response = await authFetch(`/api/auth/login/${encodeURIComponent(providerId)}`, { method: "POST", body, signal });
  const data = await response.json() as { authUrl?: unknown };
  if (typeof data?.authUrl !== "string" || !isSafeRedirectURL(data.authUrl)) {
    throw new Error("Invalid provider redirect URL");
  }
  return data.authUrl;
}

/** Revoke the active browser session cookie on the server. */
export async function logoutSession(signal?: AbortSignal): Promise<void> {
  const response = await authFetch("/api/auth/logout", { method: "POST", signal });
  await response.body?.cancel();
}

/** List external sign-in providers linked to the current user. */
export async function listMyIdentities(signal?: AbortSignal): Promise<LinkedIdentity[]> {
  const methods = await listMyAuthMethods(signal);
  return methods.identities;
}

/** List external sign-in providers and local password availability for the current user. */
export async function listMyAuthMethods(signal?: AbortSignal): Promise<UserAuthMethods> {
  const response = await authFetch("/api/auth/me/identities", { method: "GET", signal });
  const data = await response.json() as { identities?: unknown; hasLocalPassword?: unknown };
  if (!Array.isArray(data?.identities)) throw new Error("Invalid identity listing");
  return {
    identities: data.identities.map(parseIdentity),
    hasLocalPassword: data.hasLocalPassword === true,
  };
}

/** Unlink a secondary external provider from the current user. */
export async function unlinkMyIdentity(providerId: string, subject: string, signal?: AbortSignal): Promise<void> {
  assertProviderId(providerId);
  const response = await authFetch("/api/auth/me/identities/unlink", {
    method: "POST",
    body: { providerId, subject },
    signal,
  });
  await response.body?.cancel();
}

/** Execute a same-origin /api/auth/* request and throw AuthError on non-OK replies. */
export async function authFetch(
  path: string,
  options: { method: string; body?: unknown; signal?: AbortSignal; allowNotFound?: boolean },
): Promise<Response> {
  const headers = new Headers({ Accept: "application/json" });
  if (options.body !== undefined) headers.set("Content-Type", "application/json");
  const timeout = AbortSignal.timeout(10_000);
  const signal = options.signal ? AbortSignal.any([options.signal, timeout]) : timeout;
  const response = await fetch(path, {
    method: options.method,
    headers,
    body: options.body === undefined ? undefined : JSON.stringify(options.body),
    signal,
    credentials: "same-origin",
    cache: "no-store",
    redirect: "error",
  });
  if (options.allowNotFound && response.status === 404) return response;
  if (!response.ok) {
    const code = await readErrorCode(response);
    if (!response.bodyUsed) await response.body?.cancel();
    throw new AuthError(response.status, code);
  }
  return response;
}

/** Validate an entity identifier used in /api/auth/admin/* route segments. */
export function assertEntityId(id: string, label: string): string {
  if (!entityIdPattern.test(id)) throw new Error(`Invalid ${label}`);
  return encodeURIComponent(id);
}

/** Validate a configured provider identifier. */
export function assertProviderId(providerId: string): string {
  if (!providerIdPattern.test(providerId)) throw new Error("Invalid provider ID");
  return providerId;
}

/** Validate a user object parsed from forge-users JSON. */
export function parseUser(value: unknown): AuthUser {
  const data = (value ?? {}) as Record<string, unknown>;
  if (
    typeof data.id !== "string" || !entityIdPattern.test(data.id)
    || !isUserRole(data.role) || !isUserStatus(data.status)
  ) {
    throw new Error("Invalid user record");
  }
  return {
    id: data.id,
    role: data.role,
    status: data.status,
    displayName: stringField(data.displayName),
    login: stringField(data.login),
    email: stringField(data.email),
    createdAt: stringField(data.createdAt),
    updatedAt: stringField(data.updatedAt),
  };
}

/** Validate an external identity object parsed from forge-users JSON. */
export function parseIdentity(value: unknown): LinkedIdentity {
  const data = (value ?? {}) as Record<string, unknown>;
  if (
    typeof data.id !== "string" || typeof data.userId !== "string"
    || typeof data.providerId !== "string" || typeof data.subject !== "string"
  ) {
    throw new Error("Invalid identity record");
  }
  return {
    id: data.id,
    userId: data.userId,
    providerId: data.providerId,
    subject: data.subject,
    issuer: stringField(data.issuer),
    displayName: stringField(data.displayName),
    login: stringField(data.login),
    email: stringField(data.email),
    linkedAt: stringField(data.linkedAt),
    lastLoginAt: optionalString(data.lastLoginAt),
  };
}

/** Report whether a value is a supported user role. */
export function isUserRole(value: unknown): value is UserRole {
  return value === "admin" || value === "member";
}

function isUserStatus(value: unknown): value is UserStatus {
  return value === "active" || value === "disabled";
}

function parseProvider(value: unknown): AuthProvider {
  const data = (value ?? {}) as Record<string, unknown>;
  if (typeof data.id !== "string" || !providerIdPattern.test(data.id) || typeof data.kind !== "string") {
    throw new Error("Invalid auth provider");
  }
  const displayName = typeof data.displayName === "string" && data.displayName.trim() ? data.displayName.trim() : data.id;
  return { id: data.id, kind: data.kind, displayName };
}

function buildLoginStartBody(input: LoginStartInput): Record<string, unknown> {
  const body: Record<string, unknown> = {};
  if (input.bootstrapCode?.trim()) body.bootstrapCode = input.bootstrapCode.trim();
  if (input.inviteCode?.trim()) body.inviteCode = input.inviteCode.trim();
  if (input.intent) body.intent = input.intent;
  if (input.link) body.link = true;
  if (input.redirectTo) body.redirectTo = input.redirectTo;
  return body;
}

function isSafeRedirectURL(raw: string): boolean {
  if (!raw || /[\x00-\x1f\x7f]/.test(raw)) return false;
  if (raw.startsWith("/")) return !raw.startsWith("//") && !raw.includes("\\");
  const parsed = URL.parse(raw);
  return Boolean(parsed && (parsed.protocol === "http:" || parsed.protocol === "https:") && !parsed.username && !parsed.password);
}

async function readErrorCode(response: Response): Promise<string | undefined> {
  if (!response.headers.get("Content-Type")?.startsWith("application/json")) return undefined;
  const body = await response.json().catch(() => undefined) as { error?: unknown } | undefined;
  return typeof body?.error === "string" ? body.error : undefined;
}

/** Return a string field or empty string. */
export function stringField(value: unknown): string {
  return typeof value === "string" ? value : "";
}

/** Return an optional string field when present and non-empty. */
export function optionalString(value: unknown): string | undefined {
  return typeof value === "string" && value ? value : undefined;
}
