import { useState, type FormEvent } from "react";
import { ApiError } from "../api/client";
import type { APIKey, CreatedAPIKey, Role } from "../api/types";
import { useAuth } from "../auth";
import { ErrorNotice } from "../components/ErrorNotice";
import { byteLength, formatDateTime, formatRelative } from "../format";
import { useApi } from "../useApi";

// The API's limit on a key name (ADR-0006), in bytes.
export const MAX_KEY_NAME = 120;

export function validKeyName(name: string): boolean {
  const trimmed = name.trim();
  return trimmed !== "" && byteLength(trimmed) <= MAX_KEY_NAME;
}

// APIKeys lists, creates and revokes API keys (ADR-0006). It is admin only,
// as is the API behind it. A new key is shown once, right after creation;
// afterwards only its prefix is known.
export function APIKeys() {
  const { client, signOut, keyPrefix } = useAuth();
  const keys = useApi((c, signal) => c.listAPIKeys(signal), []);
  const [name, setName] = useState("");
  const [role, setRole] = useState<Role>("viewer");
  const [nameError, setNameError] = useState<string>();
  const [created, setCreated] = useState<CreatedAPIKey>();
  const [copied, setCopied] = useState(false);
  const [actionError, setActionError] = useState<ApiError>();
  const [busy, setBusy] = useState(false);

  const handle = (error: unknown) => {
    if (error instanceof ApiError && error.status === 401) signOut();
    else if (error instanceof ApiError) setActionError(error);
    else throw error;
  };

  const create = async (event: FormEvent) => {
    event.preventDefault();
    if (!validKeyName(name)) {
      setNameError(`Required, at most ${MAX_KEY_NAME} bytes.`);
      return;
    }
    setNameError(undefined);
    setActionError(undefined);
    setBusy(true);
    try {
      setCreated(await client!.createAPIKey({ name: name.trim(), role }));
      setCopied(false);
      setName("");
      keys.reload();
    } catch (error) {
      handle(error);
    } finally {
      setBusy(false);
    }
  };

  const copy = async () => {
    if (!created) return;
    // The clipboard API exists only on https and localhost; elsewhere the
    // key is selected with one click instead.
    try {
      await navigator.clipboard.writeText(created.key);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  };

  const revoke = async (key: APIKey) => {
    const own = key.prefix === keyPrefix;
    const warning = own
      ? `Revoke "${key.name}"? This dashboard signs in with it, so you will be signed out.`
      : `Revoke "${key.name}"? Requests with it are refused from now on. This cannot be undone.`;
    if (!window.confirm(warning)) return;
    setActionError(undefined);
    try {
      await client!.deleteAPIKey(key.id);
      if (own) signOut();
      else keys.reload();
    } catch (error) {
      handle(error);
    }
  };

  return (
    <section>
      <header className="detail-header">
        <h2>API keys</h2>
      </header>
      <p className="muted">
        Viewer keys can look; admin keys can also change monitors, channels, maintenance windows and keys. The last admin
        key cannot be revoked.
      </p>

      <form className="form key-form" onSubmit={(event) => void create(event)} noValidate>
        <div className="row">
          <div className="field">
            <label htmlFor="key-name">Name</label>
            <input
              id="key-name"
              value={name}
              placeholder="ci"
              aria-invalid={nameError ? true : undefined}
              aria-describedby={nameError ? "key-name-error" : undefined}
              onChange={(event) => setName(event.target.value)}
            />
            {nameError && (
              <p className="error field-error" id="key-name-error">
                {nameError}
              </p>
            )}
          </div>
          <div className="field">
            <label htmlFor="key-role">Role</label>
            <select id="key-role" value={role} onChange={(event) => setRole(event.target.value as Role)}>
              <option value="viewer">Viewer</option>
              <option value="admin">Admin</option>
            </select>
          </div>
        </div>
        <div>
          <button type="submit" className="primary" disabled={busy}>
            Create key
          </button>
        </div>
      </form>

      {created && (
        <div className="created-key" role="status">
          <p>
            Key <strong>{created.name}</strong> created. Copy it now: it is shown only once.
          </p>
          <div className="row">
            <code className="mono">{created.key}</code>
            <button type="button" disabled={!navigator.clipboard} onClick={() => void copy()}>
              {copied ? "Copied" : "Copy"}
            </button>
            <button type="button" className="link" onClick={() => setCreated(undefined)}>
              Done
            </button>
          </div>
        </div>
      )}

      <ErrorNotice error={keys.error} />
      <ErrorNotice error={actionError} />
      {keys.loading && !keys.data && <p className="muted">Loading…</p>}
      {keys.data && keys.data.length > 0 && (
        <table>
          <thead>
            <tr>
              <th>Name</th>
              <th>Role</th>
              <th>Key</th>
              <th>Created</th>
              <th>Last used</th>
              <th>Actions</th>
            </tr>
          </thead>
          <tbody>
            {keys.data.map((key) => (
              <tr key={key.id}>
                <td>
                  {key.name}
                  {key.prefix === keyPrefix && <span className="muted"> · this dashboard</span>}
                </td>
                <td>{key.role === "admin" ? "Admin" : "Viewer"}</td>
                <td className="mono">obs_{key.prefix}…</td>
                <td className="nowrap">{formatDateTime(key.created_at)}</td>
                <td className="nowrap">
                  {key.last_used_at ? formatRelative(key.last_used_at) : <span className="muted">Never</span>}
                </td>
                <td>
                  <button type="button" className="link danger" onClick={() => void revoke(key)}>
                    Revoke
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </section>
  );
}
