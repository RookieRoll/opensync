import { useCallback, useEffect, useState } from "react";

import { delNotify, getNotifyList, postAddNotify, postTestNotify, putEditNotify, putEnableNotify } from "@/api/notify";
import notifyMethod, { notifyMethodKeys } from "@/utils/notifyMethod";
import { Button, Dialog, Form, FormItem, Icon, Input, Select, Switch, Tag, Textarea, confirm, focusFirstInvalid, message } from "@/ui";
import { t } from "@/i18n";

interface NotifyRow {
  id?: number;
  enable: number;
  method: number;
  onlyFailed: number;
  remark: string;
  params: string | Record<string, any>;
  createTime?: number;
}

const emptyParamsFor = (method: number): Record<string, any> => {
  switch (method) {
    case 0:
      return { url: "", method: "POST", contentType: "application/json", needContent: true, titleName: "title", contentName: "content", notSendNull: false };
    case 1:
      return { sendKey: "", notSendNull: false };
    case 2:
      return { url: "", notSendNull: false };
    case 3:
      return { corpid: "", agentid: "", corpsecret: "", touser: "@all", notSendNull: false };
    case 4:
      return { url: "", notSendNull: false };
    case 5:
      return { url: "", method: "POST", contentType: "application/json", headers: "", body: '{\n  "title": "$title",\n  "content": "$content"\n}' };
    case 6:
      return { push: "", isArchive: 1, group: "opensync", sound: "", icon: "", level: "active", url: "" };
    case 7:
      return { token: "", topic: "", template: "html", channel: "wechat", webhook: "", callbackUrl: "", to: "" };
    default:
      return { pushkey: "", url: "https://api2.pushdeer.com/message/push" };
  }
};

const parseParams = (value: NotifyRow["params"]): Record<string, any> => {
  if (!value) return {};
  if (typeof value === "object") return value;
  try {
    const parsed = JSON.parse(String(value));
    return parsed && typeof parsed === "object" ? parsed : {};
  } catch {
    return {};
  }
};

const FIELD_IDS: Record<string, string> = {
  remark: "notify-remark",
  url: "notify-url",
  sendKey: "notify-send-key",
  corpid: "notify-corpid",
  token: "notify-token",
  push: "notify-push",
  pushkey: "notify-pushkey",
  agentid: "notify-agentid",
  corpsecret: "notify-corpsecret",
  titleName: "notify-titleName",
  contentName: "notify-contentName",
};

function providerHint(method: number) {
  if (method < 1 || method > 4) return undefined;
  const links: Record<string, string> = method === 1 ? { serverChanT: "https://sct.ftqq.com/", serverChan3: "https://sc3.ft07.com/" } : {
    configGuide: ["", "", "https://open.dingtalk.com/document/orgapp/custom-bot-creation-and-installation", "https://sct.ftqq.com/forward", "https://open.larksuite.com/document/client-docs/bot-v3/add-custom-bot"][method],
  };
  const key = ["", "serverChanTip", "dingTalkTip", "weComTip", "larkTip"][method];
  return t(`notify.${key}`).split(/(\{\w+\})/).map((part, index) => {
    const name = part.slice(1, -1);
    return links[name] ? <a key={index} href={links[name]} target="_blank" rel="noopener noreferrer">{t(`notify.${name}`)}</a> : part;
  });
}

export default function NotifyPage() {
  const [rows, setRows] = useState<NotifyRow[]>([]);
  const [draft, setDraft] = useState<NotifyRow | null>(null);
  const [params, setParams] = useState<Record<string, any>>({});
  const [errors, setErrors] = useState<Record<string, string | undefined>>({});
  const [busy, setBusy] = useState(false);
  const [testing, setTesting] = useState(false);

  const load = useCallback(async () => {
    try {
      const res = await getNotifyList();
      setRows((res.data as NotifyRow[]) ?? []);
    } catch {
      /* reported globally */
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const openEditor = (row?: NotifyRow) => {
    setErrors({});
    if (row) {
      setDraft({ ...row, params: parseParams(row.params) });
      setParams(parseParams(row.params));
    } else {
      setDraft({ enable: 1, method: 1, onlyFailed: 0, remark: "", params: {} });
      setParams(emptyParamsFor(1));
    }
  };

  const setParam = (key: string, value: unknown) => setParams((current) => ({ ...current, [key]: value }));

  const payloadFor = (row: NotifyRow): Record<string, unknown> => ({
    ...row,
    params: JSON.stringify(params),
  });

  const validate = () => {
    const next: Record<string, string | undefined> = {};
    for (const [key, label] of Object.entries(requiredFields)) {
      if (!String(params[key] ?? "").trim()) next[key] = t(label);
    }
    setErrors(next);
    return Object.keys(next).length === 0 ? null : next;
  };

  const save = async () => {
    if (!draft) return;
    const invalid = validate();
    if (invalid) {
      focusFirstInvalid(FIELD_IDS, invalid);
      return;
    }
    setBusy(true);
    try {
      const payload = payloadFor(draft);
      if (draft.id) {
        await putEditNotify(payload);
      } else {
        await postAddNotify(payload);
      }
      message.success(t("common.success"));
      setDraft(null);
      await load();
    } catch {
      /* reported globally */
    } finally {
      setBusy(false);
    }
  };

  const sendTest = async () => {
    if (!draft) return;
    const invalid = validate();
    if (invalid) {
      focusFirstInvalid(FIELD_IDS, invalid);
      return;
    }
    await testNotification({ ...draft, params: JSON.stringify(params) });
  };

  const testNotification = async (row: NotifyRow) => {
    setTesting(true);
    try {
      await postTestNotify({ ...row, params: typeof row.params === "string" ? row.params : JSON.stringify(row.params) });
      message.success(t("notify.testSent"));
    } catch {
      /* reported globally */
    } finally {
      setTesting(false);
    }
  };

  const toggle = async (row: NotifyRow) => {
    try {
      await putEnableNotify(row.id as number, !row.enable);
      await load();
    } catch {
      /* reported globally */
    }
  };

  const remove = async (row: NotifyRow) => {
    const ok = await confirm({ title: t("common.tips"), message: t("notify.deleteConfirm"), danger: true, confirmText: t("common.delete"), cancelText: t("common.cancel") });
    if (!ok) return;
    try {
      await delNotify(row.id as number);
      await load();
    } catch {
      /* reported globally */
    }
  };

  const method = draft?.method ?? 0;
  const requiredFields: Record<string, string> = [
    { url: "notify.requestUrl", titleName: "notify.titleName", ...(params.needContent ? { contentName: "notify.contentName" } : {}) },
    { sendKey: "notify.sendKey" }, { url: "notify.webhook" },
    { corpid: "notify.corpid", agentid: "notify.agentid", corpsecret: "notify.corpsecret" },
    { url: "notify.webhook" }, { url: "notify.requestUrl" }, { push: "notify.barkPush" }, { token: "notify.pushPlusToken" }, { pushkey: "notify.pushDeerKey" },
  ][method];

  const text = (label: string, key: string, type = "text") => (
    <FormItem key={key} label={label} htmlFor={`notify-${key}`} required={Boolean(requiredFields[key])} error={errors[key]}>
      <Input
        id={`notify-${key}`}
        type={type}
        placeholder={requiredFields[key] ? label : t("notify.optional")}
        value={params[key] ?? ""}
        invalid={Boolean(errors[key])}
        onChange={(event) => setParam(key, event.target.value)}
      />
    </FormItem>
  );

  const flag = (label: string, key: string) => (
    <FormItem key={key} label={label} htmlFor={`notify-${key}`}>
      <Switch id={`notify-${key}`} label={label} checked={Boolean(params[key])} onChange={(checked) => setParam(key, checked)} />
    </FormItem>
  );

  return (
    <div className="stack notifications-workspace">
      <div className="page-heading"><div><h1>{t("design.notificationsTitle")}</h1><p>{t("design.notificationsHint")}</p></div><Button icon="plus" variant="primary" onClick={() => openEditor()}>{t("design.addNotification")}</Button></div>
      <div className="notify-cards">
        {rows.map(row => (
          <article className="card notify-card" key={row.id}>
            <div className="notify-card__heading">
              <h2>{row.remark || notifyMethod(row.method)}</h2><Tag variant={row.enable ? "success" : "info"}>{t(row.enable ? "notify.enabled" : "notify.disabled")}</Tag>
            </div>
            <p className="notify-description">{notifyMethod(row.method)}<br />{row.onlyFailed ? t("notify.onlyFailed") : t("design.allResults")}</p>
            <div className="row notify-card__footer">
              <Button variant="text" size="small" onClick={() => openEditor(row)}>{t("common.edit")}</Button>
              <Button variant={row.enable ? "warning" : "success"} size="small" onClick={() => toggle(row)}>{t(row.enable ? "common.disable" : "common.enable")}</Button>
              <Button size="small" loading={testing} onClick={() => testNotification(row)}>{t("common.test")}</Button>
              <Button variant="danger" size="small" onClick={() => remove(row)}>{t("common.delete")}</Button>
            </div>
          </article>
        ))}
        {rows.length === 0 ? <button type="button" className="workspace-add-card notify-empty-card" onClick={() => openEditor()}><Icon name="bell" />{t("design.notificationsEmpty")}</button> : null}
      </div>

      <Dialog
        className="notify-editor-dialog"
        open={draft !== null}
        title={draft?.id ? t("notify.edit") : t("notify.add")}
        onClose={() => setDraft(null)}
        size="lg"
        footer={
          <>
            <Button onClick={() => setDraft(null)}>{t("common.cancel")}</Button>
            <Button variant="success" loading={testing} onClick={sendTest}>
              {t("common.test")}
            </Button>
            <Button variant="primary" loading={busy} onClick={save}>
              {t("common.confirm")}
            </Button>
          </>
        }
      >
        {draft ? (
          <Form>
            <FormItem label={t("common.enabled")} htmlFor="notify-enable">
              <Switch id="notify-enable" label={t("common.enabled")} checked={Boolean(draft.enable)} onChange={(checked) => setDraft({ ...draft, enable: checked ? 1 : 0 })} />
            </FormItem>
            <FormItem label={t("notify.onlyFailed")} htmlFor="notify-only-failed">
              <Switch id="notify-only-failed" label={t("notify.onlyFailed")} checked={Boolean(draft.onlyFailed)} onChange={(checked) => setDraft({ ...draft, onlyFailed: checked ? 1 : 0 })} />
            </FormItem>
            <FormItem label={t("notify.remark")} htmlFor="notify-remark">
              <Input id="notify-remark" placeholder={t("notify.optional")} value={draft.remark} onChange={(event) => setDraft({ ...draft, remark: event.target.value })} />
            </FormItem>
            <FormItem label={t("notify.method")} htmlFor="notify-method" hint={providerHint(method)}>
              <Select
                id="notify-method"
                value={draft.method}
                onChange={(event) => {
                  const next = Number(event.target.value);
                  setDraft({ ...draft, method: next });
                  setParams(emptyParamsFor(next));
                  setErrors({});
                }}
                options={notifyMethodKeys.map((key, index) => ({ label: t(key), value: index }))}
              />
            </FormItem>

            {method === 0 || method === 5 ? (
              <>
                {text(t("notify.requestUrl"), "url")}
                <FormItem label={t("notify.requestMethod")} htmlFor="notify-method-http">
                  <Select
                    id="notify-method-http"
                    value={params.method ?? "POST"}
                    onChange={(event) => setParam("method", event.target.value)}
                    options={(method === 5 ? ["POST", "PUT", "GET", "PATCH", "DELETE", "HEAD"] : ["POST", "PUT", "GET"]).map((value) => ({ label: value, value }))}
                  />
                </FormItem>
                {method === 5 || params.method !== "GET" ? <FormItem label={t("notify.contentType")} htmlFor="notify-content-type">
                  <Select
                    id="notify-content-type"
                    value={params.contentType ?? "application/json"}
                    onChange={(event) => setParam("contentType", event.target.value)}
                    options={[
                      { label: "application/json", value: "application/json" },
                      { label: "application/x-www-form-urlencoded", value: "application/x-www-form-urlencoded" },
                      ...(method === 5 ? [{ label: "text/plain", value: "text/plain" }] : []),
                    ]}
                  />
                </FormItem> : null}
                {method === 0 ? <>
                  {text(t("notify.titleName"), "titleName")}
                  <FormItem label={t("notify.needContent")} htmlFor="notify-need-content"><Select id="notify-need-content" value={params.needContent ? "1" : "0"} onChange={event => setParam("needContent", event.target.value === "1")} options={[{ label: t("notify.need"), value: "1" }, { label: t("notify.notNeed"), value: "0" }]} /></FormItem>
                  {params.needContent ? text(t("notify.contentName"), "contentName") : null}
                </> : <>
                  <FormItem label={t("notify.requestHeaders")} htmlFor="notify-headers"><Textarea id="notify-headers" rows={3} value={params.headers ?? ""} placeholder={t("notify.headersPlaceholder")} onChange={event => setParam("headers", event.target.value)} /></FormItem>
                  <FormItem label={t("notify.requestBody")} htmlFor="notify-body"><Textarea id="notify-body" rows={7} value={params.body ?? ""} placeholder={t("notify.bodyPlaceholder")} onChange={event => setParam("body", event.target.value)} /></FormItem>
                </>}
              </>
            ) : null}

            {method === 1 ? text(t("notify.sendKey"), "sendKey", "password") : null}
            {method === 2 || method === 4 ? text(t("notify.webhook"), "url") : null}
            {method === 3 ? (
              <>
                {text(t("notify.corpid"), "corpid")}
                {text(t("notify.agentid"), "agentid")}
                {text(t("notify.corpsecret"), "corpsecret", "password")}
                {text(t("notify.touser"), "touser")}
              </>
            ) : null}
            {method === 6 ? (
              <>
                {text(t("notify.barkPush"), "push", "password")}
                {text(t("notify.bark_group"), "group")}
                {text(t("notify.bark_sound"), "sound")}
                {text(t("notify.bark_icon"), "icon")}
                {text(t("notify.bark_url"), "url")}
                <FormItem label={t("notify.bark_level")}><Select aria-label={t("notify.bark_level")} value={params.level || "active"} options={["passive", "active", "timeSensitive", "critical"].map(value => ({ label: t(`notify.barkLevels.${value}`), value }))} onChange={event => setParam("level", event.target.value)} /></FormItem>
                <FormItem label={t("notify.bark_isArchive")}><Switch label={t("notify.bark_isArchive")} checked={Boolean(params.isArchive)} onChange={checked => setParam("isArchive", checked ? 1 : 0)} /></FormItem>
              </>
            ) : null}
            {method === 7 ? (
              <>
                {text(t("notify.pushPlusToken"), "token", "password")}
                {text(t("notify.pushPlusTopic"), "topic")}
                <FormItem label={t("notify.pushPlusTemplate")} htmlFor="notify-template"><Select id="notify-template" value={params.template || "html"} options={["html", "txt", "json", "markdown", "cloudMonitor", "jenkins", "route", "pay"].map(value => ({ label: value, value }))} onChange={event => setParam("template", event.target.value)} /></FormItem>
                <FormItem label={t("notify.pushPlusChannel")}><Select aria-label={t("notify.pushPlusChannel")} value={params.channel || "wechat"} options={["wechat", "webhook", "cp", "mail", "sms"].map(value => ({ label: t(`notify.pushPlusChannels.${value}`), value }))} onChange={event => setParam("channel", event.target.value)} /></FormItem>
                {text(t("notify.pushPlusWebhook"), "webhook")}
                {text(t("notify.pushPlusCallback"), "callbackUrl")}
                {text(t("notify.pushPlusTo"), "to")}
              </>
            ) : null}
            {method === 8 ? (
              <>
                {text(t("notify.pushDeerKey"), "pushkey", "password")}
                {text(t("notify.pushDeerUrl"), "url")}
              </>
            ) : null}
            {flag(t("notify.notSendNull"), "notSendNull")}
          </Form>
        ) : null}
      </Dialog>
    </div>
  );
}
