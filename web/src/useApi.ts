import { useCallback, useEffect, useState } from "react";
import type { ApiClient } from "./api/client";
import { ApiError } from "./api/client";
import { useAuth } from "./auth";

export interface ApiState<T> {
  data: T | undefined;
  error: ApiError | undefined;
  loading: boolean;
  // Loads again now, e.g. after a change.
  reload(): void;
}

// useApi loads data with the signed-in client, reloads it every refreshMs
// and when deps change, and cancels requests that are no longer needed.
// A 401 means the key was revoked: it signs out.
export function useApi<T>(
  load: (client: ApiClient, signal: AbortSignal) => Promise<T>,
  deps: readonly unknown[],
  refreshMs = 30_000,
): ApiState<T> {
  const { client, signOut } = useAuth();
  const [state, setState] = useState<Omit<ApiState<T>, "reload">>({ data: undefined, error: undefined, loading: true });
  const [version, setVersion] = useState(0);
  const reload = useCallback(() => setVersion((v) => v + 1), []);

  useEffect(() => {
    if (!client) return;
    const controller = new AbortController();

    const run = async () => {
      try {
        const data = await load(client, controller.signal);
        setState({ data, error: undefined, loading: false });
      } catch (error) {
        if (controller.signal.aborted) return;
        if (error instanceof ApiError) {
          if (error.status === 401) {
            signOut();
            return;
          }
          // Keep showing the last data next to the error.
          setState((previous) => ({ ...previous, error, loading: false }));
          return;
        }
        throw error;
      }
    };

    setState((previous) => ({ ...previous, loading: true }));
    void run();
    const timer = refreshMs > 0 ? setInterval(() => void run(), refreshMs) : undefined;
    return () => {
      controller.abort();
      if (timer) clearInterval(timer);
    };
    // load is recreated on each render; deps say when it really changes.
  }, [client, signOut, refreshMs, version, ...deps]);

  return { ...state, reload };
}
