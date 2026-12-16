import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { createServer, type Server, type IncomingMessage } from "node:http";
import { mkdtempSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import type { AddressInfo } from "node:net";
import { checkHealth, listTools, uploadArtifact } from "../hub-client.ts";

const TOKEN = "test-token-123";
let server: Server;
let base: string;
let lastUpload: { filename?: string; body: Buffer; auth?: string } | undefined;

function readBody(req: IncomingMessage): Promise<Buffer> {
	return new Promise((resolve) => {
		const chunks: Buffer[] = [];
		req.on("data", (c) => chunks.push(c));
		req.on("end", () => resolve(Buffer.concat(chunks)));
	});
}

before(async () => {
	server = createServer(async (req, res) => {
		const authed = req.headers.authorization === `Bearer ${TOKEN}`;
		if (req.url === "/healthz") {
			res.writeHead(200, { "content-type": "application/json" });
			res.end(JSON.stringify({ status: "ok", version: "0.2.0-test" }));
			return;
		}
		if (req.url === "/mcp" && req.method === "POST") {
			const body = JSON.parse((await readBody(req)).toString());
			if (!authed) {
				res.writeHead(401);
				res.end("unauthorized");
				return;
			}
			res.writeHead(200, { "content-type": "application/json" });
			res.end(
				JSON.stringify({
					jsonrpc: "2.0",
					id: body.id,
					result: { tools: [{ name: "device_list" }, { name: "device_boot" }, { name: "device_install" }, { name: "device_act" }, { name: "device_shutdown" }] },
				}),
			);
			return;
		}
		if (req.url === "/v1/artifacts" && req.method === "POST") {
			const body = await readBody(req);
			lastUpload = { filename: req.headers["x-filename"] as string, body, auth: req.headers.authorization };
			if (!authed) {
				res.writeHead(401);
				res.end("unauthorized");
				return;
			}
			res.writeHead(201, { "content-type": "application/json" });
			res.end(JSON.stringify({ id: "abc123", filename: lastUpload.filename, sizeBytes: body.length }));
			return;
		}
		res.writeHead(404);
		res.end();
	});
	await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
	base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
});

after(() => server.close());

test("checkHealth returns the version", async () => {
	assert.deepEqual(await checkHealth(base), { ok: true, version: "0.2.0-test" });
});

test("checkHealth reports an unreachable host with a reachability hint", async () => {
	const r = await checkHealth("http://127.0.0.1:1", 2000);
	assert.equal(r.ok, false);
	assert.match(r.error ?? "", /reach|tailscale/i);
});

test("listTools counts tools with the right token", async () => {
	assert.deepEqual(await listTools(base, TOKEN), { ok: true, tools: ["device_list", "device_boot", "device_install", "device_act", "device_shutdown"] });
});

test("listTools explains a 401 without echoing the token", async () => {
	const r = await listTools(base, "wrong-secret-value");
	assert.equal(r.ok, false);
	assert.match(r.error ?? "", /token missing or mismatched/i);
	assert.ok(!(r.error ?? "").includes("wrong-secret-value"));
});

test("uploadArtifact streams the file with X-Filename and returns the id", async () => {
	const dir = mkdtempSync(join(tmpdir(), "gmh-up-"));
	const file = join(dir, "app.apk");
	writeFileSync(file, Buffer.from("fake-apk-bytes"));
	const r = await uploadArtifact(base, TOKEN, file);
	assert.deepEqual(r, { id: "abc123", filename: "app.apk", sizeBytes: 14, platform: "android" });
	assert.equal(lastUpload?.filename, "app.apk");
	assert.equal(lastUpload?.body.toString(), "fake-apk-bytes");
});

test("uploadArtifact rejects unsupported files before any request", async () => {
	lastUpload = undefined;
	await assert.rejects(uploadArtifact(base, TOKEN, "/tmp/App.ipa"), /simulator/i);
	assert.equal(lastUpload, undefined);
});

test("uploadArtifact fails clearly on 401 and on a missing token, never echoing it", async () => {
	const dir = mkdtempSync(join(tmpdir(), "gmh-up-"));
	const file = join(dir, "app.zip");
	writeFileSync(file, "zip");
	await assert.rejects(uploadArtifact(base, "bad-secret-xyz", file), (e: Error) => /token missing or mismatched/i.test(e.message) && !e.message.includes("bad-secret-xyz"));
	await assert.rejects(uploadArtifact(base, undefined, file), /GENTLE_MOBILE_TOKEN/);
});

test("uploadArtifact reports a missing file", async () => {
	await assert.rejects(uploadArtifact(base, TOKEN, "/definitely/missing/app.apk"), /not found|no such/i);
});
