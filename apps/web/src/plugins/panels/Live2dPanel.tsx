import type { ReactNode } from "react";
import { QPanelDetails, QPanelFrame } from "../../ui/PanelPrimitives";
import { ModelLibrarySection } from "../live2d/ModelLibrary";
import type { PluginPanelProps } from "./registry";
import styles from "./Live2dPanel.module.css";
import ui from "./Panel.module.css";

export type Live2dPanelProps = PluginPanelProps;

function Row({ term, children }: { term: string; children: ReactNode }) {
  return (
    <div className={styles.row}>
      <dt>{term}</dt>
      <dd>{children}</dd>
    </div>
  );
}

/**
 * 渲染：技术细节默认折叠，避免把运行时实现误当成可编辑配置。
 */
function RenderSection() {
  return (
    <QPanelDetails summary="渲染实现 · 只读" bodyClassName={styles.detailBody}>
      <dl className={styles.list}>
        <Row term="渲染栈">
          pixi.js + pixi-live2d-display-mulmotion（Cubism 4 UMD）。当前模型需要 49 个裁剪遮罩，超过官方 0.4.0 的 36 个上限；mulmotion 支持 999 个，可避免脸部黑块。
        </Row>
        <Row term="贴图分辨率">2048 · 使用模型自带的 textures-2048 贴图，不额外生成或压缩。</Row>
        <Row term="运行时脚本">依次加载 Cubism Core、pixi、cubism4，页面内共用。优先读取 live2d/runtime/，缺失时回退 CDN。</Row>
        <Row term="加载失败时">保留场景背景，仍可聊天和查看完整对话。</Row>
      </dl>
      <p className={ui.note}>
        手机与电脑共用全屏舞台。chat.background 显示室内场景，chat.stage 以近景展示角色。
        点右上角的历史图标可展开本次对话，点场景空白处可隐藏或恢复聊天界面。
      </p>
    </QPanelDetails>
  );
}

export function Live2dPanel() {
  return (
    <QPanelFrame className={ui.panel}>
      <ModelLibrarySection />
      <QPanelDetails summary="文件位置与固定限制" bodyClassName={styles.detailBody}>
        <p className={ui.note}>模型和三个运行时脚本保存在服务数据目录 live2d/（Windows：%LOCALAPPDATA%\XDerChatBot\live2d\）。这些文件不进仓库，也不随插件分发。此处不提供导出、打包或下载。</p>
      </QPanelDetails>
      <RenderSection />
    </QPanelFrame>
  );
}

export default Live2dPanel;
