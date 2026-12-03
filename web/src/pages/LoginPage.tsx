import { useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";

import { BrandIcon, LocaleSelect, ThemeToggle } from "@/components/BrandAndHeader";
import { Button, Checkbox, Dialog, Form, FormItem, Icon, Input, focusFirstInvalid, message } from "@/ui";
import { login, resetPwd } from "@/api/user";
import { useSession } from "@/session";
import { t } from "@/i18n";
import { clearRememberedLogin, loadRememberedLogin, saveRememberedLogin } from "@/utils/loginRemember";
import loginBackground from "@/assets/images/login-bg.jpg";

const FIELD_IDS = {
  userName: "login-username",
  passwd: "login-password",
  key: "reset-key",
  newPasswd: "reset-passwd",
  newPasswd2: "reset-passwd2",
};

export default function LoginPage() {
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const { setUser } = useSession();

  const remembered = loadRememberedLogin();
  const [userName, setUserName] = useState(remembered?.userName ?? "");
  const [passwd, setPasswd] = useState(remembered?.passwd ?? "");
  const [rememberPassword, setRememberPassword] = useState(Boolean(remembered));
  const [errors, setErrors] = useState<Record<string, string | undefined>>({});
  const [loading, setLoading] = useState(false);

  const [resetOpen, setResetOpen] = useState(false);
  const [resetForm, setResetForm] = useState({ userName: "", key: "", passwd: "", passwd2: "" });
  const [resetErrors, setResetErrors] = useState<Record<string, string | undefined>>({});

  const redirectTarget = (() => {
    const raw = searchParams.get("redirect") ?? "";
    if (!raw.startsWith("/") || raw.startsWith("//") || raw.startsWith("/login")) return "/home";
    return raw;
  })();

  const submit = async (event: React.FormEvent) => {
    event.preventDefault();
    const next: Record<string, string | undefined> = {};
    if (!userName.trim()) next.userName = t("login.userNameRule");
    if (!passwd) next.passwd = t("login.passwdRule");
    setErrors(next);
    if (Object.keys(next).length) {
      focusFirstInvalid(FIELD_IDS, next);
      return;
    }
    setLoading(true);
    try {
      const res = await login({ userName: userName.trim(), passwd });
      if (rememberPassword) {
        saveRememberedLogin({ userName: userName.trim(), passwd });
      } else {
        clearRememberedLogin();
      }
      setUser(res.data as any);
      navigate(redirectTarget, { replace: true });
    } catch {
      /* the shared request layer reported the failure */
    } finally {
      setLoading(false);
    }
  };

  const submitReset = async () => {
    const next: Record<string, string | undefined> = {};
    if (!resetForm.userName.trim()) next.userName = t("login.userNameRule");
    if (!resetForm.key.trim()) next.key = t("login.keyRule");
    if (!resetForm.passwd) next.newPasswd = t("login.newPasswd");
    if (!resetForm.passwd2) next.newPasswd2 = t("login.newPasswd2Rule");
    else if (resetForm.passwd2 !== resetForm.passwd) next.newPasswd2 = t("login.newPasswd2Error");
    setResetErrors(next);
    if (Object.keys(next).length) {
      focusFirstInvalid({ ...FIELD_IDS, userName: "reset-username" }, next);
      return;
    }
    setLoading(true);
    try {
      await resetPwd({ userName: resetForm.userName.trim(), key: resetForm.key.trim(), passwd: resetForm.passwd });
      clearRememberedLogin();
      setRememberPassword(false);
      setPasswd("");
      setResetOpen(false);
      setResetForm({ userName: "", key: "", passwd: "", passwd2: "" });
      message.success(t("login.resetSuccess"));
    } catch {
      /* reported globally */
    } finally {
      setLoading(false);
    }
  };

  return (
    <div className="login-page" style={{ backgroundImage: `url(${loginBackground})` }}>
      <div className="login-card">
      <div className="login-topbar">
        <LocaleSelect />
        <ThemeToggle />
      </div>
        <div className="logo-box">
          <BrandIcon />
          <span>{t("title")}</span>
        </div>
        <h1 className="login-title">{t("login.title")}</h1>
        <form method="post" onSubmit={submit} noValidate>
          <Form>
            <FormItem label={t("login.userNameLabel")} htmlFor={FIELD_IDS.userName} error={errors.userName}>
              <div className="login-input"><Icon name="user" />
              <Input
                id={FIELD_IDS.userName}
                name="username"
                autoComplete="username"
                autoCapitalize="none"
                spellCheck={false}
                placeholder={t("login.userName")}
                value={userName}
                invalid={Boolean(errors.userName)}
                onChange={(event) => setUserName(event.target.value)}
              />
              </div>
            </FormItem>
            <FormItem label={t("login.passwdLabel")} htmlFor={FIELD_IDS.passwd} error={errors.passwd}>
              <div className="login-input"><Icon name="lock" />
              <Input
                id={FIELD_IDS.passwd}
                type="password"
                name="current-password"
                autoComplete="current-password"
                placeholder={t("login.passwd")}
                value={passwd}
                invalid={Boolean(errors.passwd)}
                onChange={(event) => setPasswd(event.target.value)}
              />
              </div>
            </FormItem>
          </Form>
          <div className="login-options">
            <Checkbox
              id="login-remember"
              checked={rememberPassword}
              label={t("login.rememberPassword")}
              onChange={(checked) => {
                setRememberPassword(checked);
                if (!checked) clearRememberedLogin();
              }}
            />
            <button type="button" className="login-forgot" onClick={() => setResetOpen(true)}>
              {t("login.forgot")}
            </button>
          </div>
          <Button type="submit" variant="primary" size="large" block loading={loading}>
            {t("login.loginBtn")}
          </Button>
        </form>
      </div>

      <Dialog
        className="reset-password-dialog"
        open={resetOpen}
        title={t("login.resetTitle")}
        onClose={() => setResetOpen(false)}
        footer={
          <>
            <Button onClick={() => setResetOpen(false)}>{t("common.cancel")}</Button>
            <Button variant="primary" loading={loading} onClick={submitReset}>
              {t("common.confirm")}
            </Button>
          </>
        }
      >
        <form
          onSubmit={(event) => {
            event.preventDefault();
            void submitReset();
          }}
          noValidate
        >
          <Form>
            <FormItem label={t("login.userNameLabel")} htmlFor="reset-username" error={resetErrors.userName}>
              <Input
                id="reset-username"
                name="reset-username"
                autoComplete="username"
                placeholder={t("login.userName")}
                value={resetForm.userName}
                invalid={Boolean(resetErrors.userName)}
                onChange={(event) => setResetForm({ ...resetForm, userName: event.target.value })}
              />
            </FormItem>
            <FormItem label={t("login.key")} htmlFor={FIELD_IDS.key} error={resetErrors.key}>
              <Input
                id={FIELD_IDS.key}
                name="reset-key"
                autoComplete="off"
                placeholder={t("login.keyPlaceholder")}
                value={resetForm.key}
                invalid={Boolean(resetErrors.key)}
                onChange={(event) => setResetForm({ ...resetForm, key: event.target.value })}
              />
            </FormItem>
            <FormItem label={t("user.newPasswdLabel")} htmlFor={FIELD_IDS.newPasswd} error={resetErrors.newPasswd}>
              <Input
                id={FIELD_IDS.newPasswd}
                type="password"
                name="new-password"
                autoComplete="new-password"
                placeholder={t("login.newPasswd")}
                value={resetForm.passwd}
                invalid={Boolean(resetErrors.newPasswd)}
                onChange={(event) => setResetForm({ ...resetForm, passwd: event.target.value })}
              />
            </FormItem>
            <FormItem label={t("user.newPasswd2Label")} htmlFor={FIELD_IDS.newPasswd2} error={resetErrors.newPasswd2}>
              <Input
                id={FIELD_IDS.newPasswd2}
                type="password"
                name="confirm-password"
                autoComplete="new-password"
                placeholder={t("login.newPasswd2")}
                value={resetForm.passwd2}
                invalid={Boolean(resetErrors.newPasswd2)}
                onChange={(event) => setResetForm({ ...resetForm, passwd2: event.target.value })}
              />
            </FormItem>
          </Form>
        </form>
      </Dialog>
    </div>
  );
}
