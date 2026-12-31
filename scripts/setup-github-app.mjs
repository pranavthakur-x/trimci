#!/usr/bin/env node
import {
  constants, closeSync, fchmodSync, fstatSync, fsyncSync, lstatSync, mkdirSync,
  openSync, readSync, renameSync, unlinkSync, writeFileSync,
} from "node:fs";
import { createPrivateKey, randomBytes } from "node:crypto";
import { resolve } from "node:path";
import { createInterface } from "node:readline/promises";

const configPath = resolve(process.cwd(), ".trimci-app.json");
const tempDir = resolve(process.cwd(), "bin");
let lockPath;
let tempPath;
let lockFD;
let tempFD;
let rl;

function fail(message) { throw new Error(message); }
function regularFile(path, description, maxBytes = 1024 * 1024) {
  let fd;
  try {
    const before = lstatSync(path);
    if (!before.isFile()) fail(description + " must be a regular file.");
    fd = openSync(path, constants.O_RDONLY | (constants.O_NOFOLLOW || 0) | (constants.O_NONBLOCK || 0));
    const stat = fstatSync(fd);
    if (!stat.isFile() || stat.dev !== before.dev || stat.ino !== before.ino) fail(description + " must be a regular file.");
    if (stat.size > maxBytes) fail(description + " is too large.");
    const buffer = Buffer.alloc(maxBytes + 1);
    let used = 0;
    while (used < buffer.length) {
      const count = readSync(fd, buffer, used, buffer.length - used, null);
      if (count === 0) break;
      used += count;
    }
    if (used > maxBytes) fail(description + " is too large.");
    return { contents: buffer.subarray(0, used), stat };
  } catch (err) {
    if (err?.message?.endsWith("must be a regular file.") || err?.message?.endsWith("is too large.")) throw err;
    fail("Could not read " + description + ".");
  } finally {
    if (fd !== undefined) closeSync(fd);
  }
}

function cleanPath(input) {
  let path = input.trim();
  if ((path.startsWith('"') && path.endsWith('"')) || (path.startsWith("'") && path.endsWith("'"))) path = path.slice(1, -1);
  if (process.platform === "linux" && /^[a-zA-Z]:[\\/]/.test(path)) {
    path = "/mnt/" + path[0].toLowerCase() + "/" + path.slice(3).replaceAll("\\", "/");
  }
  return path;
}
async function value(envName, prompt) {
  const provided = (process.env[envName] || "").trim();
  if (provided) return provided;
  if (!process.stdin.isTTY || !process.stdout.isTTY) fail("Missing " + envName + "; run in a terminal or provide it in the environment.");
  if (!rl) rl = createInterface({ input: process.stdin, output: process.stdout, terminal: true });
  return (await rl.question(prompt)).trim();
}
function cleanup() {
  if (rl) { rl.close(); rl = undefined; }
  if (tempFD !== undefined) { try { closeSync(tempFD); } catch {} tempFD = undefined; }
  if (tempPath) { try { unlinkSync(tempPath); } catch {} tempPath = undefined; }
  if (lockFD !== undefined) { try { closeSync(lockFD); } catch {} lockFD = undefined; }
  if (lockPath) { try { unlinkSync(lockPath); } catch {} lockPath = undefined; }
}
for (const signal of ["SIGINT", "SIGTERM", "SIGHUP"]) {
  process.once(signal, () => {
    cleanup();
    console.error("Setup interrupted; configuration was not changed unless the save already completed.");
    process.exit(1);
  });
}

try {
  const original = regularFile(configPath, ".trimci-app.json");
  let config;
  try { config = JSON.parse(original.contents.toString("utf8")); } catch { fail("The existing .trimci-app.json is not valid JSON."); }
  if (!config || typeof config !== "object" || Array.isArray(config)) fail("The existing .trimci-app.json is not a configuration object.");
  if (typeof config.client_id !== "string" || !/^Iv[A-Za-z0-9]+$/.test(config.client_id) || typeof config.client_secret !== "string" || !config.client_secret.trim() || typeof config.session_secret !== "string" || !config.session_secret.trim()) {
    fail("Existing sign-in must use a GitHub App client ID and include client and session secrets.");
  }

  console.log("Configure the GitHub App used for the existing sign-in. The private key stays local.");
  const idText = await value("GITHUB_APP_ID", "GitHub App ID: ");
  const slug = (await value("GITHUB_APP_SLUG", "GitHub App slug: ")).toLowerCase();
  const path = cleanPath(await value("GITHUB_APP_PRIVATE_KEY_PATH", "Path to GitHub App private key (.pem): "));
  if (!/^[0-9]+$/.test(idText) || !Number.isSafeInteger(Number(idText)) || Number(idText) <= 0) fail("GitHub App ID must be a positive integer.");
  const id = Number(idText);
  if (!/^[a-z0-9](?:[a-z0-9-]{0,98}[a-z0-9])?$/.test(slug)) fail("GitHub App slug must contain lowercase letters, digits, and interior hyphens.");
  if (!path || path.includes("\0")) fail("A private key file path is required.");
  const keyData = regularFile(resolve(path), "private key", 128 * 1024);
  const pem = keyData.contents.toString("utf8");
  if (!Buffer.from(pem, "utf8").equals(keyData.contents) || !/^\s*-----BEGIN (RSA PRIVATE KEY|PRIVATE KEY)-----/.test(pem)) fail("The key must be an unencrypted RSA PEM private key.");
  let key;
  try { key = createPrivateKey(pem); } catch { fail("The key must be an unencrypted RSA PEM private key."); }
  if (key.asymmetricKeyType !== "rsa") fail("The key must be an unencrypted RSA PEM private key.");

  if ((config.app_id !== undefined && config.app_id !== null && config.app_id !== 0 && config.app_id !== id) ||
      (config.slug !== undefined && config.slug !== null && config.slug !== "" && config.slug !== slug) ||
      (config.private_key_pem !== undefined && config.private_key_pem !== null && config.private_key_pem !== "" && config.private_key_pem !== pem)) {
    fail("Different GitHub App credentials already exist; the configuration was not changed.");
  }
  if (config.app_id === id && config.slug === slug && config.private_key_pem === pem) {
    console.log("These GitHub App credentials are already configured; no changes made.");
  } else {
    mkdirSync(tempDir, { recursive: true, mode: 0o700 });
    if (!lstatSync(tempDir).isDirectory()) fail("The gitignored bin directory must be a real directory.");
    lockPath = resolve(tempDir, ".trimci-app-setup.lock");
    try { lockFD = openSync(lockPath, constants.O_WRONLY | constants.O_CREAT | constants.O_EXCL, 0o600); }
    catch { lockPath = undefined; fail("Another setup may be running; the configuration was not changed."); }
    const current = regularFile(configPath, ".trimci-app.json");
    if (current.stat.dev !== original.stat.dev || current.stat.ino !== original.stat.ino || !current.contents.equals(original.contents)) fail("The configuration changed during setup; it was not overwritten.");
    config.app_id = id;
    config.slug = slug;
    config.private_key_pem = pem;
    const candidate = resolve(tempDir, ".trimci-app-" + randomBytes(16).toString("hex") + ".tmp");
    tempFD = openSync(candidate, constants.O_WRONLY | constants.O_CREAT | constants.O_EXCL, 0o600);
    tempPath = candidate;
    fchmodSync(tempFD, 0o600);
    writeFileSync(tempFD, JSON.stringify(config, null, 2) + "\n", "utf8");
    fsyncSync(tempFD);
    closeSync(tempFD); tempFD = undefined;
    const finalCheck = regularFile(configPath, ".trimci-app.json");
    if (finalCheck.stat.dev !== original.stat.dev || finalCheck.stat.ino !== original.stat.ino || !finalCheck.contents.equals(original.contents)) fail("The configuration changed during setup; it was not overwritten.");
    renameSync(tempPath, configPath); tempPath = undefined;
    console.log("Saved GitHub App credentials with owner-only permissions. Install the App on selected repositories, then click Check again. Older servers need a restart.");
  }
} catch (err) {
  console.error(err instanceof Error ? err.message : "Setup failed; the configuration was not changed.");
  process.exitCode = 1;
} finally {
  cleanup();
}
