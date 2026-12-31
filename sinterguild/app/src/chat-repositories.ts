import { listRepositories } from "../../connection/src/repositories.js";
import type { RepositoryIdentity } from "../../connection/src/repositories.js";
import { requestAuth } from "./request-auth.js";

/** Result of loading repositories available for starting a new chat. */
export type ChatRepositoryListing =
  | { state: "ready"; repositories: RepositoryIdentity[] }
  | { state: "empty" | "unconfigured" | "failed" };

/** Fetch deduplicated repositories visible to connected forges via the chat gateway. */
export async function listChatRepositories(token?: string, signal?: AbortSignal): Promise<ChatRepositoryListing> {
  const listing = await listRepositories(chatRepositoryTransport(token, signal));
  if (listing.state !== "ready") return listing;
  return { state: "ready", repositories: uniqueRepositories(listing.repositories) };
}

function chatRepositoryTransport(token?: string, signal?: AbortSignal): typeof fetch {
  return (path, options) => {
    const auth = requestAuth(token);
    const headers = new Headers(options?.headers);
    const bearer = auth.headers.get("Authorization");
    if (bearer) headers.set("Authorization", bearer);
    const requestSignal = options?.signal;
    const timeout = AbortSignal.timeout(10_000);
    const signals = [timeout, signal, requestSignal].filter((entry): entry is AbortSignal => Boolean(entry));
    return fetch("/api/chat" + path, {
      ...options,
      headers,
      credentials: auth.credentials,
      redirect: "error",
      signal: AbortSignal.any(signals),
    });
  };
}

function uniqueRepositories(repositories: readonly RepositoryIdentity[]): RepositoryIdentity[] {
  const seen = new Map<string, RepositoryIdentity>();
  for (const repository of repositories) {
    const key = repositoryKey(repository);
    if (!seen.has(key)) seen.set(key, repository);
  }
  return [...seen.values()];
}

/** Return a stable comparison key for a repository identity. */
export function repositoryKey({ sourceId, path }: RepositoryIdentity): string {
  return JSON.stringify([sourceId, path]);
}
