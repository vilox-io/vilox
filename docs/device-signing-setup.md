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
| Android (physical + emulator) | **Yes** | Android SDK Build Tools and JDK 17. Vilox creates the local signing identity the first time you prepare a device. |
| iOS Simulator | **Yes** | Nothing. The simulator executor is ad-hoc signed. |
| iOS physical | No | A development certificate and an exact-App-ID provisioning profile covering the device |
| HarmonyOS physical | No | Debug signing material covering the device — automated with `vilox device sign-setup`, or generated in DevEco Studio |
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
same account, UDID-registration, and certificate-trust steps. Vilox signs
the device packages locally when you prepare a device. For HarmonyOS,
acquire the material automatically with `vilox device sign-setup`, or
generate the debug signing configuration in DevEco Studio and import it
from the Vilox device page.

## Android executor signing

GitHub releases include an unsigned Android executor APK. On first prepare,
Vilox uses `keytool` from the local JDK and `apksigner` from Android SDK Build
Tools to create a local signing identity and sign a copy of the APK. The
same identity signs subsequent versions for in-place upgrades on that device.
Keep `~/.vilox/android/identity` when migrating the Engine to another Mac.
Vilox also accepts an explicitly selected Android keystore in
`~/.vilox/device-signing.json`.

### Changing the Android signing key

When you upgrade from the publisher-signed v0.0.8 APK to a locally signed
v0.0.9 APK, Android rejects the in-place update. A different debug key or
a new Mac can also trigger `ANDROID_EXECUTOR_SIGNATURE_MISMATCH`, even at
the same version. Vilox leaves the installed `dev.vilox.mobile` in place.

If you have the original signing identity, restore it and prepare again to
keep the app's data and permissions. To switch keys, **manually uninstall
`dev.vilox.mobile` only if you accept losing its data and permissions for
the current Android user**. You may need to grant permissions again.

Copy the commands from the `reason` field of the failed prepare response.
They already target the selected workspace and device. To use the examples
below, set `VILOX_WORKSPACE` to the `workspaceId` from `vilox workspace list`
and `DEVICE_ID` to the target's `deviceId` from `vilox device list`.
Verify both IDs and keep the same Android user selected.

```sh
vilox app uninstall --workspace "$VILOX_WORKSPACE" --device-id "$DEVICE_ID" --app-id dev.vilox.mobile
```

After the uninstall succeeds, prepare the same device with the bundled APK.

```sh
vilox device prepare --workspace "$VILOX_WORKSPACE" --device-id "$DEVICE_ID"
```

---

## Part 1 — iOS physical device

You need two things in place before `prepare` can sign the Runner:

1. an **Apple Development certificate** in your Keychain, and
2. a **development provisioning profile** for an explicit Runner Bundle ID
   registered to your team, with your iPhone in the device list.

### Apple account

The developer portal workflow below requires an Apple Developer Program
account. If you use a profile produced by Xcode, check that it authorizes
the exact App ID. Vilox rejects wildcard App IDs with
`IOS_SIGNING_PROFILE_APP_ID_MISMATCH`.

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

Register an explicit Bundle ID such as `com.example.vilox.automation.xctrunner`,
using your own organization prefix. The profile's `application-identifier`
contains your team prefix followed by that Bundle ID. Vilox reads the Bundle
ID from the profile and uses it for the Runner. Keep the same Bundle ID and
team when renewing the profile or upgrading the Runner.

1. <https://developer.apple.com/account/resources> → **Identifiers** → **+** →
   **App IDs** → register your Runner Bundle ID.
2. **Devices** → **+** → register the iPhone's UDID.
3. **Profiles** → **+** → **iOS App Development** → select that App ID, your
   certificate, and your iPhone → download the `.mobileprovision`.

### On-device trust

If iOS reports an untrusted developer after installation, open **Settings →
General → VPN & Device Management**, select your developer name, and tap
**Trust** on the device.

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

### Automated setup with `vilox device sign-setup`

The CLI can acquire the whole chain in one step. Connect the phone over HDC
and run:

```sh
vilox device sign-setup --platform harmony
```

A browser window opens once for the login to your Huawei account. The session
is cached in `~/.vilox/harmony-signing/`, so later runs normally need no
browser at all. Everything after the login is unattended. The command uses
Huawei's AppGallery Connect APIs to mint a reusable debug keystore and CSR
with `keytool` (taken from DevEco Studio's bundled runtime or your PATH;
missing entirely it fails with `HARMONY_AUTOSIGN_KEYTOOL_UNAVAILABLE`),
ensure the matching debug certificate exists in your account, register the
device UDIDs, issue a fresh debug profile for the bundle that covers every
registered device, and download the material. The server-side profile record
is deleted once the file is downloaded, so the profile will not appear in
AppGallery Connect afterwards. Vilox signs with the downloaded `.p7b`, which
is unaffected.

Concurrent setup commands on this Mac run in sequence. Before requesting a
certificate, Vilox saves the keystore and its password together in a private
account directory under `~/.vilox/harmony-signing/` (directories `0700`, files
`0600`). An interrupted setup can reuse this pair. Existing keystores keep
their paths. Vilox adopts a password from the previous shared selection only
when the path matches and the password opens that keystore.

After verifying the downloaded certificate and profile, Vilox updates
`harmony` in `~/.vilox/device-signing.json` (`0600`). The active store's
profiles are in `harmony.profiles`. Switching accounts saves the outgoing
map in `harmony.profilesByStore` for use when that store is selected again.
Other sections such as `ios` are preserved. Dedicated executor and application
imports still take precedence over this shared selection.

Useful variations:

- `--udid HEX64` registers devices explicitly, repeatable. Without
  `--no-discover`, UDIDs of phones connected over HDC are discovered
  automatically and merged in. With no connected device and no `--udid`, the
  command stops with `INVALID_REQUEST` before contacting Huawei.
- `--no-discover` skips the HDC scan, for example when the phone is not
  plugged into this Mac.
- `--bundle com.example.myapp` issues the profile for an application under
  test instead of the executor bundle `dev.vilox.mobile`. It lands in
  `harmony.profiles` under that bundle name.
- Re-run the command after connecting a new phone. The profile is re-issued
  to cover the account's full registered device set, so the new device
  becomes installable without losing the old ones.

This path does not use DevEco Studio's signing UI and needs no downloaded
executor project. The Studio import flow below remains for operators who
already manage their keys in DevEco, and the manual section after it covers
AppGallery Connect's web UI.

### First install in Studio

1. On the phone, enable developer mode and USB debugging. Connect the phone
   to the Mac and approve the HDC connection.
2. Select the phone in **Devices → Prepare device**. In the signing dialog,
   choose **Download executor project**. Unzip `vilox-harmony.zip` and open
   the `harmony` folder in DevEco Studio. In **File →
   Project Structure → Signing Configs**, select **Automatically generate
   signature** for the default product. Select **Support HarmonyOS** if
   DevEco shows that option. Keep the phone connected and sign into your
   Huawei developer account through DevEco when prompted.
3. Return to the signing dialog and select the DevEco project’s root
   `build-profile.json5`. You can also open the dialog from **More device
   actions → Import executor signing**.
4. Vilox checks the profile for `dev.vilox.mobile`, verifies that it covers
   the selected phone, and checks that the local key can sign. It then signs
   and installs the `entry` and `entry_test` HAPs included in the Vilox
   release. The source project is only needed to generate the signing
   configuration. You can skip building it.

Keep the same signing identity for in-place updates. Vilox uses the saved
configuration to sign later HAP versions. Re-import when you renew the
profile or add a phone. The simulator uses the unsigned HAPs directly.
An already signed app under test can be installed as supplied and can use a
different signing identity.

For an unsigned app, register its bundle in the workspace. In **Devices → More
→ Import app signing**, check the displayed bundle and select the
`build-profile.json5` generated by DevEco for that app. Vilox validates the
profile against the bundle, phone and certificate. The next install uses that
app’s own key and profile. Keep the signing materials on this Mac.

### Manual signing configuration

DevEco Studio and AppGallery Connect can also generate the three files
individually when you manage your development keys yourself.

The signing tool runs on Java. Vilox uses the Java runtime bundled with
DevEco Studio when available at its standard macOS installation path. If
you use a standalone SDK and signing material, install a JDK. Homebrew's
`openjdk` formula is keg-only, so after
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

DevEco's automatic signing writes these files and selects them in
`build-profile.json5`. Studio reads that configuration directly.

### Passwords

DevEco stores the keystore passwords in its `build-profile.json5` in encrypted
form. Vilox accepts either the plaintext passwords or the encrypted hex values
copied from that file. The encrypted form is recommended because it matches
how DevEco itself stores them — you do not create a new plaintext copy. When
using the encrypted form, also set `materialDir` to `~/.ohos/config/material`.

### Where Vilox reads HarmonyOS signing material

Vilox uses three distinct local sources. All of them stay on the Mac that runs
the Engine and should be private to that user.

1. `~/.vilox/harmony-runner-signing.json` is the executor identity imported
   through Studio. It is independent from applications under test and is used
   first when Vilox signs the two executor HAPs for `dev.vilox.mobile`.
2. `~/.vilox/harmony-signing/<bundle>.json` is the preferred complete identity
   for one application under test. The file name must be the bundle name plus
   `.json`, and its `profile` must authorize that same bundle.
3. Automatic signing writes shared keys and certificates to
   `~/.vilox/device-signing.json`. The `harmony.profiles` map selects the
   exact bundle when a dedicated document is absent.

The executor stays independent even when an application under test reuses the
same keystore or certificate. Do not copy a `dev.vilox.mobile` profile into an
application document: HarmonyOS debug profiles authorize exactly one bundle,
so the application needs a `.p7b` issued for its own bundle name.

A complete per-application document has the same fields as the global
`harmony` object, but no `profiles` map:

```json
{
  "storeFile": "/absolute/path/to/your-app.p12",
  "storePassword": "<plaintext or DevEco-encrypted hex>",
  "keyAlias": "debugKey",
  "keyPassword": "<plaintext or DevEco-encrypted hex>",
  "certPath": "/absolute/path/to/your-app.cer",
  "profile": "/absolute/path/to/that-bundle.p7b",
  "signAlg": "SHA256withECDSA",
  "materialDir": "/absolute/path/to/material"
}
```

Shared signing material uses this format:

```json
{
  "harmony": {
    "storeFile": "/absolute/path/to/your-app.p12",
    "storePassword": "<plaintext or DevEco-encrypted hex>",
    "keyAlias": "debugKey",
    "keyPassword": "<plaintext or DevEco-encrypted hex>",
    "certPath": "/absolute/path/to/your-app.cer",
    "signAlg": "SHA256withECDSA",
    "materialDir": "/absolute/path/to/material",
    "profiles": {
      "dev.vilox.mobile": "/absolute/path/to/dev-vilox-mobile.p7b",
      "com.example.myapp": "/absolute/path/to/com-example-myapp.p7b"
    }
  }
}
```

Then `vilox device prepare --device DEVICE_ID`. Vilox checks the profile is a
debug profile for exactly the bundle being signed, that it covers the device
UDID and is unexpired, and that the `certPath` leaf certificate is exactly the
`development-certificate` embedded in the selected `.p7b`. It then signs both
executor HAPs and installs them as a pair. The `HARMONY_SIGNING_*` failure
codes are listed in
[Device setup](devices.md).

The certificate/profile pairing matters because `hap-sign-tool sign-app` does
not enforce it: the tool can report success while producing a HAP the device
rejects as an untrusted app source. This mismatch is created and detected on
the Mac before installation. Uninstalling the old app on the device does not
repair it. If you regenerated a key and CSR in DevEco after applying for a
profile, the new `.cer` no longer matches the old `.p7b`. Do **not** repair
this by generating yet another key and CSR. In AppGallery Connect, apply for
a new debug profile for the same bundle while selecting the same debug
certificate named by `certPath`, download that `.p7b`, and update the
executor document, the bundle's `<bundle>.json`, or the shared
`harmony.profiles` entry that applies to it.

### Signing an application under test

When a run installs or freshens an unsigned application on a physical device,
Vilox first looks for `~/.vilox/harmony-signing/<bundle>.json`. Create that
file when the application needs a complete independent identity, for example
when it uses a different certificate or keystore from the executor. If it is
absent, the shared `harmony` object is read and `profiles[bundle]`
selects the application's `.p7b` while the surrounding keystore, certificate,
and passwords are reused. Without either source, installation fails with
`HARMONY_SIGNING_PROFILE_NOT_CONFIGURED`. Simulators install unsigned HAPs and
never need this. Applications that already carry a signature, such as a
release-signed internal build, are installed as supplied and skip this step.

---

## Verify it worked

`vilox device prepare --workspace WORKSPACE_ID --device-id DEVICE_ID` should print `{"ok": true}`. Common
failures:

| Error | Meaning | What to do |
|---|---|---|
| `IOS_SIGNING_CONFIG_REQUIRED` / `HARMONY_SIGNING_CONFIG_REQUIRED` | the applicable signing document is missing or incomplete | for HarmonyOS, check `~/.vilox/harmony-runner-signing.json`, `~/.vilox/harmony-signing/<bundle>.json`, then the global `harmony` section as applicable |
| `IOS_SIGNING_PROFILE_DEVICE_NOT_COVERED` / `HARMONY_SIGNING_PROFILE_DEVICE_NOT_COVERED` | device UDID not in the profile | register the UDID and regenerate the profile |
| `HARMONY_SIGNING_PROFILE_BUNDLE_MISMATCH` | profile is not for exactly `dev.vilox.mobile` | regenerate the `.p7b` for the executor bundle |
| `HARMONY_SIGNING_CERT_PROFILE_MISMATCH` | `certPath` leaf certificate differs from the profile's embedded `development-certificate` | in AppGallery Connect, apply for a new debug profile for that bundle using the same debug certificate; do not generate a new key and CSR in DevEco |
| `HARMONY_SIGNING_PROFILE_NOT_CONFIGURED` | the application under test has no per-bundle `.p7b` in its `<bundle>.json` or the fallback `harmony.profiles` | apply for a debug profile for that application's bundle in AppGallery Connect and configure it in the applicable document |
| `HARMONY_SIGNING_PROFILE_EXPIRED` | profile out of date | regenerate it |
| `HARMONY_SIGNING_KEYSTORE_PASSWORD_INVALID` / `HARMONY_SIGNING_KEY_PASSWORD_INVALID` | wrong password | re-check plaintext vs encrypted form and `materialDir` |
| `HARMONY_HAP_INSTALL_REJECTED` | the device package manager rejected installation | read the device's reason. For a signing identity conflict, use the identity that signed the installed bundle |
| `ANDROID_EXECUTOR_SIGNATURE_MISMATCH` | the installed `dev.vilox.mobile` was signed with a different key | restore the original key or follow [Changing the Android signing key](#changing-the-android-signing-key) |

This table is not exhaustive; see [Device setup](devices.md) and the actual
error message for less common validation and tool failures.

Vilox signs locally during device preparation. Keep the private keys and
DevEco signing files on the Mac that runs Vilox.
