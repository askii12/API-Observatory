import { useState } from "react";
import { Link } from "react-router";
import { ApiError } from "../api/client";
import type { ChannelTestResult, ChannelType, NotificationChannel } from "../api/types";
import { useAuth } from "../auth";
import { ErrorNotice } from "../components/ErrorNotice";
import { useApi } from "../useApi";
import { CHANNEL_TYPES } from "./ChannelForm";

function channelTypeLabel(type: ChannelType): string {
  return CHANNEL_TYPES.find((t) => t.value === type)?.label ?? type;
}

// Notification channels are admin-only, reads included (ADR-0006): their
// URLs often embed tokens. A viewer reaching this page sees the API's 403.
export function Channels() {
  const { client, signOut } = useAuth();
  const channels = useApi((c, signal) => c.listChannels(signal), []);
  const [results, setResults] = useState<Record<string, ChannelTestResult | "sending">>({});
  const [actionError, setActionError] = useState<ApiError>();

  const handle = (error: unknown) => {
    if (error instanceof ApiError && error.status === 401) signOut();
    else if (error instanceof ApiError) setActionError(error);
    else throw error;
  };

  const test = async (channel: NotificationChannel) => {
    setActionError(undefined);
    setResults((previous) => ({ ...previous, [channel.id]: "sending" }));
    try {
      const result = await client!.testChannel(channel.id);
      setResults((previous) => ({ ...previous, [channel.id]: result }));
    } catch (error) {
      setResults(({ [channel.id]: _, ...rest }) => rest);
      handle(error);
    }
  };

  const remove = async (channel: NotificationChannel) => {
    if (!window.confirm(`Delete "${channel.name}"? Its queued notifications are deleted too. This cannot be undone.`)) return;
    setActionError(undefined);
    try {
      await client!.deleteChannel(channel.id);
      channels.reload();
    } catch (error) {
      handle(error);
    }
  };

  return (
    <section>
      <header className="detail-header">
        <h2>Notification channels</h2>
        <div className="toolbar">
          <Link className="button primary" to="/channels/new">
            New channel
          </Link>
        </div>
      </header>
      <p className="muted">Every enabled channel (a signed webhook, a Slack channel or email) is told when a monitor opens or resolves an incident: every incident, or with tags only those of monitors with any of them.</p>
      <ErrorNotice error={channels.error} />
      <ErrorNotice error={actionError} />
      {channels.loading && !channels.data && <p className="muted">Loading…</p>}
      {channels.data && channels.data.length === 0 && <p className="muted">No channels yet.</p>}
      {channels.data && channels.data.length > 0 && (
        <table>
          <thead>
            <tr>
              <th>Name</th>
              <th>Type</th>
              <th>Destination</th>
              <th>Incidents</th>
              <th>Status</th>
              <th>Actions</th>
            </tr>
          </thead>
          <tbody>
            {channels.data.map((channel) => (
              <tr key={channel.id}>
                <td>{channel.name}</td>
                <td>{channelTypeLabel(channel.type)}</td>
                <td className="url">{channel.type === "email" ? (channel.recipients ?? []).join(", ") : channel.url}</td>
                <td>
                  {channel.tags.length === 0 ? (
                    <span className="muted">All</span>
                  ) : (
                    <span className="tags">
                      {channel.tags.map((tag) => (
                        <Link key={tag} className="tag" to={`/?${new URLSearchParams({ tag })}`} title="Monitors with this tag">
                          {tag}
                        </Link>
                      ))}
                    </span>
                  )}
                </td>
                <td>{channel.enabled ? "Enabled" : <span className="muted">Disabled</span>}</td>
                <td>
                  <div className="row-actions">
                    <Link to={`/channels/${channel.id}/edit`}>Edit</Link>
                    <button
                      type="button"
                      className="link"
                      disabled={results[channel.id] === "sending"}
                      onClick={() => void test(channel)}
                    >
                      Send test
                    </button>
                    <button type="button" className="link danger" onClick={() => void remove(channel)}>
                      Delete
                    </button>
                  </div>
                  <TestResult result={results[channel.id]} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </section>
  );
}

function TestResult({ result }: { result: ChannelTestResult | "sending" | undefined }) {
  if (result === undefined) return null;
  if (result === "sending") return <p className="muted test-result">Sending…</p>;
  if (result.delivered) return <p className="ok-text test-result">Delivered.</p>;
  return (
    <p className="error-text test-result" role="status">
      Not delivered
      {result.status_code !== undefined && `: the receiver answered ${result.status_code}`}
      {result.error && `: ${result.error}`}
    </p>
  );
}
