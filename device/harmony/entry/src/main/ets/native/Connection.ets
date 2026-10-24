export interface Bootstrap {
  deviceId: string;
  controllerBinding: string;
  port: number;
  listenHost: string;
  allowedApps: Array<string>;
  harmonyUiTestBackend: string;
}
