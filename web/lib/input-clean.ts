// Pure input hygiene & cURL auto-parse helpers for homepage connection inputs
// and failed-probe retry key inputs.

export type ParsedProtocol = "chat" | "anthropic" | "openai";

export interface CleanResult {
  value: string;
  changed: boolean;
}

export interface CleanBaseUrlResult extends CleanResult {
  protocol?: ParsedProtocol;
}

export interface ParsedCurlInput {
  baseUrl?: string;
  key?: string;
  model?: string;
  protocol?: ParsedProtocol;
}

function stripMatchingQuotes(input: string): string {
  let s = input.trim();
  while (s.length >= 2) {
    const first = s[0];
    const last = s[s.length - 1];
    if (
      (first === '"' && last === '"') ||
      (first === "'" && last === "'") ||
      (first === "`" && last === "`")
    ) {
      s = s.slice(1, -1).trim();
    } else {
      break;
    }
  }
  return s;
}

/**
 * Cleans pasted API keys: strips zero-width chars, newlines, matching quotes,
 * and repeated leading `Authorization:` / `Bearer ` / `x-api-key:` prefixes.
 */
export function cleanApiKey(raw: string): CleanResult {
  if (!raw) return { value: "", changed: false };
  let s = raw.replace(/[\u200B-\u200D\uFEFF]/g, "").trim();
  s = stripMatchingQuotes(s);
  let prev = "";
  while (s !== prev) {
    prev = s;
    s = s.replace(/^(?:authorization\s*:\s*)/i, "");
    s = s.replace(/^(?:bearer\s+)/i, "");
    s = s.replace(/^(?:x-api-key|api-key)\s*[:=]\s*/i, "");
    s = stripMatchingQuotes(s);
  }
  s = s.replace(/[\r\n\t]+/g, "").trim();
  s = stripMatchingQuotes(s);
  return { value: s, changed: s !== raw };
}

const LOCAL_HOST_RE = /^(?:localhost|127\.\d+\.\d+\.\d+|0\.0\.0\.0|\[::1\])(?::\d+)?(?:\/|$)/i;
const BARE_HOST_RE =
  /^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+|localhost|127\.\d+\.\d+\.\d+|0\.0\.0\.0|\[[0-9a-f:]+\])(?::\d+)?(?:\/.*)?$/i;

const ENDPOINT_SUFFIXES: readonly { re: RegExp; protocol: ParsedProtocol }[] = [
  { re: /\/v1\/chat\/completions\/?$/i, protocol: "chat" },
  { re: /\/chat\/completions\/?$/i, protocol: "chat" },
  { re: /\/v1\/messages\/?$/i, protocol: "anthropic" },
  { re: /\/messages\/?$/i, protocol: "anthropic" },
  { re: /\/v1\/responses\/?$/i, protocol: "openai" },
  { re: /\/responses\/?$/i, protocol: "openai" },
];

/**
 * Cleans gateway URLs: strips quotes/query/hash, auto-prepends `https://`
 * (or `http://` for localhost), trims trailing `/v1/chat/completions`,
 * `/v1/messages`, `/v1/responses` endpoint suffixes, and strips trailing slash.
 */
export function cleanBaseUrl(raw: string): CleanBaseUrlResult {
  if (!raw) return { value: "", changed: false };
  let s = raw.replace(/[\u200B-\u200D\uFEFF]/g, "").trim();
  s = stripMatchingQuotes(s);
  s = s.replace(/[\r\n\t]+/g, "").trim();
  if (!s) return { value: "", changed: raw !== "" };

  // Strip query string and fragment before parsing/suffix trimming.
  const qIdx = s.search(/[?#]/);
  if (qIdx >= 0) {
    s = s.slice(0, qIdx).trim();
  }

  // Auto-prepend scheme when user pasted a bare host/domain.
  if (!/^https?:\/\//i.test(s) && BARE_HOST_RE.test(s)) {
    const scheme = LOCAL_HOST_RE.test(s) ? "http://" : "https://";
    s = scheme + s;
  }

  let protocol: ParsedProtocol | undefined;
  try {
    const u = new URL(s);
    let pathname = u.pathname;
    for (const suffix of ENDPOINT_SUFFIXES) {
      if (suffix.re.test(pathname)) {
        pathname = pathname.replace(suffix.re, "");
        protocol = suffix.protocol;
        break;
      }
    }
    pathname = pathname.replace(/\/+$/, "");
    // Avoid exposing embedded userinfo if user accidentally pasted credentials.
    const origin = `${u.protocol}//${u.host}`;
    s = pathname ? `${origin}${pathname}` : origin;
  } catch {
    for (const suffix of ENDPOINT_SUFFIXES) {
      if (suffix.re.test(s)) {
        s = s.replace(suffix.re, "");
        protocol = suffix.protocol;
        break;
      }
    }
    s = s.replace(/\/+$/, "");
  }

  return { value: s, protocol, changed: s !== raw };
}

function tokenizeShell(input: string): string[] {
  // Collapse Unix `\` and Windows cmd `^` line continuations.
  const joined = input
    .replace(/\\\r?\n/g, " ")
    .replace(/\^\r?\n/g, " ");
  const tokens: string[] = [];
  let cur = "";
  let inToken = false;
  let quote: "'" | '"' | null = null;
  for (let i = 0; i < joined.length; i++) {
    const ch = joined[i];
    if (quote === "'") {
      if (ch === "'") {
        quote = null;
      } else {
        cur += ch;
      }
      continue;
    }
    if (quote === '"') {
      if (ch === "\\" && i + 1 < joined.length) {
        const next = joined[i + 1];
        if (next === '"' || next === "\\" || next === "$" || next === "`") {
          cur += next;
          i++;
          continue;
        }
      }
      if (ch === '"') {
        quote = null;
      } else {
        cur += ch;
      }
      continue;
    }
    // Unquoted state
    if (/\s/.test(ch)) {
      if (inToken) {
        tokens.push(cur);
        cur = "";
        inToken = false;
      }
      continue;
    }
    if (ch === "$" && joined[i + 1] === "'") {
      quote = "'";
      inToken = true;
      i++;
      continue;
    }
    if (ch === "'" || ch === '"') {
      quote = ch;
      inToken = true;
      continue;
    }
    if (ch === "\\" && i + 1 < joined.length) {
      cur += joined[i + 1];
      inToken = true;
      i++;
      continue;
    }
    cur += ch;
    inToken = true;
  }
  if (inToken) tokens.push(cur);
  return tokens;
}

function extractModelFromBody(body: string): string | undefined {
  const trimmed = body.trim();
  if (!trimmed) return undefined;
  try {
    const parsed = JSON.parse(trimmed) as { model?: unknown };
    if (typeof parsed?.model === "string" && parsed.model.trim()) {
      return parsed.model.trim();
    }
  } catch {
    // Tolerate trailing commas or shell-escaped JSON snippets.
    const m = trimmed.match(/"model"\s*:\s*"([^"]+)"/);
    if (m && m[1].trim()) return m[1].trim();
  }
  return undefined;
}

/**
 * Parses a pasted `curl ...` command snippet into gateway URL, API key, model,
 * and inferred protocol. Returns `null` if the text is not a curl snippet or
 * yields no recognizable connection fields.
 */
export function parseCurlSnippet(raw: string): ParsedCurlInput | null {
  if (!raw) return null;
  const trimmed = raw.trim();
  if (!/^curl(?:\.exe)?\s+/i.test(trimmed)) return null;

  const tokens = tokenizeShell(trimmed);
  if (tokens.length < 2) return null;

  let rawUrl = "";
  let key = "";
  let model = "";
  let protocolHint: ParsedProtocol | undefined;

  const skipValueFlags = new Set([
    "-X",
    "--request",
    "-u",
    "--user",
    "-A",
    "--user-agent",
    "-x",
    "--proxy",
    "-o",
    "--output",
    "-m",
    "--max-time",
    "--connect-timeout",
    "-w",
    "--write-out",
  ]);

  for (let i = 1; i < tokens.length; i++) {
    const tok = tokens[i];
    if (!tok) continue;

    if (tok === "--url" && i + 1 < tokens.length) {
      rawUrl = tokens[++i];
      continue;
    }
    if (tok.startsWith("--url=")) {
      rawUrl = tok.slice("--url=".length);
      continue;
    }

    if (tok === "-H" || tok === "--header" || tok.startsWith("--header=")) {
      const header = tok.startsWith("--header=")
        ? tok.slice("--header=".length)
        : tokens[++i] || "";
      const colon = header.indexOf(":");
      if (colon > 0) {
        const name = header.slice(0, colon).trim().toLowerCase();
        const val = header.slice(colon + 1).trim();
        if (name === "authorization" || name === "x-api-key" || name === "api-key") {
          const cleaned = cleanApiKey(val).value;
          if (cleaned) key = cleaned;
        } else if (name === "anthropic-version" || name === "anthropic-beta") {
          if (!protocolHint) protocolHint = "anthropic";
        }
      }
      continue;
    }

    if (
      tok === "-d" ||
      tok === "--data" ||
      tok === "--data-raw" ||
      tok === "--data-binary" ||
      tok === "--data-ascii" ||
      /^--data(?:-(?:raw|binary|ascii))?=/.test(tok)
    ) {
      const data = tok.includes("=") ? tok.slice(tok.indexOf("=") + 1) : tokens[++i] || "";
      const foundModel = extractModelFromBody(data);
      if (foundModel) model = foundModel;
      continue;
    }

    if (skipValueFlags.has(tok)) {
      i++;
      continue;
    }
    if (tok.startsWith("-")) continue;

    if (!rawUrl && (/^https?:\/\//i.test(tok) || BARE_HOST_RE.test(tok))) {
      rawUrl = tok;
    }
  }

  let baseUrl: string | undefined;
  let protocol = protocolHint;
  if (rawUrl) {
    const cleaned = cleanBaseUrl(rawUrl);
    if (cleaned.value) baseUrl = cleaned.value;
    if (cleaned.protocol) protocol = cleaned.protocol;
  }

  if (!baseUrl && !key && !model) return null;
  return {
    ...(baseUrl ? { baseUrl } : {}),
    ...(key ? { key } : {}),
    ...(model ? { model } : {}),
    ...(protocol ? { protocol } : {}),
  };
}
