import type { ExtensionAPI, ExtensionContext } from "@earendil-works/pi-coding-agent";
import { Type } from "typebox";
import { execFile } from "node:child_process";
import { homedir } from "node:os";
import { isAbsolute, resolve } from "node:path";
import { planRun } from "./artifacts.ts";
import {
	MCP_SERVER_NAME,
	TOKEN_ENV,
	hasToken,
	isLoopbackUrl,
	mcpServerConfig,
	resolveHubUrl,
	saveClientConfig,
	normalizeHubUrl,
} from "./config.ts";
import { checkHealth, listTools, uploadArtifact, type UploadResult } from "./hub-client.ts";

const SUBCOMMANDS = [
	{ value: "setup", label: "setup", description: "Save the hub URL, check health and Tailscale, register MCP" },
	{ value: "status", label: "status", description: "Show URL, token presence, health and authentication" },
	{ value: "run", label: "run", description: "Upload an .apk and/or simulator .zip and preview them" },
];

function tailscaleState(): Promise<string> {
	return new Promise((done) => {
		execFile("tailscale", ["status", "--json"], { timeout: 5000, maxBuffer: 4 * 1024 * 1024 }, (err, stdout) => {
			if (err && (err as NodeJS.ErrnoException).code === "ENOENT") return done("tailscale CLI not found (skip if you use another private network)");
			try {
				const state = (JSON.parse(stdout) as { BackendState?: string }).BackendState;
				done(state ? `tailscale ${state}` : "tailscale state unknown");
			} catch {
				done("tailscale status unavailable");
			}
		});
	});
}

function resolveFile(cwd: string, path: string): string {
	return isAbsolute(path) ? path : resolve(cwd, path);
}

function splitArgs(args: string): string[] {
	const out: string[] = [];
	for (const m of args.matchAll(/"([^"]*)"|'([^']*)'|(\S+)/g)) out.push(m[1] ?? m[2] ?? m[3]);
	return out;
}

export default function (pi: ExtensionAPI) {
	let registeredUrl: string | undefined;
	let warned = false;

	const register = (url: string) => {
		if (registeredUrl === url) return;
		pi.registerMcpServer(MCP_SERVER_NAME, mcpServerConfig(url));
		registeredUrl = url;
	};

	const current = () => resolveHubUrl(process.env, homedir());

	// Register on load so the hub connects with the session, like a mcp.json entry.
	{
		const { url } = current();
		if (url && hasToken(process.env)) register(url);
	}

	pi.on("session_start", async (_event, ctx) => {
		if (warned) return;
		const r = current();
		if (r.error) {
			warned = true;
			ctx.ui.notify(`gentle-mobile-hub: ${r.error}`, "warning");
		} else if (r.url && !hasToken(process.env) && !isLoopbackUrl(r.url)) {
			warned = true;
			ctx.ui.notify(`gentle-mobile-hub: ${TOKEN_ENV} is not set, so the hub at ${r.url} was not registered. Export it and restart, then run /mobile status.`, "warning");
		}
	});

	async function setup(arg: string, ctx: ExtensionContext) {
		let raw = arg.trim();
		if (!raw) {
			if (!ctx.hasUI) return ctx.ui.notify("Usage: /mobile setup http://<host>:8787", "warning");
			raw = (await ctx.ui.input("Hub URL (for example http://mac-mini.tailnet.ts.net:8787):", current().url ?? "")) ?? "";
			if (!raw.trim()) return ctx.ui.notify("Setup cancelled.", "info");
		}
		let url: string;
		try {
			url = normalizeHubUrl(raw);
		} catch (err) {
			return ctx.ui.notify((err as Error).message, "error");
		}
		const [health, ts] = await Promise.all([checkHealth(url), tailscaleState()]);
		const path = saveClientConfig(url, process.env, homedir());
		const lines = [`Saved ${url} to ${path}`, health.ok ? `Hub healthy (version ${health.version ?? "unknown"})` : `Hub check failed: ${health.error}`, ts];
		if (process.env.GENTLE_MOBILE_URL) lines.push("Note: GENTLE_MOBILE_URL is set and overrides the saved URL.");
		if (hasToken(process.env)) {
			register(current().url ?? url);
			lines.push(`MCP server "${MCP_SERVER_NAME}" registered for this session. Run /mobile status to check authentication.`);
		} else {
			lines.push(`${TOKEN_ENV} is not set: export it (same value as on the hub) before launching Gentle Shell, then restart.`);
		}
		ctx.ui.notify(lines.join("\n"), health.ok ? "info" : "warning");
	}

	async function status(ctx: ExtensionContext) {
		const r = current();
		if (!r.url) {
			return ctx.ui.notify(r.error ? `Hub URL invalid: ${r.error}` : "No hub configured. Run /mobile setup http://<host>:8787 or set GENTLE_MOBILE_URL.", "warning");
		}
		const tokenSet = hasToken(process.env);
		const [health, tools] = await Promise.all([checkHealth(r.url), tokenSet ? listTools(r.url, process.env[TOKEN_ENV]) : Promise.resolve(undefined)]);
		const lines = [
			`Hub URL: ${r.url} (from ${r.source === "env" ? "GENTLE_MOBILE_URL" : "client.json"})`,
			`${TOKEN_ENV}: ${tokenSet ? "set" : "not set"}`,
			health.ok ? `Health: ok, version ${health.version ?? "unknown"}` : `Health: ${health.error}`,
			tools ? (tools.ok ? `MCP: authenticated, ${tools.tools?.length ?? 0} tools` : `MCP: ${tools.error}`) : "MCP: skipped (no token)",
			`MCP registration: ${registeredUrl ? "this session" : "not registered by the extension"}`,
		];
		ctx.ui.notify(lines.join("\n"), health.ok && tools?.ok ? "info" : "warning");
	}

	async function run(arg: string, ctx: ExtensionContext) {
		const r = current();
		if (!r.url) return ctx.ui.notify("No hub configured. Run /mobile setup first.", "warning");
		let items;
		try {
			items = planRun(splitArgs(arg));
		} catch (err) {
			return ctx.ui.notify((err as Error).message, "error");
		}
		if (!ctx.isIdle()) return ctx.ui.notify("The agent is busy; run /mobile run again when it is idle.", "warning");
		const uploaded: UploadResult[] = [];
		for (const item of items) {
			ctx.ui.setStatus("gentle-mobile-hub", `Uploading ${item.platform} build…`);
			try {
				uploaded.push(await uploadArtifact(r.url, process.env[TOKEN_ENV], resolveFile(ctx.cwd, item.path)));
			} catch (err) {
				ctx.ui.setStatus("gentle-mobile-hub", undefined);
				return ctx.ui.notify((err as Error).message, "error");
			}
		}
		ctx.ui.setStatus("gentle-mobile-hub", undefined);
		const list = uploaded.map((u) => `- ${u.platform}: artifactId ${u.id} (${u.filename}, ${u.sizeBytes} bytes)`).join("\n");
		pi.sendUserMessage(
			[
				"Use the gentle-mobile-hub skill to preview these staged builds on the remote hub:",
				list,
				"For each platform: device_list, boot one device with device_boot, device_install with the artifactId, open the previewUrl privately with gentle-open (never print or log it), launch the app with device_act open, then take a snapshot. Do the platforms in parallel when possible and report what each one shows.",
			].join("\n"),
		);
	}

	pi.registerCommand("mobile", {
		description: "gentle-mobile-hub: setup | status | run <app.apk> [<app-simulator.zip>]",
		getArgumentCompletions: (prefix: string) => {
			const items = SUBCOMMANDS.filter((s) => s.value.startsWith(prefix.trim()));
			return items.length > 0 ? items : null;
		},
		handler: async (args, ctx) => {
			const [sub, ...rest] = args.trim().split(/\s+/);
			const tail = args.trim().slice(sub.length).trim();
			switch (sub) {
				case "setup":
					return setup(tail, ctx);
				case "status":
				case "":
					return status(ctx);
				case "run":
					return run(rest.length ? tail : "", ctx);
				default:
					ctx.ui.notify("Usage: /mobile setup [url] | /mobile status | /mobile run <app.apk> [<app-simulator.zip>]", "warning");
			}
		},
	});

	pi.registerTool({
		name: "mobile_upload_artifact",
		label: "Upload mobile build",
		description:
			"Upload a local Android .apk or a .zip with exactly one iOS Simulator .app to the gentle-mobile-hub server and return its artifactId for device_install. The token is handled internally.",
		promptSnippet: "Upload a local .apk or iOS Simulator .zip to gentle-mobile-hub and get an artifactId",
		promptGuidelines: [
			"Use mobile_upload_artifact instead of curl with GENTLE_MOBILE_TOKEN to stage builds for gentle-mobile-hub device_install.",
		],
		parameters: Type.Object({
			path: Type.String({ description: "Path to the .apk or .zip, absolute or relative to the working directory" }),
		}),
		async execute(_toolCallId, params, _signal, _onUpdate, ctx) {
			const r = current();
			if (!r.url) throw new Error(r.error ?? "No hub configured. Ask the user to run /mobile setup.");
			const result = await uploadArtifact(r.url, process.env[TOKEN_ENV], resolveFile(ctx.cwd, params.path));
			return {
				content: [{ type: "text", text: JSON.stringify(result) }],
				details: result,
			};
		},
	});
}
