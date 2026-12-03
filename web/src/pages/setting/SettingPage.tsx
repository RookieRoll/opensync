import { useCallback, useEffect, useState } from "react";
import { marked } from "marked";

import guideEn from "@/content/api-key.en.md?raw";
import guideZh from "@/content/api-key.zh-CN.md?raw";
import { useLocale } from "@/i18n";

import { applyHttps, changeApiKey, clearHttpsCertificate, getApiKeyStatus, getHttpsStatus, getSettings, updateSettings } from "@/api/settings";
import { ProgramUpdate } from "./ProgramUpdate";
import { Alert, Button, Dialog, Form, FormItem, Icon, Input, RadioGroup, Switch, Upload, confirm, focusFirstInvalid, message } from "@/ui";
import { useSession } from "@/session";
import { t } from "@/i18n";
import { parseTime } from "@/utils/utils";

interface Settings {
  task_save: number;
  timeout: number;
  source_full_scan_days: number;
}

interface HttpsStatus {
  enabled: boolean;
  configured: boolean;
  autoStart: boolean;
  port: number;
  httpPort?: number;
}

const SETTING_FIELDS = ["task_save", "timeout", "source_full_scan_days"] as const;

const FIELD_IDS: Record<string, string> = {
  task_save: "setting-task-save",
  timeout: "setting-timeout",
  source_full_scan_days: "setting-source-scan",
  port: "https-port",
  certificate: "https-cert",
};

function ApiKeyRow({ scope, title }: { scope: "general" | "execute"; title: string }) {
  const [enabled, setEnabled] = useState<boolean | null>(null);
  const [revealed, setRevealed] = useState("");
  const [busy, setBusy] = useState(false);

  const load = useCallback(async () => {
    try {
      const res = await getApiKeyStatus(scope);
      setEnabled(Boolean(res.data?.enabled));
    } catch {
      setEnabled(null);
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

  return <div className="api-key-row" aria-busy={busy}>
    <div className="row row--between"><strong>{title}</strong><div className="row">{enabled === null ? <Button icon="refresh" size="small" loading={busy} onClick={load}>{t("apiKey.reload")}</Button> : <><Switch label={title} checked={enabled} disabled={busy} onChange={checked => change(checked ? "enable" : "disable")} /><span>{t(enabled ? "notify.enabled" : "notify.disabled")}</span>{enabled ? <Button icon="refresh" size="small" loading={busy} onClick={() => change("reset")}>{t("apiKey.reset")}</Button> : null}</>}</div></div>
    <Dialog className="api-issued-dialog" open={Boolean(revealed)} title={t("apiKey.newKey")} onClose={() => setRevealed("")} footer={<><Button onClick={async () => { try { await navigator.clipboard.writeText(revealed); message.success(t("apiKey.copied")); } catch { message.error(t("apiKey.copyFailed")); } }}>{t("apiKey.copy")}</Button><Button variant="primary" onClick={() => setRevealed("")}>{t("apiKey.close")}</Button></>}>
      <Alert variant="error" title={t("apiKey.warning")} /><p>{t("apiKey.notice")}</p><code className="mono issued-key">{revealed}</code>
    </Dialog>
  </div>;
}

export default function SettingPage() {
  const { user } = useSession();
  const [settings, setSettings] = useState<Settings | null>(null);
  const [settingsErrors, setSettingsErrors] = useState<Record<string, string | undefined>>({});
  const [https, setHttps] = useState<HttpsStatus | null>(null);
  const [httpsModes, setHttpsModes] = useState({ certificate: "file", privateKey: "file" });
  const [httpsForm, setHttpsForm] = useState<{ enabled: boolean; port: number; certificate: string; privateKey: string } | null>(null);
  const [httpsErrors, setHttpsErrors] = useState<Record<string, string | undefined>>({});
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


  const saveSettings = async () => {
    if (!settings) return;
    const next: Record<string, string | undefined> = {};
    for (const key of SETTING_FIELDS) {
      const value = (settings as any)[key];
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

  const saveHttps = async () => {
    if (!httpsForm) return;
    const next: Record<string, string | undefined> = {};
    if (!Number.isInteger(httpsForm.port) || httpsForm.port <= 0 || httpsForm.port > 65535) next.port = t("https.invalidPort");
    if (httpsForm.enabled && !https?.configured && (!httpsForm.certificate || !httpsForm.privateKey)) {
      next.certificate = t("https.keyPairRequired");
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
    <div className="stack settings-workspace">
      <div className="settings-heading"><h1 className="settings-workspace__title">{t("setting.title")}</h1><span className="small muted"><Icon name="user" /> {t("setting.username")}: {user?.userName}{user?.createTime ? <span className="setting-created">{t("common.createdAt")}: {parseTime(user.createTime)}</span> : null}</span></div>

      <div className="card settings-sync-card">
        <h2 className="card__title"><Icon name="operation" />{t("setting.syncSettings")}</h2>
        {settings ? (
          <Form>
            <FormItem label={t("setting.task_save")} htmlFor="setting-task-save" error={settingsErrors.task_save} hint={t("setting.task_saveHint")}>
              <div className="setting-number"><Input
                id="setting-task-save"
                type="number"
                min={0}
                value={settings.task_save}
                invalid={Boolean(settingsErrors.task_save)}
                onChange={(event) => setSettings({ ...settings, task_save: Number(event.target.value) })}
              /><span>{t("setting.days")}</span></div>
            </FormItem>
            <FormItem label={t("setting.timeout")} htmlFor="setting-timeout" error={settingsErrors.timeout} hint={t("setting.timeoutHint")}>
              <div className="setting-number"><Input
                id="setting-timeout"
                type="number"
                min={0}
                value={settings.timeout}
                invalid={Boolean(settingsErrors.timeout)}
                onChange={(event) => setSettings({ ...settings, timeout: Number(event.target.value) })}
              /><span>{t("setting.hours")}</span></div>
            </FormItem>
            <FormItem
              label={t("setting.source_full_scan_days")}
              htmlFor="setting-source-scan"
              error={settingsErrors.source_full_scan_days}
              hint={t("setting.source_full_scan_daysHint")}
            >
              <div className="setting-number"><Input
                id="setting-source-scan"
                type="number"
                min={0}
                value={settings.source_full_scan_days}
                invalid={Boolean(settingsErrors.source_full_scan_days)}
                onChange={(event) => setSettings({ ...settings, source_full_scan_days: Number(event.target.value) })}
              /><span>{t("setting.days")}</span></div>
            </FormItem>
            <div className="setting-form-actions"><details className="setting-field-reference"><summary>{t("setting.configKeys")}</summary><dl>{SETTING_FIELDS.map(key => <div key={key}><dt>{t(`setting.${key}`)}</dt><dd><code>{key}</code></dd></div>)}</dl></details>
            <Button icon="check" variant="primary" loading={busy} onClick={saveSettings}>
              {t("setting.saveAndApply")}
            </Button></div>
          </Form>
        ) : (
          <p className="muted">{t("loading")}</p>
        )}
      </div>

      <div className="card https-card">
        <div className="setting-section-heading">
          <h2 className="card__title"><Icon name="lock" />HTTPS</h2>
          {httpsForm ? <Switch id="https-enabled" label={t("https.enable")} checked={httpsForm.enabled} onChange={checked => setHttpsForm({ ...httpsForm, enabled: checked })} /> : null}
          {httpsForm?.enabled ? <FormItem className="https-port-field" label={t("https.port")} htmlFor="https-port" error={httpsErrors.port}><Input id="https-port" type="number" min={1} max={65535} value={httpsForm.port} invalid={Boolean(httpsErrors.port)} onChange={event => setHttpsForm({ ...httpsForm, port: Number(event.target.value) })} /></FormItem> : null}
        </div>
        {https && httpsForm ? (
          <Form>
            {https.configured ? <p className="muted small">{https.enabled ? t("https.enable") : t("https.retained")}</p> : null}
            {httpsForm.enabled ? <>
              <p className="small muted">{t("https.files")}</p>
              {location.protocol === "http:" ? <p className="https-plain-http small">{t("https.plainHttp")}</p> : null}
              <div className="https-file-grid">
                {(["certificate", "privateKey"] as const).map(field => (
                  <FormItem key={field} label={t(`https.${field}`)} htmlFor={field === "certificate" ? "https-cert" : "https-key"} error={field === "certificate" ? httpsErrors.certificate : undefined}>
                    <RadioGroup value={httpsModes[field]} label={t("https.inputMode", { field: t(`https.${field}`) })} options={[{ label: t("https.uploadFile"), value: "file" }, { label: t("https.enterText"), value: "text" }]} onChange={mode => setHttpsModes({ ...httpsModes, [field]: mode })} />
                    {httpsModes[field] === "file" ? <Upload id={field === "certificate" ? "https-cert" : "https-key"} accept={field === "certificate" ? ".cer,.crt,.pem" : ".key,.pem"} label={t("https.chooseFile")} hint={t("https.fileHint", { formats: field === "certificate" ? ".cer, .crt, .pem" : ".key, .pem" })} onFile={async file => {
                      if (file.size > 256 * 1024) { message.error(t("https.contentSize")); return; }
                      const content = await file.text();
                      setHttpsForm(current => current ? { ...current, [field]: content } : current);
                    }} /> : <textarea id={field === "certificate" ? "https-cert" : "https-key"} aria-label={t(`https.${field}`)} className="ui-input ui-textarea" placeholder={t("https.pemPlaceholder")} value={httpsForm[field]} onChange={event => setHttpsForm({ ...httpsForm, [field]: event.target.value })} />}
                  </FormItem>
                ))}
              </div>
            </> : null}
            <div className="row">
              <Button icon="check" variant="primary" loading={busy} disabled={(httpsForm.enabled === https.autoStart && httpsForm.port === https.port && !httpsForm.certificate && !httpsForm.privateKey) || (httpsForm.enabled && !https.configured && (!httpsForm.certificate || !httpsForm.privateKey))} onClick={saveHttps}>{t("setting.saveAndApply")}</Button>
              {https.configured ? <Button icon="remove" variant="danger" onClick={clearCertificate}>{t("https.clear")}</Button> : null}
            </div>
          </Form>
        ) : <p className="muted">{t("loading")}</p>}
      </div>

      <div className="card api-key-card">
        <div className="row" style={{ marginBottom: 10 }}>
          <h2 className="card__title" style={{ margin: 0 }}>
            <Icon name="key" />{t("apiKey.groupTitle")}
          </h2>
          <Button variant="text" size="small" onClick={() => setGuideOpen(true)}>
            {t("apiKey.help")}
          </Button>
        </div>
        <ApiKeyRow scope="general" title={t("apiKey.title")} />
        <ApiKeyRow scope="execute" title={t("apiKey.executeTitle")} />
      </div>

      <Dialog className="api-help-dialog" open={guideOpen} title={t("apiKey.helpTitle")} onClose={() => setGuideOpen(false)}>
        <div
          className="markdown-body"
          // Static guide shipped with the bundle, not user input.
          dangerouslySetInnerHTML={{ __html: marked.parse(locale === "en" ? guideEn : guideZh) as string }}
        />
      </Dialog>

      <ProgramUpdate />

    </div>
  );
}
