import { useState } from "react";
import { ApiError } from "../api/client";
import type { Incident } from "../api/types";
import { useAuth } from "../auth";
import { formatRelative } from "../format";
import { ErrorNotice } from "./ErrorNotice";

// Acknowledgement shows who took an incident, or lets an admin take an open
// one, which stops its reminders (ADR-0023). It shows nothing for a
// resolved incident nobody acknowledged.
export function Acknowledgement({ incident, onAcknowledged }: { incident: Incident; onAcknowledged: () => void }) {
  const { client, role, signOut } = useAuth();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<ApiError>();

  if (incident.acknowledged_at) {
    return (
      <span className="muted" title={incident.acknowledged_at}>
        Acknowledged by {incident.acknowledged_by?.name ?? "a deleted key"}, {formatRelative(incident.acknowledged_at)}
      </span>
    );
  }
  if (incident.resolved_at || role !== "admin" || !client) return null;

  const acknowledge = async () => {
    setBusy(true);
    setFailure(undefined);
    try {
      await client.acknowledgeIncident(incident.id);
      onAcknowledged();
    } catch (error) {
      if (error instanceof ApiError && error.status === 401) signOut();
      // 409: it resolved meanwhile; the reload shows that.
      else if (error instanceof ApiError && error.status === 409) onAcknowledged();
      else if (error instanceof ApiError) setFailure(error);
      else throw error;
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <button
        type="button"
        className="small"
        disabled={busy}
        title="Stops reminders for this incident. Cannot be undone."
        onClick={() => void acknowledge()}
      >
        Acknowledge
      </button>
      <ErrorNotice error={failure} />
    </>
  );
}
