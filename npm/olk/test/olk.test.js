"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const { spawn } = require("node:child_process");
const fs = require("node:fs");
const path = require("node:path");

const wrapperPath = path.resolve(__dirname, "../bin/olk.js");
const pkgName = `olk-${process.platform}-${process.arch}`;
const exeName = process.platform === "win32" ? "olk.exe" : "olk";

function makeTmpDir(t, prefix) {
  const tmpDir = fs.mkdtempSync(path.join(__dirname, prefix));
  t.after(() => fs.rmSync(tmpDir, { recursive: true, force: true }));
  return tmpDir;
}

function makeFakePkg(t, scriptBody) {
  const tmpDir = makeTmpDir(t, ".tmp-pkg-");
  const binDir = path.join(tmpDir, pkgName, "bin");
  fs.mkdirSync(binDir, { recursive: true });
  const binPath = path.join(binDir, exeName);
  fs.writeFileSync(binPath, scriptBody, { mode: 0o755 });
  return { nodePath: tmpDir, binPath };
}

function runWrapper(args, env = {}) {
  return new Promise((resolve, reject) => {
    const child = spawn(process.execPath, [wrapperPath, ...args], {
      env: { ...process.env, ...env },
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
    const timer = setTimeout(() => {
      reject(new Error(`Timed out waiting for ${JSON.stringify(expected)}; got ${JSON.stringify(buf)}`));
    }, timeoutMs);
    stream.on("data", (chunk) => {
      buf += chunk.toString();
      if (buf.includes(expected)) {
        clearTimeout(timer);
        resolve(buf);
      }
    });
  });
}

test("forwards arguments and exit code", async (t) => {
  const { nodePath } = makeFakePkg(
    t,
    `#!/usr/bin/env node
process.stdout.write(JSON.stringify(process.argv.slice(2)));
process.exit(Number(process.argv[2] || 0));
`
  );

  const ok = await runWrapper(["0", "hello", "--json"], { NODE_PATH: nodePath });
  assert.equal(ok.code, 0);
  assert.equal(ok.signal, null);
  assert.equal(ok.stdout, '["0","hello","--json"]');

  const fail = await runWrapper(["42"], { NODE_PATH: nodePath });
  assert.equal(fail.code, 42);
  assert.equal(fail.signal, null);
});

test("exits 1 with message when platform package is missing", async (t) => {
  const emptyDir = makeTmpDir(t, ".tmp-empty-");

  const res = await runWrapper(["version"], { NODE_PATH: emptyDir });
  assert.equal(res.code, 1);
  assert.match(res.stderr, new RegExp(`no prebuilt binary for ${process.platform}-${process.arch}`));
});

test("exits 1 when binary cannot be spawned", async (t) => {
  const { nodePath, binPath } = makeFakePkg(t, "#!/bin/sh\nexit 0\n");
  fs.chmodSync(binPath, 0o644);

  const res = await runWrapper(["version"], { NODE_PATH: nodePath });
  assert.equal(res.code, 1);
  assert.ok(res.stderr.length > 0);
});

for (const sig of ["SIGTERM", "SIGINT", "SIGHUP"]) {
  test(`forwards ${sig} to child and waits for graceful exit`, { skip: process.platform === "win32" }, async (t) => {
    const tmpDir = makeTmpDir(t, `.tmp-sig-${sig}-`);
    const pidFile = path.join(tmpDir, "child.pid");

    const { nodePath } = makeFakePkg(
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

    const wrapper = spawn(process.execPath, [wrapperPath, "mcp"], {
      env: { ...process.env, NODE_PATH: nodePath },
      stdio: ["ignore", "pipe", "pipe"],
    });

    let stdout = "";
    wrapper.stdout.on("data", (d) => {
      stdout += d.toString();
    });

    await waitForLine(wrapper.stdout, "ready\n");
    const childPid = Number(fs.readFileSync(pidFile, "utf8").trim());

    wrapper.kill(sig);

    const { code, signal } = await new Promise((resolve) => {
      wrapper.on("exit", (c, s) => resolve({ code: c, signal: s }));
    });

    assert.equal(code, 0);
    assert.equal(signal, null);
    assert.ok(stdout.includes(`caught:${sig}`), `expected child to catch ${sig}, got ${JSON.stringify(stdout)}`);

    // Verify child process is no longer alive (not orphaned).
    assert.throws(() => process.kill(childPid, 0), { code: "ESRCH" });
  });
}

test("propagates signal when child terminates by signal", { skip: process.platform === "win32" }, async (t) => {
  const { nodePath } = makeFakePkg(
    t,
    `#!/usr/bin/env node
process.stdout.write("ready\\n");
setInterval(() => {}, 1000);
`
  );

  const wrapper = spawn(process.execPath, [wrapperPath, "mcp"], {
    env: { ...process.env, NODE_PATH: nodePath },
    stdio: ["ignore", "pipe", "pipe"],
  });

  await waitForLine(wrapper.stdout, "ready\n");
  wrapper.kill("SIGTERM");

  const { code, signal } = await new Promise((resolve) => {
    wrapper.on("exit", (c, s) => resolve({ code: c, signal: s }));
  });

  assert.equal(code, null);
  assert.equal(signal, "SIGTERM");
});
