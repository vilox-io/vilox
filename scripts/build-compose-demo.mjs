#!/usr/bin/env node
import { createHash } from "node:crypto";
import { createReadStream, createWriteStream } from "node:fs";
import { access, mkdir, readFile, readdir, rename, rm, stat } from "node:fs/promises";
import https from "node:https";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { spawnSync } from "node:child_process";
import { Transform } from "node:stream";
import { pipeline } from "node:stream/promises";

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const PROJECT = path.join(ROOT, "android-compose-demo");
const APK_SOURCE = path.join(PROJECT, "app", "build", "outputs", "apk", "debug", "app-debug.apk");
const APK_OUTPUT = path.join(ROOT, "bin", "vela-compose-demo.apk");
const MANIFEST_OUTPUT = path.join(ROOT, "bin", "vela-compose-demo.json");
const GRADLE_VERSION = "8.13";
const GRADLE_URL = `https://services.gradle.org/distributions/gradle-${GRADLE_VERSION}-bin.zip`;
const GRADLE_SHA256 = "20f1b1176237254a6fc204d8434196fa11a4cfb387567519c61556e8710aed78";
const GRADLE_CACHE = path.join(PROJECT, ".gradle", "verified-distributions");
const GRADLE_ARCHIVE = path.join(GRADLE_CACHE, `gradle-${GRADLE_VERSION}-bin.zip`);
const GRADLE_HOME = path.join(GRADLE_CACHE, `gradle-${GRADLE_VERSION}`);

function usage() {
  console.log(`Usage: node scripts/build-compose-demo.mjs [--gradle /path/to/gradle] [--sdk /path/to/android-sdk] [--offline]

Uses Gradle ${GRADLE_VERSION}. If no matching local Gradle is found, downloads the official distribution
and verifies SHA-256 ${GRADLE_SHA256} before extraction. Android SDK platform android-36 is required.`);
}

function parseArgs(argv) {
  const options = { gradle: null, sdk: null, offline: false };
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (arg === "--help" || arg === "-h") {
      usage();
      process.exit(0);
    } else if (arg === "--gradle" || arg === "--sdk") {
      if (!argv[i + 1]) throw new Error(`${arg} requires a path`);
      options[arg === "--gradle" ? "gradle" : "sdk"] = path.resolve(argv[++i]);
    } else if (arg === "--offline") {
      options.offline = true;
    } else {
      throw new Error(`Unknown argument: ${arg}`);
    }
  }
  return options;
}

function sha256(bytes) {
  return createHash("sha256").update(bytes).digest("hex");
}

async function hashFile(file) {
  const hash = createHash("sha256");
  for await (const chunk of createReadStream(file)) {
    hash.update(chunk);
  }
  return hash.digest("hex");
}

function runCaptured(command, args, options = {}) {
  const result = spawnSync(command, args, { encoding: "utf8", ...options });
  if (result.error) throw result.error;
  if (result.status !== 0) {
    const details = `${result.stdout ?? ""}${result.stderr ?? ""}`.trim();
    throw new Error(`${path.basename(command)} exited ${result.status ?? "with a signal"}${details ? `:\n${details}` : ""}`);
  }
  return `${result.stdout ?? ""}${result.stderr ?? ""}`;
}

function runInherited(command, args, options = {}) {
  const result = spawnSync(command, args, { stdio: "inherit", ...options });
  if (result.error) throw result.error;
  if (result.status !== 0) throw new Error(`${path.basename(command)} exited ${result.status ?? "with a signal"}`);
}

async function isExecutable(file) {
  try {
    await access(file);
    return (await stat(file)).isFile();
  } catch {
    return false;
  }
}

function gradleVersion(binary, env) {
  const output = runCaptured(binary, ["--version"], { cwd: PROJECT, env });
  return /^Gradle\s+([0-9][^\s]*)$/m.exec(output)?.[1] ?? "unknown";
}

async function pathGradle() {
  for (const directory of (process.env.PATH ?? "").split(path.delimiter)) {
    if (!directory) continue;
    const candidate = path.join(directory, process.platform === "win32" ? "gradle.bat" : "gradle");
    if (await isExecutable(candidate)) return candidate;
  }
  return null;
}

function httpsDownload(url, destination, redirectCount = 0) {
  return new Promise((resolve, reject) => {
    if (redirectCount > 8) return reject(new Error("Too many redirects while retrieving the official Gradle distribution"));
    const request = https.get(url, (response) => {
      const status = response.statusCode ?? 0;
      if ([301, 302, 303, 307, 308].includes(status)) {
        const location = response.headers.location;
        response.resume();
        if (!location) return reject(new Error(`Gradle distribution redirect had no Location header (HTTP ${status})`));
        const next = new URL(location, url).toString();
        return resolve(httpsDownload(next, destination, redirectCount + 1));
      }
      if (status !== 200) {
        response.resume();
        return reject(new Error(`Official Gradle distribution request returned HTTP ${status}`));
      }
      const hash = createHash("sha256");
      const hashingStream = new Transform({
        transform(chunk, _encoding, callback) {
          hash.update(chunk);
          callback(null, chunk);
        },
      });
      pipeline(response, hashingStream, createWriteStream(destination, { flags: "w" }))
        .then(() => resolve(hash.digest("hex")))
        .catch(reject);
    });
    request.on("error", reject);
  });
}

async function extractVerifiedGradle(archive) {
  await mkdir(GRADLE_CACHE, { recursive: true });
  const extractRoot = path.join(GRADLE_CACHE, `.extract-${process.pid}`);
  await rm(extractRoot, { recursive: true, force: true });
  await mkdir(extractRoot, { recursive: true });
  try {
    runCaptured("unzip", ["-q", archive, "-d", extractRoot], { cwd: PROJECT });
    const extracted = path.join(extractRoot, `gradle-${GRADLE_VERSION}`);
    if (!(await isExecutable(path.join(extracted, "bin", "gradle")))) {
      throw new Error(`Verified Gradle archive did not contain gradle-${GRADLE_VERSION}/bin/gradle`);
    }
    await rm(GRADLE_HOME, { recursive: true, force: true });
    await rename(extracted, GRADLE_HOME);
  } finally {
    await rm(extractRoot, { recursive: true, force: true });
  }
}

async function findGradle(options, env) {
  const explicit = options.gradle ?? process.env.GRADLE_BIN ?? null;
  const candidates = [];
  if (explicit) candidates.push({ file: path.resolve(explicit), explicit: true });
  if (process.env.GRADLE_HOME) candidates.push({ file: path.join(process.env.GRADLE_HOME, "bin", "gradle"), explicit: false });
  candidates.push({ file: path.join(GRADLE_HOME, "bin", "gradle"), explicit: false });
  const pathBinary = await pathGradle();
  if (pathBinary) candidates.push({ file: pathBinary, explicit: false });

  for (const candidate of candidates) {
    if (!(await isExecutable(candidate.file))) {
      if (candidate.explicit) throw new Error(`Gradle executable not found: ${candidate.file}`);
      continue;
    }
    let version;
    try {
      version = gradleVersion(candidate.file, env);
    } catch (error) {
      if (candidate.explicit) throw error;
      continue;
    }
    if (version === GRADLE_VERSION) return candidate.file;
    if (candidate.explicit) {
      throw new Error(`Gradle ${version} supplied, but this fixture pins Gradle ${GRADLE_VERSION}; supply its bin/gradle with --gradle`);
    }
  }

  await mkdir(GRADLE_CACHE, { recursive: true });
  let validArchive = false;
  try {
    validArchive = (await hashFile(GRADLE_ARCHIVE)) === GRADLE_SHA256;
  } catch {
    validArchive = false;
  }
  if (!validArchive) {
    const partial = `${GRADLE_ARCHIVE}.part`;
    await rm(partial, { force: true });
    console.log(`Downloading official Gradle ${GRADLE_VERSION} to the fixture project cache (SHA-256 pinned).`);
    try {
      const downloadedHash = await httpsDownload(GRADLE_URL, partial);
      if (downloadedHash !== GRADLE_SHA256) {
        throw new Error(`Gradle archive checksum mismatch: expected ${GRADLE_SHA256}, received ${downloadedHash}`);
      }
      await rename(partial, GRADLE_ARCHIVE);
    } catch (error) {
      await rm(partial, { force: true });
      throw new Error(
        `Could not obtain the pinned official Gradle ${GRADLE_VERSION} distribution. ` +
          `Check network access to services.gradle.org/GitHub releases or rerun with --gradle /path/to/gradle-8.13/bin/gradle.\n${error.message}`,
      );
    }
  }

  const distributionBinary = path.join(GRADLE_HOME, "bin", "gradle");
  if (!(await isExecutable(distributionBinary))) await extractVerifiedGradle(GRADLE_ARCHIVE);
  const version = gradleVersion(distributionBinary, env);
  if (version !== GRADLE_VERSION) throw new Error(`Verified distribution reports Gradle ${version}, expected ${GRADLE_VERSION}`);
  return distributionBinary;
}

async function listProjectInputs(directory, relative = "") {
  const result = [];
  for (const entry of await readdir(directory, { withFileTypes: true })) {
    if (entry.name === ".gradle" || entry.name === "build" || entry.name === "local.properties") continue;
    const absolute = path.join(directory, entry.name);
    const local = path.join(relative, entry.name);
    if (entry.isDirectory()) result.push(...(await listProjectInputs(absolute, local)));
    else if (entry.isFile()) result.push(absolute);
  }
  return result;
}

async function sourceManifest() {
  const files = [...(await listProjectInputs(PROJECT)), path.join(ROOT, "scripts", "build-compose-demo.mjs")]
    .sort((a, b) => path.relative(ROOT, a).localeCompare(path.relative(ROOT, b)));
  const inputs = [];
  for (const file of files) {
    const bytes = await readFile(file);
    inputs.push({ path: path.relative(ROOT, file).split(path.sep).join("/"), sha256: sha256(bytes) });
  }
  const treeHash = createHash("sha256");
  for (const input of inputs) treeHash.update(`${input.path}\0${input.sha256}\n`);
  return { files: inputs, treeSha256: treeHash.digest("hex") };
}

async function selectBuildTools(sdk) {
  const buildToolsRoot = path.join(sdk, "build-tools");
  let entries;
  try {
    entries = await readdir(buildToolsRoot);
  } catch (error) {
    throw new Error(`Android SDK build-tools are unavailable under ${buildToolsRoot}: ${error.message}`);
  }
  const candidates = entries
    .filter((value) => /^\d+(?:\.\d+){1,2}$/.test(value))
    .sort((a, b) => a.localeCompare(b, undefined, { numeric: true }))
    .reverse();
  let selected = null;
  for (const version of candidates) {
    const directory = path.join(buildToolsRoot, version);
    if (await isExecutable(path.join(directory, "aapt")) && await isExecutable(path.join(directory, "apksigner"))) {
      selected = version;
      break;
    }
  }
  if (!selected) throw new Error(`Install Android SDK Build-Tools containing aapt and apksigner under ${buildToolsRoot}`);
  return {
    version: selected,
    aapt: path.join(buildToolsRoot, selected, "aapt"),
    apksigner: path.join(buildToolsRoot, selected, "apksigner"),
  };
}

function assertIncludes(text, expected, description) {
  if (!text.includes(expected)) throw new Error(`APK inspection failed: ${description} (${JSON.stringify(expected)} not found)`);
}

async function main() {
  const options = parseArgs(process.argv.slice(2));
  const sdkValue = options.sdk ?? process.env.ANDROID_HOME ?? process.env.ANDROID_SDK_ROOT;
  if (!sdkValue) {
    throw new Error("Android SDK not configured. Set ANDROID_HOME/ANDROID_SDK_ROOT or pass --sdk /path/to/android-sdk.");
  }
  const sdk = path.resolve(sdkValue);
  const androidJar = path.join(sdk, "platforms", "android-36", "android.jar");
  if (!(await isRegularFile(androidJar))) {
    throw new Error(`Android SDK platform android-36 is missing at ${androidJar}; install platform 36 or pass --sdk with a complete SDK.`);
  }
  const tools = await selectBuildTools(sdk);
  const env = { ...process.env, ANDROID_HOME: sdk, ANDROID_SDK_ROOT: sdk };
  const gradle = await findGradle(options, env);
  console.log(`Gradle: ${gradleVersion(gradle, env)} (${path.basename(path.dirname(path.dirname(gradle)))})`);
  console.log(`Android SDK: platform android-36; Build-Tools ${tools.version}`);

  const gradleArgs = ["--no-daemon", "--console=plain", ":app:assembleDebug"];
  if (options.offline) gradleArgs.splice(2, 0, "--offline");
  runInherited(gradle, gradleArgs, { cwd: PROJECT, env });
  if (!(await isRegularFile(APK_SOURCE))) throw new Error(`Gradle reported success but debug APK is missing: ${APK_SOURCE}`);

  const badging = runCaptured(tools.aapt, ["dump", "badging", APK_SOURCE]);
  assertIncludes(badging, "package: name='dev.vela.demo.compose'", "application id");
  assertIncludes(badging, "sdkVersion:'26'", "minimum SDK");
  assertIncludes(badging, "targetSdkVersion:'35'", "target SDK");
  assertIncludes(badging, "launchable-activity: name='dev.vela.demo.compose.MainActivity'", "launcher Activity");

  const manifestTree = runCaptured(tools.aapt, ["dump", "xmltree", APK_SOURCE, "AndroidManifest.xml"]);
  const manifestLines = manifestTree.split(/\r?\n/);
  const providerNameIndex = manifestLines.findIndex((line) => line.includes('"dev.vela.demo.compose.TruthProvider"'));
  if (providerNameIndex < 0) throw new Error("APK inspection failed: truth provider class is missing");
  let providerStart = providerNameIndex;
  while (providerStart > 0 && !/^\s+E: provider\b/.test(manifestLines[providerStart])) providerStart -= 1;
  const providerIndent = /^\s*/.exec(manifestLines[providerStart])?.[0].length ?? 0;
  let providerEnd = providerNameIndex + 1;
  while (providerEnd < manifestLines.length) {
    const tagIndent = /^(\s*)E: /.exec(manifestLines[providerEnd])?.[1].length;
    if (tagIndent !== undefined && tagIndent <= providerIndent) break;
    providerEnd += 1;
  }
  const ownProvider = manifestLines.slice(providerStart, providerEnd).join("\n");
  assertIncludes(ownProvider, 'android:authorities(0x01010018)="dev.vela.demo.compose.truth"', "truth provider authority");
  assertIncludes(ownProvider, 'android:readPermission(0x01010007)="android.permission.DUMP"', "provider DUMP read permission");
  assertIncludes(ownProvider, 'android:writePermission(0x01010008)="android.permission.DUMP"', "provider DUMP write permission");
  assertIncludes(ownProvider, "android:exported(0x01010010)=(type 0x12)0xffffffff", "exported truth provider");
  const appUsesPermissions = [...badging.matchAll(/^uses-permission: name='([^']+)'/gm)].map((match) => match[1]);
  const forbiddenPermissions = appUsesPermissions.filter((permission) =>
    /^(?:android\.permission\.(?:INTERNET|ACCESS_NETWORK_STATE|ACCESS_WIFI_STATE|READ_EXTERNAL_STORAGE|WRITE_EXTERNAL_STORAGE|MANAGE_EXTERNAL_STORAGE|READ_MEDIA_[A-Z_]+|WRITE_MEDIA_[A-Z_]+)|dev\.vela\.helper\.)/.test(permission),
  );
  if (forbiddenPermissions.length) throw new Error(`APK unexpectedly declares restricted permissions: ${forbiddenPermissions.join(", ")}`);
  const providerSource = await readFile(path.join(PROJECT, "app", "src", "main", "java", "dev", "vela", "demo", "compose", "TruthProvider.kt"), "utf8");
  assertIncludes(providerSource, "content://$AUTHORITY$STATE_PATH", "read-only state content URI implementation");
  assertIncludes(providerSource, 'private const val STATE_PATH = "/state"', "truth endpoint path");
  if (!/android:debuggable[^\n]*(?:0xffffffff|true)/.test(manifestTree)) {
    throw new Error("APK inspection failed: debug variant is not marked debuggable");
  }
  const signatureVerification = runCaptured(tools.apksigner, ["verify", "--verbose", "--print-certs", APK_SOURCE]);
  console.log(signatureVerification.trim());

  await mkdir(path.dirname(APK_OUTPUT), { recursive: true });
  await import("node:fs/promises").then(({ copyFile }) => copyFile(APK_SOURCE, APK_OUTPUT));
  const apkBytes = await readFile(APK_OUTPUT);
  const sources = await sourceManifest();
  const manifest = {
    schemaVersion: 1,
    packageName: "dev.vela.demo.compose",
    versionName: "1.0",
    versionCode: 1,
    buildType: "debug",
    debuggable: true,
    minSdk: 26,
    targetSdk: 35,
    compileSdk: 36,
    buildPins: {
      gradle: GRADLE_VERSION,
      gradleDistributionUrl: GRADLE_URL,
      gradleDistributionSha256: GRADLE_SHA256,
      androidGradlePlugin: "8.10.0",
      kotlinAndroid: "2.2.21",
      kotlinComposeCompilerPlugin: "2.2.21",
      composeUi: "1.11.0",
      composeFoundation: "1.11.0",
      activityCompose: "1.12.1",
      androidBuildTools: tools.version,
    },
    sdkPlatform: "android-36",
    apk: {
      path: "bin/vela-compose-demo.apk",
      sizeBytes: apkBytes.length,
      sha256: sha256(apkBytes),
    },
    inspectedManifest: {
      applicationId: "dev.vela.demo.compose",
      minSdk: 26,
      launcherActivity: "dev.vela.demo.compose.MainActivity",
      truthProviderAuthority: "dev.vela.demo.compose.truth",
      truthProviderPath: "/state",
      truthProviderExported: true,
      truthProviderReadPermission: "android.permission.DUMP",
      truthProviderWritePermission: "android.permission.DUMP",
      appUsesPermissions,
      appUsesPermissionNote: "AndroidX merges only its package-scoped signature-protected DYNAMIC_RECEIVER_NOT_EXPORTED_PERMISSION; no network, storage, or helper permissions are present.",
    },
    sourceTreeSha256: sources.treeSha256,
    sourceFiles: sources.files,
    builtAtWallClock: new Date().toISOString(),
  };
  await import("node:fs/promises").then(({ writeFile }) =>
    writeFile(MANIFEST_OUTPUT, `${JSON.stringify(manifest, null, 2)}\n`, "utf8"),
  );
  console.log(`APK: ${path.relative(ROOT, APK_OUTPUT)} (${apkBytes.length} bytes, SHA-256 ${manifest.apk.sha256})`);
  console.log(`Source tree SHA-256: ${manifest.sourceTreeSha256}`);
  console.log(`Manifest: ${path.relative(ROOT, MANIFEST_OUTPUT)}`);
  console.log("APK package/minSdk/launcher/provider checks and apksigner verification passed.");
}

async function isRegularFile(file) {
  try {
    return (await stat(file)).isFile();
  } catch {
    return false;
  }
}

main().catch((error) => {
  console.error(`Compose fixture build failed: ${error.message}`);
  process.exitCode = 1;
});
