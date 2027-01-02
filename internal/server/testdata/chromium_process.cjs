// Shared Chromium process for fixtures using the native DevTools Protocol.
const fs = require("node:fs/promises");
const path = require("node:path");
const { spawn } = require("node:child_process");
const { setTimeout: delay } = require("node:timers/promises");

function launchChrome(bin, profile, extraArgs = []) {
  const chrome = spawn(bin, ["--headless=new", "--remote-debugging-port=0", "--user-data-dir=" + profile,
    "--no-first-run", "--no-default-browser-check", "--disable-background-networking",
    "--disable-sync", "--disable-component-update", "--disable-extensions", "--mute-audio",
    // Use a repeatable credential store for disposable, isolated test profiles.
    "--password-store=basic", "--use-mock-keychain",
    "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE localhost, EXCLUDE 127.0.0.1",
    ...extraArgs, "about:blank"], {stdio:["ignore", "ignore", "pipe"]});
  // Save only the startup tail. Do not accumulate browser logs from test sessions.
  let stderr = "", starting = true, stopped;
  chrome.stderr.setEncoding("utf8");
  chrome.stderr.on("data", chunk => { if (starting) stderr = (stderr + chunk).slice(-4096); });
  chrome.once("error", error => { stopped = error.message; });
  const closed = new Promise(resolve => chrome.once("close", (code, signal) => {
    stopped ??= signal ? "signal " + signal : "exit " + code;
    resolve({code, signal});
  }));

  async function debuggingPort() {
    const deadline = Date.now() + 10000;
    try {
      while (!stopped && Date.now() < deadline) {
        try {
          const [port] = (await fs.readFile(path.join(profile, "DevToolsActivePort"), "utf8")).split("\n");
          if (/^\d+$/.test(port) && Number(port) > 0 && Number(port) <= 65535) return port;
        } catch (err) {
          if (err.code !== "ENOENT") throw err;
        }
        await delay(80);
      }
      throw new Error("Chromium " + bin + ": " + (stopped || "timed out after 10s") +
        " before a DevTools port was available. stderr: " + (stderr.trim() || "(empty)"));
    } finally {
      starting = false;
    }
  }

  async function close() {
    if (!stopped) chrome.kill("SIGTERM");
    await Promise.race([closed, delay(2000, undefined, { ref: false })]);
  }

  // Cold-restart tests close the browser gracefully over CDP and require
  // a successful exit before reusing the profile. SIGTERM is only cleanup.
  async function waitForExit(ms = 10000) {
    const result = await Promise.race([closed, delay(ms, null, { ref: false })]);
    if (!result) throw Error("Chromium did not exit after graceful shutdown within " + ms + "ms");
    if (result.code !== 0 || result.signal) {
      throw Error("Chromium failed to exit normally: " + stopped);
    }
  }

  return {debuggingPort, close, waitForExit};
}
module.exports = {launchChrome};
