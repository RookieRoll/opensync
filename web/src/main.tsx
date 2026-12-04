import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { HashRouter } from "react-router-dom";

import "@/assets/style/css-vars.css";
import "@/styles/ui.css";
import "@/styles/desktop.css";
import App from "@/App";
import { initTheme } from "@/theme";
import { t } from "@/i18n";

initTheme();
document.title = t("title");
document.documentElement.lang = localStorage.getItem("lang") === "en" ? "en" : "zh-CN";

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <HashRouter>
      <App />
    </HashRouter>
  </StrictMode>
);
