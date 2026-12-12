"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const { execFileSync, spawn } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");

const wrapperPath = path.resolve(__dirname, "../bin/olk.js");
const pkgName = `olk-${process.platform}-${process.arch}`;
const exeName = process.platform === "win32" ? "olk.exe" : "olk";

function makeTmpDir(t, prefix) {
  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), prefix));
  t.after(() => fs.rmSync(tmpDir, { recursive: true, force: true, maxRetries: 3, retryDelay: 100 }));
  return tmpDir;
}

// Copy the wrapper into an isolated temp directory outside the repository so
// Node's CommonJS resolver cannot walk up into a real local node_modules.
function makeIsolatedWrapper(t) {
  const tmpDir = makeTmpDir(t, "olk-test-");
  const binDir = path.join(tmpDir, "bin");
  fs.mkdirSync(binDir, { recursive: true });
  const wrapper = path.join(binDir, "olk.js");
  fs.copyFileSync(wrapperPath, wrapper);
  return { tmpDir, wrapper };
}

function makeFakePkg(t, scriptBody) {
  const { tmpDir, wrapper } = makeIsolatedWrapper(t);
  const binDir = path.join(tmpDir, "node_modules", pkgName, "bin");
  fs.mkdirSync(binDir, { recursive: true });
  const binPath = path.join(binDir, exeName);
  fs.writeFileSync(binPath, scriptBody, { mode: 0o755 });
  return { tmpDir, wrapper, binPath };
}

function buildWin32Fixture(tmpDir, binPath) {
  const winDir = process.env.WINDIR || "C:\\Windows";
  const cscCandidates = [
    path.join(winDir, "Microsoft.NET", "Framework64", "v4.0.30319", "csc.exe"),
    path.join(winDir, "Microsoft.NET", "Framework", "v4.0.30319", "csc.exe"),
  ];
  const csc = cscCandidates.find((p) => fs.existsSync(p));
  if (csc) {
    const csPath = path.join(tmpDir, "fixture.cs");
    fs.writeFileSync(
      csPath,
      `using System;
using System.Text;

class Program {
  static int Main(string[] args) {
    var sb = new StringBuilder("[");
    for (int i = 0; i < args.Length; i++) {
      if (i > 0) sb.Append(",");
      sb.Append("\\"");
      foreach (char c in args[i]) {
        if (c == '\\\\' || c == '"') sb.Append('\\\\');
        sb.Append(c);
      }
      sb.Append("\\"");
    }
    sb.Append("]");
    Console.Write(sb.ToString());
    int code;
    return args.Length > 0 && int.TryParse(args[0], out code) ? code : 0;
  }
}
`
    );
    execFileSync(csc, ["/nologo", `/out:${binPath}`, csPath], { stdio: "pipe" });
    return;
  }

  const goPath = path.join(tmpDir, "fixture.go");
  fs.writeFileSync(
    goPath,
    `package main

import (
	"encoding/json"
	"os"
	"strconv"
)

func main() {
	args := os.Args[1:]
	b, _ := json.Marshal(args)
	os.Stdout.Write(b)
	if len(args) > 0 {
		if code, err := strconv.Atoi(args[0]); err == nil {
			os.Exit(code)
		}
	}
}
`
  );
  execFileSync("go", ["build", "-o", binPath, goPath], { stdio: "pipe" });
}

function makeEchoFixture(t) {
  if (process.platform === "win32") {
    const { tmpDir, wrapper } = makeIsolatedWrapper(t);
    const binDir = path.join(tmpDir, "node_modules", pkgName, "bin");
    fs.mkdirSync(binDir, { recursive: true });
    const binPath = path.join(binDir, exeName);
    buildWin32Fixture(tmpDir, binPath);
    return { tmpDir, wrapper, binPath };
  }
  return makeFakePkg(
    t,
    `#!/usr/bin/env node
process.stdout.write(JSON.stringify(process.argv.slice(2)));
process.exit(Number(process.argv[2] || 0));
`
  );
}

function isolatedEnv(extra = {}) {
  const env = { ...process.env, ...extra };
  delete env.NODE_PATH;
  return env;
}

function runWrapper(wrapper, args, env = {}) {
  return new Promise((resolve, reject) => {
    const child = spawn(process.execPath, [wrapper, ...args], {
      env: isolatedEnv(env),
      stdio: ["ignore", "pipe", "pipe"],
    });
    let stdout = "";
    let stderr = "";
    child.stdout.on("data", (d) => {
      stdout += d.toString();
    });
    child.stderr.on("data", (d) => {
      stderr += d.toString();
    });
    child.on("error", reject);
    child.on("exit", (code, signal) => {
      resolve({ code, signal, stdout, stderr });
    });
  });
}

function waitForLine(stream, expected, timeoutMs = 5000) {
  return new Promise((resolve, reject) => {
    let buf = "";
    const onData = (chunk) => {
      buf += chunk.toString();
      if (buf.includes(expected)) {
        clearTimeout(timer);
        stream.removeListener("data", onData);
        resolve(buf);
      }
    };
    const timer = setTimeout(() => {
      stream.removeListener("data", onData);
      reject(new Error(`Timed out waiting for ${JSON.stringify(expected)}; got ${JSON.stringify(buf)}`));
    }, timeoutMs);
    stream.on("data", onData);
  });
}

test("forwards arguments and exit code", async (t) => {
  const { wrapper } = makeEchoFixture(t);

  const ok = await runWrapper(wrapper, ["0", "hello", "--json"]);
  assert.equal(ok.code, 0);
  assert.equal(ok.signal, null);
  assert.equal(ok.stdout, '["0","hello","--json"]');

  const fail = await runWrapper(wrapper, ["42"]);
  assert.equal(fail.code, 42);
  assert.equal(fail.signal, null);
});

test("exits 1 with message when platform package is missing", async (t) => {
  const { wrapper } = makeIsolatedWrapper(t);

  const res = await runWrapper(wrapper, ["version"]);
  assert.equal(res.code, 1);
  assert.match(res.stderr, new RegExp(`no prebuilt binary for ${process.platform}-${process.arch}`));
});

test("exits 1 when binary cannot be spawned", async (t) => {
  const { wrapper, binPath } = makeFakePkg(t, "not a valid executable\n");
  if (process.platform !== "win32") {
    fs.writeFileSync(binPath, "#!/bin/sh\nexit 0\n");
    fs.chmodSync(binPath, 0o644);
  }

  const res = await runWrapper(wrapper, ["version"]);
  assert.equal(res.code, 1);
  assert.ok(res.stderr.length > 0);
});

for (const sig of ["SIGTERM", "SIGINT", "SIGHUP"]) {
  test(`forwards ${sig} to child and waits for graceful exit`, { skip: process.platform === "win32" }, async (t) => {
    const tmpDir = makeTmpDir(t, `olk-sig-${sig}-`);
    const pidFile = path.join(tmpDir, "child.pid");

    const { wrapper } = makeFakePkg(
      t,
      `#!/usr/bin/env node
const fs = require("fs");
fs.writeFileSync(${JSON.stringify(pidFile)}, String(process.pid));
process.on(${JSON.stringify(sig)}, () => {
  process.stdout.write("caught:${sig}\\n");
  process.exit(0);
});
process.stdout.write("ready\\n");
setInterval(() => {}, 1000);
`
    );

    const wrapperProc = spawn(process.execPath, [wrapper, "mcp"], {
      env: isolatedEnv(),
      stdio: ["ignore", "pipe", "pipe"],
    });

    let stdout = "";
    wrapperProc.stdout.on("data", (d) => {
      stdout += d.toString();
    });

    await waitForLine(wrapperProc.stdout, "ready\n");
    const childPid = Number(fs.readFileSync(pidFile, "utf8").trim());

    wrapperProc.kill(sig);

    const { code, signal } = await new Promise((resolve) => {
      wrapperProc.on("exit", (c, s) => resolve({ code: c, signal: s }));
    });

    assert.equal(code, 0);
    assert.equal(signal, null);
    assert.ok(stdout.includes(`caught:${sig}`), `expected child to catch ${sig}, got ${JSON.stringify(stdout)}`);

    // Verify child process is no longer alive (not orphaned).
    assert.throws(() => process.kill(childPid, 0), { code: "ESRCH" });
  });
}

test("propagates signal when child terminates by signal", { skip: process.platform === "win32" }, async (t) => {
  const { wrapper } = makeFakePkg(
    t,
    `#!/usr/bin/env node
process.stdout.write("ready\\n");
setInterval(() => {}, 1000);
`
  );

  const wrapperProc = spawn(process.execPath, [wrapper, "mcp"], {
    env: isolatedEnv(),
    stdio: ["ignore", "pipe", "pipe"],
  });

  await waitForLine(wrapperProc.stdout, "ready\n");
  wrapperProc.kill("SIGTERM");

  const { code, signal } = await new Promise((resolve) => {
    wrapperProc.on("exit", (c, s) => resolve({ code: c, signal: s }));
  });

  assert.equal(code, null);
  assert.equal(signal, "SIGTERM");
});
