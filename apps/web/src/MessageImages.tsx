import { Modal } from "@mantine/core";
import { useEffect, useMemo, useState } from "react";
import styles from "./MessageImages.module.css";

const DATA_IMAGE_PATTERN =
  /^data:image\/(?:png|jpeg);base64,[A-Za-z0-9+/]+={0,2}$/;

/** Only render the image data URLs produced by the attachment pipeline. */
function isRenderableImage(source: string): boolean {
  if (!DATA_IMAGE_PATTERN.test(source)) return false;
  const payload = source.slice(source.indexOf(",") + 1);
  return payload.length > 0 && payload.length % 4 === 0;
}

interface MessageImagesProps {
  images?: readonly string[];
  onImageLoad?: () => void;
}

export function MessageImages({ images, onImageLoad }: MessageImagesProps) {
  const safeImages = useMemo(
    () => (images ?? []).filter(isRenderableImage).slice(0, 4),
    [images],
  );
  const [selectedIndex, setSelectedIndex] = useState<number | null>(null);
  const selectedImage =
    selectedIndex === null ? undefined : safeImages[selectedIndex];

  useEffect(() => {
    if (selectedIndex !== null && !selectedImage) setSelectedIndex(null);
  }, [selectedImage, selectedIndex]);

  if (safeImages.length === 0) return null;

  return (
    <>
      <div className={styles.grid} data-count={safeImages.length}>
        {safeImages.map((source, index) => (
          <button
            className={styles.thumbnail}
            key={`${source.slice(0, 32)}-${index}`}
            type="button"
            aria-haspopup="dialog"
            aria-label={`查看图片 ${index + 1}/${safeImages.length}`}
            title="点击放大图片"
            onClick={() => setSelectedIndex(index)}
          >
            <img
              src={source}
              alt={`附件图片 ${index + 1}`}
              decoding="async"
              loading={index === 0 ? "eager" : "lazy"}
              onLoad={onImageLoad}
            />
          </button>
        ))}
      </div>
      <Modal
        opened={selectedImage !== undefined}
        onClose={() => setSelectedIndex(null)}
        title={
          selectedIndex === null
            ? "图片预览"
            : `图片预览 ${selectedIndex + 1}/${safeImages.length}`
        }
        centered
        closeOnClickOutside
        closeOnEscape
        closeButtonProps={{ "aria-label": "关闭图片预览" }}
        classNames={{
          content: styles.previewContent,
          header: styles.previewHeader,
          title: styles.previewTitle,
          body: styles.previewBody,
          close: styles.previewClose,
        }}
      >
        {selectedImage && selectedIndex !== null && (
          <figure className={styles.previewFigure}>
            <div className={styles.previewStage}>
              <img
                className={styles.previewImage}
                src={selectedImage}
                alt={`附件图片 ${selectedIndex + 1}`}
                decoding="async"
                onLoad={onImageLoad}
              />
            </div>
            {safeImages.length > 1 && (
              <figcaption className={styles.previewControls}>
                <button
                  className={styles.previewButton}
                  type="button"
                  disabled={selectedIndex === 0}
                  onClick={() => setSelectedIndex(Math.max(0, selectedIndex - 1))}
                >
                  上一张
                </button>
                <span aria-live="polite">{selectedIndex + 1}/{safeImages.length}</span>
                <button
                  className={styles.previewButton}
                  type="button"
                  disabled={selectedIndex === safeImages.length - 1}
                  onClick={() =>
                    setSelectedIndex(Math.min(safeImages.length - 1, selectedIndex + 1))
                  }
                >
                  下一张
                </button>
              </figcaption>
            )}
          </figure>
        )}
      </Modal>
    </>
  );
}
