import "@mantine/core/styles.layer.css";
import {
  createTheme,
  localStorageColorSchemeManager,
  MantineProvider,
} from "@mantine/core";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { domAnimation, LazyMotion, MotionConfig } from "motion/react";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router";
import { App } from "./App";
import "./theme.css";

const theme = createTheme({
  fontFamily:
    'system-ui, "PingFang SC", "Microsoft YaHei", "Noto Sans SC", sans-serif',
  defaultRadius: "md",
  primaryColor: "green",
});
const colorSchemeManager = localStorageColorSchemeManager({
  key: "xder-chat-color-scheme",
});
const queryClient = new QueryClient({
  defaultOptions: { queries: { retry: false, staleTime: 10_000 } },
});

const root = document.getElementById("root");
if (!root) throw new Error("找不到应用挂载点。");

createRoot(root).render(
  <StrictMode>
    <MantineProvider
      theme={theme}
      defaultColorScheme="auto"
      colorSchemeManager={colorSchemeManager}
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
