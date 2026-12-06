const { createServer } = require("node:http");

createServer((req, res) => {
  if (req.headers.authorization !== "Bearer volume-test-worker-local") return res.writeHead(401).end();
  if (req.method !== "GET" || req.url !== "/v1/agents") return res.writeHead(404).end();
  res.writeHead(200, { "Content-Type": "application/json" }).end('{"agents":[{"id":"worker-chat"}]}');
}).listen(8080);
