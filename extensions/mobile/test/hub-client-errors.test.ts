import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { createServer, type Server } from "node:http";
import { mkdirSync, mkdtempSync, realpathSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import type { AddressInfo } from "node:net";
import { checkHealth, listTools, uploadArtifact, uploadEach } from "../hub-client.ts";
import { resolveUploadPath } from "../artifacts.ts";

let server: Server;
let base: string;
let mode = "html";
let lastFilename: string | undefined;
let uploads = 0;

before(async () => {
	server = createServer((req, res) => {
		const chunks: Buffer[] = [];
		req.on("data", (c) => chunks.push(c));
		req.on("end", () => {
			lastFilename = req.headers["x-filename"] as string | undefined;
			if (mode === "html") {
				res.writeHead(200, { "content-type": "text/html" });
				res.end("<html>captive portal</html>");
			} else if (mode === "no-id") {
				res.writeHead(201, { "content-type": "application/json" });
				res.end(JSON.stringify({ filename: "x.apk", sizeBytes: 1 }));
			} else if (mode === "413-text") {
				res.writeHead(413, { "content-type": "text/plain" });
				res.end("request entity too large");
			} else if (mode === "degraded") {
				res.writeHead(200, { "content-type": "application/json" });
				res.end(JSON.stringify({ status: "degraded", version: "1" }));
			} else if (mode === "slow") {
				setTimeout(() => {
					res.writeHead(201);
					res.end(JSON.stringify({ id: "late" }));
				}, 3000);
			} else {
				uploads++;
				res.writeHead(201, { "content-type": "application/json" });
				res.end(JSON.stringify({ id: `id${uploads}`, filename: lastFilename, sizeBytes: Buffer.concat(chunks).length }));
			}
		});
	});
	await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
	base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
});
after(() => server.close());

function tmpFile(name: string, content = "bytes"): string {
	const dir = mkdtempSync(join(tmpdir(), "gmh-err-"));
	const p = join(dir, name);
	writeFileSync(p, content);
	return p;
}

test("a non-hub answer is reported as a protocol problem, not as unreachable", async () => {
	mode = "html";
	const h = await checkHealth(base);
	assert.equal(h.ok, false);
	assert.match(h.error ?? "", /not a gentle-mobile-hub response/i);
	assert.doesNotMatch(h.error ?? "", /could not reach/i);
	const t = await listTools(base, "tok");
	assert.match(t.error ?? "", /not a gentle-mobile-hub response/i);
	await assert.rejects(uploadArtifact(base, "tok", tmpFile("a.apk")), /not a gentle-mobile-hub response/i);
});

test("a 201 without an artifact id is rejected", async () => {
	mode = "no-id";
	await assert.rejects(uploadArtifact(base, "tok", tmpFile("a.apk")), /no artifact id/i);
});

test("non-ASCII file names are sent with an ASCII-safe X-Filename that keeps the extension", async () => {
	mode = "ok";
	const r = await uploadArtifact(base, "tok", tmpFile("ñandú app 🚀.apk"));
	assert.equal(lastFilename, "_and_ app _.apk");
	assert.equal(r.platform, "android");
});

test("an aborted upload stops with a cancellation error", async () => {
	mode = "slow";
	const ctrl = new AbortController();
	const p = uploadArtifact(base, "tok", tmpFile("a.zip"), { signal: ctrl.signal });
	setTimeout(() => ctrl.abort(), 100);
	await assert.rejects(p, /cancelled/i);
});

test("uploadEach keeps the artifacts already staged when a later upload fails", async () => {
	mode = "ok";
	uploads = 0;
	const r = await uploadEach(base, "tok", [tmpFile("a.apk"), "/definitely/missing/b.zip"]);
	assert.deepEqual(r.uploaded.map((u) => u.id), ["id1"]);
	assert.equal(r.failed?.path, "/definitely/missing/b.zip");
	assert.match(r.failed?.error ?? "", /not found/i);
});

test("resolveUploadPath keeps agent uploads inside the working directory", () => {
	const root = realpathSync(mkdtempSync(join(tmpdir(), "gmh-root-")));
	mkdirSync(join(root, "build"));
	writeFileSync(join(root, "build", "app.apk"), "x");
	const outside = tmpFile("secret.zip");
	symlinkSync(outside, join(root, "build", "link.zip"));
	assert.equal(resolveUploadPath(root, "build/app.apk"), join(root, "build", "app.apk"));
	assert.equal(resolveUploadPath(root, join(root, "build", "app.apk")), join(root, "build", "app.apk"));
	assert.throws(() => resolveUploadPath(root, outside), /outside the working directory/i);
	assert.throws(() => resolveUploadPath(root, "../x.apk"), /outside the working directory|not found/i);
	assert.throws(() => resolveUploadPath(root, "build/link.zip"), /outside the working directory/i);
	assert.throws(() => resolveUploadPath(root, "build/missing.apk"), /not found/i);
	mkdirSync(join(root, "..builds"));
	writeFileSync(join(root, "..builds", "app.apk"), "x");
	assert.equal(resolveUploadPath(root, "..builds/app.apk"), join(root, "..builds", "app.apk"));
});

test("a hub error with a non-JSON body keeps its HTTP status", async () => {
	mode = "413-text";
	await assert.rejects(uploadArtifact(base, "tok", tmpFile("a.apk")), (e: Error) => /Upload failed with HTTP 413/.test(e.message) && !/not a gentle-mobile-hub/.test(e.message));
});

test("a hub reporting a non-ok status is not called a foreign service", async () => {
	mode = "degraded";
	const h = await checkHealth(base);
	assert.equal(h.ok, false);
	assert.match(h.error ?? "", /reported status "degraded"/);
});
