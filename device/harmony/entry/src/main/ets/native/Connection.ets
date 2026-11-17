export interface Bootstrap {
  deviceId: string;
  preparationId: string;
  harmonyCaSha256: string;
  port: number;
  listenHost: string;
  allowedApps: Array<string>;
  editorPort: number;
  editorSourceHash: string;
}
