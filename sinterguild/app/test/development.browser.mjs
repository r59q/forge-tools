import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { createInterface } from "node:readline";
import { test } from "node:test";
import { chromium } from "playwright";

test("the development shell hydrates a chat bookmark with hot reload connected", { timeout: 60_000 }, async t => {
  const server = spawn(process.execPath, ["server.mjs", "--dev"], {
    env: { ...process.env, SINTERGUILD_HOST: "127.0.0.1", SINTERGUILD_PORT: "0", SINTERGUILD_USERS_URL: "" },
    stdio: ["ignore", "pipe", "inherit"],
  });
  const exited = once(server, "exit");
  t.after(async () => {
    server.kill();
    await exited;
  });

  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_EXECUTABLE });
  t.after(() => browser.close());
  const page = await browser.newPage();
  const url = await listeningURL(server.stdout);
  const connected = page.waitForEvent("websocket").then(socket => socket.waitForEvent("framereceived"));
  await page.goto(url + "/#chat/default/saved");
  await connected;
  await page.getByLabel("Chat service token").waitFor();
  assert.equal(await page.title(), "SinterGuild");
});

async function listeningURL(output) {
  const lines = createInterface({ input: output });
  for await (const line of lines) {
    const match = /^SinterGuild listening on (127\.0\.0\.1:\d+)$/.exec(line);
    if (match) return "http://" + match[1];
  }
  throw new Error("Development server exited before listening");
}
