import { AlertTriangle } from 'lucide-react';
import { Link } from 'react-router-dom';
import { PageHeader } from '../components/ui/PageHeader';
import { useAuth } from '../features/auth/AuthContext';
import { useQuery } from '../lib/query/queryClient';

export default function ObservabilityFailures() {
  const { session, api } = useAuth();
  const query = useQuery({
    key: ['failure-summary', session?.tenantId || ''], enabled: Boolean(api), staleTime: 10_000,
    query: async signal => {
      const [failedTasks, expiredTasks, failedCommands, expiredCommands, stale, offline] = await Promise.all([
        api!.tasks({ status: 'FAILED' }, 50, '', signal), api!.tasks({ status: 'EXPIRED' }, 50, '', signal),
        api!.commands({ status: 'FAILED' }, 50, '', signal), api!.commands({ status: 'EXPIRED' }, 50, '', signal),
        api!.twins({ connectivity: 'STALE' }, 50, '', signal), api!.twins({ connectivity: 'OFFLINE' }, 50, '', signal),
      ]);
      return { tasks: [...failedTasks, ...expiredTasks], commands: [...failedCommands, ...expiredCommands], twins: [...stale, ...offline] };
    },
  });
  return <div className="page-stack">
    <PageHeader eyebrow="Actionable current records" title="Failures" description="Tenant-scoped failed and expired tasks/commands plus stale and offline twins. Results are bounded to 50 per queried state." />
    <section className="metric-grid"><article><span className="metric-icon red"><AlertTriangle/></span><div><small>Tasks</small><strong>{query.data?.tasks.length ?? '—'}</strong><p>Failed or expired</p></div></article><article><span className="metric-icon red"><AlertTriangle/></span><div><small>Commands</small><strong>{query.data?.commands.length ?? '—'}</strong><p>Failed or expired</p></div></article><article><span className="metric-icon amber"><AlertTriangle/></span><div><small>Devices</small><strong>{query.data?.twins.length ?? '—'}</strong><p>Stale or offline</p></div></article></section>
    <section className="panel"><h2>Orchestration failures</h2><div className="failure-list">{query.data?.tasks.map(item => <Link to={`/tasks/${item.task_id}`} key={item.task_id}><strong>Task · {item.status}</strong><code>{item.task_id}</code><span>{item.failure_reason || 'No failure reason returned'}</span></Link>)}{query.data?.commands.map(item => <Link to={`/commands/${item.command_id}`} key={item.command_id}><strong>Command · {item.status}</strong><code>{item.command_id}</code><span>{item.last_error || 'No failure reason returned'}</span></Link>)}</div></section>
    <section className="panel"><h2>Connectivity attention</h2><div className="failure-list">{query.data?.twins.map(item => <Link to={`/devices/${item.device_id}`} key={item.device_id}><strong>{item.connectivity.status}</strong><code>{item.device_id}</code><span>{item.connectivity.last_seen_at ? `Last seen ${new Date(item.connectivity.last_seen_at).toLocaleString()}` : 'Never connected'}</span></Link>)}</div></section>
  </div>;
}
