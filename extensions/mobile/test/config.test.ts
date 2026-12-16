import { test } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, statSync, writeFileSync, mkdirSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import {
	normalizeHubUrl,
	resolveHubUrl,
	clientConfigPath,
	saveClientConfig,
	isLoopbackUrl,
	mcpServerConfig,
} from "../config.ts";

test("normalizeHubUrl accepts http and https and trims trailing slashes", () => {
	assert.equal(normalizeHubUrl("http://mac-mini.tailnet.ts.net:8787/"), "http://mac-mini.tailnet.ts.net:8787");
	assert.equal(normalizeHubUrl("  https://hub.example.com// "), "https://hub.example.com");
	assert.equal(normalizeHubUrl("http://127.0.0.1:8787"), "http://127.0.0.1:8787");
	assert.equal(normalizeHubUrl("http://10.0.0.2:8787/base/"), "http://10.0.0.2:8787/base");
});

test("normalizeHubUrl rejects credentials, query, fragment, other schemes and garbage", () => {
	for (const bad of [
		"http://user:pass@host:8787",
		"http://user@host:8787",
		"http://host:8787/?token=x",
		"http://host:8787/#frag",
		"ftp://host",
		"file:///etc/passwd",
		"host:8787",
		"not a url",
		"",
	]) {
		assert.throws(() => normalizeHubUrl(bad), /hub URL/i, bad);
	}
});

test("normalizeHubUrl error never echoes userinfo", () => {
	assert.throws(
		() => normalizeHubUrl("http://alice:s3cret@host:8787"),
		(err: Error) => !err.message.includes("s3cret") && !err.message.includes("alice"),
	);
});

test("clientConfigPath honours XDG_CONFIG_HOME and falls back to ~/.config", () => {
	assert.equal(
		clientConfigPath({ XDG_CONFIG_HOME: "/x/cfg" }, "/home/u"),
		join("/x/cfg", "gentle-mobile-hub", "client.json"),
	);
	assert.equal(clientConfigPath({}, "/home/u"), join("/home/u", ".config", "gentle-mobile-hub", "client.json"));
});

test("resolveHubUrl prefers env over client.json over none", () => {
	const dir = mkdtempSync(join(tmpdir(), "gmh-cfg-"));
	const env = { XDG_CONFIG_HOME: dir } as Record<string, string | undefined>;
	assert.deepEqual(resolveHubUrl(env, "/nowhere"), { url: undefined, source: "none" });

	mkdirSync(join(dir, "gentle-mobile-hub"), { recursive: true });
	writeFileSync(join(dir, "gentle-mobile-hub", "client.json"), JSON.stringify({ url: "http://file-host.tailnet.ts.net:8787/" }));
	assert.deepEqual(resolveHubUrl(env, "/nowhere"), { url: "http://file-host.tailnet.ts.net:8787", source: "file" });

	env.GENTLE_MOBILE_URL = "http://env-host.tailnet.ts.net:8787";
	assert.deepEqual(resolveHubUrl(env, "/nowhere"), { url: "http://env-host.tailnet.ts.net:8787", source: "env" });
});

test("resolveHubUrl reports an invalid source instead of throwing", () => {
	const r = resolveHubUrl({ GENTLE_MOBILE_URL: "ftp://bad" }, "/nowhere");
	assert.equal(r.url, undefined);
	assert.equal(r.source, "env");
	assert.match(r.error ?? "", /hub URL/i);

	const dir = mkdtempSync(join(tmpdir(), "gmh-cfg-"));
	mkdirSync(join(dir, "gentle-mobile-hub"), { recursive: true });
	writeFileSync(join(dir, "gentle-mobile-hub", "client.json"), "{not json");
	const f = resolveHubUrl({ XDG_CONFIG_HOME: dir }, "/nowhere");
	assert.equal(f.url, undefined);
	assert.equal(f.source, "file");
	assert.ok(f.error);
});

test("saveClientConfig writes only the url with private permissions", { skip: process.platform === "win32" }, () => {
	const dir = mkdtempSync(join(tmpdir(), "gmh-cfg-"));
	const env = { XDG_CONFIG_HOME: dir, GENTLE_MOBILE_TOKEN: "tok-should-not-be-saved" };
	const path = saveClientConfig("http://host.tailnet.ts.net:8787/", env, "/nowhere");
	assert.equal(path, join(dir, "gentle-mobile-hub", "client.json"));
	const raw = readFileSync(path, "utf8");
	assert.deepEqual(JSON.parse(raw), { url: "http://host.tailnet.ts.net:8787" });
	assert.ok(!raw.includes("tok-should-not-be-saved"));
	assert.equal(statSync(path).mode & 0o777, 0o600);
	assert.equal(statSync(join(dir, "gentle-mobile-hub")).mode & 0o777, 0o700);
});

test("saveClientConfig rejects an invalid url without writing", () => {
	const dir = mkdtempSync(join(tmpdir(), "gmh-cfg-"));
	assert.throws(() => saveClientConfig("ftp://x", { XDG_CONFIG_HOME: dir }, "/nowhere"), /hub URL/i);
	assert.throws(() => statSync(join(dir, "gentle-mobile-hub", "client.json")));
});

test("isLoopbackUrl", () => {
	assert.equal(isLoopbackUrl("http://127.0.0.1:8787"), true);
	assert.equal(isLoopbackUrl("http://localhost:8787"), true);
	assert.equal(isLoopbackUrl("http://[::1]:8787"), true);
	assert.equal(isLoopbackUrl("http://mac.tailnet.ts.net:8787"), false);
});

test("mcpServerConfig keeps the token as a literal env reference", () => {
	const cfg = mcpServerConfig("http://host:8787");
	assert.equal(cfg.url, "http://host:8787/mcp");
	assert.equal(cfg.headers.Authorization, "Bearer ${GENTLE_MOBILE_TOKEN}");
	assert.ok(cfg.description.length > 0);
});

test("resolveHubUrl refuses a plain-http URL that would send the token in clear", () => {
	const r = resolveHubUrl({ GENTLE_MOBILE_URL: "http://192.168.1.50:8787" }, "/nowhere", { gateway: undefined });
	assert.equal(r.url, undefined);
	assert.equal(r.source, "env");
	assert.match(r.error ?? "", /clear/i);
	const ok = resolveHubUrl({ GENTLE_MOBILE_URL: "http://172.22.16.1:8787" }, "/nowhere", { gateway: "172.22.16.1" });
	assert.equal(ok.url, "http://172.22.16.1:8787");
});

test("saveClientConfig refuses a plain-http URL that would send the token in clear", () => {
	const dir = mkdtempSync(join(tmpdir(), "gmh-cfg-"));
	assert.throws(() => saveClientConfig("http://hub.example.com:8787", { XDG_CONFIG_HOME: dir }, "/nowhere", { gateway: undefined }), /clear/i);
	assert.throws(() => statSync(join(dir, "gentle-mobile-hub", "client.json")));
});
