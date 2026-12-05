import assert from "node:assert/strict";
import { test } from "node:test";
import { readChatAddress } from "../dist/web/sinterguild/app/src/chat-navigation.js";

test("bookmarks accept only public machine and local agent identifiers", () => {
  const machineId = "a".repeat(32);
  assert.deepEqual(readChatAddress(`#chat/${machineId}/a-b_0`), { machineId, id: "a-b_0" });
  assert.deepEqual(readChatAddress("#chat/default/a-b_0"), { id: "a-b_0" });
  for (const hash of [
    "#settings", "#chat/default/", "#chat/unknown/same", "#chat/default/%2e%2e",
    `#chat/${machineId}/a%2fb`, `#chat/${machineId}/same/extra`, `#chat/${machineId}/same?token=private`,
  ]) {
    assert.equal(readChatAddress(hash), undefined, hash);
  }
});
