import { Live2dPanel } from "../panels/Live2dPanel";
import type { PluginPanelProps } from "../panels/registry";

// 注册表已按插件懒加载；两个入口共用模型库和同一份当前模型署名。
export function PortraitSettings(_props: PluginPanelProps) {
  return <Live2dPanel />;
}

export default PortraitSettings;
