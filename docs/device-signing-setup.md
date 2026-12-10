# Device signing setup

Running Vilox on a **physical** iOS or HarmonyOS device requires signing
material that only you can produce, because Apple and Huawei both tie a signed
app to the devices registered inside its signing profile. This page explains
what is required and how to produce it.

It is the hands-on companion to the reference in
[Device setup](devices.md); that page has the exact `device-signing.json`
format and the full error-code list. Read this first.

## What each platform requires

| Platform | Works with no setup? | What you must provide |
|---|---|---|
| Android (physical + emulator) | **Yes** | Nothing. Vilox signs the APK with its own key. |
| iOS Simulator | **Yes** | Nothing. The simulator executor is ad-hoc signed. |
| iOS physical | No | A development certificate and an exact-App-ID provisioning profile covering the device |
| HarmonyOS physical | No | DevEco-generated signing material covering the device |
| HarmonyOS emulator | **Yes** | Nothing. Huawei does not require signing for the emulator, so Vilox installs the unsigned executor directly. |

> **A note on the HarmonyOS emulator.** Huawei's own tooling does not require
> signing for the emulator or previewer — only for real devices. Vilox
> follows that platform rule: the emulator installs the unsigned executor HAPs
> as-is, with no signing material and no `device-signing.json` entry. Only a
> HarmonyOS **physical** device goes through the local re-signing preparation
> described below. If you want a zero-setup first run, use Android, the iOS
> Simulator, or the HarmonyOS emulator.

Nothing on this page is a Vilox invention. Apple and Huawei impose these
requirements on every automation tool — Appium, XCTest, and the rest face the
same account, UDID-registration, and certificate-trust steps. Vilox automates
the *signing itself* during `vilox device prepare`, and on HarmonyOS it can
also acquire the material for you (`vilox device sign-setup`, below). What it
cannot do is create an Apple or Huawei account for you or accept the
on-device trust prompt — those belong to you and the platform vendors, for
every tool.

## Android executor signing

Android executors are **release-signed by Vilox**, not by the device owner.
Every payload carries one APK signed with the Vilox Android release key, so
there is no per-device signing configuration and no Android section in
`device-signing.json`. The keystore is still publisher material: it never
enters the repository or a public payload, and losing it prevents existing
installs from accepting future executor updates.

For a development machine, create the ignored local identity once:

```sh
python3 scripts/prepare-android-signing.py
```

This writes `.toolchains/android/vilox-release.jks` and its `0600`
`signing.properties`. Both are gitignored. The release workflow instead reads
GitHub Actions secrets:

| Secret | Value |
|---|---|
| `VILOX_ANDROID_KEYSTORE_BASE64` | base64-encoded release keystore |
| `VILOX_ANDROID_KEYSTORE_PASSWORD` | keystore password |
| `VILOX_ANDROID_KEY_PASSWORD` | key password (may equal the keystore password) |

The local script prints the certificate SHA-256 fingerprint. `packaging/plugin.py`
verifies the built APK against that key and records the fingerprint in
`build-receipt.json`; a build signed by any other key is rejected.

An executor previously installed with the Android debug key cannot be
updated in place by the release-signed payload. Android reports
`ANDROID_EXECUTOR_SIGNATURE_MISMATCH` and preparation stops. Uninstall
`dev.vilox.mobile` explicitly, then prepare again:

```sh
adb uninstall dev.vilox.mobile
# or: vilox app uninstall --device DEVICE_ID --app dev.vilox.mobile
```

Vilox never uninstalls the executor automatically: that discards the package
trust decision on the user's device and must remain an explicit choice.

---

## Part 1 — iOS physical device

You need two things in place before `prepare` can sign the Runner:

1. an **Apple Development certificate** in your Keychain, and
2. a **development provisioning profile** whose App ID is exactly
   `dev.vilox.automation.xctrunner` and whose device list includes your iPhone.

### Apple account

A free Apple ID can sign apps onto your own device through Xcode's automatic
signing flow, but it does not expose the developer-portal path for creating an
explicit App ID and downloading its provisioning profile. Vilox re-signing
requires a profile whose `application-identifier` is exactly
`<team>.dev.vilox.automation.xctrunner`; a wildcard or Xcode-generated
`XC`/`iOS Team Provisioning` profile is rejected with
`IOS_SIGNING_PROFILE_APP_ID_MISMATCH`. In practice, the reliable portal path
below requires a paid Apple Developer Program account. A free account is
limited to what Xcode automatic signing can produce, which normally does not
satisfy Vilox's exact-App-ID requirement.

### Certificate

Install Xcode, open **Xcode → Settings… → Accounts**, sign in with your Apple
ID, select the account, open **Manage Certificates…**, and ensure an
**Apple Development** certificate exists (create it with **+** if not). Xcode
stores it in your Keychain. Its name — `Apple Development: Your Name
(XXXXXXXXXX)` — is the value for the `identity` field.

### Device UDID

Find the iPhone's UDID with `vilox device list` once it is plugged in and
paired, or in Xcode under **Window → Devices and Simulators** → select the
device → **Identifier**. Also enable **Settings → Privacy & Security →
Developer Mode** on the phone.

### Provisioning profile

The profile's `application-identifier` must end in
`.dev.vilox.automation.xctrunner` exactly, and its device list must include
your iPhone's UDID. More precisely, Vilox requires it to be exactly
`<your-team-id>.dev.vilox.automation.xctrunner`; a wildcard profile such as
`<team>.*` is not accepted for re-signing and fails with
`IOS_SIGNING_PROFILE_APP_ID_MISMATCH`. Xcode's "Automatically manage signing"
usually produces wildcard/team App IDs rather than this exact one, so the
reliable path is the Apple developer site:

1. <https://developer.apple.com/account/resources> → **Identifiers** → **+** →
   **App IDs** → register the bundle ID `dev.vilox.automation.xctrunner`.
2. **Devices** → **+** → register the iPhone's UDID.
3. **Profiles** → **+** → **iOS App Development** → select that App ID, your
   certificate, and your iPhone → download the `.mobileprovision`.

### On-device trust

The first time an app signed with your certificate is installed, iOS refuses
to launch it until you approve it on the device: **Settings → General → VPN &
Device Management →** your developer name → **Trust**. This prompt only
appears after the app is installed, and it is a mandatory manual step that no
tool can perform for you.

### Point Vilox at the material

`~/.vilox/device-signing.json` (create with permission `0600` if missing):

```json
{
  "ios": {
    "identity": "Apple Development: Your Name (TEAMID)",
    "profile": "/absolute/path/to/the.mobileprovision"
  }
}
```

Then `vilox device prepare --device DEVICE_ID`. Vilox verifies the profile
covers the device, re-signs a frozen copy of the Runner, and installs it. The
`IOS_SIGNING_*` failure codes are listed in [Device setup](devices.md).

---

## Part 2 — HarmonyOS physical device

### Automatic setup: `vilox device sign-setup`

Vilox can acquire the complete HarmonyOS signing chain for you. Run:

```sh
vilox device sign-setup --platform harmony
```

One browser window opens on your own machine, showing Huawei's developer
login page. Sign in with your **own real-name Huawei developer account** —
the same account you would use inside DevEco Studio. After that single
interactive step, everything else is unattended: Vilox mints the debug
keystore, applies for the debug certificate, registers every connected
device's UDID (idempotently — re-running adds new devices without disturbing
old ones), issues a debug profile covering them, downloads the `.p12`/`.cer`/
`.p7b` into `~/.vilox/harmony-signing/`, and writes
`~/.vilox/device-signing.json` so `vilox device prepare` consumes it without
further interaction.

What this means in practice:

- **You log in once.** The session is cached under `~/.vilox/harmony-signing/`
  with `0600` permissions and silently re-exchanged while Huawei accepts it.
  You only see the browser again if Huawei invalidates the session.
- **A new device is one command.** Connect it over USB (or pass
  `--udid HEX64` for a device not currently connected) and re-run
  `vilox device sign-setup --platform harmony`. The debug profile is
  re-issued to cover it; the certificate and keystore are reused.
- **Multiple machines are independent.** Each machine mints its own keystore
  locally; the account-level debug certificate is shared per team, exactly as
  when several developers share one Huawei account through DevEco.

Important caveats, stated plainly:

- **This uses Huawei's non-public, reverse-engineered AppGallery Connect
  endpoints** — the same ones DevEco Studio itself drives when you click
  "automatic signing". Huawei does not document them and can change them at
  any time. When they change, `vilox device sign-setup` fails with an
  explicit `HARMONY_AUTOSIGN_*` error; the manual DevEco path below always
  remains available as the fallback.
- **The account must be yours.** Huawei caps every account at 100 registered
  devices and a small number of debug certificates, and every registered
  device is bound to a real-name identity. Vilox cannot and does not sign for
  you centrally — no legitimate automation tool can. This is a Huawei
  platform constraint, identical to what Appium and every other tool faces.
- Only the **Test profile (APL=normal)** chain is automated, which is what
  the Vilox executor needs. Restricted-permission apps still need the manual
  path.
- The command needs `keytool` (any JDK) to mint the keystore — the same Java
  dependency the re-signing step itself already requires, described below.

If you prefer DevEco's own flow, or the automatic chain ever breaks, the
manual path below produces exactly the same files.

The manual HarmonyOS signing path produces material (`.p12` keystore, `.cer`
certificate, `.p7b` profile) through **DevEco Studio** together with
**AppGallery Connect**. Prefer `vilox device sign-setup` above when it works
for you; this section is the fallback and the reference for what the material
means.

The signing tool itself is a Java program. You need a Java runtime
(`java` on `PATH`) available when Vilox re-signs the executor. Without it,
`vilox device prepare` fails with `HARMONY_SIGNING_JAVA_UNAVAILABLE`. Install
any modern JDK. Homebrew's `openjdk` formula is keg-only, so after
`brew install openjdk` either follow its caveat and export the JDK bin
directory, or install a cask that links `java` into PATH:

```sh
export PATH="$(brew --prefix openjdk)/bin:$PATH"
# or: brew install --cask temurin
```

Following Huawei's own documentation, the manual-signing path is:

1. **Generate a key and CSR** in DevEco Studio (**Build → Generate Key and
   CSR**, or **File → Project Structure → Signing Configs**). This produces the
   `.p12` keystore and a `.csr` request file under `~/.ohos/config/`.
2. **Apply for a debug certificate** in AppGallery Connect: sign in, choose
   **Users and permissions → Certificate management → New certificate**, type
   **Debug certificate**, upload the CSR, and download the resulting `.cer`.
3. **Register the device** in AppGallery Connect so its UDID is recorded.
4. **Apply for a debug profile** (`.p7b`) for your app's bundle name, selecting
   the certificate and the registered device, and download it.

Huawei also offers **automatic signing** inside DevEco Studio, which handles a
single connected device in one step. That is convenient for debugging your own
app in DevEco, but Vilox needs the explicit `.p12`/`.cer`/`.p7b` files to sign
the executor itself, so the manual path above is the one that produces them.

### Passwords

DevEco stores the keystore passwords in its `build-profile.json5` in encrypted
form. Vilox accepts either the plaintext passwords or the encrypted hex values
copied from that file. The encrypted form is recommended because it matches
how DevEco itself stores them — you do not create a new plaintext copy. When
using the encrypted form, also set `materialDir` to `~/.ohos/config/material`.

### Point Vilox at the material

```json
{
  "harmony": {
    "storeFile": "~/.ohos/config/your-app.p12",
    "storePassword": "<plaintext or DevEco-encrypted hex>",
    "keyAlias": "debugKey",
    "keyPassword": "<plaintext or DevEco-encrypted hex>",
    "certPath": "~/.ohos/config/your-app.cer",
    "profile": "~/.ohos/config/your-app.p7b",
    "signAlg": "SHA256withECDSA",
    "materialDir": "~/.ohos/config/material"
  }
}
```

Then `vilox device prepare --device DEVICE_ID`. Vilox checks the profile is a
debug profile for exactly `dev.vilox.mobile`, that it covers the device UDID
and is unexpired, and that the `certPath` leaf certificate is exactly the
`development-certificate` embedded in the selected `.p7b`. It then signs both
executor HAPs and installs them as a pair. The `HARMONY_SIGNING_*` failure
codes are listed in
[Device setup](devices.md).

The certificate/profile pairing matters because `hap-sign-tool sign-app` does not
enforce it: the tool can report success while producing a HAP the device
rejects as an untrusted app source. If you regenerated a key and CSR in DevEco
after applying for a profile, the new `.cer` no longer matches the old `.p7b`.
Do **not** repair this by generating yet another key and CSR. In AppGallery
Connect, apply for a new debug profile for the same bundle while selecting
the same debug certificate named by `certPath`, download that `.p7b`, and use
it in `device-signing.json`.

### Signing an application under test

A HarmonyOS debug profile authorizes exactly one bundle, so the executor
profile that signs `dev.vilox.mobile` cannot sign the application you want to
test. When a run installs or freshens an application on a physical device,
Vilox signs that application with a profile registered for **its own** bundle.
Add one `.p7b` per bundle under `harmony.profiles`, reusing the same keystore,
certificate, and passwords — you only apply for additional profiles in
AppGallery Connect, never a new key:

```json
{
  "harmony": {
    "storeFile": "~/.ohos/config/your-app.p12",
    "storePassword": "<plaintext or DevEco-encrypted hex>",
    "keyAlias": "debugKey",
    "keyPassword": "<plaintext or DevEco-encrypted hex>",
    "certPath": "~/.ohos/config/your-app.cer",
    "profile": "~/.ohos/config/dev-vilox-mobile.p7b",
    "signAlg": "SHA256withECDSA",
    "materialDir": "~/.ohos/config/material",
    "profiles": {
      "dev.vilox.mobile": "~/.ohos/config/dev-vilox-mobile.p7b",
      "com.example.myapp": "~/.ohos/config/com-example-myapp.p7b"
    }
  }
}
```

The legacy single `profile` field keeps signing the executor bundle, so an
existing configuration needs no change. An entry in `profiles` wins for its
bundle; without one, installing that application on a physical device fails
with `HARMONY_SIGNING_PROFILE_NOT_CONFIGURED`. Simulators install unsigned
HAPs and never need this. Applications that already carry a signature (for
example a release-signed internal build) are installed as supplied and skip
this step entirely.

---

## Verify it worked

`vilox device prepare --device DEVICE_ID` should print `{"ok": true}`. Common
failures:

| Error | Meaning | What to do |
|---|---|---|
| `IOS_SIGNING_CONFIG_REQUIRED` / `HARMONY_SIGNING_CONFIG_REQUIRED` | `device-signing.json` missing or incomplete | fill in that platform's section |
| `IOS_SIGNING_PROFILE_DEVICE_NOT_COVERED` / `HARMONY_SIGNING_PROFILE_DEVICE_NOT_COVERED` | device UDID not in the profile | register the UDID and regenerate the profile |
| `HARMONY_SIGNING_PROFILE_BUNDLE_MISMATCH` | profile is not for exactly `dev.vilox.mobile` | regenerate the `.p7b` for the executor bundle |
| `HARMONY_SIGNING_CERT_PROFILE_MISMATCH` | `certPath` leaf certificate differs from the profile's embedded `development-certificate` | in AppGallery Connect, apply for a new debug profile for that bundle using the same debug certificate; do not generate a new key and CSR in DevEco |
| `HARMONY_SIGNING_PROFILE_NOT_CONFIGURED` | the application under test has no per-bundle `.p7b` in `harmony.profiles` | apply for a debug profile for that application's bundle in AppGallery Connect and name it under `harmony.profiles` |
| `HARMONY_SIGNING_PROFILE_EXPIRED` | profile out of date | regenerate it |
| `HARMONY_SIGNING_KEYSTORE_PASSWORD_INVALID` / `HARMONY_SIGNING_KEY_PASSWORD_INVALID` | wrong password | re-check plaintext vs encrypted form and `materialDir` |
| `HARMONY_HAP_INSTALL_REJECTED` | a bundle signed under a different identity is already installed | uninstall it explicitly, then re-prepare |
| `ANDROID_EXECUTOR_SIGNATURE_MISMATCH` | the installed `dev.vilox.mobile` was signed with a different key | uninstall `dev.vilox.mobile` explicitly, then prepare again |

This table is not exhaustive; see [Device setup](devices.md) and the actual
error message for less common validation and tool failures.

## What Vilox does and does not do for you

Vilox **does** the signing itself during `prepare` — you never run a signing
command, and your private keys never leave your machine or enter the
repository, the payload, or any upload.

Vilox **does not** — and cannot — create an Apple or Huawei developer account
or accept the on-device trust prompt. On HarmonyOS it does register devices
and generate the provisioning material for you once you have logged into your
own account (`vilox device sign-setup`); on iOS those steps remain yours,
exactly as they are for every other mobile automation tool.
