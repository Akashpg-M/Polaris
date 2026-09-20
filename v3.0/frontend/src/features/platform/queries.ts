import { useAuth } from '../auth/AuthContext';
import { useQuery } from '../../lib/query/queryClient';

export function useAuditEvents() { const { session, api } = useAuth(); return useQuery({ key: ['audit', session?.tenantId || ''], query: signal => api!.auditEvents(signal), enabled: Boolean(api), staleTime: 15_000 }); }
export function useGatewayReadiness() { const { api } = useAuth(); return useQuery({ key: ['gateway-ready'], query: signal => api!.gatewayReadiness(signal), enabled: Boolean(api), staleTime: 5_000 }); }
export function useGatewayHealth() { const { api } = useAuth(); return useQuery({ key: ['gateway-health'], query: signal => api!.gatewayHealth(signal), enabled: Boolean(api), staleTime: 5_000 }); }
export function useEngineHealth() { const { api } = useAuth(); return useQuery({ key: ['engine-health'], query: signal => api!.engineHealth(signal), enabled: Boolean(api), staleTime: 5_000 }); }
export function useEngineMetrics() { const { session, api } = useAuth(); return useQuery({ key: ['engine-metrics', session?.tenantId || ''], query: signal => api!.engineMetrics(signal), enabled: Boolean(api), staleTime: 5_000 }); }
export function useGatewayMetrics() { const { api } = useAuth(); return useQuery({ key: ['gateway-metrics'], query: signal => api!.gatewayMetrics(signal), enabled: Boolean(api), staleTime: 5_000 }); }
