import assert from "node:assert/strict";
import { test } from "node:test";
import { parseSignInInstruction } from "../src/sign-in-instruction.ts";

test("extracts Codex https verification URL and one-time code while preserving raw text", () => {
  const codex = "Open https://auth.openai.com/codex/device, sign in to ChatGPT, and enter ABCD-1234 within 15 minutes. "
    + "Continue only if you started this sign-in. Keep the code private.";
  assert.deepEqual(parseSignInInstruction(codex), {
    raw: codex,
    verificationUrl: "https://auth.openai.com/codex/device",
    deviceCode: "ABCD-1234",
  });

  const fiveChar = "Visit (https://auth.openai.com/codex/device). Verification code: A1B2C-3D4E5.";
  assert.deepEqual(parseSignInInstruction(fiveChar), {
    raw: fiveChar,
    verificationUrl: "https://auth.openai.com/codex/device",
    deviceCode: "A1B2C-3D4E5",
  });

  const google = "Open https://accounts.google.com/o/oauth2/auth?client_id=test&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&state=st1 in your browser.";
  assert.deepEqual(parseSignInInstruction(google), {
    raw: google,
    verificationUrl: "https://accounts.google.com/o/oauth2/auth?client_id=test&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&state=st1",
  });
});

test("extracts cued fixture codes and keeps non-device Claude instructions as plain text", () => {
  const fixture = "Use provider verification code FIXTURE-CODE. <b>Provider text</b>";
  assert.deepEqual(parseSignInInstruction(fixture), {
    raw: fixture,
    deviceCode: "FIXTURE-CODE",
  });

  const claude = "Ask your operator to open the private Claude login terminal for profile TEAM-1234. "
    + "Complete claude auth login --claudeai there within 15 minutes. "
    + "Enter any browser code only in Claude. Then check sign-in here.";
  assert.deepEqual(parseSignInInstruction(claude), { raw: claude });

  assert.deepEqual(parseSignInInstruction(""), { raw: "" });
});

test("rejects non-https schemes, credentials in URLs, and HTML injection in instructions", () => {
  for (const unsafe of [
    "Open http://auth.openai.com/codex/device and enter <b>ABCD-1234</b>",
    "Open javascript:alert(1) now",
    "Open data:text/html,<script>alert(1)</script>",
    "Open file:///etc/passwd",
    "Open https://user:pass@auth.openai.com/codex/device",
    '<a href="https://attacker.example/device">Sign in</a>',
    'Open https://attacker.example/device"onclick="alert(1)',
    "Open https://attacker.example/<script>alert(1)</script>",
    "<script>alert('ABCD-1234')</script>",
  ]) {
    const parsed = parseSignInInstruction(unsafe);
    assert.equal(parsed.raw, unsafe);
    assert.equal(parsed.verificationUrl, undefined, `unexpected URL from: ${unsafe}`);
    assert.equal(parsed.deviceCode, undefined, `unexpected code from: ${unsafe}`);
  }
});
