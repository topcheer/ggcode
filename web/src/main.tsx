import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "./styles/tokens.css";
import App from "./App";
import { installEmbedBridge } from "./embed";

// Embed hosts (VS Code webview) need the host theme applied before first
// paint and the link bridge installed before anything is clickable.
installEmbedBridge();

// document.hidden 禁动画由 tokens.css 全局规则消费,此处维护标记
document.addEventListener("visibilitychange", () => {
  if (document.hidden) document.documentElement.setAttribute("data-document-hidden", "");
  else document.documentElement.removeAttribute("data-document-hidden");
});

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <App />
  </StrictMode>,
);
