import { test } from "node:test";
import assert from "node:assert/strict";
import { parseMobileArgs, splitArgs } from "../commands.ts";

test("splitArgs keeps quoted paths with spaces", () => {
	assert.deepEqual(splitArgs(`"My Builds/app.apk" 'ios sim.zip' plain.zip`), ["My Builds/app.apk", "ios sim.zip", "plain.zip"]);
	assert.deepEqual(splitArgs("   "), []);
});

test("parseMobileArgs dispatches subcommands and defaults to status", () => {
	assert.deepEqual(parseMobileArgs(""), { sub: "status", rest: "" });
	assert.deepEqual(parseMobileArgs("  status "), { sub: "status", rest: "" });
	assert.deepEqual(parseMobileArgs("setup http://h.ts.net:8787"), { sub: "setup", rest: "http://h.ts.net:8787" });
	assert.deepEqual(parseMobileArgs(`run "a b.apk"  c.zip`), { sub: "run", rest: `"a b.apk"  c.zip` });
	assert.deepEqual(parseMobileArgs("bogus x"), { sub: "unknown", rest: "x" });
});
