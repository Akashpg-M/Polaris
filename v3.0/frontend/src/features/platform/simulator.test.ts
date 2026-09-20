import { describe, expect, it } from 'vitest';
import { serializeProtobufTelemetry } from '../../types/polaris';
import { isDeviceCommandEnvelope } from './simulator';

describe('Phase 4 device protocol', () => {
  it('encodes long identities without a fixed-buffer overflow', () => {
    const frame = serializeProtobufTelemetry({ id: 'vehicle-'.repeat(40), tenantId: 'tenant-'.repeat(30), type: 4, status: 1, lat: 12.9, lon: 77.5, velocityMps: 2, headingDeg: 90, energyPercent: 80, timestamp: 1_700_000_000_000, deviceBootId: 'boot-'.repeat(30), sequenceNumber: 9, bootStartedAt: 1_699_999_000_000, observedAt: 1_700_000_000_000 });
    expect(frame.byteLength).toBeGreaterThan(600);
    expect(frame[0]).toBe(10);
  });
  it('accepts only complete command envelopes', () => {
    expect(isDeviceCommandEnvelope({ frame_type:'COMMAND', command_id:'c', command_type:'STOP', schema_version:1, tenant_id:'t', device_id:'d', task_id:'task', sequence_number:1, created_at:'now', expires_at:'later', correlation_id:'x', causation_id:'y', payload:{} })).toBe(true);
    expect(isDeviceCommandEnvelope({ frame_type:'COMMAND', command_id:'c', sequence_number:0 })).toBe(false);
  });
});
