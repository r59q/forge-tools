import { createAuthGateway, safeRedirectLocation } from "./auth-gateway.mjs";
import { contentPolicy, loadProduct } from "./product.mjs";
import { createServer, request as httpRequest } from "node:http";
import { request as httpsRequest } from "node:https";
import { pipeline } from "node:stream/promises";
import { machineSetup, pairingOrigin, publicOrigin } from "./machine-setup.mjs";
import { workerUpgrade } from "./worker-ingress.mjs";

const id = "[A-Za-z0-9_-]{1,64}";
const directory = "/v1/chat-machines";
const machinePrefix = new RegExp(`^${directory}/(?:default|[0-9a-f]{32})(?=/)`);
const chatRoutes = {
  GET: new RegExp(`^/v1/(?:chat-metadata|agents(?:/${id}(?:/(?:events|stream))?)?)$`),
  POST: new RegExp(`^/v1/agents(?:/${id}/(?:messages|stop|inputs/${id}))?$`),
  PATCH: new RegExp(`^/v1/chat-metadata/${id}$`),
};
const client = "/v1/clients/(?:agy|claude|codex|gemini)";
const setupRoutes = {
  GET: new RegExp(`^(?:/v1/clients|${client}/sign-in)$`),
  POST: new RegExp(`^${client}/(?:key/verify|sign-in/(?:start|cancel|sign-out))$`),
  PUT: new RegExp(`^${client}/(?:key|source)$`),
  DELETE: new RegExp(`^${client}/key$`),
};
const machines = "/api/setup/v1/machines";
const machinePath = new RegExp(`^${machines}/[0-9a-f]{32}$`);
const retryMachine = new RegExp(`^${machines}/[0-9a-f]{32}/retry$`);
const exchange = "/v1/machine-enrollments/exchange";
const subscribers = "/v1/subscribers";
const invites = "/v1/subscriber-invites";
const redeemInvite = `${invites}/redeem`;
const sharedHeaders = ["content-type", "content-length", "accept", "host", "origin", "sec-fetch-site"];
const chatPrefixes = [
  ["/api/chat/", chatRoutes, [redeemInvite]],
  ["/api/setup/", setupRoutes, [subscribers, invites, redeemInvite]],
];

/** Serve SinterGuild and forward its API calls to the configured services. */
export function createSinterGuild(options) {
  const { managementURL, chatURL, publicURL, devHandler } = options;
  const product = devHandler ?? loadProduct();
  const management = new URL(managementURL);
  const chat = new URL(chatURL);
  const origin = publicURL ? publicOrigin(publicURL) : undefined;
  const auth = createAuthGateway(options);
  const server = createServer((req, res) => {
    res.setHeader("Cache-Control", "no-store");
    res.setHeader("X-Content-Type-Options", "nosniff");
    res.setHeader("Referrer-Policy", "no-referrer");
    res.setHeader("Content-Security-Policy", contentPolicy());
    void dispatch(req, res, { management, chat, origin, product, auth }).catch(() => {
      if (res.headersSent) res.destroy();
      else res.writeHead(502).end("Service unavailable");
    });
  });
  server.on("upgrade", (req, socket, head) => {
    // Next installs its own upgrade listener for development hot reload.
    if (devHandler && req.url.split("?")[0] === "/_next/hmr") return;
    workerUpgrade(req, socket, head, chat);
  });
  return server;
}

async function dispatch(req, res, { management, chat, origin, product, auth }) {
  const [pathname] = req.url.split("?", 1);
  const search = req.url.slice(pathname.length);
  const { method } = req;
  const authRoute = auth?.matchRoute(pathname, search, method);
  if (authRoute) return forward(req, res, authRoute.target, { authProxy: { allowRedirect: authRoute.allowRedirect } });
  if (managementRoute(pathname, method)) {
    const path = pathname.slice("/api/management".length);
    return forwardAuthorized(req, res, new URL(path + search, management), { auth, service: "management", adminOnly: true });
  }
  const machineAPI = machineEndpoint(req.url, method);
  if (machineAPI) return forwardMachine(req, res, new URL(machineAPI, chat), origin, auth);
  for (const [prefix, routes, enrollment] of chatPrefixes) {
    if (!pathname.startsWith(prefix)) continue;
    const path = pathname.slice(prefix.length - 1);
    if (!search && localChatRoute(method, path, enrollment)) {
      const adminOnly = path === subscribers || path === invites;
      return forwardAuthorized(req, res, new URL(path, chat), { auth, service: "chat", adminOnly });
    }
    const operation = path.replace(machinePrefix, "/v1");
    if (Object.hasOwn(routes, method) && routes[method].test(operation)) {
      const adminOnly = prefix === "/api/setup/" && !(method === "GET" && operation === "/v1/clients");
      return forwardAuthorized(req, res, new URL(path + search, chat), {
        auth, service: "chat", adminOnly, subscriber: !operation.startsWith("/v1/chat-metadata"),
      });
    }
  }

  if (pathname.startsWith("/api/")) return res.writeHead(404).end();
  return product(req, res, pathname);
}

function localChatRoute(method, path, enrollment) {
  if (method === "GET") return path === directory;
  return method === "POST" && enrollment.includes(path);
}

function machineEndpoint(path, method) {
  if (path === "/api/worker" + exchange && method === "POST") return exchange;
  if (machineRoute(path, method)) return path.slice("/api/setup".length);
}

function machineRoute(path, method) {
  if (path === machines) return method === "GET" || method === "POST";
  if (method === "DELETE") return machinePath.test(path);
  return method === "POST" && retryMachine.test(path);
}

function managementRoute(path, method) {
  if (path === "/api/management/v1/connections") return method === "GET" || method === "POST";
  return path === "/api/management/v1/repositories" && method === "GET";
}

function forwardMachine(req, res, target, configuredOrigin, auth) {
  const path = target.pathname;
  if (path === exchange) return forward(req, res, target);
  let enrollment;
  if (req.method === "POST") {
    const origin = pairingOrigin(req.headers.host, configuredOrigin);
    const expected = path.endsWith("/retry") ? path.split("/").at(-2) : undefined;
    enrollment = { origin, expected };
  }
  return forwardAuthorized(req, res, target, { auth, service: "chat", adminOnly: true, enrollment });
}

async function forwardAuthorized(req, res, target, { auth, service, adminOnly, subscriber, enrollment }) {
  if (!auth) return forward(req, res, target, { subscriber, enrollment });
  const result = await auth.authorize(req, res, service, { adminOnly });
  if (result.mode === "reject") {
    res.writeHead(result.status).end(result.status >= 500 ? "Service unavailable" : "");
    return;
  }
  return forward(req, res, target, { subscriber, enrollment, gatewayHeaders: result.headers });
}

async function replyEnrollment(reply, res, { origin, expected }) {
  const parts = [];
  let length = 0;
  for await (const part of reply) {
    length += part.length;
    if (length > 8_192) throw new Error("Invalid machine enrollment response");
    parts.push(part);
  }
  const enrollment = machineSetup(JSON.parse(Buffer.concat(parts)), origin, expected);
  res.writeHead(200, { "Content-Type": "application/json" }).end(JSON.stringify(enrollment));
}

function buildForwardHeaders(req, target, { subscriber, gatewayHeaders, authProxy }) {
  const headers = {};
  // Keep the public Host and browser origin metadata for the services' cross-origin checks.
  for (const name of sharedHeaders) {
    if (req.headers[name]) headers[name] = req.headers[name];
  }
  if (authProxy) {
    if (req.headers.cookie) headers.cookie = req.headers.cookie;
    return headers;
  }
  if (gatewayHeaders) return Object.assign(headers, gatewayHeaders);
  if (target.pathname !== exchange && req.headers.authorization) headers.authorization = req.headers.authorization;
  if (subscriber && req.headers["x-forge-subscriber-token"]) {
    headers["x-forge-subscriber-token"] = req.headers["x-forge-subscriber-token"];
  }
  return headers;
}

function replyUpstream(reply, res, { enrollment, authProxy }) {
  if (enrollment && reply.statusCode === 200) return replyEnrollment(reply, res, enrollment);
  if (reply.statusCode >= 300 && reply.statusCode < 400) {
    const location = reply.headers.location;
    if (!authProxy?.allowRedirect || !safeRedirectLocation(location)) {
      reply.destroy();
      return Promise.reject(new Error("Unexpected upstream redirect"));
    }
    res.setHeader("Location", location);
  }
  if (authProxy && reply.headers["set-cookie"]?.length) {
    res.setHeader("Set-Cookie", reply.headers["set-cookie"]);
  }
  const type = reply.headers["content-type"];
  if (type) res.setHeader("Content-Type", type);
  res.writeHead(reply.statusCode);
  res.flushHeaders();
  return pipeline(reply, res);
}

function forward(req, res, target, options = {}) {
  const headers = buildForwardHeaders(req, target, options);
  const send = target.protocol === "https:" ? httpsRequest : httpRequest;
  return new Promise((resolve, reject) => {
    const upstream = send(target, { method: req.method, headers }, reply => {
      replyUpstream(reply, res, options).then(resolve, reject);
    });
    upstream.once("error", reject);
    // Relay records as they arrive, and stop the upstream stream on disconnect.
    res.once("close", () => {
      if (!res.writableFinished) upstream.destroy();
    });
    req.pipe(upstream);
  });
}

if (import.meta.main) {
  const host = process.env.SINTERGUILD_HOST ?? "127.0.0.1";
  const port = Number(process.env.SINTERGUILD_PORT ?? 8098);
  let devHandler;
  if (process.argv.includes("--dev")) {
    const { default: next } = await import("next");
    const app = next({ dev: true, webpack: true, hostname: host, port });
    await app.prepare();
    const handle = app.getRequestHandler();
    devHandler = (req, res) => {
      res.removeHeader("Content-Security-Policy");
      return handle(req, res);
    };
  }
  const server = createSinterGuild({
    devHandler,
    managementURL: process.env.SINTERGUILD_MANAGEMENT_URL ?? "http://127.0.0.1:8083",
    chatURL: process.env.SINTERGUILD_CHAT_URL ?? "http://127.0.0.1:8097",
    publicURL: process.env.SINTERGUILD_PUBLIC_URL,
    usersURL: process.env.SINTERGUILD_USERS_URL,
    usersToken: process.env.SINTERGUILD_USERS_TOKEN,
    usersTokenFile: process.env.SINTERGUILD_USERS_TOKEN_FILE,
    usersCookieName: process.env.SINTERGUILD_USERS_COOKIE_NAME,
    managementGatewayToken: process.env.SINTERGUILD_MANAGEMENT_GATEWAY_TOKEN,
    managementGatewayTokenFile: process.env.SINTERGUILD_MANAGEMENT_GATEWAY_TOKEN_FILE,
    chatGatewayToken: process.env.SINTERGUILD_CHAT_GATEWAY_TOKEN,
    chatGatewayTokenFile: process.env.SINTERGUILD_CHAT_GATEWAY_TOKEN_FILE,
  });
  server.listen(port, host, () => {
    console.log(`SinterGuild listening on ${host}:${server.address().port}`);
  });
}
