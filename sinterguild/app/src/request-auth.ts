/** Build authorization headers and credentials for bearer-token or cookie-session mode. */
export function requestAuth(
  token?: string,
  subscriber?: string,
): { headers: Headers; credentials: RequestCredentials; sessionMode: boolean } {
  const headers = new Headers();
  const bearer = token?.trim();
  if (bearer) {
    headers.set("Authorization", `Bearer ${bearer}`);
    const proof = subscriber?.trim();
    if (proof) headers.set("X-Forge-Subscriber-Token", proof);
    return { headers, credentials: "omit", sessionMode: false };
  }
  return { headers, credentials: "same-origin", sessionMode: true };
}
