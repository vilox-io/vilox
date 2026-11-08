export interface BridgeOptions {
  bridgeId: string;
  host: string;
  port: number;
  networkId: number;
  handshake: string;
}
export interface BridgeSnapshot {
  bridgeId: string;
  acknowledged: boolean;
  active: boolean;
  tunClosed: boolean;
  carrierClosed: boolean;
  producersRetired: boolean;
  packetsFromTun: number;
  packetsToTun: number;
  ack: string;
  error: string;
}
export interface PacketBridge {
  /** Duplicates tunFd synchronously; the caller always owns and closes its original FD. */
  start(tunFd: number, options: BridgeOptions): Promise<BridgeSnapshot>;
  /** Only the caller that validated the complete JSON ACK may activate packet forwarding. */
  activate(bridgeId: string): void;
  snapshot(bridgeId: string): BridgeSnapshot;
  /** -1 waits without a deadline, 0 inspects now; positive values are caller budgets. */
  wait(bridgeId: string, timeoutMs: number): Promise<BridgeSnapshot>;
  stop(bridgeId: string, timeoutMs: number): Promise<BridgeSnapshot>;
  /** Removes a joined, closed producer after the owner has retired its consumers. */
  release(bridgeId: string): void;
}
declare const bridge: PacketBridge;
export default bridge;
