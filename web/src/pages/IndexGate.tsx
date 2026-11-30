import { useEffect } from "react";
import { useNavigate } from "react-router-dom";

import { BootScreen } from "@/App";
import { useSession } from "@/session";

/**
 * Cold-start entry (#/). The frozen app verified the session here before
 * replacing the location, so a deep link still resolves after the check.
 */
export default function IndexGate() {
  const { status, user, error, reload } = useSession();
  const navigate = useNavigate();

  useEffect(() => {
    if (status !== "ready") return;
    navigate(user ? "/home" : "/login", { replace: true });
  }, [status, user, navigate]);

  return <BootScreen error={status === "error" ? error : undefined} onRetry={reload} />;
}
