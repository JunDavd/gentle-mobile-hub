import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { isIPv4 } from "node:net";

/** What the transport check needs to know about the local network. */
export interface NetContext {
	/** Default gateway seen from WSL (the Windows host), when running inside WSL. */
	gateway: string | undefined;
}

export interface TransportCheck {
	ok: boolean;
	reason?: string;
}

/** Decodes the default route gateway from /proc/net/route (hex, little-endian). */
export function parseDefaultGateway(routeTable: string): string | undefined {
	for (const line of routeTable.split("\n").slice(1)) {
		const cols = line.trim().split(/\s+/);
		if (cols.length < 3 || cols[1] !== "00000000") continue;
		const hex = cols[2];
		if (!/^[0-9A-Fa-f]{8}$/.test(hex) || hex === "00000000") continue;
		const bytes = [6, 4, 2, 0].map((i) => parseInt(hex.slice(i, i + 2), 16));
		return bytes.join(".");
	}
	return undefined;
}

export function isWsl(env: Record<string, string | undefined>, procVersion: string): boolean {
	return Boolean(env.WSL_DISTRO_NAME) || /microsoft/i.test(procVersion);
}

function inPrivate172(host: string): boolean {
	if (!isIPv4(host)) return false;
	const [a, b] = host.split(".").map(Number);
	return a === 172 && b >= 16 && b <= 31; // 172.16.0.0/12, the range WSL NAT uses
}

/**
 * The default gateway is the Windows host only in WSL's NAT mode. In mirrored mode it is
 * the LAN router, so it must not be trusted. Without wslinfo, only 172.16.0.0/12 counts.
 */
export function trustedWslGateway(gateway: string | undefined, networkingMode: string | undefined): string | undefined {
	if (!gateway) return undefined;
	if (networkingMode !== undefined) return networkingMode.trim() === "nat" ? gateway : undefined;
	return inPrivate172(gateway) ? gateway : undefined;
}

function wslNetworkingMode(): string | undefined {
	try {
		return execFileSync("wslinfo", ["--networking-mode"], { encoding: "utf8", timeout: 2000, stdio: ["ignore", "pipe", "ignore"] });
	} catch {
		return undefined;
	}
}

/** Reads the WSL gateway of this machine; undefined outside WSL, in mirrored mode or when unreadable. */
export function systemNetContext(env: Record<string, string | undefined> = process.env): NetContext {
	try {
		if (!isWsl(env, readFileSync("/proc/version", "utf8"))) return { gateway: undefined };
		const gateway = parseDefaultGateway(readFileSync("/proc/net/route", "utf8"));
		return { gateway: trustedWslGateway(gateway, wslNetworkingMode()) };
	} catch {
		return { gateway: undefined };
	}
}

function isTailscaleIPv4(host: string): boolean {
	if (!isIPv4(host)) return false;
	const [a, b] = host.split(".").map(Number);
	return a === 100 && b >= 64 && b <= 127; // 100.64.0.0/10
}

function isLoopback(host: string): boolean {
	return host === "localhost" || host === "::1" || (isIPv4(host) && host.startsWith("127."));
}

/**
 * The hub token travels as a Bearer header, so plain http is only accepted where the
 * traffic is already protected or never leaves the machine:
 * loopback, the WSL gateway (the Windows host of this PC) and Tailscale (WireGuard).
 */
export function checkTransport(url: string, net: NetContext): TransportCheck {
	const parsed = new URL(url);
	if (parsed.protocol === "https:") return { ok: true };
	const host = parsed.hostname.toLowerCase().replace(/^\[|\]$/g, "");
	if (isLoopback(host)) return { ok: true };
	if (net.gateway && host === net.gateway) return { ok: true };
	if (isTailscaleIPv4(host) || host.startsWith("fd7a:115c:a1e0:") || host.endsWith(".ts.net")) return { ok: true };
	return {
		ok: false,
		reason:
			`Refusing http://${parsed.host}: the hub token would travel in clear text over that network. ` +
			"Use the hub's Tailscale name (http://<machine>.<tailnet>.ts.net:8787) or its 100.x address, or https://.",
	};
}
