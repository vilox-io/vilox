export interface Bootstrap {
  deviceId: string;
  preparationId: string;
  port: number;
  listenHost: string;
  allowedApps: Array<string>;
  editorPort: number;
  editorSourceHash: string;
}
