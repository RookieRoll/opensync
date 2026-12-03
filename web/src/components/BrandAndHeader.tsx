import { useEffect, useRef, useState } from "react";
import { Link, useLocation, useNavigate } from "react-router-dom";

import { LANGS, setLocale, t, useLocale } from "@/i18n";
import { useSession } from "@/session";
import { useColorScheme } from "@/theme";
import { Button, Input, Dialog, Form, FormItem, Icon, message, focusFirstInvalid, type IconName } from "@/ui";
import { logout, putUser } from "@/api/user";
import { clearRememberedLogin, updateRememberedUserName } from "@/utils/loginRemember";

export function BrandIcon() {
  return (
    <img className="brand-icon" src="/logo.png" alt="" width="36" height="36" />
  );
}

export function GithubLink() {
  return (
    <a
      className="ui-button ui-button--text"
      href="https://github.com/RookieRoll/opensync"
      target="_blank"
      rel="noreferrer noopener"
      aria-label={t("header.github")}
      title={t("header.github")}
    >
      <svg viewBox="0 0 16 16" width="18" height="18" aria-hidden="true" fill="currentColor">
        <path d="M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82a7.4 7.4 0 0 1 2-.27c.68 0 1.36.09 2 .27 1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.01 8.01 0 0 0 16 8c0-4.42-3.58-8-8-8Z" />
      </svg>
    </a>
  );
}

export function LocaleSelect() {
  const locale = useLocale();
  return (
    <select
      className="ui-input ui-select header-locale"
      aria-label={t("a11y.language")}
      value={locale}
      onChange={(event) => setLocale(event.target.value as keyof typeof LANGS)}
    >
      {Object.entries(LANGS).map(([key, value]) => (
        <option key={key} value={key}>
          {value.label}
        </option>
      ))}
    </select>
  );
}

export function ThemeToggle() {
  const { isDark, toggle } = useColorScheme();
  return (
    <Button className="theme-toggle" variant="text" aria-label={t("a11y.theme")} title={t("a11y.theme")} onClick={toggle}>
      <Icon name={isDark ? "moon" : "sunny"} />
    </Button>
  );
}

function UserMenu() {
  const { user, setUser } = useSession();
  const navigate = useNavigate();
  const [open, setOpen] = useState(false);
  const [dialog, setDialog] = useState<"name" | "passwd" | null>(null);
  const [values, setValues] = useState({ userName: "", oldPasswd: "", passwd: "", passwd2: "" });
  const [errors, setErrors] = useState<Record<string, string | undefined>>({});
  const [saving, setSaving] = useState(false);
  const containerRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const onDocClick = (event: MouseEvent) => {
      if (!containerRef.current?.contains(event.target as Node)) {
        setOpen(false);
      }
    };
    document.addEventListener("mousedown", onDocClick);
    return () => document.removeEventListener("mousedown", onDocClick);
  }, []);

  const startEdit = (mode: "name" | "passwd") => {
    setValues({ userName: String(user?.userName ?? ""), oldPasswd: "", passwd: "", passwd2: "" });
    setErrors({});
    setDialog(mode);
    setOpen(false);
  };

  const submit = async (mode: "name" | "passwd") => {
    const next: Record<string, string | undefined> = {};
    if (mode === "name") {
      if (!values.userName.trim()) next.userName = t("user.userNameRule");
    } else {
      if (!values.oldPasswd) next.oldPasswd = t("user.oldPasswdRule");
      if (!values.passwd) next.passwd = t("user.newPasswdRule");
      if (!values.passwd2) next.passwd2 = t("user.newPasswd2Rule");
      else if (values.passwd2 !== values.passwd) next.passwd2 = t("user.newPasswd2Error");
    }
    setErrors(next);
    if (Object.keys(next).length) {
      focusFirstInvalid({ userName: "user-name", oldPasswd: "user-old-passwd", passwd: "user-passwd", passwd2: "user-passwd2" }, next);
      return;
    }
    setSaving(true);
    try {
      if (mode === "name") {
        const res = await putUser({ userName: values.userName.trim() });
        setUser(res.data as any);
        updateRememberedUserName(String(user?.userName ?? ""), values.userName.trim());
      } else {
        await putUser({ oldPasswd: values.oldPasswd, passwd: values.passwd });
      }
      message.success(t("user.success"));
      setDialog(null);
    } catch {
      /* the shared request layer already reported the failure */
    } finally {
      setSaving(false);
    }
  };

  const doLogout = async () => {
    setOpen(false);
    try {
      await logout();
    } catch {
      /* ignore: the local session is dropped either way */
    }
    clearRememberedLogin();
    setUser(null);
    navigate("/login", { replace: true });
  };

  return (
    <div className="ui-tooltip" ref={containerRef} style={{ position: "relative" }}>
      <Button variant="text" aria-haspopup="menu" aria-expanded={open} onClick={() => setOpen((value) => !value)}>
        <Icon name="user" />
        {String(user?.userName ?? "")}
        <Icon name="down" />
      </Button>
      {open ? (
        <div
          role="menu"
          style={{
            position: "absolute",
            right: 0,
            top: "100%",
            background: "var(--home-item-background-color)",
            border: "1px solid var(--border-color)",
            borderRadius: 8,
            padding: 6,
            minWidth: 160,
            zIndex: 40,
            display: "flex",
            flexDirection: "column",
          }}
        >
          <Button variant="text" role="menuitem" onClick={() => startEdit("name")}>
            {t("header.setUserName")}
          </Button>
          <Button variant="text" role="menuitem" onClick={() => startEdit("passwd")}>
            {t("header.setPwd")}
          </Button>
          <Button variant="text" role="menuitem" onClick={doLogout}>
            {t("header.logout")}
          </Button>
        </div>
      ) : null}

      <Dialog
        className={`account-dialog${dialog === "name" ? " account-dialog--name" : ""}`}
        open={dialog !== null}
        title={dialog === "name" ? t("header.setUserName") : t("header.setPwd")}
        onClose={() => setDialog(null)}
        size="sm"
        footer={
          <>
            <Button onClick={() => setDialog(null)}>{t("common.cancel")}</Button>
            <Button variant="primary" loading={saving} onClick={() => dialog && submit(dialog)}>
              {t("common.confirm")}
            </Button>
          </>
        }
      >
        <Form>
          {dialog === "name" ? (
            <FormItem label={t("login.userNameLabel")} htmlFor="user-name" required error={errors.userName}>
              <Input
                id="user-name"
                name="username"
                autoComplete="username"
                value={values.userName}
                invalid={Boolean(errors.userName)}
                onChange={(event) => setValues({ ...values, userName: event.target.value })}
              />
            </FormItem>
          ) : (
            <>
              <FormItem label={t("user.oldPasswdLabel")} htmlFor="user-old-passwd" required error={errors.oldPasswd}>
                <Input
                  id="user-old-passwd"
                  type="password"
                  name="current-password"
                  placeholder={t("user.oldPasswd")}
                  autoComplete="current-password"
                  value={values.oldPasswd}
                  invalid={Boolean(errors.oldPasswd)}
                  onChange={(event) => setValues({ ...values, oldPasswd: event.target.value })}
                />
              </FormItem>
              <FormItem label={t("user.newPasswdLabel")} htmlFor="user-passwd" required error={errors.passwd}>
                <Input
                  id="user-passwd"
                  type="password"
                  name="new-password"
                  placeholder={t("user.newPasswd")}
                  autoComplete="new-password"
                  value={values.passwd}
                  invalid={Boolean(errors.passwd)}
                  onChange={(event) => setValues({ ...values, passwd: event.target.value })}
                />
              </FormItem>
              <FormItem label={t("user.newPasswd2Label")} htmlFor="user-passwd2" required error={errors.passwd2}>
                <Input
                  id="user-passwd2"
                  type="password"
                  name="new-password2"
                  placeholder={t("user.newPasswd2")}
                  autoComplete="new-password"
                  value={values.passwd2}
                  invalid={Boolean(errors.passwd2)}
                  onChange={(event) => setValues({ ...values, passwd2: event.target.value })}
                />
              </FormItem>
            </>
          )}
        </Form>
      </Dialog>
    </div>
  );
}

export function AppHeader() {
  return (
    <header className="app-header">
      <div className="header-box">
        <Link className="logo-box" to="/">
          <BrandIcon />
          <span>{t("title")}</span>
        </Link>
        <div className="header-right">
          <GithubLink />
          <LocaleSelect />
          <ThemeToggle />
          <UserMenu />
        </div>
      </div>
    </header>
  );
}

export function AppAside({ collapsed, onToggleCollapse }: { collapsed: boolean; onToggleCollapse: () => void }) {
  const pathname = useLocation().pathname || "/";
  const items = [
    { to: "/home", label: t("menu.home"), icon: "monitor" },
    { to: "/engine", label: t("menu.engine"), icon: "folder" },
    { to: "/notify", label: t("menu.notify"), icon: "bell" },
    { to: "/setting", label: t("menu.setting"), icon: "setting" },
  ];
  return (
    <nav className={`app-left${collapsed ? " left-collapse" : ""}`} aria-label={t("menu.home")}>
      <div className="app-left__nav">
        {items.map((item) => {
          const active = pathname === item.to || pathname.startsWith(`${item.to}/`);
          return (
            <Link key={item.to} className={`nav-item${active ? " is-active" : ""}`} to={item.to} aria-current={active ? "page" : undefined}>
              <Icon name={item.icon as IconName} />
              <span className="nav-item__label">{item.label}</span>
            </Link>
          );
        })}
      </div>
      <div className="app-left__footer">
        <button
          type="button"
          className="app-left__toggle"
          aria-label={collapsed ? t("a11y.expandAside") : t("a11y.collapseAside")}
          aria-expanded={!collapsed}
          onClick={onToggleCollapse}
        >
          <Icon name={collapsed ? "expand" : "fold"} />
        </button>
      </div>
    </nav>
  );
}

export function AppShell({ children }: { children: React.ReactNode }) {
  const [collapsed, setCollapsed] = useState(false);
  return (
    <div className="app-main">
      <AppHeader />
      <AppAside collapsed={collapsed} onToggleCollapse={() => setCollapsed((value) => !value)} />
      <div className={`app-content${collapsed ? " content-collapse" : ""}`}>
        <div className="app-page">{children}</div>
      </div>
    </div>
  );
}
