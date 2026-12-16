import { chmodSync, existsSync, mkdirSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { checkTransport, systemNetContext, type NetContext } from "./transport.ts";

export type Env = Record<string, string | undefined>;

export type UrlSource = "env" | "file" | "none";

export interface ResolvedUrl {
	url: string | undefined;
	source: UrlSource;
	error?: string;
}

export const MCP_SERVER_NAME = "gentle-mobile-hub";
export const TOKEN_ENV = "GENTLE_MOBILE_TOKEN";
export const URL_ENV = "GENTLE_MOBILE_URL";

/**
 * Validates a hub base URL and returns it without trailing slashes.
 * Only http/https without credentials, query or fragment are accepted.
 * Error messages never repeat the input, so pasted secrets are not echoed.
 */
export function normalizeHubUrl(raw: string): string {
	const trimmed = (raw ?? "").trim();
	let parsed: URL;
	try {
		parsed = new URL(trimmed);
	} catch {
		throw new Error("Invalid hub URL: expected http(s)://<host>:<port>, for example http://mac-mini.tailnet.ts.net:8787");
	}
	if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
		throw new Error("Invalid hub URL: only http:// and https:// are supported");
	}
	if (parsed.username || parsed.password) {
		throw new Error("Invalid hub URL: remove the user name or password; the token comes from GENTLE_MOBILE_TOKEN");
	}
	if (parsed.search || trimmed.includes("?")) {
		throw new Error("Invalid hub URL: remove the query string");
	}
	if (parsed.hash || trimmed.includes("#")) {
		throw new Error("Invalid hub URL: remove the fragment");
	}
	if (!parsed.hostname) {
		throw new Error("Invalid hub URL: missing host");
	}
	const path = parsed.pathname.replace(/\/+$/, "");
	return `${parsed.protocol}//${parsed.host}${path}`;
}

export function clientConfigPath(env: Env, home: string): string {
	const base = env.XDG_CONFIG_HOME && env.XDG_CONFIG_HOME.trim() !== "" ? env.XDG_CONFIG_HOME : join(home, ".config");
	return join(base, "gentle-mobile-hub", "client.json");
}

/** Validates the URL and refuses transports that would expose the token. */
export function validateHubUrl(raw: string, net: NetContext): string {
	const url = normalizeHubUrl(raw);
	const check = checkTransport(url, net);
	if (!check.ok) throw new Error(check.reason);
	return url;
}

/** Resolves the hub URL: GENTLE_MOBILE_URL, then client.json, then none. Never throws. */
export function resolveHubUrl(env: Env, home: string, net: NetContext = systemNetContext(env)): ResolvedUrl {
	const fromEnv = env[URL_ENV];
	if (fromEnv && fromEnv.trim() !== "") {
		try {
			return { url: validateHubUrl(fromEnv, net), source: "env" };
		} catch (err) {
			return { url: undefined, source: "env", error: `${URL_ENV}: ${(err as Error).message}` };
		}
	}
	const path = clientConfigPath(env, home);
	if (!existsSync(path)) {
		return { url: undefined, source: "none" };
	}
	try {
		const data = JSON.parse(readFileSync(path, "utf8")) as { url?: unknown };
		if (typeof data.url !== "string") {
			return { url: undefined, source: "file", error: `${path}: missing "url"` };
		}
		return { url: validateHubUrl(data.url, net), source: "file" };
	} catch (err) {
		return { url: undefined, source: "file", error: `${path}: ${(err as Error).message}` };
	}
}

/** Saves only the URL to client.json (dir 0700, file 0600). Returns the file path. */
export function saveClientConfig(rawUrl: string, env: Env, home: string, net: NetContext = systemNetContext(env)): string {
	const url = validateHubUrl(rawUrl, net);
	const path = clientConfigPath(env, home);
	const dir = dirname(path);
	mkdirSync(dir, { recursive: true, mode: 0o700 });
	chmodSync(dir, 0o700);
	const tmp = `${path}.${process.pid}.tmp`;
	writeFileSync(tmp, `${JSON.stringify({ url }, null, 2)}\n`, { mode: 0o600 });
	chmodSync(tmp, 0o600);
	renameSync(tmp, path);
	return path;
}

export function isLoopbackUrl(url: string): boolean {
	const host = new URL(url).hostname.replace(/^\[|\]$/g, "");
	return host === "localhost" || host === "::1" || /^127\./.test(host);
}

export function hasToken(env: Env): boolean {
	const t = env[TOKEN_ENV];
	return typeof t === "string" && t.trim() !== "";
}

export interface HubMcpConfig {
	url: string;
	headers: { Authorization: string };
	description: string;
}

/** MCP server entry. The token stays a literal ${GENTLE_MOBILE_TOKEN} reference that Pi expands. */
export function mcpServerConfig(baseUrl: string): HubMcpConfig {
	return {
		url: `${baseUrl}/mcp`,
		headers: { Authorization: `Bearer \${${TOKEN_ENV}}` },
		description:
			"Remote iOS Simulators and Android Emulators: list, boot (returns a private live previewUrl), install staged builds, drive the UI and shut down.",
	};
}
