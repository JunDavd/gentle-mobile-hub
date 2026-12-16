import { createReadStream, statSync } from "node:fs";
import { basename, extname } from "node:path";
import { Readable } from "node:stream";
import { platformForFile, type Platform } from "./artifacts.ts";

export interface HealthResult {
	ok: boolean;
	version?: string;
	error?: string;
}

export interface ToolsResult {
	ok: boolean;
	tools?: string[];
	error?: string;
}

export interface UploadResult {
	id: string;
	filename: string;
	sizeBytes: number;
	platform: Platform;
}

export interface UploadOptions {
	signal?: AbortSignal;
	timeoutMs?: number;
}

const AUTH_HINT = "token missing or mismatched: GENTLE_MOBILE_TOKEN must hold the same value on this machine and on the hub";

/** The hub answered, but not like a gentle-mobile-hub (wrong port, proxy, captive portal). */
class ProtocolError extends Error {}

function protocolError(base: string, path: string, status: number): ProtocolError {
	return new ProtocolError(
		`${base}${path} answered HTTP ${status} but it is not a gentle-mobile-hub response. Check the port and that nothing else (a proxy or another service) is answering there.`,
	);
}

function networkError(base: string, err: unknown): string {
	const cause = (err as { cause?: { code?: string } })?.cause?.code ?? (err as Error)?.name ?? "error";
	return `Could not reach ${base} (${cause}). Check that the hub is running and reachable over Tailscale or your private network.`;
}

async function readJson<T>(res: Response, base: string, path: string): Promise<T> {
	const text = await res.text();
	const body = text.trimStart().startsWith("{") ? text : (text.split("\n").find((l) => l.startsWith("data:"))?.slice(5) ?? "");
	try {
		const parsed = JSON.parse(body) as unknown;
		if (parsed && typeof parsed === "object") return parsed as T;
	} catch {
		// fall through
	}
	throw protocolError(base, path, res.status);
}

export async function checkHealth(base: string, timeoutMs = 5000): Promise<HealthResult> {
	let res: Response;
	try {
		res = await fetch(`${base}/healthz`, { signal: AbortSignal.timeout(timeoutMs) });
	} catch (err) {
		return { ok: false, error: networkError(base, err) };
	}
	if (!res.ok) return { ok: false, error: `GET /healthz returned HTTP ${res.status}` };
	try {
		const body = await readJson<{ status?: string; version?: string }>(res, base, "/healthz");
		if (typeof body.status !== "string") throw protocolError(base, "/healthz", res.status);
		if (body.status !== "ok") return { ok: false, error: `The hub answered but reported status "${body.status}"` };
		return { ok: true, version: body.version };
	} catch (err) {
		return { ok: false, error: (err as Error).message };
	}
}

/** Authenticated MCP tools/list against the stateless JSON endpoint. */
export async function listTools(base: string, token: string | undefined, timeoutMs = 10000): Promise<ToolsResult> {
	if (!token) return { ok: false, error: "GENTLE_MOBILE_TOKEN is not set in this environment" };
	let res: Response;
	try {
		res = await fetch(`${base}/mcp`, {
			method: "POST",
			headers: {
				Authorization: `Bearer ${token}`,
				"Content-Type": "application/json",
				Accept: "application/json, text/event-stream",
			},
			body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "tools/list" }),
			signal: AbortSignal.timeout(timeoutMs),
		});
	} catch (err) {
		return { ok: false, error: networkError(base, err) };
	}
	if (res.status === 401) return { ok: false, error: `HTTP 401: ${AUTH_HINT}` };
	if (!res.ok) return { ok: false, error: `POST /mcp returned HTTP ${res.status}` };
	try {
		const body = await readJson<{ result?: { tools?: Array<{ name: string }> }; error?: { message?: string } }>(res, base, "/mcp");
		if (body.error) return { ok: false, error: `MCP error: ${body.error.message ?? "unknown"}` };
		if (!Array.isArray(body.result?.tools)) throw protocolError(base, "/mcp", res.status);
		return { ok: true, tools: body.result.tools.map((t) => t.name) };
	} catch (err) {
		return { ok: false, error: (err as Error).message };
	}
}

/** fetch only accepts Latin-1 header values: keep printable ASCII and the extension. */
export function headerSafeFilename(name: string): string {
	const ext = extname(name);
	const stem = name.slice(0, name.length - ext.length).replace(/[^\x20-\x7e]+/gu, "_");
	return `${stem || "build"}${ext.replace(/[^\x20-\x7e]/g, "")}`;
}

/** Streams a build to POST /v1/artifacts. The token is only sent as a header. */
export async function uploadArtifact(base: string, token: string | undefined, path: string, opts: UploadOptions = {}): Promise<UploadResult> {
	const platform = platformForFile(path);
	if (!token) throw new Error("GENTLE_MOBILE_TOKEN is not set in this environment; export it before launching Gentle Shell.");
	let size: number;
	try {
		const st = statSync(path);
		if (!st.isFile()) throw new Error("not a regular file");
		size = st.size;
	} catch (err) {
		const code = (err as NodeJS.ErrnoException).code;
		throw new Error(code === "ENOENT" ? `${path}: file not found` : `${path}: ${(err as Error).message}`);
	}
	const filename = headerSafeFilename(basename(path));
	const timeout = AbortSignal.timeout(opts.timeoutMs ?? 30 * 60 * 1000);
	const signal = opts.signal ? AbortSignal.any([opts.signal, timeout]) : timeout;
	let res: Response;
	try {
		res = await fetch(`${base}/v1/artifacts`, {
			method: "POST",
			headers: {
				Authorization: `Bearer ${token}`,
				"X-Filename": filename,
				"Content-Type": "application/octet-stream",
				"Content-Length": String(size),
			},
			body: Readable.toWeb(createReadStream(path)) as unknown as BodyInit,
			duplex: "half",
			signal,
		} as RequestInit & { duplex: "half" });
	} catch (err) {
		if (opts.signal?.aborted) throw new Error(`Upload of ${filename} cancelled.`);
		throw new Error(networkError(base, err));
	}
	if (res.status === 401) throw new Error(`Upload rejected with HTTP 401: ${AUTH_HINT}`);
	if (res.status !== 201) {
		let detail = "";
		try {
			detail = ((await res.json()) as { error?: string }).error ?? "";
		} catch {
			// A hub answers 201; any other success with a non-JSON body is some other service.
			if (res.ok) throw protocolError(base, "/v1/artifacts", res.status);
			// Errors (413 from a size limit, 502 from a proxy) keep their status as the best signal.
		}
		throw new Error(`Upload failed with HTTP ${res.status}${detail ? `: ${detail}` : ""}`);
	}
	const body = await readJson<{ id?: unknown; filename?: string; sizeBytes?: number }>(res, base, "/v1/artifacts");
	if (typeof body.id !== "string" || body.id === "") throw new Error("The hub accepted the upload but returned no artifact id.");
	return { id: body.id, filename: body.filename ?? filename, sizeBytes: body.sizeBytes ?? size, platform };
}

/** Uploads in order and stops at the first failure, keeping what was already staged. */
export async function uploadEach(
	base: string,
	token: string | undefined,
	paths: string[],
	opts: UploadOptions = {},
): Promise<{ uploaded: UploadResult[]; failed?: { path: string; error: string } }> {
	const uploaded: UploadResult[] = [];
	for (const path of paths) {
		try {
			uploaded.push(await uploadArtifact(base, token, path, opts));
		} catch (err) {
			return { uploaded, failed: { path, error: (err as Error).message } };
		}
	}
	return { uploaded };
}
