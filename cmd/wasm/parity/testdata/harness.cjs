// Runs each request on stdin through the full WASM build and writes the
// results to stdout in the same order, both as JSON arrays.
//
// usage: node harness.cjs <wasm_exec.js> <boilerplate-full.wasm>
"use strict";

const fs = require("fs");

const [wasmExecPath, wasmPath] = process.argv.slice(2);

const registrationTimeoutMs = 30_000;

// wasm_exec.js needs these globals. Without fs it prints what Go writes to
// stderr on stdout, in the middle of the results.
globalThis.fs = fs;
globalThis.path = require("path");
globalThis.crypto ??= require("crypto");
require(wasmExecPath);

// vars is JSON text. It goes to the render functions as it came, because
// JSON.stringify would write 5.0 as 5.
const renderers = {
	boilerplateRenderTemplate: ({ template, vars }) => boilerplateRenderTemplate(template, vars),
	boilerplateRenderFile: ({ bundle, path, vars }) => boilerplateRenderFile(bundle, path, vars),
	boilerplateRenderFiles: ({ bundle, path, vars }) =>
		onlyResult(boilerplateRenderFiles(bundle, JSON.stringify([path]), vars)),
	boilerplateRenderFilesWithHandle: ({ bundle, path, vars }) => {
		const handle = boilerplatePrepareBundle(bundle);
		if (typeof handle !== "string") {
			return handle;
		}

		const payload = boilerplateRenderFilesWithHandle(handle, JSON.stringify([path]), vars);
		boilerplateReleaseBundle(handle);

		return onlyResult(payload);
	},
	boilerplateInputsMap: ({ bundle, vars }) => {
		const payload = boilerplateInputsMap(bundle, JSON.stringify(JSON.parse(vars)));

		return typeof payload === "string" ? Object.keys(JSON.parse(payload).files).join("\n") : payload;
	},
};

function onlyResult(payload) {
	if (typeof payload !== "string") {
		return payload;
	}

	const [{ content, error }] = JSON.parse(payload).results;

	// The WASM leaves content out when the file is empty.
	return error ? new Error(error.message) : (content ?? "");
}

function run(request) {
	const rendered = renderers[request.function](request);
	if (typeof rendered === "string") {
		return { output: rendered };
	}

	// A handler that recovers from a panic returns no Error object.
	return { error: String(rendered) };
}

// go.run returns before Go's main has set the functions.
async function registered() {
	const names = [...Object.keys(renderers), "boilerplatePrepareBundle", "boilerplateReleaseBundle"];
	const missing = () => names.filter((name) => !(name in globalThis));
	const deadline = Date.now() + registrationTimeoutMs;

	while (missing().length > 0) {
		if (Date.now() > deadline) {
			throw new Error(`the WASM has not set ${missing().join(", ")} after ${registrationTimeoutMs} ms`);
		}

		await new Promise((resolve) => setTimeout(resolve, 1));
	}
}

async function main() {
	const go = new Go();
	// go.env stays empty: wasm_exec.js fails on a large environment, such as a CI runner's.
	const { instance } = await WebAssembly.instantiate(fs.readFileSync(wasmPath), go.importObject);
	const exited = go.run(instance).then(() => {
		throw new Error("the WASM exited, but it should wait for calls");
	});
	await Promise.race([exited, registered()]);

	const requests = JSON.parse(fs.readFileSync(0, "utf8"));

	// The Go program never returns, so the process has to be ended.
	process.stdout.write(JSON.stringify(requests.map(run)), () => process.exit(0));
}

main().catch((err) => {
	console.error(err);
	process.exit(1);
});
