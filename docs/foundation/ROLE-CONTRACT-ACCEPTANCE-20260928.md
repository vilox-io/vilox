# Semantic role contract (2026-09-28)

`Selector.role` matches normalized element semantics, not a suffix guess or the presence of an editable flag. Role names remain Vela's public vocabulary (`textbox`, `text`, `button`, and so on); native platform context is explicit.

| Platform | Native type | Normalized role |
| --- | --- | --- |
| Android | Known `EditText` classes | `textbox` |
| Android | Known `TextView` classes | `text`, or `textbox` only when native `editable` is true |
| iOS | `TextField`, `SecureTextField`, `SearchField`, `TextView` | `textbox` |
| iOS | `StaticText` | `text` |
| iOS | Native `CheckBox` | `checkbox` |
| Harmony | Exact `TextInput`, `TextArea`, `Search` types | `textbox` |
| Harmony | Exact `Text`, `StaticText` types | `text` |

Other roles are mapped only for enumerated native types in `packages/device/src/roles.ts`. Unrecognized types stay unmapped, even when native editability is reported; the native `editable` fact is still retained. Role, editability, enabled state, and password state are separate facts. A role does not grant permission to mutate an element. Actual WDA source emits native type/value/rawValue data but does not emit `isEditable`; WDA and the legacy Bridge therefore use known native `TextField`, `SearchField`, and `TextView` types as an input-capability fallback only when editability is absent. This fallback is not a semantic-role permission and does not apply to unknown types. Explicit read-only, disabled, or password state still blocks input actions; iOS simulator fill continues to require one unique accessibility identifier and rejects before clear/fill dispatch when the target is read-only, disabled, or secure. XCTest native absence queries use the same role mapping, including `XCUIElementTypeCheckBox` as spelled in `vendor/WebDriverAgent/WebDriverAgentLib/Utilities/FBElementTypeTransformer.m`.

Password values, descriptions, hints, and placeholders are redacted from normalized elements and published native trees. Secure state is inherited while traversing Android JSON/XML, WDA, and the legacy iOS Runner trees, including through ancestors without geometry; siblings retain their native state. Android XML redaction parses and validates the document, and malformed JSON/XML is reported rather than replaced with an apparently valid empty tree. Fill and focused typing reject a protected descendant before mutation dispatch. iOS native absence queries classify candidates with the same platform role map; secure-field fallback may use its native type but does not guess missing identity or read a secure value.

Focused regressions cover Portal `isEditable`/`isFocused` aliases and Android no-dispatch guards, Android raw/normalized JSON and XML parity, numeric password flags, WDA/legacy Bridge multiline fallback, iOS `CheckBox` normalization/native absence agreement, secure ancestry, ordinary siblings, and no-dispatch behavior. Repository checks are `npm run check`, `npm run build:ts`, and the focused Android/iOS/Harmony test files; final logs are saved under `../work/vela-enterprise-goal/roles/`. Parent-owned Android/iOS Demo input validation and independent review are separate. Harmony device acceptance remains pending; this contract does not claim device validation.
