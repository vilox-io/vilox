import type { Device } from './contracts.js';

export function preferredDeviceId(devices: Device[], platform: Device['platform'], currentId: string, savedId: string): string {
  const matching = devices.filter(device => device.platform === platform);
  if (currentId && matching.some(device => device.id === currentId)) return currentId;
  if (savedId && matching.some(device => device.id === savedId)) return savedId;
  const available = matching.filter(device => device.status === 'device');
  return available.length === 1 ? available[0]!.id : '';
}
