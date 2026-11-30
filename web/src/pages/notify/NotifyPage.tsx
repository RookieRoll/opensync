import { useCallback, useEffect, useState } from "react";

import { delNotify, getNotifyList, postAddNotify, putEditNotify, putEnableNotify } from "@/api/notify";
import notifyMethod, { notifyMethodKeys } from "@/utils/notifyMethod";
import { Button, Checkbox, Dialog, Form, FormItem, Input, Select, Switch, Table, Tag, Textarea, confirm, focusFirstInvalid, message, type Column } from "@/ui";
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
      return { corpid: "", agentid: "", corpsecret: "", notSendNull: false };
    case 4:
      return { url: "", notSendNull: false };
    case 5:
      return { url: "", method: "POST", contentType: "application/json", headers: "", body: "" };
    case 6:
      return { push: "", isArchive: 1, group: "", sound: "", icon: "", level: "", url: "" };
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
  push: "notify-bark-push",
  pushkey: "notify-pushdeer-key",
};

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
    const method = draft?.method ?? 0;
    if (method === 0 || method === 2 || method === 4 || method === 5) {
      if (!String(params.url ?? "").trim()) next.url = t("engine.addressRule");
    }
    if (method === 1 && !String(params.sendKey ?? "").trim()) next.sendKey = t("notify.sendKey");
    if (method === 3 && !String(params.corpid ?? "").trim()) next.corpid = t("notify.corpid");
    if (method === 6 && !String(params.push ?? "").trim()) next.push = t("notify.barkPush");
    if (method === 7 && !String(params.token ?? "").trim()) next.token = t("notify.pushPlusToken");
    if (method === 8 && !String(params.pushkey ?? "").trim()) next.pushkey = t("notify.pushDeerKey");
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
    setTesting(true);
    try {
      await postAddNotify(payloadFor(draft));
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

  const columns: Column<NotifyRow>[] = [
    { key: "remark", title: t("notify.remark"), render: (row) => row.remark || `#${row.id}` },
    { key: "method", title: t("notify.method"), render: (row) => <Tag>{notifyMethod(row.method)}</Tag> },
    { key: "onlyFailed", title: t("notify.onlyFailed"), render: (row) => (row.onlyFailed ? t("common.enabled") : t("common.disabled")) },
    {
      key: "enable",
      title: t("common.enabled"),
      render: (row) => <Switch label={t("common.enabled")} checked={Boolean(row.enable)} onChange={() => toggle(row)} />,
    },
    {
      key: "operate",
      title: t("common.operate"),
      render: (row) => (
        <div className="row">
          <Button size="small" onClick={() => openEditor(row)}>
            {t("common.edit")}
          </Button>
          <Button size="small" variant="danger" onClick={() => remove(row)}>
            {t("common.delete")}
          </Button>
        </div>
      ),
    },
  ];

  const method = draft?.method ?? 0;

  const text = (label: string, key: string, type = "text") => (
    <FormItem key={key} label={label} htmlFor={`notify-${key}`} error={errors[key]}>
      <Input
        id={`notify-${key}`}
        type={type}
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
    <div className="stack">
      <div className="card">
        <div className="row row--between">
          <h1 className="card__title" style={{ margin: 0 }}>
            {t("menu.notify")}
          </h1>
          <div className="row">
            <Button size="small" variant="success" onClick={() => openEditor()}>
              {t("notify.add")}
            </Button>
            <Button size="small" onClick={load}>
              {t("common.refresh")}
            </Button>
          </div>
        </div>
      </div>

      <Table columns={columns} data={rows} rowKey={(row) => row.id as number} empty={t("notify.empty")} />

      <Dialog
        open={draft !== null}
        title={draft?.id ? t("notify.edit") : t("notify.add")}
        onClose={() => setDraft(null)}
        size="lg"
        footer={
          <>
            <Button onClick={() => setDraft(null)}>{t("common.cancel")}</Button>
            <Button loading={testing} onClick={sendTest}>
              {t("notify.testSent") === "" ? t("common.test") : t("common.test")}
            </Button>
            <Button variant="primary" loading={busy} onClick={save}>
              {t("common.save")}
            </Button>
          </>
        }
      >
        {draft ? (
          <Form>
            <FormItem label={t("notify.remark")} htmlFor="notify-remark">
              <Input id="notify-remark" value={draft.remark} onChange={(event) => setDraft({ ...draft, remark: event.target.value })} />
            </FormItem>
            <FormItem label={t("notify.method")} htmlFor="notify-method">
              <Select
                id="notify-method"
                value={draft.method}
                onChange={(event) => {
                  const next = Number(event.target.value);
                  setDraft({ ...draft, method: next });
                  setParams(emptyParamsFor(next));
                }}
                options={notifyMethodKeys.map((key, index) => ({ label: t(key), value: index }))}
              />
            </FormItem>
            <FormItem label={t("common.enabled")} htmlFor="notify-enable">
              <Switch id="notify-enable" label={t("common.enabled")} checked={Boolean(draft.enable)} onChange={(checked) => setDraft({ ...draft, enable: checked ? 1 : 0 })} />
            </FormItem>
            <FormItem label={t("notify.onlyFailed")} htmlFor="notify-only-failed">
              <Checkbox id="notify-only-failed" label={t("notify.onlyFailed")} checked={Boolean(draft.onlyFailed)} onChange={(checked) => setDraft({ ...draft, onlyFailed: checked ? 1 : 0 })} />
            </FormItem>

            {method === 0 ? (
              <>
                {text(t("notify.requestUrl"), "url")}
                <FormItem label={t("notify.requestMethod")} htmlFor="notify-method-http">
                  <Select
                    id="notify-method-http"
                    value={params.method ?? "POST"}
                    onChange={(event) => setParam("method", event.target.value)}
                    options={["GET", "POST", "PUT"].map((value) => ({ label: value, value }))}
                  />
                </FormItem>
                <FormItem label={t("notify.contentType")} htmlFor="notify-content-type">
                  <Select
                    id="notify-content-type"
                    value={params.contentType ?? "application/json"}
                    onChange={(event) => setParam("contentType", event.target.value)}
                    options={[
                      { label: "application/json", value: "application/json" },
                      { label: "application/x-www-form-urlencoded", value: "application/x-www-form-urlencoded" },
                    ]}
                  />
                </FormItem>
                {text(t("notify.titleName"), "titleName")}
                {text(t("notify.contentName"), "contentName")}
                {flag(t("notify.needContent"), "needContent")}
                {flag(t("notify.notSendNull"), "notSendNull")}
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
                {flag(t("notify.notSendNull"), "notSendNull")}
              </>
            ) : null}
            {method === 5 ? (
              <>
                {text(t("notify.requestUrl"), "url")}
                <FormItem label={t("notify.requestHeaders")} htmlFor="notify-headers">
                  <Textarea id="notify-headers" value={params.headers ?? ""} placeholder={t("notify.headersPlaceholder")} onChange={(event) => setParam("headers", event.target.value)} />
                </FormItem>
                <FormItem label={t("notify.requestBody")} htmlFor="notify-body">
                  <Textarea id="notify-body" value={params.body ?? ""} placeholder={t("notify.bodyPlaceholder")} onChange={(event) => setParam("body", event.target.value)} />
                </FormItem>
              </>
            ) : null}
            {method === 6 ? (
              <>
                {text(t("notify.barkPush"), "push", "password")}
                {text(t("notify.bark_group"), "group")}
                {text(t("notify.bark_sound"), "sound")}
                {text(t("notify.bark_icon"), "icon")}
                {text(t("notify.bark_level"), "level")}
                {text(t("notify.bark_url"), "url")}
              </>
            ) : null}
            {method === 7 ? (
              <>
                {text(t("notify.pushPlusToken"), "token", "password")}
                {text(t("notify.pushPlusTopic"), "topic")}
                {text(t("notify.pushPlusWebhook"), "webhook")}
              </>
            ) : null}
            {method === 8 ? (
              <>
                {text(t("notify.pushDeerKey"), "pushkey", "password")}
                {text(t("notify.pushDeerUrl"), "url")}
              </>
            ) : null}
          </Form>
        ) : null}
      </Dialog>
    </div>
  );
}
