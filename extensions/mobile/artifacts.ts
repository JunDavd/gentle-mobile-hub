import { realpathSync } from "node:fs";
import { extname, isAbsolute, relative, resolve, sep } from "node:path";

export type Platform = "android" | "ios";

export interface RunItem {
	path: string;
	platform: Platform;
}

/** Maps a build file to its platform: .apk → android, .zip (one Simulator .app) → ios. */
export function platformForFile(path: string): Platform {
	const ext = extname(path).toLowerCase();
	if (ext === ".apk") return "android";
	if (ext === ".zip") return "ios";
	if (ext === ".ipa") {
		throw new Error(
			`${path}: an .ipa is a physical-device build and cannot be installed on an iOS simulator. Upload a ZIP with exactly one Simulator .app (for example an EAS Build simulator profile).`,
		);
	}
	throw new Error(`${path}: unsupported file. Use an Android .apk or a .zip with one iOS Simulator .app.`);
}

/** Validates the files passed to /mobile run: at most one per platform. */
export function planRun(paths: string[]): RunItem[] {
	const files = paths.filter((p) => p.trim() !== "");
	if (files.length === 0) {
		throw new Error("Usage: /mobile run <app.apk> [<app-simulator.zip>]");
	}
	const seen = new Set<Platform>();
	const items: RunItem[] = [];
	for (const path of files) {
		const platform = platformForFile(path);
		if (seen.has(platform)) {
			throw new Error(`Pass only one ${platform} build per run (at most two files: one .apk and one .zip).`);
		}
		seen.add(platform);
		items.push({ path, platform });
	}
	return items;
}

/**
 * Resolves a path the agent asked to upload and keeps it inside the working directory
 * (after following symlinks), so a prompt-injected agent cannot ship arbitrary files.
 * User-typed /mobile run paths do not go through this check.
 */
export function resolveUploadPath(cwd: string, path: string): string {
	const root = realpathSync(cwd);
	let real: string;
	try {
		real = realpathSync(resolve(root, path));
	} catch (err) {
		const code = (err as NodeJS.ErrnoException).code;
		throw new Error(code === "ENOENT" ? `${path}: file not found` : `${path}: cannot be read (${code ?? "error"})`);
	}
	const rel = relative(root, real);
	if (rel === "" || rel === ".." || rel.startsWith(`..${sep}`) || isAbsolute(rel)) {
		throw new Error(`${path}: outside the working directory; mobile_upload_artifact only uploads files under ${root}. Ask the user to run /mobile run with that path instead.`);
	}
	return real;
}
