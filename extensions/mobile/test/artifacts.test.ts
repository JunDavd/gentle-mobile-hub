import { test } from "node:test";
import assert from "node:assert/strict";
import { platformForFile, planRun } from "../artifacts.ts";

test("platformForFile maps .apk to android and .zip to ios, case-insensitively", () => {
	assert.equal(platformForFile("build/app.apk"), "android");
	assert.equal(platformForFile("build/App.APK"), "android");
	assert.equal(platformForFile("/tmp/MyApp-sim.zip"), "ios");
});

test("platformForFile rejects .ipa with an explanation", () => {
	assert.throws(() => platformForFile("dist/App.ipa"), /\.ipa.*simulator/i);
});

test("platformForFile rejects other extensions", () => {
	for (const f of ["app.aab", "app.tar.gz", "App.app", "noext"]) {
		assert.throws(() => platformForFile(f), /\.apk.*\.zip/i, f);
	}
});

test("planRun accepts one file per platform", () => {
	assert.deepEqual(planRun(["a.apk", "b.zip"]), [
		{ path: "a.apk", platform: "android" },
		{ path: "b.zip", platform: "ios" },
	]);
	assert.deepEqual(planRun(["b.zip"]), [{ path: "b.zip", platform: "ios" }]);
});

test("planRun rejects empty input, duplicates per platform and more than two files", () => {
	assert.throws(() => planRun([]), /usage/i);
	assert.throws(() => planRun(["a.apk", "b.apk"]), /one .*android/i);
	assert.throws(() => planRun(["a.zip", "b.zip"]), /one .*ios/i);
	assert.throws(() => planRun(["a.apk", "b.zip", "c.zip"]), /one .*ios|at most two/i);
});
