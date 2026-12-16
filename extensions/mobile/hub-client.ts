import { createReadStream, statSync } from "node:fs";
import { basename } from "node:path";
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

const AUTH_HINT = "token missing or mismatched: GENTLE_MOBILE_TOKEN must hold the same value on this machine and on the hub";

function networkError(base: string, err: unknown): string {
	const cause = (err as { cause?: { code?: string } })?.cause?.code ?? (err as Error)?.name ?? "error";
	return `Could not reach ${base} (${cause}). Check that the hub is running and reachable over Tailscale or your private network.`;
}

export async function checkHealth(base: string, timeoutMs = 5000): Promise<HealthResult> {
	try {
		const res = await fetch(`${base}/healthz`, { signal: AbortSignal.timeout(timeoutMs) });
		if (!res.ok) return { ok: false, error: `GET /healthz returned HTTP ${res.status}` };
		const body = (await res.json()) as { status?: string; version?: string };
		return body.status === "ok" ? { ok: true, version: body.version } : { ok: false, error: "GET /healthz did not report status ok" };
	} catch (err) {
		return { ok: false, error: networkError(base, err) };
	}
}

/** Authenticated MCP tools/list against the stateless JSON endpoint. */
export async function listTools(base: string, token: string | undefined, timeoutMs = 10000): Promise<ToolsResult> {
	if (!token) return { ok: false, error: "GENTLE_MOBILE_TOKEN is not set in this environment" };
	try {
		const res = await fetch(`${base}/mcp`, {
			method: "POST",
			headers: {
				Authorization: `Bearer ${token}`,
				"Content-Type": "application/json",
				Accept: "application/json, text/event-stream",
			},
			body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "tools/list" }),
			signal: AbortSignal.timeout(timeoutMs),
		});
		if (res.status === 401) return { ok: false, error: `HTTP 401: ${AUTH_HINT}` };
		if (!res.ok) return { ok: false, error: `POST /mcp returned HTTP ${res.status}` };
		const text = await res.text();
		const json = text.trimStart().startsWith("{") ? text : (text.split("\n").find((l) => l.startsWith("data:"))?.slice(5) ?? "{}");
		const body = JSON.parse(json) as { result?: { tools?: Array<{ name: string }> }; error?: { message?: string } };
		if (body.error) return { ok: false, error: `MCP error: ${body.error.message ?? "unknown"}` };
		return { ok: true, tools: (body.result?.tools ?? []).map((t) => t.name) };
	} catch (err) {
		return { ok: false, error: networkError(base, err) };
	}
}

/** Streams a build to POST /v1/artifacts. The token is only sent as a header. */
export async function uploadArtifact(base: string, token: string | undefined, path: string, timeoutMs = 30 * 60 * 1000): Promise<UploadResult> {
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
	const filename = basename(path);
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
			signal: AbortSignal.timeout(timeoutMs),
		} as RequestInit & { duplex: "half" });
	} catch (err) {
		throw new Error(networkError(base, err));
	}
	if (res.status === 401) throw new Error(`Upload rejected with HTTP 401: ${AUTH_HINT}`);
	if (res.status !== 201) {
		let detail = "";
		try {
			detail = ((await res.json()) as { error?: string }).error ?? "";
		} catch {
			// body was not JSON
		}
		throw new Error(`Upload failed with HTTP ${res.status}${detail ? `: ${detail}` : ""}`);
	}
	const body = (await res.json()) as { id: string; filename?: string; sizeBytes?: number };
	return { id: body.id, filename: body.filename ?? filename, sizeBytes: body.sizeBytes ?? size, platform };
}
