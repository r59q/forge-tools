/** Safe verification details extracted from a provider sign-in instruction. */
export interface ParsedSignInInstruction {
  raw: string;
  verificationUrl?: string;
  deviceCode?: string;
}

const unsafeTokenChars = /[<>"'=]/;
const unsafeCodeChars = /[<>"'=/]/;
const cueCodePattern = /^[A-Z0-9]{3,12}(?:-[A-Z0-9]{3,12}){1,3}$/;
const shortDeviceCodePattern = /^[A-Z0-9]{4,5}-[A-Z0-9]{4,5}$/;
const codeCues = new Set(["enter", "code", "sign-in"]);

/** Inspect provider sign-in text for an optional safe https verification URL and one-time code. */
export function parseSignInInstruction(instruction: string): ParsedSignInInstruction {
  const tokens = instruction.trim().split(/\s+/).filter(Boolean);
  const verificationUrl = extractVerificationUrl(tokens);
  const deviceCode = extractDeviceCode(tokens);
  return {
    raw: instruction,
    ...(verificationUrl ? { verificationUrl } : {}),
    ...(deviceCode ? { deviceCode } : {}),
  };
}

function extractVerificationUrl(tokens: string[]): string | undefined {
  for (const token of tokens) {
    const url = parseSafeHttpsUrl(token);
    if (url) return url;
  }
  return undefined;
}

function parseSafeHttpsUrl(token: string): string | undefined {
  if (unsafeTokenChars.test(token)) return undefined;
  const candidate = stripOuterPunctuation(token);
  if (!candidate.toLowerCase().startsWith("https://")) return undefined;
  try {
    const url = new URL(candidate);
    if (url.protocol !== "https:" || !url.hostname || url.username || url.password) return undefined;
    return url.href;
  } catch {
    return undefined;
  }
}

function extractDeviceCode(tokens: string[]): string | undefined {
  const cued = findCuedCode(tokens);
  if (cued) return cued;
  for (let i = 0; i < tokens.length; i += 1) {
    if (previousWord(tokens, i) === "profile") continue;
    const candidate = cleanCodeToken(tokens[i] ?? "");
    if (candidate && shortDeviceCodePattern.test(candidate)) return candidate;
  }
  return undefined;
}

function findCuedCode(tokens: string[]): string | undefined {
  for (let i = 1; i < tokens.length; i += 1) {
    const candidate = cleanCodeToken(tokens[i] ?? "");
    if (!candidate || !cueCodePattern.test(candidate)) continue;
    if (hasCodeCue(tokens, i)) return candidate;
  }
  return undefined;
}

function hasCodeCue(tokens: string[], index: number): boolean {
  const previous = previousWord(tokens, index);
  if (codeCues.has(previous)) return true;
  return previous === "is" && previousWord(tokens, index - 1) === "code";
}

function previousWord(tokens: string[], index: number): string {
  const token = index > 0 ? tokens[index - 1] : undefined;
  return token ? stripOuterPunctuation(token).toLowerCase() : "";
}

function cleanCodeToken(token: string): string | undefined {
  if (unsafeCodeChars.test(token)) return undefined;
  const candidate = stripOuterPunctuation(token);
  if (!candidate || candidate.length > 32) return undefined;
  return candidate;
}

function stripOuterPunctuation(token: string): string {
  return token.replace(/^\(+/, "").replace(/[.,;:!?)]+$/, "");
}
