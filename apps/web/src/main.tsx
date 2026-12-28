import "@mantine/core/styles.layer.css";
import { Button, createTheme, MantineProvider } from "@mantine/core";
import type { MantineColorSchemeManager } from "@mantine/core";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { domAnimation, LazyMotion, MotionConfig } from "motion/react";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router";
import { App } from "./App";
import "./theme.css";

const theme = createTheme({
  fontFamily: '"PingFang SC", "Microsoft YaHei", "Noto Sans SC", system-ui, sans-serif',
  primaryColor: "green",
  cursorType: "pointer",
  focusRing: "auto",
  defaultRadius: "sm",
  radius: { xs: "0.375rem", sm: "0.5rem", md: "0.75rem", lg: "1rem", xl: "1.5rem" },
  fontSizes: { xs: "0.75rem", sm: "0.875rem", md: "1rem", lg: "1.125rem", xl: "1.25rem" },
  spacing: { xs: "0.5rem", sm: "0.75rem", md: "1rem", lg: "1.5rem", xl: "2rem" },
  primaryShade: { light: 9, dark: 8 },
  components: {
    Button: Button.extend({
      vars: (_theme, { color, variant }) => ({
        root: color || variant ? {} : { "--button-color": "var(--chat-accent-ink)" },
      }),
    }),
  },
});

// Mantine 在应用 forceColorScheme 前仍会读取管理器，首帧也不能依赖本地偏好。
const fixedColorScheme: MantineColorSchemeManager = {
  get: () => "light",
  set: () => undefined,
  subscribe: () => undefined,
  unsubscribe: () => undefined,
  clear: () => undefined,
};

const queryClient = new QueryClient({
  defaultOptions: { queries: { retry: false, staleTime: 10_000 } },
});

const root = document.getElementById("root");
if (!root) throw new Error("找不到应用挂载点。");

createRoot(root).render(
  <StrictMode>
    <MantineProvider
      theme={theme}
      forceColorScheme="light"
      colorSchemeManager={fixedColorScheme}
    >
      <MotionConfig reducedMotion="user">
        <LazyMotion features={domAnimation} strict>
          <QueryClientProvider client={queryClient}>
            <BrowserRouter>
              <App />
            </BrowserRouter>
          </QueryClientProvider>
        </LazyMotion>
      </MotionConfig>
    </MantineProvider>
  </StrictMode>,
);
