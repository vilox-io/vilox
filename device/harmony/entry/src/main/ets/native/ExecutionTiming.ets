import systemDateTime from '@ohos.systemDateTime';

// Stage labels and preparation IDs only; native values/arguments are never
// needed to measure SDK cost. This clock is monotonic within this device.
export function executionStage(preparationId: string, stage: string): () => void {
  const started = systemDateTime.getUptime(systemDateTime.TimeType.STARTUP, false);
  return (): void => {
    const ended = systemDateTime.getUptime(systemDateTime.TimeType.STARTUP, false);
    console.info('VILOX_EXECUTION_TIMING preparationId=' + preparationId + ' stage=' + stage +
      ' start_ms=' + String(started) + ' end_ms=' + String(ended) + ' duration_ms=' + String(ended - started));
  };
}
