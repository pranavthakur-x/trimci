#!/usr/bin/env node
import { constants, closeSync, existsSync, fchmodSync, fsyncSync, openSync, unlinkSync, writeFileSync } from "node:fs";
import { randomBytes } from "node:crypto";
import { resolve } from "node:path";

const portText = process.env.WEB_PORT || "3000";
if (!/^[0-9]+$/.test(portText) || Number(portText) < 1 || Number(portText) > 65535) {
  console.error("WEB_PORT must be an integer between 1 and 65535.");
  process.exit(1);
}
const port = Number(portText);
const file = resolve(process.cwd(), ".trimci-app.json");
console.log(`GitHub OAuth registration: https://github.com/settings/applications/new
Homepage URL: http://localhost:${port}
Authorization callback URL: http://localhost:${port}/auth/github/callback

Run this on the machine running the TrimCI server. A GitHub OAuth App enables
sign-in; repository scanning also requires a separately configured GitHub App
and installation. See README.md for repository permissions and setup.
`);
if (!process.stdin.isTTY || !process.stdout.isTTY || typeof process.stdin.setRawMode !== "function") {
  console.error("Setup requires an interactive terminal; no credentials were saved.");
  process.exit(1);
}
if (existsSync(file)) {
  console.error(".trimci-app.json already exists; it was not changed.");
  process.exit(1);
}
let phase = 0;
let input = "";
let clientID = "";
let finished = false;
let previousCR = false;
function stop(code, message) {
  if (finished) return;
  finished = true;
  process.stdin.setRawMode(false);
  process.stdin.pause();
  if (message) (code === 0 ? console.log : console.error)(message);
  process.exitCode = code;
}
function save(secret) {
  let fd;
  let created = false;
  try {
    fd = openSync(file, constants.O_WRONLY | constants.O_CREAT | constants.O_EXCL, 0o600);
    created = true;
    fchmodSync(fd, 0o600);
    const config = { client_id: clientID, client_secret: secret, session_secret: randomBytes(48).toString("base64url") };
    writeFileSync(fd, JSON.stringify(config, null, 2) + "\n", "utf8");
    fsyncSync(fd);
    closeSync(fd);
    fd = undefined;
    stop(0, "Saved .trimci-app.json with owner-only permissions. If make dev is running, click Check again on the sign-in page.");
  } catch (err) {
    if (fd !== undefined) { try { closeSync(fd); } catch {} }
    if (created) { try { unlinkSync(file); } catch {} }
    stop(1, err?.code === "EEXIST" ? ".trimci-app.json already exists; it was not changed." : "Could not save the configuration; no credentials were retained.");
  }
}
process.stdin.setRawMode(true);
process.stdin.setEncoding("utf8");
process.stdin.resume();
process.stdout.write("GitHub Client ID: ");
process.stdin.on("data", (data) => {
  for (const char of data) {
    if (finished) return;
    if (char === "\n" && previousCR) { previousCR = false; continue; }
    previousCR = char === "\r";
    if (char === "\u0003" || char === "\u0004") { stop(1, "\nSetup cancelled; no credentials were saved."); return; }
    if (char === "\r" || char === "\n") {
      process.stdout.write("\n");
      if (!input || input.length > 512) { stop(1, "Input must contain 1–512 visible characters; no credentials were saved."); return; }
      if (phase === 0) { clientID = input; input = ""; phase = 1; process.stdout.write("GitHub Client Secret (hidden): "); }
      else { const secret = input; input = ""; save(secret); }
    } else if (char === "\u007f" || char === "\b") {
      if (input.length) { input = input.slice(0, -1); if (phase === 0) process.stdout.write("\b \b"); }
    } else if (char >= "!" && char <= "~") {
      if (input.length < 513) { input += char; if (phase === 0) process.stdout.write(char); }
    }
  }
});
for (const signal of ["SIGINT", "SIGTERM", "SIGHUP"]) process.on(signal, () => stop(1, "\nSetup cancelled; no credentials were saved."));
