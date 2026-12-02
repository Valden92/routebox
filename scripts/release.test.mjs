import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { spawnSync } from "node:child_process";
import {
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";
import {
  readProjectVersion,
  releaseVersion,
  setProjectVersion,
  verifyReleaseAssets,
  verifyReleaseSource,
} from "./release.mjs";

function fixture(t) {
  const root = mkdtempSync(join(tmpdir(), "routebox-release-test-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const files = {
    "desktop/src-tauri/tauri.conf.json": { version: "0.1.0" },
    "desktop/package.json": {
      name: "desktop",
      version: "0.1.0",
      dependencies: { example: "1.2.3" },
    },
    "desktop/package-lock.json": {
      name: "desktop",
      version: "0.1.0",
      packages: {
        "": { version: "0.1.0" },
        "node_modules/example": { version: "1.2.3" },
      },
    },
    "desktop/src-tauri/Cargo.toml":
      '[package]\nname = "desktop"\nversion = "0.1.0"\n\n[dependencies]\nexample = "1.2.3"\n',
    "desktop/src-tauri/Cargo.lock":
      'version = 4\n\n[[package]]\nname = "desktop"\nversion = "0.1.0"\n\n[[package]]\nname = "example"\nversion = "1.2.3"\n',
  };
  for (const [name, content] of Object.entries(files)) {
    mkdirSync(dirname(join(root, name)), { recursive: true });
    writeFileSync(
      join(root, name),
      typeof content === "string"
        ? content
        : `${JSON.stringify(content, null, 2)}\n`,
    );
  }
  return root;
}

function run(root, command, args) {
  const result = spawnSync(command, args, { cwd: root, encoding: "utf8" });
  assert.equal(result.status, 0, result.stderr || result.error?.message);
  return result.stdout.trim();
}

function makePackage(root, arch, version = "0.1.0", fieldArch = arch) {
  const stage = join(root, `stage-${arch}`);
  mkdirSync(join(stage, "DEBIAN"), { recursive: true });
  writeFileSync(
    join(stage, "DEBIAN/control"),
    `Package: router-box\nVersion: ${version}\nArchitecture: ${fieldArch}\nMaintainer: Test <test@example.invalid>\nDescription: fixture\n`,
  );
  const directory = join(root, "dist");
  mkdirSync(directory, { recursive: true });
  const path = join(directory, `router-box_${version}_${arch}.deb`);
  run(root, "dpkg-deb", ["--root-owner-group", "--build", stage, path]);
  return path;
}

test("maps stable and rc tags to Debian versions; rejects ambiguous or unsafe versions", () => {
  assert.deepEqual(releaseVersion("1.2.3-rc.2", "v1.2.3-rc.2"), {
    appVersion: "1.2.3-rc.2",
    packageVersion: "1.2.3~rc.2",
    prerelease: true,
    tag: "v1.2.3-rc.2",
  });
  assert.equal(releaseVersion("0.1.0").prerelease, false);
  assert.throws(() => releaseVersion("0.1.0", "v0.2.0"));
  for (const version of [
    undefined,
    "01.0.0",
    "0.1",
    "0.1.0-rc.0",
    "0.1.0-rc.01",
    "0.1.0-beta.1",
    "0.1.0+build",
    "0.1.0\n",
    "0.1.0$(id)",
    "0.1.0/../../x",
  ])
    assert.throws(() => releaseVersion(version));
  run(process.cwd(), "dpkg", [
    "--compare-versions",
    "0.1.0~dev.123.abc",
    "lt",
    "0.1.0~rc.1",
  ]);
  run(process.cwd(), "dpkg", [
    "--compare-versions",
    "0.1.0~rc.1",
    "lt",
    "0.1.0",
  ]);
});

test("synchronizes all app manifests without changing dependency versions", (t) => {
  const root = fixture(t);
  assert.equal(readProjectVersion(root).appVersion, "0.1.0");
  setProjectVersion(root, "0.2.0-rc.1");
  assert.equal(
    readProjectVersion(root, "v0.2.0-rc.1").packageVersion,
    "0.2.0~rc.1",
  );
  assert.match(
    readFileSync(join(root, "desktop/src-tauri/Cargo.lock"), "utf8"),
    /name = "example"\nversion = "1.2.3"/,
  );
  assert.equal(
    JSON.parse(readFileSync(join(root, "desktop/package-lock.json"))).packages[
      "node_modules/example"
    ].version,
    "1.2.3",
  );
  assert.equal(
    JSON.parse(readFileSync(join(root, "desktop/package.json"))).dependencies
      .example,
    "1.2.3",
  );
});

test("detects version drift in every manifest and npm root lock record", (t) => {
  const root = fixture(t);
  const paths = [
    "desktop/src-tauri/tauri.conf.json",
    "desktop/package.json",
    "desktop/package-lock.json",
    "desktop/src-tauri/Cargo.toml",
    "desktop/src-tauri/Cargo.lock",
  ];
  for (const name of paths) {
    const path = join(root, name);
    const original = readFileSync(path, "utf8");
    writeFileSync(path, original.replace('"0.1.0"', '"0.2.0"'));
    assert.throws(() => readProjectVersion(root), /Версии расходятся/);
    writeFileSync(path, original);
  }
  const lock = join(root, "desktop/package-lock.json");
  const data = JSON.parse(readFileSync(lock));
  data.packages[""].version = "0.2.0";
  writeFileSync(lock, JSON.stringify(data));
  assert.throws(() => readProjectVersion(root), /Версии расходятся/);
});

test("invalid input or incomplete manifests cause no partial version edits", (t) => {
  const root = fixture(t);
  const first = join(root, "desktop/src-tauri/tauri.conf.json");
  const original = readFileSync(first, "utf8");
  assert.throws(() => setProjectVersion(root, "bad"));
  assert.equal(readFileSync(first, "utf8"), original);
  writeFileSync(join(root, "desktop/src-tauri/Cargo.lock"), "version = 4\n");
  assert.throws(() => setProjectVersion(root, "0.2.0"));
  assert.equal(readFileSync(first, "utf8"), original);
});

test("release source must be the exact version tag and a commit already in origin/main", (t) => {
  const root = fixture(t);
  const git = (...args) => run(root, "git", args);
  git("init", "-q", "-b", "main");
  git("config", "user.name", "Fixture");
  git("config", "user.email", "fixture@example.invalid");
  git("config", "core.hooksPath", "/dev/null");
  git("config", "commit.gpgsign", "false");
  git("config", "tag.gpgsign", "false");
  git("add", ".");
  git("commit", "-qm", "fixture");
  git("update-ref", "refs/remotes/origin/main", "HEAD");
  git("tag", "-a", "v0.1.0", "-m", "release");
  const original = git("rev-parse", "HEAD");
  assert.equal(verifyReleaseSource(root, "v0.1.0").commit, original);
  assert.throws(() => verifyReleaseSource(root, "v0.2.0"));
  git("checkout", "-qb", "feature");
  writeFileSync(join(root, "new-file"), "new");
  git("add", ".");
  git("commit", "-qm", "not merged");
  assert.throws(() => verifyReleaseSource(root, "v0.1.0"), /HEAD/);
  setProjectVersion(root, "0.2.0");
  git("add", ".");
  git("commit", "-qm", "version");
  git("tag", "v0.2.0");
  assert.throws(() => verifyReleaseSource(root, "v0.2.0"), /Проверка Git/);
  git("update-ref", "refs/remotes/origin/main", "HEAD");
  assert.equal(verifyReleaseSource(root, "v0.2.0").appVersion, "0.2.0");
  assert.throws(() => verifyReleaseSource(root, "v0.2.0-rc.1"));
});

test("release assets require both architectures with matching Debian metadata before checksums", (t) => {
  const root = fixture(t);
  const a = makePackage(root, "amd64");
  const directory = join(root, "dist");
  assert.throws(
    () => verifyReleaseAssets(root, directory, "v0.1.0"),
    /ровно два/,
  );
  const b = makePackage(root, "arm64", "0.1.0", "amd64");
  assert.throws(
    () => verifyReleaseAssets(root, directory, "v0.1.0"),
    /Architecture/,
  );
  makePackage(root, "arm64");
  assert.equal(
    verifyReleaseAssets(root, directory, "v0.1.0").prerelease,
    false,
  );
  const hashes = readFileSync(join(directory, "SHA256SUMS"), "utf8");
  for (const path of [a, b])
    assert.ok(
      hashes.includes(
        createHash("sha256").update(readFileSync(path)).digest("hex"),
      ),
    );
  run(directory, "sha256sum", ["-c", "SHA256SUMS"]);
  writeFileSync(a, "corrupted");
  assert.throws(
    () => verifyReleaseAssets(root, directory, "v0.1.0"),
    /Package/,
  );
});

test("rc artifacts use Debian tilde versions and are explicitly marked prerelease", (t) => {
  const root = fixture(t);
  setProjectVersion(root, "0.2.0-rc.1");
  makePackage(root, "amd64", "0.2.0~rc.1");
  makePackage(root, "arm64", "0.2.0~rc.1");
  assert.equal(
    verifyReleaseAssets(root, join(root, "dist"), "v0.2.0-rc.1").prerelease,
    true,
  );
  assert.throws(() => verifyReleaseAssets(root, join(root, "dist"), "v0.2.0"));
});
