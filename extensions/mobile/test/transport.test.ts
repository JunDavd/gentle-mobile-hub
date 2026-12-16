import { test } from "node:test";
import assert from "node:assert/strict";
import { checkTransport, parseDefaultGateway, isWsl, trustedWslGateway } from "../transport.ts";

const ROUTE = [
	"Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT",
	"eth0\t00000000\t011016AC\t0003\t0\t0\t0\t00000000\t0\t0\t0",
	"eth0\t001016AC\t00000000\t0001\t0\t0\t0\t00F0FFFF\t0\t0\t0",
].join("\n");

const wsl = { gateway: "172.22.16.1" };
const plain = { gateway: undefined };

test("parseDefaultGateway decodes the little-endian default route", () => {
	assert.equal(parseDefaultGateway(ROUTE), "172.22.16.1");
	assert.equal(parseDefaultGateway("Iface\tDestination\tGateway\n"), undefined);
	assert.equal(parseDefaultGateway(""), undefined);
});

test("isWsl detects the Microsoft kernel or WSL env", () => {
	assert.equal(isWsl({}, "Linux version 6.6.87.2-microsoft-standard-WSL2"), true);
	assert.equal(isWsl({ WSL_DISTRO_NAME: "Ubuntu" }, "Linux version 6.8.0-generic"), true);
	assert.equal(isWsl({}, "Linux version 6.8.0-generic"), false);
});

test("https is always accepted", () => {
	for (const u of ["https://hub.example.com", "https://192.168.1.50:8787", "https://mac.tailnet.ts.net"]) {
		assert.deepEqual(checkTransport(u, plain), { ok: true }, u);
	}
});

test("http is accepted for loopback, Tailscale and the WSL gateway", () => {
	for (const u of [
		"http://127.0.0.1:8787",
		"http://localhost:8787",
		"http://[::1]:8787",
		"http://mac-mini.tailnet.ts.net:8787",
		"http://MAC-MINI.Tailnet.TS.NET:8787",
		"http://100.64.0.1:8787",
		"http://100.101.102.103:8787",
		"http://100.127.255.254:8787",
		"http://[fd7a:115c:a1e0::1]:8787",
	]) {
		assert.deepEqual(checkTransport(u, plain), { ok: true }, u);
	}
	assert.deepEqual(checkTransport("http://172.22.16.1:8787", wsl), { ok: true });
});

test("other http hosts are rejected with guidance and without leaking anything", () => {
	for (const u of [
		"http://192.168.1.50:8787",
		"http://10.0.0.2:8787",
		"http://hub.example.com:8787",
		"http://100.63.255.255:8787",
		"http://100.128.0.1:8787",
		"http://ts.net.evil.com:8787",
		"http://evilts.net:8787",
		"http://172.22.16.1:8787",
	]) {
		const r = checkTransport(u, plain);
		assert.equal(r.ok, false, u);
		assert.match(r.reason ?? "", /token.*(clear|plain)/i, u);
		assert.match(r.reason ?? "", /ts\.net|https/i, u);
	}
	// a WSL gateway only counts for its exact address
	assert.equal(checkTransport("http://172.22.16.2:8787", wsl).ok, false);
});

test("the WSL gateway is trusted only in NAT mode (mirrored mode routes to the LAN router)", () => {
	assert.equal(trustedWslGateway("172.22.16.1", "nat\n"), "172.22.16.1");
	assert.equal(trustedWslGateway("192.168.1.1", "mirrored\n"), undefined);
	assert.equal(trustedWslGateway("192.168.1.1", "virtioproxy"), undefined);
	// without wslinfo, only the 172.16.0.0/12 range WSL NAT uses is trusted
	assert.equal(trustedWslGateway("172.22.16.1", undefined), "172.22.16.1");
	assert.equal(trustedWslGateway("192.168.1.1", undefined), undefined);
	assert.equal(trustedWslGateway(undefined, "nat"), undefined);
});
