import { extname } from "node:path";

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
