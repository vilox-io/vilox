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
same account, UDID-registration, and certificate-trust steps. Vilox signs
the device packages locally when you prepare a device. For HarmonyOS,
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

### First install in Studio

1. On the phone, enable developer mode and USB debugging. Connect the phone
   to the Mac and approve the HDC connection.
2. Download or clone the [Vilox source](https://github.com/vilox-io/vilox/releases)
   and open its `device/harmony` folder in DevEco Studio. In **File →
   Project Structure → Signing Configs**, select **Automatically generate
   signature** for the default product. Select **Support HarmonyOS** if
   DevEco shows that option. Keep the phone connected and sign into your
   Huawei developer account through DevEco when prompted.
3. In Vilox Studio, select the phone under **Devices** and click **Prepare
   device**. In the signing dialog, select the DevEco project's root
   `build-profile.json5`. You can also open the dialog from **More device
   actions → Import HarmonyOS debug signing**.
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

`vilox device prepare --workspace WORKSPACE_ID --device-id DEVICE_ID` should print `{"ok": true}`. Common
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
| `HARMONY_HAP_INSTALL_REJECTED` | the device package manager rejected installation | read the device's reason. For a signing identity conflict, use the identity that signed the installed bundle |
| `ANDROID_EXECUTOR_SIGNATURE_MISMATCH` | the installed `dev.vilox.mobile` was signed with a different key | restore the original key or follow [Changing the Android signing key](#changing-the-android-signing-key) |

This table is not exhaustive; see [Device setup](devices.md) and the actual
error message for less common validation and tool failures.

Vilox signs locally during device preparation. Keep the private keys and
DevEco signing files on the Mac that runs Vilox.
