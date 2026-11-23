export interface LabGrpcProxy {
  host: string;
  port: number;
  exclusionList: Array<string>;
  username?: string;
  password?: string;
}
export interface LabGrpcResponse {
  responseCode: number;
  httpVersion: string;
  requestCount: number;
  headers: Record<string, string>;
  trailers: Record<string, string>;
  body: ArrayBuffer;
}
export interface LabGrpcTransport {
  post(token: string, url: string, headers: Record<string, string>, body: ArrayBuffer,
    proxy: LabGrpcProxy, caPem: string): Promise<LabGrpcResponse>;
  cancel(token: string): void;
}
declare const transport: LabGrpcTransport;
export default transport;
