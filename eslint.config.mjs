import tseslint from "typescript-eslint";

export default tseslint.config(
  { ignores: ["**/dist/**", "playwright-report/**", "test-results/**"] },
  // apps/world 是内置的第三方项目（MIT），按上游原样保留，不套我们的规则。
  { ignores: ["**/dist/**", "playwright-report/**", "test-results/**", "apps/world/**"] },
  ...tseslint.configs.recommended,
);
