import { useEffect, useState } from "react";
import { Navigate, Route, Routes, useLocation, useNavigate } from "react-router-dom";

import { AppShell } from "@/components/BrandAndHeader";
import { LocaleSelect, ThemeToggle } from "@/components/BrandAndHeader";
import { SessionProvider, useSession } from "@/session";
import { ConfirmHost, LoadingMask, ToastHost, Button } from "@/ui";
import { onPendingChange, onRequestError } from "@/api/client";
import { message } from "@/ui";
import { t, useLocale } from "@/i18n";

import IndexGate from "@/pages/IndexGate";
import LoginPage from "@/pages/LoginPage";
import JobListPage from "@/pages/home/JobListPage";
import CurrentTaskPage from "@/pages/home/CurrentTaskPage";
import TaskDetailPage from "@/pages/home/TaskDetailPage";
import EnginePage from "@/pages/engine/EnginePage";
import NotifyPage from "@/pages/notify/NotifyPage";
import SettingPage from "@/pages/setting/SettingPage";

export function BootScreen({ error, onRetry }: { error?: string; onRetry?: () => void }) {
  return (
    <div className="boot-screen">
      <div className="boot-screen__actions">
        <LocaleSelect />
        <ThemeToggle />
      </div>
      {error ? (
        <>
          <p>{t("error")}</p>
          {onRetry ? (
            <Button size="large" variant="primary" onClick={onRetry}>
              {t("retry")}
            </Button>
          ) : null}
        </>
      ) : (
        <span className="ui-spinner ui-spinner--lg" role="status" aria-label={t("loading")} />
      )}
    </div>
  );
}

function Protected({ children }: { children: React.ReactNode }) {
  const { status, user, error, reload } = useSession();
  const location = useLocation();
  const navigate = useNavigate();

  useEffect(() => {
    if (status === "ready" && !user) {
      const target = `${location.pathname}${location.search}${location.hash}`;
      navigate(`/login?redirect=${encodeURIComponent(target)}`, { replace: true });
    }
  }, [status, user, location.pathname, location.search, location.hash, navigate]);

  if (status === "loading") return <BootScreen />;
  if (status === "error") return <BootScreen error={error} onRetry={reload} />;
  if (!user) return <BootScreen />;
  return <AppShell>{children}</AppShell>;
}

function GlobalRequestHost() {
  const [pending, setPending] = useState(false);
  useEffect(() => onPendingChange(setPending), []);
  useEffect(
    () =>
      onRequestError((text) => {
        message.error(text);
      }),
    []
  );
  return <LoadingMask visible={pending} label={t("loading")} />;
}

export default function App() {
  // Remount the routed tree on a language change so every page re-reads its labels.
  const locale = useLocale();
  return (
    <SessionProvider>
      <Routes key={locale}>
        <Route path="/" element={<IndexGate />} />
        <Route path="/login" element={<LoginPage />} />
        <Route
          path="/home"
          element={
            <Protected>
              <JobListPage />
            </Protected>
          }
        />
        <Route
          path="/home/task"
          element={
            <Protected>
              <CurrentTaskPage />
            </Protected>
          }
        />
        <Route
          path="/home/task/detail"
          element={
            <Protected>
              <TaskDetailPage />
            </Protected>
          }
        />
        <Route
          path="/engine"
          element={
            <Protected>
              <EnginePage />
            </Protected>
          }
        />
        <Route
          path="/notify"
          element={
            <Protected>
              <NotifyPage />
            </Protected>
          }
        />
        <Route
          path="/setting"
          element={
            <Protected>
              <SettingPage />
            </Protected>
          }
        />
        <Route path="*" element={<Navigate to="/" replace />} />
      </Routes>
      <ToastHost />
      <ConfirmHost />
      <GlobalRequestHost />
    </SessionProvider>
  );
}
