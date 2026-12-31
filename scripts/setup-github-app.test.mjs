import { test } from "node:test";
import assert from "node:assert/strict";
import { generateKeyPairSync } from "node:crypto";
import { mkdtempSync, readFileSync, rmSync, statSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";

const script = fileURLToPath(new URL("./setup-github-app.mjs", import.meta.url));
const { privateKey } = generateKeyPairSync("rsa", { modulusLength: 2048, privateKeyEncoding: { type: "pkcs1", format: "pem" }, publicKeyEncoding: { type: "spki", format: "pem" } });
const oauth = { client_id: "Iv1fixture", client_secret: "fixture-client-secret", session_secret: "fixture-session-secret", retained: { nested: true } };
function fixture() {
  const dir = mkdtempSync(join(tmpdir(), "trimci-app-test-"));
  const path = join(dir, ".trimci-app.json");
  const key = join(dir, "key with spaces.pem");
  writeFileSync(path, JSON.stringify(oauth), { mode: 0o600 });
  writeFileSync(key, privateKey, { mode: 0o600 });
  return { dir, path, key };
}
function run(f, overrides = {}) {
  return spawnSync(process.execPath, [script], {
    cwd: f.dir, encoding: "utf8",
    env: { ...process.env, GITHUB_APP_ID: "12345", GITHUB_APP_SLUG: "fixture-app", GITHUB_APP_PRIVATE_KEY_PATH: '"' + f.key + '"', ...overrides },
  });
}
function clean(f) { rmSync(f.dir, { recursive: true, force: true }); }

test("extends App sign-in config atomically, preserves fields and key, and never prints secrets", () => {
  const f = fixture();
  try {
    const result = run(f); assert.equal(result.status, 0, result.stderr);
    const saved = JSON.parse(readFileSync(f.path, "utf8"));
    assert.equal(saved.app_id, 12345); assert.equal(saved.slug, "fixture-app"); assert.equal(saved.private_key_pem, privateKey);
    for (const k of Object.keys(oauth)) assert.deepEqual(saved[k], oauth[k]);
    assert.equal(statSync(f.path).mode & 0o777, 0o600);
    assert.ok(!result.stdout.includes(privateKey) && !result.stdout.includes(oauth.client_secret));
    assert.ok(!result.stderr.includes(privateKey) && !result.stderr.includes(oauth.client_secret));
    const before = readFileSync(f.path); assert.equal(run(f).status, 0); assert.deepEqual(readFileSync(f.path), before);
    assert.notEqual(run(f, { GITHUB_APP_ID: "23456" }).status, 0); assert.deepEqual(readFileSync(f.path), before);
  } finally { clean(f); }
});

test("rejects OAuth-only sign-in, invalid IDs and invalid keys without changing config", () => {
  const f = fixture();
  try {
    const before = readFileSync(f.path);
    for (const overrides of [{ GITHUB_APP_ID: "0" }, { GITHUB_APP_ID: "1e3" }, { GITHUB_APP_SLUG: "../bad" }, { GITHUB_APP_PRIVATE_KEY_PATH: "/missing/fixture.pem" }, { GITHUB_APP_ID: "" }]) {
      const result = run(f, overrides); assert.notEqual(result.status, 0); assert.deepEqual(readFileSync(f.path), before);
    }
    writeFileSync(f.key, "not a private key", { mode: 0o600 }); assert.notEqual(run(f).status, 0); assert.deepEqual(readFileSync(f.path), before);
    writeFileSync(f.path, JSON.stringify({ ...oauth, client_id: "oauth-client" })); const oauthBefore = readFileSync(f.path);
    assert.notEqual(run(f).status, 0); assert.deepEqual(readFileSync(f.path), oauthBefore);
  } finally { clean(f); }
});

test("rejects symlink config and private-key files", () => {
  const f = fixture();
  try {
    const original = readFileSync(f.path); const alias = join(f.dir, "alias.pem"); symlinkSync(f.key, alias);
    assert.notEqual(run(f, { GITHUB_APP_PRIVATE_KEY_PATH: alias }).status, 0); assert.deepEqual(readFileSync(f.path), original);
    const originalPath = join(f.dir, "original.json"); writeFileSync(originalPath, original); rmSync(f.path); symlinkSync(originalPath, f.path);
    assert.notEqual(run(f).status, 0); assert.deepEqual(readFileSync(originalPath), original);
  } finally { clean(f); }
});

test("rejects oversized files and FIFOs without blocking", (t) => {
  const f = fixture();
  try {
    const before = readFileSync(f.path);
    writeFileSync(f.key, Buffer.alloc(128 * 1024 + 1, 65));
    const tooLarge = run(f); assert.notEqual(tooLarge.status, 0); assert.deepEqual(readFileSync(f.path), before);
    const fifo = join(f.dir, "pipe.pem");
    const mk = spawnSync("mkfifo", [fifo], { encoding: "utf8" });
    if (mk.error?.code === "ENOENT") { t.diagnostic("mkfifo unavailable; FIFO portion skipped"); }
    else {
      assert.equal(mk.status, 0, mk.stderr);
      const result = spawnSync(process.execPath, [script], {
        cwd: f.dir, encoding: "utf8", timeout: 3000,
        env: { ...process.env, GITHUB_APP_ID: "12345", GITHUB_APP_SLUG: "fixture-app", GITHUB_APP_PRIVATE_KEY_PATH: fifo },
      });
      assert.notEqual(result.status, 0); assert.equal(result.error, undefined); assert.deepEqual(readFileSync(f.path), before);
    }
    writeFileSync(f.path, Buffer.alloc(1024 * 1024 + 1, 65)); const huge = readFileSync(f.path);
    assert.notEqual(run(f).status, 0); assert.deepEqual(readFileSync(f.path), huge);
  } finally { clean(f); }
});
