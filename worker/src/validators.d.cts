import type { CheckResult } from "./generated/protocol.js";

export function validateAuthorProject(value: unknown): boolean;
export function validateAuthorTestOptions(value: unknown): boolean;
export function validateCheckResult(value: unknown): value is CheckResult;
