import { createHash } from "node:crypto";
import { spawnSync } from "node:child_process";
import { readFileSync, readdirSync, statSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const projectRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const number = "(?:0|[1-9][0-9]*)";
const versionPattern = new RegExp(
  `^${number}\\.${number}\\.${number}(?:-rc\\.[1-9][0-9]*)?$`,
);

export function releaseVersion(version, tag = `v${version}`) {
  if (!versionPattern.test(version) || tag !== `v${version}`)
    throw new Error(
      "Версия должна иметь вид 0.1.0 или 0.1.0-rc.1; тег — vВЕРСИЯ",
    );
  return {
    appVersion: version,
    packageVersion: version.replace("-rc.", "~rc."),
    prerelease: version.includes("-rc."),
    tag,
  };
}

// Read and validate all manifests before changing any of them. Dependency
// versions stay untouched; only the local desktop package is synchronized.
function versionFiles(root) {
  const files = [
    "desktop/src-tauri/tauri.conf.json",
    "desktop/package.json",
    "desktop/package-lock.json",
    "desktop/src-tauri/Cargo.toml",
    "desktop/src-tauri/Cargo.lock",
  ];
  return files.map((name) => {
    const path = join(root, name);
    const text = readFileSync(path, "utf8");
    if (name.endsWith(".json")) {
      const data = JSON.parse(text);
      if (typeof data.version !== "string")
        throw new Error(`Нет версии: ${name}`);
      if (name.endsWith("package-lock.json") && !data.packages?.[""]?.version)
        throw new Error(`Нет версии корневого npm-пакета: ${name}`);
      return { path, name, text, data, version: data.version };
    }
    const section = name.endsWith("Cargo.toml")
      ? /(^\[package\]\n)([\s\S]*?)(?=^\[|$(?![\s\S]))/m
      : /(^\[\[package\]\]\n)(name = "desktop"\n[\s\S]*?)(?=^\[\[package\]\]|$(?![\s\S]))/m;
    const match = text.match(section);
    const version = match?.[2].match(/^version = "([^"]+)"$/m)?.[1];
    if (!version) throw new Error(`Нет версии desktop: ${name}`);
    return { path, name, text, section, version };
  });
}

export function readProjectVersion(root = projectRoot, tag) {
  const files = versionFiles(root);
  const version = files[0].version;
  const metadata = releaseVersion(version, tag);
  for (const file of files) {
    if (
      file.version !== version ||
      (file.data?.packages && file.data.packages[""].version !== version)
    )
      throw new Error(
        `Версии расходятся: ${file.name}; выполните make version VERSION=${version}`,
      );
  }
  return metadata;
}

export function setProjectVersion(root, version) {
  releaseVersion(version);
  const files = versionFiles(root);
  const updates = files.map((file) => {
    let text;
    if (file.data) {
      file.data.version = version;
      if (file.data.packages) file.data.packages[""].version = version;
      text = `${JSON.stringify(file.data, null, 2)}\n`;
    } else {
      text = file.text.replace(
        file.section,
        (_, heading, body) =>
          heading +
          body.replace(/^version = "[^"]+"$/m, `version = "${version}"`),
      );
    }
    return { path: file.path, text };
  });
  for (const file of updates) writeFileSync(file.path, file.text);
  return readProjectVersion(root);
}

function git(root, args) {
  const result = spawnSync("git", args, { cwd: root, encoding: "utf8" });
  if (result.error) throw result.error;
  if (result.status !== 0)
    throw new Error(`Проверка Git не пройдена: git ${args.join(" ")}`);
  return result.stdout.trim();
}

export function verifyReleaseSource(root, tag) {
  const metadata = readProjectVersion(root, tag);
  const head = git(root, ["rev-parse", "HEAD"]);
  const commit = git(root, [
    "rev-parse",
    "--verify",
    `refs/tags/${tag}^{commit}`,
  ]);
  if (head !== commit)
    throw new Error("HEAD не совпадает с коммитом релизного тега");
  git(root, ["merge-base", "--is-ancestor", head, "origin/main"]);
  return { ...metadata, commit };
}

export function verifyReleaseAssets(root, directory, tag) {
  const metadata = readProjectVersion(root, tag);
  const names = ["amd64", "arm64"].map(
    (arch) => `router-box_${metadata.packageVersion}_${arch}.deb`,
  );
  const packages = readdirSync(directory)
    .filter((name) => name.endsWith(".deb"))
    .sort();
  if (JSON.stringify(packages) !== JSON.stringify([...names].sort()))
    throw new Error(
      "Для релиза нужны ровно два пакета одной версии: amd64 и arm64",
    );
  const hashes = names.map((name, index) => {
    const path = join(directory, name);
    if (!statSync(path).isFile()) throw new Error(`Не файл: ${name}`);
    const fields = spawnSync("dpkg-deb", ["--field", path], {
      cwd: root,
      encoding: "utf8",
    });
    if (fields.error) throw fields.error;
    const expected = {
      Package: "router-box",
      Version: metadata.packageVersion,
      Architecture: ["amd64", "arm64"][index],
    };
    for (const [field, value] of Object.entries(expected)) {
      if (
        fields.status !== 0 ||
        !fields.stdout.split("\n").includes(`${field}: ${value}`)
      )
        throw new Error(`Неверные метаданные ${field}: ${name}`);
    }
    return `${createHash("sha256").update(readFileSync(path)).digest("hex")}  ${name}`;
  });
  writeFileSync(join(directory, "SHA256SUMS"), `${hashes.join("\n")}\n`);
  writeFileSync(
    join(directory, "RELEASE-NOTES.md"),
    `Пакеты для Ubuntu 24.04: amd64 (Intel/AMD x86-64) и arm64 (64-битный ARM).\n\n` +
      `Версия приложения: ${metadata.appVersion}. Версия Debian-пакетов: ${metadata.packageVersion}.\n\n` +
      `Архитектура системы: \`dpkg --print-architecture\`. Перед обновлением закройте Router BOX. ` +
      `Установка: \`sudo apt install ./router-box_ВЕРСИЯ_АРХИТЕКТУРА.deb\`. Настройки сохраняются.\n\n` +
      `Проверка скачанных файлов: \`sha256sum --ignore-missing -c SHA256SUMS\`.\n\n` +
      `Пакет включает sing-box. Поддержка других выпусков Debian/Ubuntu требует отдельной проверки.\n`,
  );
  return metadata;
}

if (
  process.argv[1] &&
  import.meta.url === pathToFileURL(resolve(process.argv[1])).href
) {
  try {
    const [command, argument] = process.argv.slice(2);
    let metadata;
    if (command === "set")
      metadata = setProjectVersion(projectRoot, process.env.VERSION);
    else if (command === "check")
      metadata = readProjectVersion(projectRoot, argument || undefined);
    else if (command === "source")
      metadata = verifyReleaseSource(projectRoot, argument);
    else if (command === "assets")
      metadata = verifyReleaseAssets(projectRoot, resolve("dist"), argument);
    else
      throw new Error(
        "Команды: check [тег], set (VERSION=…), source тег, assets тег",
      );
    console.log(
      `app_version=${metadata.appVersion}\npackage_version=${metadata.packageVersion}\nprerelease=${metadata.prerelease}`,
    );
    if (metadata.commit) console.log(`commit=${metadata.commit}`);
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
