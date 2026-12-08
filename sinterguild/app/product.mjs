import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { readFile } from "node:fs/promises";

const output = new URL("./out/", import.meta.url);
const asset = /^\/_next\/static\/(?:[\w~-]+\/)*[\w.~-]+\.(js|css)$/;
const types = { js: "text/javascript", css: "text/css" };

/** Build the gateway policy, optionally authorizing the exported inline scripts. */
export function contentPolicy(scripts = []) {
  const sources = ["'self'", ...scripts].join(" ");
  return `default-src 'none'; script-src ${sources}; style-src 'self'; connect-src 'self'; ` +
    "base-uri 'none'; frame-ancestors 'none'; form-action 'none'";
}

/** Serve the exported shell and public bundles through the gateway. */
export function loadProduct() {
  const shell = readFileSync(new URL("index.html", output));
  // Only trust the inline hydration scripts in the locally built document.
  const scripts = [...shell.toString().matchAll(/<script>([\s\S]*?)<\/script>/g)];
  const policy = contentPolicy(scripts.map(([, code]) =>
    `'sha256-${createHash("sha256").update(code).digest("base64")}'`));

  return async (req, res, pathname) => {
    if (req.method !== "GET" && req.method !== "HEAD") return res.writeHead(404).end();
    if (pathname === "/" || pathname === "/index.html") {
      res.setHeader("Content-Security-Policy", policy);
      return send(req, res, "text/html", shell);
    }
    const match = asset.exec(pathname);
    if (!match) return res.writeHead(404).end();
    try {
      const file = await readFile(new URL(pathname.slice(1), output));
      return send(req, res, types[match[1]], file);
    } catch (error) {
      if (error.code !== "ENOENT" && error.code !== "ENOTDIR") throw error;
      res.writeHead(404).end();
    }
  };
}

function send(req, res, type, content) {
  res.writeHead(200, { "Content-Type": type + "; charset=utf-8", "Content-Length": content.length });
  res.end(req.method === "HEAD" ? undefined : content);
}
