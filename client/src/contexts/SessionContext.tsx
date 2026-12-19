import { useCallback, useEffect, useState } from "react";
import {
  ensureAnonymousSession,
  revokeAnonymousSession,
  subscribeSessionEvents,
} from "@/services/api";
import type { AnonymousSessionMetadata } from "@/types/api";
import { SessionContext } from "./useSession";

export function SessionProvider({ children }: { children: React.ReactNode }) {
  const [session, setSession] = useState<AnonymousSessionMetadata | null>(null);
  const [initializing, setInitializing] = useState(true);
  const [ready, setReady] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  const init = useCallback(async (force = false) => {
    setInitializing(true);
    setError(null);
    try {
      const meta = await ensureAnonymousSession(force);
      setSession(meta);
      setReady(true);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Unable to initialize anonymous session");
      setReady(false);
    } finally {
      setInitializing(false);
    }
  }, []);

  useEffect(() => {
    init(false);
    return subscribeSessionEvents((msg, meta) => {
      if (meta) setSession(meta);
      if (msg) setNotice(msg);
    });
  }, [init]);

  const rotateSession = useCallback(async () => {
    await revokeAnonymousSession();
    const fresh = await ensureAnonymousSession(true);
    setSession(fresh);
    setNotice("Started a fresh anonymous session. Previous history remains isolated.");
  }, []);

  return (
    <SessionContext.Provider
      value={{
        session,
        ready,
        initializing,
        error,
        notice,
        dismissNotice: () => setNotice(null),
        retryInit: () => init(false),
        rotateSession,
      }}
    >
      {children}
    </SessionContext.Provider>
  );
}
