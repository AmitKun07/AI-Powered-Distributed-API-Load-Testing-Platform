import { createContext, useContext } from "react";
import type { AnonymousSessionMetadata } from "@/types/api";

export type SessionContextValue = {
  session: AnonymousSessionMetadata | null;
  ready: boolean;
  initializing: boolean;
  error: string | null;
  notice: string | null;
  dismissNotice: () => void;
  retryInit: () => void;
  rotateSession: () => Promise<void>;
};

export const SessionContext = createContext<SessionContextValue | null>(null);

export function useSession(): SessionContextValue {
  const ctx = useContext(SessionContext);
  if (!ctx) {
    throw new Error("useSession must be used inside SessionProvider");
  }
  return ctx;
}
