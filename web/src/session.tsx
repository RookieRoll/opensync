import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from "react";
import { useNavigate } from "react-router-dom";

import { getUser } from "@/api/user";
import { onSessionExpired } from "@/api/client";
import { confirm } from "@/ui";
import { t } from "@/i18n";

export interface SessionUser {
  id: number;
  userName: string;
  [key: string]: unknown;
}

type Status = "loading" | "ready" | "error";

interface SessionValue {
  user: SessionUser | null;
  status: Status;
  error: string;
  reload: () => void;
  setUser: (user: SessionUser | null) => void;
}

const SessionContext = createContext<SessionValue | null>(null);

export function SessionProvider({ children }: { children: ReactNode }) {
  const [user, setUser] = useState<SessionUser | null>(null);
  const [status, setStatus] = useState<Status>("loading");
  const [error, setError] = useState("");
  const [nonce, setNonce] = useState(0);
  const navigate = useNavigate();

  const reload = useCallback(() => setNonce((value) => value + 1), []);

  useEffect(() => {
    const controller = new AbortController();
    setStatus("loading");
    setError("");
    getUser(controller.signal)
      .then((res) => {
        if (controller.signal.aborted) return;
        setUser((res.data as SessionUser) ?? null);
        setStatus("ready");
      })
      .catch((err) => {
        if (controller.signal.aborted) return;
        // A rejected session is a normal signed-out state; anything else is a load failure.
        if (err?.code === 401) {
          setUser(null);
          setStatus("ready");
          return;
        }
        setUser(null);
        setStatus("error");
        setError(String(err?.message ?? err));
      });
    return () => controller.abort();
  }, [nonce]);

  useEffect(() => {
    return onSessionExpired(() => {
      setUser(null);
      const current = `${window.location.hash.slice(1) || "/home"}`;
      const target = `/login?redirect=${encodeURIComponent(current)}`;
      if (current.startsWith("/login")) {
        return;
      }
      void confirm({
        title: t("common.tips"),
        message: t("network.loginExpiredMessage"),
        confirmText: t("network.relogin"),
        cancelText: t("common.cancel"),
      }).then((ok) => {
        if (ok) {
          navigate(target, { replace: true });
        }
      });
    });
  }, [navigate]);

  const value = useMemo<SessionValue>(
    () => ({ user, status, error, reload, setUser }),
    [user, status, error, reload]
  );

  return <SessionContext.Provider value={value}>{children}</SessionContext.Provider>;
}

export function useSession(): SessionValue {
  const value = useContext(SessionContext);
  if (!value) {
    throw new Error("useSession must be used inside SessionProvider");
  }
  return value;
}
