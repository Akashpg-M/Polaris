import type { DeviceCommandEnvelope } from '../../types/domain';

export function isDeviceCommandEnvelope(value: unknown): value is DeviceCommandEnvelope {
  const item = value as Partial<DeviceCommandEnvelope>;
  return Boolean(item && item.frame_type === 'COMMAND' && item.command_id && item.command_type && item.device_id && item.tenant_id && item.task_id && item.created_at && item.expires_at && item.correlation_id && item.causation_id && Number.isSafeInteger(item.sequence_number) && item.sequence_number! > 0 && Number.isSafeInteger(item.schema_version) && item.schema_version! > 0 && item.payload && typeof item.payload === 'object');
}
