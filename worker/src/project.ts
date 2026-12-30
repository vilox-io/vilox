import {CollectionValidationError} from "./author-error.js";
import {checkedJSONValue} from "./json.js";
import type {Registration} from "./runtime.js";
import type {AuthorProject} from "./generated/protocol.js";
import {Ajv2020} from "ajv/dist/2020.js";
import schema from "./generated/schema.json" with {type:"json"};

const object = (value: unknown): value is Record<string,unknown> => value !== null && typeof value === "object" && !Array.isArray(value);
const text = (value: unknown): value is string => typeof value === "string" && value.trim().length > 0;
const ajv = new Ajv2020({strict:false,validateFormats:false});
ajv.addSchema(schema);
let validateProject: ReturnType<typeof ajv.compile> | undefined;
let validateOptions: ReturnType<typeof ajv.compile> | undefined;
export function validAuthorOptions(value: unknown): boolean {
  validateOptions ??= ajv.compile({$ref:schema.$id+"#/$defs/AuthorTestOptions"});
  if (!value || typeof value !== "object" || Array.isArray(value)) return false;
  const {requires: _requires, ...rest} = value as Record<string, unknown>;
  return validateOptions({...rest, requires: {}}) as boolean;
}
function invalid(): never { throw new CollectionValidationError("INVALID_PROJECT_CONFIG"); }

// The app block declares the tested application per platform: id is the
// package the device resolves, artifact is the workspace-relative or absolute
// path of the build the workspace produces. artifact accepts one string for
// every runtime kind or a per-kind object, because iOS produces a different
// artifact for simulator (.app) and physical (.ipa) devices. A malformed
// declaration fails collection instead of silently dropping freshness: the
// Engine cannot compare a build it cannot name.
function validateAppDeclaration(config: Record<string,unknown>): void {
  if (!Object.hasOwn(config,"app")) return;
  const apps = config.app;
  if (!object(apps)) invalid();
  for (const [platform, entry] of Object.entries(apps)) {
    if (!["android","ios","harmony"].includes(platform) || !object(entry)) invalid();
    if (!text(entry.id)) invalid();
    for (const key of Object.keys(entry)) {
      if (!["id","artifact","abilityName","launchType","webviewPort"].includes(key)) invalid();
    }
    const artifact = entry.artifact;
    if (artifact === undefined) continue;
    if (text(artifact)) continue;
    if (!object(artifact)) invalid();
    for (const [kind, path] of Object.entries(artifact)) {
      if (!["simulator","physical"].includes(kind) || !text(path)) invalid();
    }
  }
}

function declaredProjects(config: Record<string,unknown>): AuthorProject[] | undefined {
  if (!Object.hasOwn(config,"projects")) return;
  if (!Array.isArray(config.projects) || config.projects.length === 0) invalid();
  const names = new Set<string>();
  for (const project of config.projects) {
    validateProject ??= ajv.compile({$ref:schema.$id+"#/$defs/AuthorProject"});
    if (!validateProject(project) || !object(project) || !text(project.name) || names.has(project.name)) invalid();
    names.add(project.name);
    const ids = new Set<string>();
    const providers = project.providers as AuthorProject["providers"];
    for (const provider of providers ?? []) {
      if (ids.has(provider.id)) invalid();
      ids.add(provider.id);
    }
    if (Array.isArray(project.deviceIds) && project.deviceIds.some(id => !text(id))) invalid();
    if (object(project.use) && Object.hasOwn(project.use,"app") && !text(project.use.app)) invalid();
    JSON.stringify(project,(key,item) => {
      if (item === undefined || typeof item === "function") invalid();
      return checkedJSONValue(key,item);
    });
  }
  return config.projects as AuthorProject[];
}

// Selection happens once against the actual bundled author configuration. The
// resulting object is part of the snapshot, never a live workspace override.
export function selectProject(config: Record<string,unknown>): void {
  if (Object.hasOwn(config,"selectedProject")) throw new CollectionValidationError("RESERVED_DEFINITION_CONFIG_KEY");
  validateAppDeclaration(config);
  const projects = declaredProjects(config);
  const selection = config.projectSelection;
  const requested = Object.hasOwn(config,"projectSelection");
  delete config.projectSelection;
  let selected: AuthorProject | undefined;
  if (requested) {
    if (!text(selection)) invalid();
    selected = projects?.find(project => project.name === selection);
    if (!selected) throw new CollectionValidationError("PROJECT_NOT_FOUND");
  } else {
    selected = projects?.[0];
    if (!selected) return;
  }
  config.selectedProject = JSON.parse(JSON.stringify(selected,checkedJSONValue));
  if (selected.use?.app !== undefined) {
    const snapshot = config.workspaceSnapshot;
    if (!object(snapshot) || !object(snapshot.apps)) throw new CollectionValidationError("DEFINITION_WORKSPACE_SCOPE_MISSING");
    const apps = {...snapshot.apps,[selected.platform]:selected.use.app};
    for (const key of Object.keys(apps)) if (key.startsWith(`${selected.platform}:`)) delete apps[key];
    config.workspaceSnapshot = {...snapshot,apps};
  }
}

// Both collection and frozen attempt registration use the same defaults before
// normal finalization validates budgets, selectors, and hooks.
export function applyProjectDefaults(config: Record<string,unknown>, registrations: Registration[]): void {
  const project = config.selectedProject as AuthorProject | undefined;
  if (!project?.use) return;
  const {app: _app, ...defaults} = project.use;
  for (const registration of registrations) registration.options = {...defaults,...registration.options};
}
