import { readFile } from "node:fs/promises";
import { createServer, request as httpRequest } from "node:http";
import { request as httpsRequest } from "node:https";
import { pipeline } from "node:stream/promises";
import { machineSetup, pairingOrigin, publicOrigin } from "./machine-setup.mjs";
import { workerUpgrade } from "./worker-ingress.mjs";

const assets = new URL("./dist/web/", import.meta.url);
const modules = /^\/(?:sinterguild\/(?:app|connection)|forge-chat\/frontend)\/src\/[a-z-]+\.(js|css)$/;
const id = "[A-Za-z0-9_-]{1,64}";
const directory = "/v1/chat-machines";
const machinePrefix = new RegExp(`^${directory}/(?:default|[0-9a-f]{32})(?=/)`);
const chatRoutes = {
  GET: new RegExp(`^/v1/(?:chat-metadata|agents(?:/${id}(?:/(?:events|stream))?)?)$`),
  POST: new RegExp(`^/v1/agents(?:/${id}/(?:messages|stop|inputs/${id}))?$`),
  PATCH: new RegExp(`^/v1/chat-metadata/${id}$`),
};
const client = "/v1/clients/(?:claude|codex|gemini)";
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
const invites = "/v1/subscriber-invites";
const redeemInvite = `${invites}/redeem`;
const chatPrefixes = [
  ["/api/chat/", chatRoutes, [redeemInvite]],
  ["/api/setup/", setupRoutes, [invites, redeemInvite]],
];
const types = {
  css: "text/css; charset=utf-8",
  html: "text/html; charset=utf-8",
  js: "text/javascript; charset=utf-8",
};

/** Serve SinterGuild and forward its API calls to the two configured services. */
export function createSinterGuild({ managementURL, chatURL, publicURL }) {
  const management = new URL(managementURL);
  const chat = new URL(chatURL);
  const origin = publicURL ? publicOrigin(publicURL) : undefined;
  const server = createServer((req, res) => {
    res.setHeader("Cache-Control", "no-store");
    res.setHeader("X-Content-Type-Options", "nosniff");
    res.setHeader("Referrer-Policy", "no-referrer");
    res.setHeader("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; " +
      "connect-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'");
    void dispatch(req, res, { management, chat, origin }).catch(() => {
      if (res.headersSent) res.destroy();
      else res.writeHead(502).end("Service unavailable");
    });
  });
  server.on("upgrade", (req, socket, head) => workerUpgrade(req, socket, head, chat));
  return server;
}

async function dispatch(req, res, { management, chat, origin }) {
  const [pathname] = req.url.split("?", 1);
  const search = req.url.slice(pathname.length);
  const { method } = req;
  if (managementRoute(pathname, method)) {
    const path = pathname.slice("/api/management".length);
    return forward(req, res, new URL(path + search, management));
  }
  const machineAPI = machineEndpoint(req.url, method);
  if (machineAPI) return forwardMachine(req, res, new URL(machineAPI, chat), origin);
  for (const [prefix, routes, enrollment] of chatPrefixes) {
    if (!pathname.startsWith(prefix)) continue;
    const path = pathname.slice(prefix.length - 1);
    if (!search && localChatRoute(method, path, enrollment)) {
      return forward(req, res, new URL(path, chat));
    }
    const operation = path.replace(machinePrefix, "/v1");
    if (Object.hasOwn(routes, method) && routes[method].test(operation)) {
      return forward(req, res, new URL(path + search, chat), { subscriber: !operation.startsWith("/v1/chat-metadata") });
    }
  }

  if (method === "GET" || method === "HEAD") {
    const file = pathname === "/" ? "/index.html" : pathname;
    if (file === "/index.html" || modules.test(file)) return serveAsset(req, res, file);
  }
  res.writeHead(404).end();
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

async function serveAsset(req, res, file) {
  const content = await readFile(new URL(file.slice(1), assets)).catch(error => {
    if (error.code !== "ENOENT") throw error;
  });
  if (!content) return res.writeHead(404).end();
  res.writeHead(200, { "Content-Type": types[file.split(".").pop()], "Content-Length": content.length });
  res.end(req.method === "HEAD" ? undefined : content);
}

function forwardMachine(req, res, target, configuredOrigin) {
  const path = target.pathname;
  if (req.method !== "POST" || path === exchange) return forward(req, res, target);
  const origin = pairingOrigin(req.headers.host, configuredOrigin);
  const expected = path.endsWith("/retry") ? path.split("/").at(-2) : undefined;
  return forward(req, res, target, { enrollment: { origin, expected } });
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

function forward(req, res, target, { subscriber, enrollment } = {}) {
  const headers = {};
  // Keep the public Host and browser origin metadata for the services' cross-origin checks.
  for (const name of ["content-type", "content-length", "accept", "host", "origin", "sec-fetch-site"]) {
    if (req.headers[name]) headers[name] = req.headers[name];
  }
  if (target.pathname !== exchange && req.headers.authorization) headers.authorization = req.headers.authorization;
  if (subscriber && req.headers["x-forge-subscriber-token"]) {
    headers["x-forge-subscriber-token"] = req.headers["x-forge-subscriber-token"];
  }
  const send = target.protocol === "https:" ? httpsRequest : httpRequest;
  return new Promise((resolve, reject) => {
    const upstream = send(target, { method: req.method, headers }, reply => {
      if (enrollment && reply.statusCode === 200) {
        resolve(replyEnrollment(reply, res, enrollment));
        return;
      }
      if (reply.statusCode >= 300 && reply.statusCode < 400) {
        reply.destroy();
        reject(new Error("Unexpected upstream redirect"));
        return;
      }
      const type = reply.headers["content-type"];
      if (type) res.setHeader("Content-Type", type);
      res.writeHead(reply.statusCode);
      res.flushHeaders();
      resolve(pipeline(reply, res));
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
  const server = createSinterGuild({
    managementURL: process.env.SINTERGUILD_MANAGEMENT_URL ?? "http://127.0.0.1:8083",
    chatURL: process.env.SINTERGUILD_CHAT_URL ?? "http://127.0.0.1:8097",
    publicURL: process.env.SINTERGUILD_PUBLIC_URL,
  });
  const host = process.env.SINTERGUILD_HOST ?? "127.0.0.1";
  const port = Number(process.env.SINTERGUILD_PORT ?? 8098);
  server.listen(port, host, () => {
    console.log(`SinterGuild listening on ${host}:${server.address().port}`);
  });
}
