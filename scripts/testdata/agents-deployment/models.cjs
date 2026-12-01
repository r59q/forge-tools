const { createServer } = require("node:https");
const { readFileSync } = require("node:fs");

const options = {
  key: readFileSync("/fixture/tls/key.pem"),
  cert: readFileSync("/fixture/tls/cert.pem"),
};
const keys = new Set(["Bearer codex-synthetic-saved", "Bearer client-credential"]);
createServer(options, (req, res) => {
  const valid = req.method === "GET" && req.url === "/v1/models"
    && req.headers.host === "api.openai.com" && keys.has(req.headers.authorization);
  res.writeHead(valid ? 200 : 401).end("{}");
}).listen(443, "0.0.0.0");
