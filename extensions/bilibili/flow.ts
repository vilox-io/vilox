/** Stable JSON contract for the optional `vilox-bilibili` `flow decode` command. */
export type JSONValue = null | boolean | number | string | JSONValue[] | { [key: string]: JSONValue }
export type DetailStatus = 'decoded' | 'partial' | 'unsupported' | 'error'
export type SectionKind = 'metadata' | 'grpc' | 'neuron' | 'moss' | 'advertising'
export interface DetailError { code: string; message: string }
export interface FlowSection {
  id: string
  kind: SectionKind
  title: string
  status: DetailStatus
  evidenceIds?: string[]
  data?: { [key: string]: JSONValue }
  error?: DetailError
}
export interface FlowDetails {
  schemaVersion: 1
  flowId: string
  status: DetailStatus
  sections: FlowSection[]
}
export interface FlowDecodeInput<Flow> {
  context?: { descriptorBase64: string; source: { kind: 'bsr' | 'bapis' | 'desc'; reference: string; sha256: string; endpoint?: string; owners?: string[]; commit?: string; moduleCommits?: Record<string,string>; failedModules?: Record<string,string> }; complete: true }
  flow: Flow
  payloads: Record<string, string>
  descriptorBase64?: string
  requestMessageType?: string
  responseMessageType?: string
  neuronQuery?: { eventId: string; extendedFields?: Record<string, string> }
}
