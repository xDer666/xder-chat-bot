import { useEffect, useRef, useState } from "react";
import styles from "./stage.module.css";

// 素材可选。Vite 只导入实际存在的文件地址；没有原片时不发占位请求。
const clips = import.meta.glob<string>("./bedroom.{mp4,webm}", {
  eager: true,
  query: "?url",
  import: "default",
});
const bedroomClip = clips["./bedroom.mp4"] ?? clips["./bedroom.webm"];

export function BedroomBackground() {
  return (
    <div className={styles.bedroom}>
      <div className={styles.bedroomView}>
        {bedroomClip && <BedroomLoop src={bedroomClip} />}
      </div>
    </div>
  );
}

function BedroomLoop({ src }: { src: string }) {
  const videoRef = useRef<HTMLVideoElement>(null);
  const [ready, setReady] = useState(false);

  useEffect(() => {
    const video = videoRef.current;
    if (!video) return;

    const reducedMotion = window.matchMedia("(prefers-reduced-motion: reduce)");
    const pause = () => video.pause();
    const syncPlayback = () => {
      if (document.hidden || reducedMotion.matches) {
        pause();
        return;
      }
      // 首次可见时才加载，之后只续播，不因切换标签页而重置进度。
      if (!video.hasAttribute("src")) video.src = src;
      if (video.paused && !video.error) {
        void video.play().catch(() => {
          // 省电策略可能拒绝自动播放，切到后台也会中断 play()。
          // 只有 playing 事件会显示视频，未开播时保留同构图的静态首帧。
        });
      }
    };

    document.addEventListener("visibilitychange", syncPlayback);
    window.addEventListener("pagehide", pause);
    window.addEventListener("pageshow", syncPlayback);
    reducedMotion.addEventListener("change", syncPlayback);
    syncPlayback();

    return () => {
      document.removeEventListener("visibilitychange", syncPlayback);
      window.removeEventListener("pagehide", pause);
      window.removeEventListener("pageshow", syncPlayback);
      reducedMotion.removeEventListener("change", syncPlayback);
      pause();
      video.removeAttribute("src");
      video.load();
    };
  }, [src]);

  return (
    <video
      ref={videoRef}
      className={styles.bedroomVideo}
      data-ready={ready || undefined}
      aria-hidden="true"
      muted
      loop
      playsInline
      preload="none"
      disablePictureInPicture
      disableRemotePlayback
      onPlaying={() => setReady(true)}
      onError={() => setReady(false)}
    />
  );
}
