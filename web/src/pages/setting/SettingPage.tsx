import { useCallback, useEffect, useState } from "react";
import { marked } from "marked";

import guideEn from "@/content/api-key.en.md?raw";
import guideZh from "@/content/api-key.zh-CN.md?raw";
import { useLocale } from "@/i18n";

import { applyHttps, changeApiKey, clearHttpsCertificate, getApiKeyStatus, getHttpsStatus, getSettings, updateSettings } from "@/api/settings";
import { putUser } from "@/api/user";
import { ProgramUpdate } from "./ProgramUpdate";
import { Alert, Button, Dialog, Form, FormItem, Input, Select, Switch, Tag, Upload, confirm, focusFirstInvalid, message } from "@/ui";
import { useSession } from "@/session";
import { t } from "@/i18n";

interface Settings {
  task_save: number;
  timeout: number;
  aliyun_auth_server: string;
  source_full_scan_days: number;
  anonymous_stats: boolean;
}

interface HttpsStatus {
  enabled: boolean;
  configured: boolean;
  autoStart: boolean;
  port: number;
  httpPort?: number;
}

const SETTING_FIELDS = ["task_save", "timeout", "source_full_scan_days", "aliyun_auth_server"] as const;

const FIELD_IDS: Record<string, string> = {
  task_save: "setting-task-save",
  timeout: "setting-timeout",
  source_full_scan_days: "setting-source-scan",
  aliyun_auth_server: "setting-aliyun-auth",
  userName: "setting-username",
  oldPasswd: "setting-old-passwd",
  passwd: "setting-passwd",
  passwd2: "setting-passwd2",
  port: "https-port",
};

function ApiKeyRow({ scope, title }: { scope: "general" | "exec"; title: string }) {
  const [enabled, setEnabled] = useState(false);
  const [revealed, setRevealed] = useState("");
  const [busy, setBusy] = useState(false);

  const load = useCallback(async () => {
    try {
      const res = await getApiKeyStatus(scope);
      setEnabled(Boolean(res.data?.enabled));
    } catch {
      /* reported globally */
    }
  }, [scope]);

  useEffect(() => {
    void load();
  }, [load]);

  const change = async (action: "enable" | "reset" | "disable") => {
    if (action === "disable") {
      const ok = await confirm({ title: t("apiKey.disableTitle"), message: t("apiKey.confirmHint"), danger: true, confirmText: t("common.confirm"), cancelText: t("common.cancel") });
      if (!ok) return;
    }
    if (action === "reset") {
      const ok = await confirm({ title: t("apiKey.resetTitle"), message: t("apiKey.confirmHint"), confirmText: t("common.confirm"), cancelText: t("common.cancel") });
      if (!ok) return;
    }
    setBusy(true);
    try {
      const res = await changeApiKey(action, scope);
      setEnabled(Boolean(res.data?.enabled));
      // The server only returns the plaintext key once.
      setRevealed(String(res.data?.key ?? ""));
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="card">
      <div className="row row--between">
        <strong>{title}</strong>
        <Tag variant={enabled ? "success" : "info"}>{enabled ? t("common.enabled") : t("common.disabled")}</Tag>
      </div>
      <p className="muted small">{t("apiKey.warning")}</p>
      <div className="row">
        {enabled ? (
          <>
            <Button size="small" loading={busy} onClick={() => change("reset")}>
              {t("apiKey.reset")}
            </Button>
            <Button size="small" variant="danger" loading={busy} onClick={() => change("disable")}>
              {t("common.disabled")}
            </Button>
          </>
        ) : (
          <Button size="small" variant="primary" loading={busy} onClick={() => change("enable")}>
            {t("apiKey.enable")}
          </Button>
        )}
      </div>
      {revealed ? (
        <Alert variant="warning" title={t("apiKey.newKey")}>
          <div className="row">
            <code className="mono">{revealed}</code>
            <Button
              size="small"
              onClick={() => {
                void navigator.clipboard?.writeText(revealed);
                message.success(t("apiKey.copied"));
              }}
            >
              {t("apiKey.copy")}
            </Button>
          </div>
          <p className="small">{t("apiKey.notice")}</p>
        </Alert>
      ) : null}
    </div>
  );
}

export default function SettingPage() {
  const { user, setUser } = useSession();
  const [settings, setSettings] = useState<Settings | null>(null);
  const [settingsErrors, setSettingsErrors] = useState<Record<string, string | undefined>>({});
  const [https, setHttps] = useState<HttpsStatus | null>(null);
  const [httpsForm, setHttpsForm] = useState<{ enabled: boolean; port: number; certificate: string; privateKey: string } | null>(null);
  const [httpsErrors, setHttpsErrors] = useState<Record<string, string | undefined>>({});
  const [account, setAccount] = useState({ userName: "", oldPasswd: "", passwd: "", passwd2: "" });
  const [accountErrors, setAccountErrors] = useState<Record<string, string | undefined>>({});
  const [passwordDialog, setPasswordDialog] = useState(false);
  const [guideOpen, setGuideOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const locale = useLocale();

  const loadSettings = useCallback(async () => {
    try {
      const res = await getSettings();
      setSettings(res.data as Settings);
    } catch {
      /* reported globally */
    }
  }, []);

  const loadHttps = useCallback(async () => {
    try {
      const res = await getHttpsStatus();
      const data = (res.data as HttpsStatus) ?? null;
      setHttps(data);
      setHttpsForm({ enabled: Boolean(data?.autoStart), port: data?.port ?? 8025, certificate: "", privateKey: "" });
    } catch {
      /* reported globally */
    }
  }, []);

  useEffect(() => {
    void loadSettings();
    void loadHttps();
  }, [loadSettings, loadHttps]);

  useEffect(() => {
    setAccount({ userName: String(user?.userName ?? ""), oldPasswd: "", passwd: "", passwd2: "" });
  }, [user]);

  const saveSettings = async () => {
    if (!settings) return;
    const next: Record<string, string | undefined> = {};
    for (const key of SETTING_FIELDS) {
      const value = (settings as any)[key];
      if (key === "aliyun_auth_server") {
        if (value && !/^https?:\/\/[^\s]+$/i.test(String(value))) next[key] = t("engine.addressRule");
        continue;
      }
      if (value === null || value === undefined || Number(value) < 0 || !Number.isFinite(Number(value))) {
        next[key] = t("home.nonNegativeInt");
      }
    }
    setSettingsErrors(next);
    if (Object.keys(next).length) {
      focusFirstInvalid(FIELD_IDS, next);
      return;
    }
    setBusy(true);
    try {
      await updateSettings(settings as unknown as Record<string, unknown>);
      // Re-read the server values so the form shows what actually got applied.
      await loadSettings();
      message.success(t("setting.saved"));
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  const saveAccount = async () => {
    const next: Record<string, string | undefined> = {};
    if (!account.userName.trim()) next.userName = t("user.userNameRule");
    setAccountErrors(next);
    if (Object.keys(next).length) {
      focusFirstInvalid(FIELD_IDS, next);
      return;
    }
    if (account.userName.trim() === String(user?.userName ?? "")) return;
    setBusy(true);
    try {
      const res = await putUser({ userName: account.userName.trim() });
      setUser(res.data as any);
      message.success(t("user.success"));
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  const savePassword = async () => {
    const next: Record<string, string | undefined> = {};
    if (!account.oldPasswd) next.oldPasswd = t("user.oldPasswdRule");
    if (!account.passwd) next.passwd = t("user.newPasswdRule");
    if (!account.passwd2) next.passwd2 = t("user.newPasswd2Rule");
    else if (account.passwd2 !== account.passwd) next.passwd2 = t("user.newPasswd2Error");
    setAccountErrors(next);
    if (Object.keys(next).length) {
      focusFirstInvalid(FIELD_IDS, next);
      return;
    }
    setBusy(true);
    try {
      await putUser({ oldPasswd: account.oldPasswd, passwd: account.passwd });
      message.success(t("user.success"));
      setPasswordDialog(false);
      setAccount({ ...account, oldPasswd: "", passwd: "", passwd2: "" });
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  const saveHttps = async () => {
    if (!httpsForm) return;
    const next: Record<string, string | undefined> = {};
    if (!Number.isInteger(httpsForm.port) || httpsForm.port <= 0 || httpsForm.port > 65535) next.port = t("https.invalidPort");
    if (httpsForm.enabled && !https?.configured && (!httpsForm.certificate || !httpsForm.privateKey)) {
      next.certificate = t("https.invalidPort");
    }
    setHttpsErrors(next);
    if (Object.keys(next).length) {
      focusFirstInvalid(FIELD_IDS, next);
      return;
    }
    setBusy(true);
    try {
      await applyHttps({
        enabled: httpsForm.enabled,
        port: httpsForm.port,
        ...(httpsForm.certificate ? { certificate: httpsForm.certificate, privateKey: httpsForm.privateKey } : {}),
      });
      await loadHttps();
      message.success(t("common.success"));
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  const clearCertificate = async () => {
    const ok = await confirm({ title: t("https.clearConfirm"), message: t("https.disableHint"), danger: true, confirmText: t("common.confirm"), cancelText: t("common.cancel") });
    if (!ok) return;
    try {
      await clearHttpsCertificate();
      await loadHttps();
      message.success(t("https.cleared"));
    } catch {
      /* reported globally */
    }
  };

  return (
    <div className="stack">
      <div className="card">
        <h1 className="card__title">{t("setting.title")}</h1>
      </div>

      <div className="card">
        <h2 className="card__title">{t("setting.username")}</h2>
        <Form>
          <FormItem label={t("setting.username")} htmlFor="setting-username" error={accountErrors.userName}>
            <div className="row">
              <Input
                id="setting-username"
                name="username"
                autoComplete="username"
                value={account.userName}
                invalid={Boolean(accountErrors.userName)}
                onChange={(event) => setAccount({ ...account, userName: event.target.value })}
              />
              <Button variant="primary" loading={busy} onClick={saveAccount}>
                {t("common.save")}
              </Button>
              <Button onClick={() => setPasswordDialog(true)}>{t("header.setPwd")}</Button>
            </div>
          </FormItem>
        </Form>
      </div>

      <div className="card">
        <h2 className="card__title">{t("setting.syncSettings")}</h2>
        {settings ? (
          <Form>
            <FormItem label={t("setting.task_save")} htmlFor="setting-task-save" error={settingsErrors.task_save} hint={t("setting.task_saveHint")}>
              <Input
                id="setting-task-save"
                type="number"
                min={0}
                value={settings.task_save}
                invalid={Boolean(settingsErrors.task_save)}
                onChange={(event) => setSettings({ ...settings, task_save: Number(event.target.value) })}
              />
            </FormItem>
            <FormItem label={t("setting.timeout")} htmlFor="setting-timeout" error={settingsErrors.timeout} hint={t("setting.timeoutHint")}>
              <Input
                id="setting-timeout"
                type="number"
                min={0}
                value={settings.timeout}
                invalid={Boolean(settingsErrors.timeout)}
                onChange={(event) => setSettings({ ...settings, timeout: Number(event.target.value) })}
              />
            </FormItem>
            <FormItem
              label={t("setting.source_full_scan_days")}
              htmlFor="setting-source-scan"
              error={settingsErrors.source_full_scan_days}
              hint={t("setting.source_full_scan_daysHint")}
            >
              <Input
                id="setting-source-scan"
                type="number"
                min={0}
                value={settings.source_full_scan_days}
                invalid={Boolean(settingsErrors.source_full_scan_days)}
                onChange={(event) => setSettings({ ...settings, source_full_scan_days: Number(event.target.value) })}
              />
            </FormItem>
            <FormItem label={t("setting.aliyun_auth_server")} htmlFor="setting-aliyun-auth" error={settingsErrors.aliyun_auth_server}>
              <Input
                id="setting-aliyun-auth"
                value={settings.aliyun_auth_server}
                invalid={Boolean(settingsErrors.aliyun_auth_server)}
                onChange={(event) => setSettings({ ...settings, aliyun_auth_server: event.target.value })}
              />
            </FormItem>
            <FormItem label={t("setting.anonymous_stats")} htmlFor="setting-anonymous-stats" hint={t("setting.statsHint")}>
              <Switch
                id="setting-anonymous-stats"
                label={t("setting.anonymous_stats")}
                checked={Boolean(settings.anonymous_stats)}
                onChange={(checked) => setSettings({ ...settings, anonymous_stats: checked })}
              />
            </FormItem>
            <Button variant="primary" loading={busy} onClick={saveSettings}>
              {t("setting.saveAndApply")}
            </Button>
          </Form>
        ) : (
          <p className="muted">{t("loading")}</p>
        )}
      </div>

      <div className="card">
        <h2 className="card__title">{t("https.setting")}</h2>
        {https ? (
          <>
            <p className="muted small">
              {https.enabled ? t("https.enable") : t("https.inactive")}
              {https.configured ? ` · ${t("https.retained")}` : ""}
              {https.port ? ` · ${https.port}` : ""}
            </p>
            {httpsForm ? (
              <Form>
                <FormItem label={t("https.enable")} htmlFor="https-enabled">
                  <Switch id="https-enabled" label={t("https.enable")} checked={httpsForm.enabled} onChange={(checked) => setHttpsForm({ ...httpsForm, enabled: checked })} />
                </FormItem>
                <FormItem label={t("https.port")} htmlFor="https-port" error={httpsErrors.port}>
                  <Input
                    id="https-port"
                    type="number"
                    min={1}
                    value={httpsForm.port}
                    invalid={Boolean(httpsErrors.port)}
                    onChange={(event) => setHttpsForm({ ...httpsForm, port: Number(event.target.value) })}
                  />
                </FormItem>
                <FormItem label={t("https.certificate")} htmlFor="https-cert" error={httpsErrors.certificate} hint={t("https.fileHint")}>
                  <textarea
                    id="https-cert"
                    className="ui-input ui-textarea"
                    placeholder={t("https.pemPlaceholder")}
                    value={httpsForm.certificate}
                    onChange={(event) => setHttpsForm({ ...httpsForm, certificate: event.target.value })}
                  />
                </FormItem>
                <FormItem label={t("https.privateKey")} htmlFor="https-key">
                  <textarea
                    id="https-key"
                    className="ui-input ui-textarea"
                    placeholder={t("https.pemPlaceholder")}
                    value={httpsForm.privateKey}
                    onChange={(event) => setHttpsForm({ ...httpsForm, privateKey: event.target.value })}
                  />
                </FormItem>
                <div className="row">
                  <Button variant="primary" loading={busy} onClick={saveHttps}>
                    {t("common.save")}
                  </Button>
                  <Button variant="danger" onClick={clearCertificate}>
                    {t("https.clear")}
                  </Button>
                </div>
              </Form>
            ) : null}
          </>
        ) : (
          <p className="muted">{t("loading")}</p>
        )}
      </div>

      <div className="card">
        <div className="row row--between" style={{ marginBottom: 10 }}>
          <h2 className="card__title" style={{ margin: 0 }}>
            {t("apiKey.groupTitle")}
          </h2>
          <Button size="small" onClick={() => setGuideOpen(true)}>
            {t("apiKey.help")}
          </Button>
        </div>
        <ApiKeyRow scope="general" title={t("apiKey.title")} />
        <ApiKeyRow scope="exec" title={t("apiKey.executeTitle")} />
      </div>

      <Dialog open={guideOpen} title={t("apiKey.helpTitle")} onClose={() => setGuideOpen(false)} size="lg" footer={<Button onClick={() => setGuideOpen(false)}>{t("apiKey.close")}</Button>}>
        <div
          className="markdown-body"
          // Static guide shipped with the bundle, not user input.
          dangerouslySetInnerHTML={{ __html: marked.parse(locale === "en" ? guideEn : guideZh) as string }}
        />
      </Dialog>

      <ProgramUpdate />

      <Dialog
        open={passwordDialog}
        title={t("header.setPwd")}
        onClose={() => setPasswordDialog(false)}
        size="sm"
        footer={
          <>
            <Button onClick={() => setPasswordDialog(false)}>{t("common.cancel")}</Button>
            <Button variant="primary" loading={busy} onClick={savePassword}>
              {t("common.save")}
            </Button>
          </>
        }
      >
        <Form>
          <FormItem label={t("user.oldPasswdLabel")} htmlFor="setting-old-passwd" required error={accountErrors.oldPasswd}>
            <Input
              id="setting-old-passwd"
              type="password"
              name="current-password"
              autoComplete="current-password"
              value={account.oldPasswd}
              invalid={Boolean(accountErrors.oldPasswd)}
              onChange={(event) => setAccount({ ...account, oldPasswd: event.target.value })}
            />
          </FormItem>
          <FormItem label={t("user.newPasswdLabel")} htmlFor="setting-passwd" required error={accountErrors.passwd}>
            <Input
              id="setting-passwd"
              type="password"
              name="new-password"
              autoComplete="new-password"
              value={account.passwd}
              invalid={Boolean(accountErrors.passwd)}
              onChange={(event) => setAccount({ ...account, passwd: event.target.value })}
            />
          </FormItem>
          <FormItem label={t("user.newPasswd2Label")} htmlFor="setting-passwd2" required error={accountErrors.passwd2}>
            <Input
              id="setting-passwd2"
              type="password"
              name="new-password2"
              autoComplete="new-password"
              value={account.passwd2}
              invalid={Boolean(accountErrors.passwd2)}
              onChange={(event) => setAccount({ ...account, passwd2: event.target.value })}
            />
          </FormItem>
        </Form>
      </Dialog>
    </div>
  );
}
