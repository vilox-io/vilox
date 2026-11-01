export interface LabGrpcHeaders {
  begin(token: string, url: string): void;
  read(token: string): Array<string>;
  drop(token: string): void;
}
declare const headers: LabGrpcHeaders;
export default headers;
