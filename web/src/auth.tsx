import { createContext, useCallback, useContext, useMemo, useState, type ReactNode } from "react";
import { ApiClient } from "./api/client";

// The key lives in sessionStorage: it is gone when the tab closes and other
// tabs do not see it (ADR-0007).
const STORAGE_KEY = "observatory.apiKey";

interface Auth {
  client: ApiClient | null;
  // Checks the key against the API and keeps it. Rejects with an Error for
  // text that is not a key, and with an ApiError when the API refuses it.
  signIn(key: string): Promise<void>;
  signOut(): void;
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

  const value = useMemo<Auth>(
    () => ({ client: key ? new ApiClient(key, fetchFn) : null, signIn, signOut }),
    [key, fetchFn, signIn, signOut],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): Auth {
  const auth = useContext(AuthContext);
  if (!auth) throw new Error("useAuth outside AuthProvider");
  return auth;
}
