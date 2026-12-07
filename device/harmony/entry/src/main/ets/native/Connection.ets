export interface Bootstrap {
  deviceId: string;
  preparationId: string;
  port: number;
  listenHost: string;
  systemApps: Array<string>;
  editorPort: number;
}
