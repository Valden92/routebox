import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { spawnSync } from "node:child_process";
import {
  chmod,
  mkdir,
  mkdtemp,
  readFile,
  readdir,
  rm,
  stat,
  symlink,
  writeFile,
} from "node:fs/promises";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import {
  runtime,
  stagePackage,
  validVersion,
  verifyArchive,
} from "./build-deb.mjs";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
async function fixture(t) {
  const dir = await mkdtemp(join(tmpdir(), "routebox-package-test-"));
  t.after(() => rm(dir, { recursive: true, force: true }));
  const binaries = {};
  for (const name of [
    "router-box",
    "vpn-router-daemon",
    "vpn-router-netclean",
    "sing-box",
  ]) {
    binaries[name] = join(dir, name);
    await writeFile(binaries[name], "fixture binary");
  }
  const stage = join(dir, "stage");
  stagePackage({
    stage,
    binaries,
    version: "0.1.0~dev.1",
    architecture: "amd64",
    shlibDepends: "libc6 (>= 2.35)",
    license: "fixture license",
  });
  return { dir, stage };
}

test("assembles an installable deb with private runtime, menu entry and no user data or service", async (t) => {
  const { dir, stage } = await fixture(t);
  const file = join(dir, "fixture.deb");
  const built = spawnSync(
    "dpkg-deb",
    ["--root-owner-group", "--build", stage, file],
    { encoding: "utf8" },
  );
  if (built.error?.code === "ENOENT") {
    t.skip("dpkg-deb unavailable");
    return;
  }
  assert.equal(built.status, 0, built.stderr);
  const unpacked = join(dir, "unpacked");
  const extracted = spawnSync("dpkg-deb", ["--raw-extract", file, unpacked], {
    encoding: "utf8",
  });
  assert.equal(extracted.status, 0, extracted.stderr);
  const control = await readFile(join(unpacked, "DEBIAN/control"), "utf8");
  assert.match(control, /Package: router-box\n/);
  assert.match(control, /libc6 \(>= 2.35\).*network-manager.*systemd-resolved/);
  for (const name of [
    "router-box",
    "vpn-router-daemon",
    "vpn-router-netclean",
    "sing-box",
  ]) {
    assert.equal(
      (await stat(join(unpacked, "usr/lib/router-box", name))).mode & 0o777,
      0o755,
    );
  }
  assert.match(
    await readFile(join(unpacked, "usr/bin/router-box"), "utf8"),
    /exec \/usr\/lib\/router-box\/router-box "\$@"/,
  );
  assert.match(
    await readFile(
      join(unpacked, "usr/share/applications/ru.dzaytsev.vpn-router.desktop"),
      "utf8",
    ),
    /Exec=router-box/,
  );
  for (const size of [32, 128, 256, 512]) {
    const png = await readFile(
      join(
        unpacked,
        `usr/share/icons/hicolor/${size}x${size}/apps/router-box.png`,
      ),
    );
    assert.equal(png.readUInt32BE(16), size);
    assert.equal(png.readUInt32BE(20), size);
  }
  assert.equal(
    await readFile(
      join(unpacked, "usr/share/icons/hicolor/scalable/apps/router-box.svg"),
      "utf8",
    ),
    await readFile(
      join(root, "desktop/src-tauri/icons/router-box.svg"),
      "utf8",
    ),
  );
  assert.deepEqual((await readdir(unpacked)).sort(), ["DEBIAN", "etc", "usr"]);
  await assert.rejects(stat(join(unpacked, "usr/lib/systemd")), {
    code: "ENOENT",
  });
  assert.match(
    await readFile(join(unpacked, "DEBIAN/conffiles"), "utf8"),
    /99-vpn-router.conf/,
  );
  const config = await readFile(
    join(unpacked, "etc/NetworkManager/conf.d/99-vpn-router.conf"),
    "utf8",
  );
  assert.match(config, /unmanaged-devices\+=interface-name:tun100\n/);
  assert.doesNotMatch(config, /type:tun|interface-name:tun0\b/);
});

test("rejects corrupted core archives and invalid package versions", async (t) => {
  const { dir } = await fixture(t);
  const file = join(dir, "archive");
  await writeFile(file, "original");
  const hash = createHash("sha256").update("original").digest("hex");
  verifyArchive(file, hash);
  await writeFile(file, "corrupted");
  assert.throws(() => verifyArchive(file, hash), /SHA256/);
  for (const version of [
    "x",
    "0.1\nDepends: evil",
    "0.1$(bad)",
    "0.1/../../bad",
  ])
    assert.throws(() => validVersion(version));
  assert.equal(validVersion("0.1.0~dev.123.abc"), "0.1.0~dev.123.abc");
  assert.match(
    await readFile(join(root, "scripts/sync-deps.sh"), "utf8"),
    new RegExp(runtime.singBoxVersion.replaceAll(".", "\\.")),
  );
});

test("install and removal guards reject a running daemon without signaling it", async (t) => {
  const { dir, stage } = await fixture(t);
  const proc = join(dir, "proc");
  await mkdir(join(proc, "123"), { recursive: true });
  for (const hook of ["preinst", "prerm"]) {
    const script = (
      await readFile(join(stage, "DEBIAN", hook), "utf8")
    ).replaceAll("/proc/", `${proc}/`);
    const path = join(dir, hook);
    await writeFile(path, script);
    const exe = join(proc, "123/exe");
    for (const running of [
      "/fixture/vpn-router-daemon",
      "/fixture/vpn-router-daemon (deleted)",
      "/usr/lib/router-box/sing-box",
      "/usr/lib/router-box/router-box",
    ]) {
      await symlink(running, exe);
      for (const action of ["install", "upgrade", "remove"]) {
        const result = spawnSync("sh", [path, action], { encoding: "utf8" });
        assert.equal(result.status, 1, action);
        assert.match(result.stderr, /Закройте приложение/);
      }
      await rm(exe);
    }
    assert.equal(spawnSync("sh", [path, "upgrade"]).status, 0);
    assert.equal(spawnSync("sh", [path, "abort-upgrade"]).status, 0);
  }
});

test("configure verifies the core before capabilities; upgrade and purge preserve user files", async (t) => {
  const { dir, stage } = await fixture(t);
  const bin = join(dir, "commands");
  await mkdir(bin);
  const calls = join(dir, "calls");
  for (const command of ["setcap", "nmcli"]) {
    await writeFile(
      join(bin, command),
      '#!/bin/sh\nprintf "%s %s\\n" "' +
        command +
        '" "$*" >> "$FIXTURE_CALLS"\n',
    );
    await chmod(join(bin, command), 0o755);
  }
  const runtimeDir = join(stage, "usr/lib/router-box");
  const core = join(runtimeDir, "sing-box");
  const env = {
    ...process.env,
    HOME: join(dir, "home"),
    XDG_CONFIG_HOME: join(dir, "home/.config"),
    PATH: `${bin}:${process.env.PATH}`,
    FIXTURE_CALLS: calls,
  };
  const config = join(dir, "home/.config/vpn-router/settings.json");
  await mkdir(dirname(config), { recursive: true });
  await writeFile(config, "user settings");
  for (const hook of ["postinst", "postrm"]) {
    const script = (
      await readFile(join(stage, "DEBIAN", hook), "utf8")
    ).replaceAll("/usr/lib/router-box", runtimeDir);
    const path = join(dir, hook);
    await writeFile(path, script);
    if (hook === "postinst") {
      await writeFile(
        core,
        '#!/bin/sh\necho "sing-box version incompatible"\n',
        { mode: 0o755 },
      );
      assert.equal(spawnSync("sh", [path, "configure"], { env }).status, 1);
      await assert.rejects(stat(calls), { code: "ENOENT" });
      await writeFile(
        core,
        `#!/bin/sh\necho "sing-box version ${runtime.singBoxVersion}"\n`,
      );
      for (let n = 0; n < 2; n++)
        assert.equal(spawnSync("sh", [path, "configure"], { env }).status, 0);
      const log = await readFile(calls, "utf8");
      assert.equal(
        log.split("\n").filter((line) => line.startsWith("setcap ")).length,
        4,
      );
      assert.match(log, /nmcli general reload conf/);
      assert.doesNotMatch(log, /restart|connection (down|up)|kill/);
    } else {
      assert.equal(spawnSync("sh", [path, "remove"], { env }).status, 0);
      assert.equal(spawnSync("sh", [path, "purge"], { env }).status, 0);
    }
    assert.equal(await readFile(config, "utf8"), "user settings");
  }
});
