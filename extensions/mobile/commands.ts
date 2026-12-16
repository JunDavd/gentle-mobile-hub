export type MobileSub = "setup" | "status" | "run" | "unknown";

/** Splits command arguments, keeping "double" or 'single' quoted paths with spaces. */
export function splitArgs(args: string): string[] {
	const out: string[] = [];
	for (const m of args.matchAll(/"([^"]*)"|'([^']*)'|(\S+)/g)) out.push(m[1] ?? m[2] ?? m[3]);
	return out;
}

/** Parses `/mobile <sub> <rest>`; an empty argument means status. */
export function parseMobileArgs(args: string): { sub: MobileSub; rest: string } {
	const trimmed = args.trim();
	const sub = trimmed.split(/\s+/, 1)[0] ?? "";
	const rest = trimmed.slice(sub.length).trim();
	if (sub === "" || sub === "status") return { sub: "status", rest };
	if (sub === "setup" || sub === "run") return { sub, rest };
	return { sub: "unknown", rest };
}
