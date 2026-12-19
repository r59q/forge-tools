import { createServer } from "node:http";
import { readFile } from "node:fs/promises";
import { extname, resolve } from "node:path";

const CONTENT_TYPES = {
  ".html": "text/html; charset=utf-8",
  ".js": "text/javascript; charset=utf-8",
  ".css": "text/css; charset=utf-8",
};

/** Start a minimal static HTTP server for dist/web on an ephemeral localhost port. */
export async function startStaticServer(rootDir = resolve("dist/web")) {
  const server = createServer(async (req, res) => {
    const url = new URL(req.url ?? "/", "http://127.0.0.1");
    const rel = url.pathname === "/" ? "index.html" : url.pathname.slice(1);
    const fullPath = resolve(rootDir, rel);
    if (!fullPath.startsWith(rootDir + "/") && fullPath !== rootDir) {
      res.writeHead(404).end();
      return;
    }
    try {
      const data = await readFile(fullPath);
      res.writeHead(200, { "Content-Type": CONTENT_TYPES[extname(fullPath)] ?? "application/octet-stream" });
      res.end(data);
    } catch {
      res.writeHead(404).end();
    }
  });

  await new Promise(resolveListen => server.listen(0, "127.0.0.1", resolveListen));
  const address = server.address();
  const port = typeof address === "object" && address ? address.port : 0;
  return {
    url: `http://127.0.0.1:${port}`,
    close: () => new Promise(resolveClose => server.close(resolveClose)),
  };
}
