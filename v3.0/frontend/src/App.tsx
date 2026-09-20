import { BrowserRouter, Route, Routes } from 'react-router-dom';
import { lazy, Suspense, type ReactNode } from 'react';
import { AppShell } from './components/layout/AppShell';
import { PageLoader } from './components/ui/States';
import { AccessPage } from './features/auth/AccessPage';
import { AuthProvider, useAuth } from './features/auth/AuthContext';
import { DashboardProvider } from './features/dashboard/DashboardContext';
import { ProjectProvider } from './features/projects/ProjectContext';
import { QueryProvider } from './lib/query/queryClient';
import { can, type Permission } from './lib/permissions';
const DeviceDetail = lazy(() => import('./pages/DeviceDetail'));
const Devices = lazy(() => import('./pages/Devices'));
const FleetMap = lazy(() => import('./pages/FleetMap'));
const NotFound = lazy(() => import('./pages/NotFound'));
const Overview = lazy(() => import('./pages/Overview'));
const ProjectDetail = lazy(() => import('./pages/ProjectDetail'));
const Projects = lazy(() => import('./pages/Projects'));
const Twins = lazy(() => import('./pages/Twins'));
const Tasks = lazy(() => import('./pages/Tasks'));
const CreateTask = lazy(() => import('./pages/CreateTask'));
const TaskDetail = lazy(() => import('./pages/TaskDetail'));
const Commands = lazy(() => import('./pages/Commands'));
const CommandDetail = lazy(() => import('./pages/CommandDetail'));
const OperationsActivity = lazy(() => import('./pages/OperationsActivity'));
const MobilityOverview = lazy(() => import('./pages/MobilityOverview'));
const NearbySearch = lazy(() => import('./pages/NearbySearch'));
const RouteExplorer = lazy(() => import('./pages/RouteExplorer'));
const MobilityTraffic = lazy(() => import('./pages/MobilityTraffic'));
const MobilityDiagnostics = lazy(() => import('./pages/MobilityDiagnostics'));
const MobilityExperimental = lazy(() => import('./pages/MobilityExperimental'));
const RegistryTenants = lazy(() => import('./pages/RegistryTenants'));
const RegistryProjects = lazy(() => import('./pages/RegistryProjects'));
const RegisterDevice = lazy(() => import('./pages/RegisterDevice'));
const RegistryDevice = lazy(() => import('./pages/RegistryDevice'));
const RegistryCapabilities = lazy(() => import('./pages/RegistryCapabilities'));
const RegistryCredentials = lazy(() => import('./pages/RegistryCredentials'));
const ObservabilityHealth = lazy(() => import('./pages/ObservabilityHealth'));
const ObservabilityMetrics = lazy(() => import('./pages/ObservabilityMetrics'));
const ObservabilityFailures = lazy(() => import('./pages/ObservabilityFailures'));
const ObservabilityAudit = lazy(() => import('./pages/ObservabilityAudit'));
const ObservabilityEvents = lazy(() => import('./pages/ObservabilityEvents'));
const DeveloperArchitecture = lazy(() => import('./pages/DeveloperArchitecture'));
const DeveloperTrace = lazy(() => import('./pages/DeveloperTrace'));
const DeveloperSimulator = lazy(() => import('./pages/DeveloperSimulator'));

function Require({ permission, children }: { permission: Permission; children: ReactNode }) { const { session } = useAuth(); return session && can(session.role, permission) ? children : <div className="page-state error-state"><strong>Access denied</strong><span>Your selected operator role does not include this responsibility.</span></div>; }

function AuthenticatedApp() {
  const { session } = useAuth();
  if (!session) return <AccessPage />;

  return (
    <ProjectProvider key={session.tenantId}>
      <DashboardProvider>
        <AppShell>
          <Suspense fallback={<PageLoader label="Loading workspace" />}><Routes>
            <Route path="/" element={<Overview />} />
            <Route path="/devices" element={<Devices />} />
            <Route path="/devices/:deviceId" element={<DeviceDetail />} />
            <Route path="/fleet/map" element={<FleetMap />} />
            <Route path="/twins" element={<Twins />} />
            <Route path="/projects" element={<Projects />} />
            <Route path="/projects/:projectId" element={<ProjectDetail />} />
            <Route path="/tasks" element={<Tasks />} />
            <Route path="/tasks/new" element={<CreateTask />} />
            <Route path="/tasks/:taskId" element={<TaskDetail />} />
            <Route path="/commands" element={<Commands />} />
            <Route path="/commands/:commandId" element={<CommandDetail />} />
            <Route path="/operations/activity" element={<OperationsActivity />} />
            <Route path="/mobility" element={<MobilityOverview />} />
            <Route path="/mobility/nearby" element={<NearbySearch />} />
            <Route path="/mobility/routes" element={<RouteExplorer />} />
            <Route path="/mobility/traffic" element={<MobilityTraffic />} />
            <Route path="/mobility/diagnostics" element={<MobilityDiagnostics />} />
            <Route path="/mobility/experimental" element={<MobilityExperimental />} />
            <Route path="/registry/tenants" element={<Require permission="manageRegistry"><RegistryTenants /></Require>} />
            <Route path="/registry/projects" element={<Require permission="manageRegistry"><RegistryProjects /></Require>} />
            <Route path="/registry/devices/new" element={<Require permission="manageRegistry"><RegisterDevice /></Require>} />
            <Route path="/registry/devices/:deviceId" element={<Require permission="manageRegistry"><RegistryDevice /></Require>} />
            <Route path="/registry/capabilities" element={<Require permission="manageRegistry"><RegistryCapabilities /></Require>} />
            <Route path="/registry/credentials" element={<Require permission="manageRegistry"><RegistryCredentials /></Require>} />
            <Route path="/observability/health" element={<ObservabilityHealth />} />
            <Route path="/observability/metrics" element={<ObservabilityMetrics />} />
            <Route path="/observability/failures" element={<ObservabilityFailures />} />
            <Route path="/observability/audit" element={<Require permission="viewAudit"><ObservabilityAudit /></Require>} />
            <Route path="/observability/events" element={<ObservabilityEvents />} />
            <Route path="/developer/architecture" element={<DeveloperArchitecture />} />
            <Route path="/developer/trace" element={<DeveloperTrace />} />
            <Route path="/developer/simulator" element={<Require permission="manageRegistry"><DeveloperSimulator /></Require>} />
            <Route path="*" element={<NotFound />} />
          </Routes></Suspense>
        </AppShell>
      </DashboardProvider>
    </ProjectProvider>
  );
}

export default function App() {
  return (
    <BrowserRouter>
      <QueryProvider>
        <AuthProvider>
          <AuthenticatedApp />
        </AuthProvider>
      </QueryProvider>
    </BrowserRouter>
  );
}
