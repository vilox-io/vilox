import type { Device, HostServiceRoute, NetworkCaptureScope, NetworkCaptureAuthority, NetworkCaptureEnvironment, NetworkCaptureSourceTerminationRequest, NetworkSession } from "./generated/protocol";

export function capturePreparationScopes(environment: NetworkCaptureEnvironment | null): NetworkCaptureScope["kind"][] {
  if (!environment) return [];
  const scopes: NetworkCaptureScope["kind"][] = [...(environment.captureAvailable ? environment.requestedScopes : []), ...(environment.explicitProxyAvailable ? ["explicit-proxy" as const] : [])];
  return environment.hostRouteAvailable ? [...scopes, "host-route"] : scopes;
}

export function capturePreparationAvailable(environment: NetworkCaptureEnvironment | null) {
  return capturePreparationScopes(environment).length > 0;
}

export function captureHostRoutes(routes: HostServiceRoute[], workspace: string, session: NetworkSession, device?: Device) {
  if (!device || device.deviceId !== session.deviceId || !device.platformIdentityRef) return [];
  return routes.filter(route => route.workspaceId === workspace && route.deviceId === session.deviceId &&
    route.kind === "reverse" && route.state === "ready" && route.platform === device.platform &&
    route.platformIdentityRef === device.platformIdentityRef && route.bootIdentity === device.bootIdentity &&
    route.connectionGeneration === device.connectionGeneration);
}

export function captureSourceTerminationSelection(session: NetworkSession, device?: Device): NetworkCaptureSourceTerminationRequest | undefined {
  const capture = session.capture;
  if (!capture || (capture.scope.requested.kind === "host-route" || capture.scope.requested.kind === "explicit-proxy") || capture.facts.platform !== "harmony") return;
  const terminated = capture.facts.sourceTermination;
  // A continuation always targets the retired source, even after a new device preparation.
  if (terminated) return { preparationId: terminated.preparationId, connectionGeneration: terminated.connectionGeneration };
  if (!device || device.deviceId !== session.deviceId || device.platform !== "harmony" ||
    !device.preparationId || !device.connectionGeneration || !device.bootIdentity ||
    device.platformIdentityRef !== capture.scope.deviceIdentity || device.bootIdentity !== capture.scope.bootIdentity) return;
  return { preparationId: device.preparationId, connectionGeneration: device.connectionGeneration };
}

export function captureAuthorityMatches(session: NetworkSession, authority: NetworkCaptureAuthority) {
  const current = session.capture?.scope.authority;
  return !!current && current.kind === authority.kind && (authority.kind === "definition"
    ? current.definitionHash === authority.definitionHash
    : current.principalId === authority.principalId);
}

// This admits capture preparation. Engine checks each device lane before App
// input; an approved proxy listener can admit the first ordinary App request
// without prior traffic evidence. A host-route preparation additionally needs
// the exact route identity and a human scope grant, not VPN system permission.
// Manual capture is active; a frozen definition stays ready until Run borrows
// the route and attaches each attempt. Traffic and HTTPS trust stay independent.
export function captureReady(session: NetworkSession, authority: NetworkCaptureAuthority, device?: Device) {
  const capture = session.capture;
  if (!capture) return false;
  const hostRouteCapture = capture.scope.requested.kind === "host-route";
  const permissionAllowsPreparation = hostRouteCapture
    ? !!capture.scope.requested.hostRouteId && capture.facts.hostRouteId === capture.scope.requested.hostRouteId &&
      !!capture.facts.hostRouteAttachmentId && capture.facts.sourceStrength === "route-only" && capture.facts.permission === "granted" &&
      capture.grant?.approvedBy === session.owner.principalId
    : capture.facts.permission === "granted" ||
    authority.kind === "definition" && capture.facts.platform === "harmony" && capture.facts.permission === "unknown";
  const sourceReady = hostRouteCapture && authority.kind === "manual" ? capture.state === "active" : capture.state === "ready";
  return !!device && session.state === "active" && session.owner.kind === "manual" &&
    captureAuthorityMatches(session, authority) && sourceReady &&
    permissionAllowsPreparation && !capture.grantedRunId && !!capture.scopeHash &&
    capture.grant?.scopeHash === capture.scopeHash &&
      capture.scope.workspaceId === session.workspaceId && capture.scope.sessionId === session.sessionId &&
      capture.scope.deviceId === device.deviceId && capture.scope.deviceIdentity === device.platformIdentityRef &&
      capture.scope.bootIdentity === device.bootIdentity && capture.scope.connectionGeneration === device.connectionGeneration;
}
