import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from "react";
import { ApiClient, ApiError } from "./api/client";
import type { Role } from "./api/types";

// The key lives in sessionStorage: it is gone when the tab closes and other
// tabs do not see it (ADR-0007).
const STORAGE_KEY = "observatory.apiKey";

interface Auth {
  client: ApiClient | null;
  // What the key may do; undefined while it is being found out. The API
  // enforces roles anyway: this only decides which actions to show.
  role: Role | undefined;
  // Checks the key against the API and keeps it. Rejects with an Error for
  // text that is not a key, and with an ApiError when the API refuses it.
  signIn(key: string): Promise<void>;
  signOut(): void;
  // A client without a key, for the public status page (ADR-0013).
  publicClient: ApiClient;
  // The signed-in key's display prefix (the 8 characters after "obs_"), to
  // tell it apart on the API keys page; null when signed out.
  keyPrefix: string | null;
}

const AuthContext = createContext<Auth | null>(null);

export function AuthProvider({
  children,
  fetchFn,
}: {
  children: ReactNode;
  fetchFn?: typeof fetch;
}) {
  const [key, setKey] = useState(() => sessionStorage.getItem(STORAGE_KEY));

  const signOut = useCallback(() => {
    sessionStorage.removeItem(STORAGE_KEY);
    setKey(null);
  }, []);

  const signIn = useCallback(
    async (candidate: string) => {
      const trimmed = candidate.trim();
      if (!/^obs_[A-Z2-7]{26}$/.test(trimmed)) {
        throw new Error("This does not look like an API key (obs_ followed by 26 characters).");
      }
      // Any key may list monitors: viewer is the lowest role.
      await new ApiClient(trimmed, fetchFn).listMonitors();
      sessionStorage.setItem(STORAGE_KEY, trimmed);
      setKey(trimmed);
    },
    [fetchFn],
  );

  const client = useMemo(() => (key ? new ApiClient(key, fetchFn) : null), [key, fetchFn]);
  const [role, setRole] = useState<Role>();

  useEffect(() => {
    setRole(undefined);
    if (!client) return;
    const controller = new AbortController();
    client.role(controller.signal).then(setRole, (error: unknown) => {
      if (error instanceof ApiError && error.status === 401) signOut();
      // Otherwise (API unreachable) no admin actions are shown; the pages
      // report the error themselves.
    });
    return () => controller.abort();
  }, [client, signOut]);

  const publicClient = useMemo(() => new ApiClient(null, fetchFn), [fetchFn]);
  const keyPrefix = key ? key.slice(4, 12) : null;
  const value = useMemo<Auth>(
    () => ({ client, role, signIn, signOut, publicClient, keyPrefix }),
    [client, role, signIn, signOut, publicClient, keyPrefix],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): Auth {
  const auth = useContext(AuthContext);
  if (!auth) throw new Error("useAuth outside AuthProvider");
  return auth;
}
