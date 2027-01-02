import type {
  CatalogInfo,
  LinkOptions,
  LinkRecord,
  LinkResponse,
  NodeID,
  SyncStatus,
  Target,
  WebView,
} from "./types.js";

/** Configuration for LinkerClient. */
export interface LinkerClientConfig {
  baseUrl: string;
  token?: string;
  fetchImpl?: typeof fetch;
}

/** HTTP error returned by forge-linker/service REST endpoints. */
export class LinkerAPIError extends Error {
  readonly status: number;

  constructor(status: number, message: string) {
    super(message);
    this.name = "LinkerAPIError";
    this.status = status;
  }
}

/** Optional query filters for ListTargets. */
export interface ListTargetsFilter {
  kind?: string;
  connection?: string;
  repository?: string;
  source?: string;
}

/** Query options for forward links and backlinks. */
export interface LinkQueryOptions {
  node: NodeID;
  linkKind?: string;
  limit?: number;
  offset?: number;
}

/** Query options for GetDirectView. */
export interface DirectViewOptions {
  focus: NodeID;
  maxNodes?: number;
  maxLinks?: number;
  linkKinds?: string[];
}

/** Query options for GetExpandedView. */
export interface ExpandedViewOptions extends DirectViewOptions {
  maxDepth?: number;
}

/** Typed REST client for forge-linker/service. */
export class LinkerClient {
  private readonly baseUrl: string;
  private readonly token?: string;
  private readonly fetchImpl: typeof fetch;

  constructor(config: LinkerClientConfig) {
    this.baseUrl = config.baseUrl.replace(/\/+$/, "");
    this.token = config.token;
    this.fetchImpl = config.fetchImpl ?? globalThis.fetch.bind(globalThis);
  }

  /** Link text against stored catalog(s) in options.scope.catalogs. */
  async link(options: LinkOptions): Promise<LinkResponse> {
    return this.request<LinkResponse>("POST", "/v1/link", { options });
  }

  /** Link text against caller-supplied inline targets. */
  async linkInline(options: LinkOptions, targets: readonly Target[]): Promise<LinkResponse> {
    return this.request<LinkResponse>("POST", "/v1/link:inline", { options, targets });
  }

  /** Create a named catalog. */
  async createCatalog(name: string): Promise<CatalogInfo> {
    const res = await this.request<{ catalog: CatalogInfo }>("POST", "/v1/catalogs", { name });
    return res.catalog;
  }

  /** List all catalogs. */
  async listCatalogs(): Promise<CatalogInfo[]> {
    const res = await this.request<{ catalogs?: CatalogInfo[] }>("GET", "/v1/catalogs");
    return res.catalogs ?? [];
  }

  /** Read metadata for one catalog. */
  async getCatalog(name: string): Promise<CatalogInfo> {
    const res = await this.request<{ catalog: CatalogInfo }>("GET", `/v1/catalogs/${encodeURIComponent(name)}`);
    return res.catalog;
  }

  /** Delete a catalog and its stored targets. */
  async deleteCatalog(name: string): Promise<void> {
    await this.request<Record<string, never>>("DELETE", `/v1/catalogs/${encodeURIComponent(name)}`);
  }

  /** Upsert manual targets into a catalog. */
  async upsertTargets(catalog: string, targets: readonly Target[]): Promise<CatalogInfo> {
    const path = `/v1/catalogs/${encodeURIComponent(catalog)}/targets:upsert`;
    const res = await this.request<{ catalog: CatalogInfo }>("POST", path, { targets });
    return res.catalog;
  }

  /** Delete targets by NodeID or canonical URI from a catalog. */
  async deleteTargets(catalog: string, ids: readonly NodeID[]): Promise<CatalogInfo> {
    const path = `/v1/catalogs/${encodeURIComponent(catalog)}/targets:delete`;
    const res = await this.request<{ catalog: CatalogInfo }>("POST", path, { ids });
    return res.catalog;
  }

  /** List targets stored in a catalog with optional filters. */
  async listTargets(catalog: string, filter?: ListTargetsFilter): Promise<Target[]> {
    const params = new URLSearchParams();
    if (filter?.kind) params.set("kind", filter.kind);
    if (filter?.connection) params.set("connection", filter.connection);
    if (filter?.repository) params.set("repository", filter.repository);
    if (filter?.source) params.set("source", filter.source);
    const qs = params.toString();
    const suffix = qs ? `?${qs}` : "";
    const path = `/v1/catalogs/${encodeURIComponent(catalog)}/targets${suffix}`;
    const res = await this.request<{ targets?: Target[] }>("GET", path);
    return res.targets ?? [];
  }

  /** Trigger sync for a catalog, optionally scoped to specific source adapters. */
  async triggerSync(catalog: string, sources?: readonly string[]): Promise<SyncStatus> {
    const path = `/v1/catalogs/${encodeURIComponent(catalog)}:sync`;
    const res = await this.request<{ status: SyncStatus }>("POST", path, { sources: sources ?? [] });
    return res.status;
  }

  /** Read the latest sync status and per-source cursors for a catalog. */
  async getSyncStatus(catalog: string): Promise<SyncStatus> {
    const path = `/v1/catalogs/${encodeURIComponent(catalog)}/sync`;
    const res = await this.request<{ status: SyncStatus }>("GET", path);
    return res.status;
  }

  /** Query outgoing links from a node. */
  async getForwardLinks(query: LinkQueryOptions): Promise<LinkRecord[]> {
    const res = await this.request<{ links?: LinkRecord[] }>("POST", "/v1/web:forwardLinks", query);
    return res.links ?? [];
  }

  /** Query incoming links (backlinks) with mention excerpts pointing to a node. */
  async getBacklinks(query: LinkQueryOptions): Promise<LinkRecord[]> {
    const res = await this.request<{ links?: LinkRecord[] }>("POST", "/v1/web:backlinks", query);
    return res.links ?? [];
  }

  /** Query immediate neighbors and incident links around a focus node. */
  async getDirectView(options: DirectViewOptions): Promise<WebView> {
    return this.request<WebView>("POST", "/v1/web:directView", options);
  }

  /** Query bounded multi-hop neighborhood reachable from a focus node. */
  async getExpandedView(options: ExpandedViewOptions): Promise<WebView> {
    return this.request<WebView>("POST", "/v1/web:expandedView", options);
  }

  private async request<T>(method: string, path: string, body?: unknown): Promise<T> {
    const headers: Record<string, string> = { Accept: "application/json" };
    if (this.token) {
      headers["Authorization"] = `Bearer ${this.token}`;
    }
    const init: RequestInit = { method, headers };
    if (body !== undefined) {
      headers["Content-Type"] = "application/json";
      init.body = JSON.stringify(body);
    }

    const resp = await this.fetchImpl(`${this.baseUrl}${path}`, init);
    const text = await resp.text();
    if (!resp.ok) {
      throw new LinkerAPIError(resp.status, extractErrorMessage(text, resp.status));
    }
    if (!text) return {} as T;
    return JSON.parse(text) as T;
  }
}

function extractErrorMessage(raw: string, status: number): string {
  if (!raw) return `HTTP ${status}`;
  try {
    const parsed = JSON.parse(raw) as { message?: string; error?: string };
    if (parsed.message) return parsed.message;
    if (parsed.error) return parsed.error;
  } catch {
    // Fall back to trimmed plain text body.
  }
  return raw.slice(0, 240);
}
