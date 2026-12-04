import { useCallback, useEffect, useState } from "react";

import { getSettings, updateSettings } from "@/api/settings";
import { Button, Form, FormItem, Icon, Input, focusFirstInvalid, message } from "@/ui";
import { useSession } from "@/session";
import { t } from "@/i18n";
import { parseTime } from "@/utils/utils";

interface Settings {
  task_save: number;
  timeout: number;
  source_full_scan_days: number;
}

const SETTING_FIELDS = ["task_save", "timeout", "source_full_scan_days"] as const;
const FIELD_IDS: Record<string, string> = {
  task_save: "setting-task-save",
  timeout: "setting-timeout",
  source_full_scan_days: "setting-source-scan",
};

export default function SettingPage() {
  const { user } = useSession();
  const [settings, setSettings] = useState<Settings | null>(null);
  const [settingsErrors, setSettingsErrors] = useState<Record<string, string | undefined>>({});
  const [busy, setBusy] = useState(false);

  const loadSettings = useCallback(async () => {
    try {
      const res = await getSettings();
      setSettings(res.data as Settings);
    } catch {
      /* reported globally */
    }
  }, []);

  useEffect(() => {
    void loadSettings();
  }, [loadSettings]);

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

  return (
    <div className="stack settings-workspace">
      <div className="settings-heading page-heading"><div><h1 className="settings-workspace__title">{t("setting.title")}</h1><p>{t("design.settingsHint")}</p></div><span className="small muted" title={user?.createTime ? `${t("common.createdAt")}: ${parseTime(user.createTime)}` : undefined}>{t("setting.username")}: {user?.userName}</span></div>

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
            <div className="setting-form-actions">
            <Button icon="check" variant="primary" loading={busy} onClick={saveSettings}>
              {t("design.saveSettings")}
            </Button></div>
          </Form>
        ) : (
          <p className="muted">{t("loading")}</p>
        )}
      </div>

    </div>
  );
}
