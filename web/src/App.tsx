import { Link, NavLink, Navigate, Route, Routes, useLocation } from "react-router";
import { useAuth } from "./auth";
import { SignIn } from "./components/SignIn";
import { ChannelFormPage } from "./pages/ChannelForm";
import { APIKeys } from "./pages/APIKeys";
import { Audit } from "./pages/Audit";
import { Channels } from "./pages/Channels";
import { Incidents } from "./pages/Incidents";
import { Maintenance } from "./pages/Maintenance";
import { MaintenanceFormPage } from "./pages/MaintenanceForm";
import { MonitorDetail } from "./pages/MonitorDetail";
import { MonitorFormPage } from "./pages/MonitorForm";
import { MonitorList } from "./pages/MonitorList";
import { StatusPage } from "./pages/Status";

export function App() {
  const { client, role, signOut } = useAuth();
  const { pathname } = useLocation();

  // The public status page needs no key (ADR-0013).
  if (pathname === "/status") {
    return (
      <>
        <header className="topbar">
          <span className="brand">API Observatory</span>
          {client && <Link to="/">Dashboard</Link>}
        </header>
        <main className="content">
          <StatusPage />
        </main>
      </>
    );
  }
  if (!client) return <SignIn />;

  return (
    <>
      <header className="topbar">
        <span className="brand">API Observatory</span>
        <nav>
          <NavLink to="/" end>
            Monitors
          </NavLink>
          <NavLink to="/incidents">Incidents</NavLink>
          <NavLink to="/maintenance">Maintenance</NavLink>
          {role === "admin" && <NavLink to="/channels">Channels</NavLink>}
          {role === "admin" && <NavLink to="/keys">Keys</NavLink>}
          {role === "admin" && <NavLink to="/audit">Audit</NavLink>}
          <NavLink to="/status">Status</NavLink>
        </nav>
        <button type="button" className="link" onClick={signOut}>
          Sign out
        </button>
      </header>
      <main className="content">
        <Routes>
          <Route path="/" element={<MonitorList />} />
          <Route path="/incidents" element={<Incidents />} />
          <Route path="/monitors/new" element={<MonitorFormPage />} />
          <Route path="/monitors/:id" element={<MonitorDetail />} />
          <Route path="/monitors/:id/edit" element={<MonitorFormPage />} />
          <Route path="/maintenance" element={<Maintenance />} />
          <Route path="/maintenance/new" element={<MaintenanceFormPage />} />
          <Route path="/maintenance/:id/edit" element={<MaintenanceFormPage />} />
          <Route path="/channels" element={<Channels />} />
          <Route path="/channels/new" element={<ChannelFormPage />} />
          <Route path="/channels/:id/edit" element={<ChannelFormPage />} />
          <Route path="/keys" element={<APIKeys />} />
          <Route path="/audit" element={<Audit />} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
      </main>
    </>
  );
}
