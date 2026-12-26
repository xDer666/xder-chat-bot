import { Radio, Skeleton } from "@mantine/core";
import { lazy, Suspense } from "react";
import { QPanelDetails, QPanelFrame, QPanelSection } from "../../ui/PanelPrimitives";
import type { PluginPanelProps } from "../panels/registry";
import { FishPortrait } from "./FishPortrait";
import { usePortraitSource } from "./portraitSource";
import styles from "./PortraitSettings.module.css";

// 本机模式的描述文件、许可和渲染器与原创插画相互独立。
const LocalModelInfo = lazy(() => import("../panels/Live2dPanel"));

export function PortraitSettings(props: PluginPanelProps) {
  const [source, setSource] = usePortraitSource(props.characterId);
  return (
    <QPanelFrame>
      <QPanelSection title="角色形象" description="只在这台设备上切换，不改变其他人物的设置。">
        <div className={styles.picker}>
          {source === "original" && <FishPortrait className={styles.preview} />}
          <Radio.Group
            aria-label="立绘来源"
            value={source}
            onChange={(next) => {
              if (next === "local" || next === "original") setSource(next);
            }}
          >
            <div className={styles.sources}>
              <Radio
                label="原创大肥鱼"
                value="original"
                color="var(--hub-accent)"
                description="内置动态插画，无需下载模型。"
              />
              <Radio
                label="本机 Live2D"
                value="local"
                color="var(--hub-accent)"
                description="使用自己准备的模型，文件不随应用分发。"
              />
            </div>
          </Radio.Group>
        </div>
      </QPanelSection>
      {source === "local" ? (
        <Suspense fallback={<Skeleton height={96} radius="md" />}>
          <LocalModelInfo {...props} />
        </Suspense>
      ) : (
        <QPanelDetails summary="渲染实现 · 原创插画">
          <p className={styles.note}>
            宽屏显示完整立绘，手机使用淡色背景。开启系统的“减少动态效果”后，呼吸和眨眼会自动停止。
          </p>
        </QPanelDetails>
      )}
    </QPanelFrame>
  );
}
