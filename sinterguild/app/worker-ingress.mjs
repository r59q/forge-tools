import { request as httpRequest } from "node:http";
import { request as httpsRequest } from "node:https";

const connect = /^\/api\/worker(\/v1\/machines\/[0-9a-f]{32}\/connect)$/;
const protocol = "forge-agents-h2-v1";

function reject(socket, status) {
  socket.end(`HTTP/1.1 ${status}\r\nConnection: close\r\nContent-Length: 0\r\nCache-Control: no-store\r\n\r\n`, () => socket.destroy());
}

/** Relay the single worker WebSocket upgrade to the configured Chat service. */
export function workerUpgrade(req, socket, head, chat) {
  const match = connect.exec(req.url);
  socket.on("error", () => socket.destroy());
  if (!match || req.method !== "GET") return reject(socket, "404 Not Found");
  if (req.headers.upgrade?.toLowerCase() !== "websocket" || req.headers["sec-websocket-protocol"] !== protocol) {
    return reject(socket, "400 Bad Request");
  }

  const headers = { connection: "Upgrade", upgrade: "websocket", "sec-websocket-protocol": protocol };
  for (const name of ["authorization", "origin", "host", "sec-websocket-key", "sec-websocket-version"]) {
    if (req.headers[name]) headers[name] = req.headers[name];
  }
  const send = chat.protocol === "https:" ? httpsRequest : httpRequest;
  const upstream = send(new URL(match[1], chat), { headers, agent: false });
  socket.once("close", () => upstream.destroy());
  upstream.once("error", () => reject(socket, "502 Bad Gateway"));
  upstream.once("response", reply => {
    reply.destroy();
    reject(socket, reply.statusCode === 401 ? "401 Unauthorized" : "502 Bad Gateway");
  });
  upstream.once("upgrade", (reply, peer, peerHead) => {
    peer.on("error", () => peer.destroy());
    if (socket.destroyed || reply.headers["sec-websocket-protocol"] !== protocol || !reply.headers["sec-websocket-accept"]) {
      peer.destroy();
      return reject(socket, "502 Bad Gateway");
    }
    socket.once("close", () => peer.destroy());
    peer.once("close", () => socket.destroy());
    socket.write("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n" +
      `Sec-WebSocket-Protocol: ${protocol}\r\nSec-WebSocket-Accept: ${reply.headers["sec-websocket-accept"]}\r\n\r\n`);
    if (head.length) peer.write(head);
    if (peerHead.length) socket.write(peerHead);
    socket.pipe(peer).pipe(socket);
  });
  upstream.end();
}
