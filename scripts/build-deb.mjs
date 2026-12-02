import { createHash } from "node:crypto";
import { spawnSync } from "node:child_process";
import {
  chmodSync,
  copyFileSync,
  cpSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  renameSync,
  rmSync,
  statSync,
  writeFileSync,
} from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

import { readProjectVersion } from "./release.mjs";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
export const runtime = JSON.parse(
  readFileSync(join(root, "packaging/debian/runtime.json"), "utf8"),
);

function run(command, args, options = {}) {
  const { capture = false, ...rest } = options;
  const result = spawnSync(command, args, {
    cwd: root,
    encoding: "utf8",
    stdio: capture ? "pipe" : "inherit",
    ...rest,
  });
  if (result.error) throw result.error;
  if (result.status !== 0)
    throw new Error(
      `${command} завершился с кодом ${result.status}: ${result.stderr ?? ""}`,
    );
  if (capture && result.stderr) process.stderr.write(result.stderr);
  return result.stdout?.trim() ?? "";
}

export function validVersion(version) {
  if (!/^[0-9][A-Za-z0-9.+~:-]*$/.test(version))
    throw new Error("Некорректная Debian-версия пакета");
  return version;
}

export function verifyArchive(file, expected) {
  const actual = createHash("sha256").update(readFileSync(file)).digest("hex");
  if (actual !== expected)
    throw new Error(
      "SHA256 архива sing-box не совпадает с закреплённым release",
    );
}

function requireELF(file, machine) {
  const bytes = readFileSync(file);
  if (
    bytes.length < 20 ||
    bytes.subarray(0, 4).toString("hex") !== "7f454c46" ||
    bytes[4] !== 2 ||
    bytes[5] !== 1 ||
    bytes.readUInt16LE(18) !== machine
  ) {
    throw new Error(`Неожиданный формат или архитектура бинарника: ${file}`);
  }
}

function put(stage, path, content, mode = 0o644) {
  const dest = join(stage, path);
  mkdirSync(dirname(dest), { recursive: true });
  writeFileSync(dest, content, { mode });
  chmodSync(dest, mode);
}

// Package assembly is independent of compilation and never invokes its hooks.
export function stagePackage({
  stage,
  binaries,
  version,
  architecture,
  shlibDepends,
  license,
}) {
  validVersion(version);
  if (!["amd64", "arm64"].includes(architecture))
    throw new Error("Неподдерживаемая архитектура");
  for (const [name, source] of Object.entries(binaries)) {
    if (
      ![
        "router-box",
        "vpn-router-daemon",
        "vpn-router-netclean",
        "sing-box",
      ].includes(name)
    )
      throw new Error("Неожиданный бинарник пакета");
    const dest = join(stage, "usr/lib/router-box", name);
    mkdirSync(dirname(dest), { recursive: true });
    copyFileSync(source, dest);
    chmodSync(dest, 0o755);
  }
  put(
    stage,
    "usr/lib/router-box/sing-box-version",
    `${runtime.singBoxVersion}\n`,
  );
  put(
    stage,
    "usr/bin/router-box",
    '#!/bin/sh\nexec /usr/lib/router-box/router-box "$@"\n',
    0o755,
  );
  const dependencies = [
    ...new Set(
      [
        shlibDepends,
        "libcap2-bin",
        "iproute2",
        "network-manager",
        "systemd-resolved",
        "xdg-utils",
        "polkitd | policykit-1",
      ].filter(Boolean),
    ),
  ].join(", ");
  put(
    stage,
    "DEBIAN/control",
    `Package: router-box\nVersion: ${version}\nArchitecture: ${architecture}\nMaintainer: Router BOX contributors <noreply@github.com>\nSection: net\nPriority: optional\nDepends: ${dependencies}\nHomepage: https://github.com/Valden92/routebox\nDescription: Desktop VPN traffic router\n Route domains and applications through direct, system VPN or personal VPN.\n Includes the pinned sing-box core; no background service is installed.\n`,
  );
  put(
    stage,
    "DEBIAN/conffiles",
    "/etc/NetworkManager/conf.d/99-vpn-router.conf\n/etc/polkit-1/rules.d/50-vpn-router.rules\n",
  );
  for (const hook of ["preinst", "prerm", "postinst", "postrm"]) {
    const source = ["preinst", "prerm"].includes(hook)
      ? "require-stopped.sh"
      : hook;
    put(
      stage,
      `DEBIAN/${hook}`,
      readFileSync(join(root, "packaging/debian", source)),
      0o755,
    );
  }
  put(
    stage,
    "etc/NetworkManager/conf.d/99-vpn-router.conf",
    readFileSync(join(root, "packaging/debian/99-vpn-router.conf")),
  );
  put(
    stage,
    "etc/polkit-1/rules.d/50-vpn-router.rules",
    readFileSync(join(root, "scripts/polkit-vpn-router.rules")),
  );
  put(
    stage,
    "usr/share/applications/ru.dzaytsev.vpn-router.desktop",
    readFileSync(join(root, "packaging/debian/router-box.desktop")),
  );
  put(
    stage,
    "usr/share/icons/hicolor/128x128/apps/router-box.png",
    readFileSync(join(root, "desktop/src-tauri/icons/128x128.png")),
  );
  for (const [size, file] of [
    ["32x32", "32x32.png"],
    ["256x256", "128x128@2x.png"],
    ["512x512", "icon.png"],
    ["scalable", "router-box.svg"],
  ]) {
    const extension = size === "scalable" ? "svg" : "png";
    put(
      stage,
      `usr/share/icons/hicolor/${size}/apps/router-box.${extension}`,
      readFileSync(join(root, "desktop/src-tauri/icons", file)),
    );
  }
  put(
    stage,
    "usr/share/doc/router-box/copyright",
    `Router BOX: https://github.com/Valden92/routebox\nBundled sing-box ${runtime.singBoxVersion}: Copyright SagerNet contributors, GPL-3.0-or-later.\nCorresponding source: https://github.com/SagerNet/sing-box/tree/v${runtime.singBoxVersion}\n\n${license}\n`,
  );
  const bytes = Object.values(binaries).reduce(
    (sum, file) => sum + statSync(file).size,
    0,
  );
  const control = join(stage, "DEBIAN/control");
  writeFileSync(
    control,
    `${readFileSync(control, "utf8")}Installed-Size: ${Math.ceil(bytes / 1024)}\n`,
  );
}

export function buildDeb() {
  if (process.platform !== "linux" || !runtime.architectures[process.arch])
    throw new Error(
      "Сборка поддерживает Linux amd64/arm64, только нативную архитектуру",
    );
  const arch = runtime.architectures[process.arch];
  const baseVersion = readProjectVersion(root).packageVersion;
  const revision = run("git", ["show", "-s", "--format=%ct.%h", "HEAD"], {
    capture: true,
  });
  const version = validVersion(
    process.env.PACKAGE_VERSION || `${baseVersion}~dev.${revision}`,
  );
  const cache = join(root, ".tmp/deb-downloads");
  mkdirSync(cache, { recursive: true });
  const archiveName = `sing-box-${runtime.singBoxVersion}-linux-${arch.go}.tar.gz`;
  const archive = join(cache, archiveName);
  if (!existsSync(archive)) {
    const partial = `${archive}.${process.pid}.part`;
    try {
      run("curl", [
        "--proto",
        "=https",
        "--tlsv1.2",
        "--fail",
        "--location",
        "--retry",
        "2",
        "--max-time",
        "180",
        `https://github.com/SagerNet/sing-box/releases/download/v${runtime.singBoxVersion}/${archiveName}`,
        "-o",
        partial,
      ]);
      verifyArchive(partial, arch.sha256);
      renameSync(partial, archive);
    } finally {
      rmSync(partial, { force: true });
    }
  }
  verifyArchive(archive, arch.sha256);
  const work = mkdtempSync(join(root, ".tmp/deb-build-"));
  try {
    const coreDir = join(work, "core");
    mkdirSync(coreDir);
    run("tar", ["-xzf", archive, "-C", coreDir, "--strip-components=1"]);
    const core = join(coreDir, "sing-box");
    requireELF(core, arch.machine);
    const reported = run(core, ["version"], { capture: true });
    if (
      reported.split("\n")[0].trim() !==
      `sing-box version ${runtime.singBoxVersion}`
    )
      throw new Error("Неожиданная версия sing-box");
    const goEnv = {
      ...process.env,
      GOMAXPROCS: process.env.GOMAXPROCS || "2",
      CGO_ENABLED: "0",
      GOOS: "linux",
      GOARCH: arch.go,
    };
    const daemon = join(work, "vpn-router-daemon");
    const netclean = join(work, "vpn-router-netclean");
    run(
      "go",
      ["build", "-trimpath", "-ldflags=-s -w", "-o", daemon, "./cmd/daemon"],
      { env: goEnv },
    );
    run(
      "go",
      [
        "build",
        "-trimpath",
        "-ldflags=-s -w",
        "-o",
        netclean,
        "./cmd/netclean",
      ],
      { env: goEnv },
    );
    // Build an isolated frontend and sidecar, including an independent copy of
    // node_modules: Vite may write temporary configuration files into it.
    const desktop = join(work, "desktop");
    cpSync(join(root, "desktop"), desktop, {
      recursive: true,
      filter: (source) =>
        !["node_modules", "target", "dist", "binaries"].includes(
          source.split("/").at(-1),
        ),
    });
    run("cp", [
      "-a",
      "--reflink=auto",
      realpathSync(join(root, "desktop/node_modules")),
      join(desktop, "node_modules"),
    ]);
    const tauriDir = join(desktop, "src-tauri");
    mkdirSync(join(tauriDir, "binaries"));
    copyFileSync(
      daemon,
      join(tauriDir, "binaries", `vpn-router-daemon-${arch.target}`),
    );
    const target = join(root, ".tmp/deb-cargo-target");
    run("npm", ["run", "tauri", "--", "build", "--no-bundle"], {
      cwd: desktop,
      env: {
        ...process.env,
        CARGO_TARGET_DIR: target,
        CARGO_BUILD_JOBS: process.env.CARGO_BUILD_JOBS || "2",
      },
    });
    const ui = join(target, "release/desktop");
    const binaries = {
      "router-box": ui,
      "vpn-router-daemon": daemon,
      "vpn-router-netclean": netclean,
      "sing-box": core,
    };
    for (const file of Object.values(binaries)) requireELF(file, arch.machine);
    mkdirSync(join(work, "debian"));
    writeFileSync(
      join(work, "debian/control"),
      "Source: router-box\nSection: net\nPriority: optional\nMaintainer: Router BOX contributors <noreply@github.com>\n\nPackage: router-box\nArchitecture: any\nDescription: Desktop VPN traffic router\n",
    );
    const stage = join(work, "debian/router-box");
    const stagedUI = join(stage, "usr/lib/router-box/router-box");
    mkdirSync(dirname(stagedUI), { recursive: true });
    mkdirSync(join(stage, "DEBIAN"), { recursive: true });
    copyFileSync(ui, stagedUI);
    const shlibs = run("dpkg-shlibdeps", ["-O", `-e${stagedUI}`], {
      cwd: work,
      capture: true,
    });
    const shlibDepends = shlibs
      .split("\n")
      .find((line) => line.startsWith("shlibs:Depends="))
      ?.slice("shlibs:Depends=".length);
    if (!shlibDepends)
      throw new Error("Не удалось определить зависимости установленного UI");
    stagePackage({
      stage,
      binaries,
      version,
      architecture: arch.deb,
      shlibDepends,
      license: readFileSync(join(coreDir, "LICENSE"), "utf8"),
    });
    const output = join(root, "dist", `router-box_${version}_${arch.deb}.deb`);
    mkdirSync(dirname(output), { recursive: true });
    run("dpkg-deb", ["--root-owner-group", "--build", stage, output]);
    console.log(`Готово: ${output}`);
    return output;
  } finally {
    rmSync(work, { recursive: true, force: true });
  }
}

if (
  process.argv[1] &&
  import.meta.url === pathToFileURL(resolve(process.argv[1])).href
) {
  try {
    buildDeb();
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
