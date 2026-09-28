import type { Device } from './contracts.js';

export function preferredDeviceId(devices: Device[], currentId: string, savedId: string): string {
  if (currentId || savedId) return currentId || savedId;
  const available = devices.filter(device => device.platform === 'android' && device.status === 'device');
  return available.length === 1 ? available[0]!.id : '';
}
