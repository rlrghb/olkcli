#!/usr/bin/env node
"use strict";

// Launcher for the `olk` CLI distributed via npm. The actual binary ships in a
// per-platform optional dependency (olk-<platform>-<arch>); npm installs only
// the one matching this host (via the package's "os"/"cpu" fields). We resolve
// that binary and spawn it, forwarding args, stdio, signals, and exit code.

const { spawn } = require("child_process");
const os = require("os");

function binaryPath() {
  const pkg = `olk-${process.platform}-${process.arch}`;
  const exe = process.platform === "win32" ? "olk.exe" : "olk";
  try {
    return require.resolve(`${pkg}/bin/${exe}`);
  } catch (_) {
    throw new Error(
      `olk: no prebuilt binary for ${process.platform}-${process.arch}. ` +
        `The optional dependency "${pkg}" is missing — reinstall without ` +
        `--no-optional, or build from source (https://github.com/rlrghb/olkcli).`
    );
  }
}

let bin;
try {
  bin = binaryPath();
} catch (err) {
  if (err && err.message) {
    process.stderr.write(err.message + "\n");
  }
  process.exit(1);
}

const child = spawn(bin, process.argv.slice(2), { stdio: "inherit" });

const signals = ["SIGINT", "SIGTERM", "SIGHUP"];
if (process.platform === "win32") {
  signals.push("SIGBREAK");
} else {
  signals.push("SIGQUIT");
}

const handlers = new Map();
for (const sig of signals) {
  const handler = () => {
    if (child.exitCode === null && child.signalCode === null) {
      try {
        child.kill(sig);
      } catch (_) {
        // Child may have exited between the status check and kill().
      }
    }
  };
  handlers.set(sig, handler);
  process.on(sig, handler);
}

function cleanup() {
  for (const [sig, handler] of handlers) {
    process.removeListener(sig, handler);
  }
}

child.on("error", (err) => {
  cleanup();
  if (err && err.message) {
    process.stderr.write(err.message + "\n");
  }
  process.exit(1);
});

child.on("exit", (code, signal) => {
  cleanup();
  if (signal) {
    if (process.platform !== "win32") {
      try {
        process.kill(process.pid, signal);
      } catch (_) {
        // Fall through to numeric exit code if re-raising fails.
      }
    }
    const sigNum = os.constants.signals[signal];
    process.exit(typeof sigNum === "number" ? 128 + sigNum : 1);
  }
  process.exit(typeof code === "number" ? code : 1);
});
