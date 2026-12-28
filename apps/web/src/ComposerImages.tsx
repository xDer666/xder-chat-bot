import { ActionIcon, FileButton } from "@mantine/core";
import {
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ClipboardEvent,
  type DragEvent,
} from "react";
import {
  acceptedImages,
  ChatImageError,
  imageBytes,
  maxImageCount,
  maxTotalImageBytes,
  prepareChatImage,
} from "./chatImages";
import { Icon } from "./Icon";
import styles from "./Composer.module.css";

export interface ComposerImageProps {
  images?: string[];
  onImagesChange?: (images: string[]) => void;
  imageScope?: string;
}

function transferredFiles(data: DataTransfer) {
  if (data.files.length) return Array.from(data.files);
  // Some clipboard implementations only expose images through items.
  const files: File[] = [];
  for (const item of data.items) {
    if (item.kind !== "file") continue;
    const file = item.getAsFile();
    if (file) files.push(file);
  }
  return files;
}

export function useComposerImages({
  images = [],
  onImagesChange,
  imageScope,
  disabled,
}: ComposerImageProps & { disabled: boolean }) {
  const queue = useRef<File[] | null>(null);
  const resetPicker = useRef<() => void>(null);
  const [pending, setPending] = useState(false);
  const [dragging, setDragging] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const editable = !!onImagesChange && !disabled;
  const sizes = useMemo(() => images.map(imageBytes), [images]);
  const total = sizes.reduce((sum, size) => sum + size, 0);
  const valid = images.length <= maxImageCount && total <= maxTotalImageBytes;
  const full = images.length >= maxImageCount || total >= maxTotalImageBytes;

  useLayoutEffect(() => {
    setPending(false);
    setDragging(false);
    setError(null);
    return () => {
      queue.current = null;
    };
  }, [imageScope, editable]);

  async function add(files: File[]) {
    if (!onImagesChange || !files.length) return;
    if (!editable) {
      setError("当前暂时无法添加图片，请稍后再试。");
      return;
    }
    const batch = queue.current ?? [];
    if (images.length + batch.length + files.length > maxImageCount) {
      setError(`一条消息最多添加 ${maxImageCount} 张图片，请减少选择。`);
      return;
    }
    if (total >= maxTotalImageBytes) {
      setError("图片合计不能超过 2 MiB，请先移除图片。");
      return;
    }
    batch.push(...files);
    if (queue.current) return;
    queue.current = batch;
    setPending(true);
    setError(null);

    // Append repeated pastes to this same ordered batch. Decode one file at
    // a time and publish once; switching sessions invalidates the whole job.
    const next = [...images];
    let bytes = total;
    for (const file of batch) {
      try {
        const data = await prepareChatImage(file);
        if (queue.current !== batch) return;
        const size = imageBytes(data);
        if (bytes + size > maxTotalImageBytes)
          throw new ChatImageError("图片合计不能超过 2 MiB，请减少图片。");
        bytes += size;
        next.push(data);
      } catch (reason) {
        if (queue.current !== batch) return;
        setError(
          reason instanceof ChatImageError
            ? reason.message
            : "图片读取失败，请检查文件或更换图片。",
        );
      }
    }
    queue.current = null;
    setPending(false);
    if (next.length !== images.length) onImagesChange(next);
  }

  function onPaste(event: ClipboardEvent) {
    const files = transferredFiles(event.clipboardData);
    if (!files.length) return;
    event.preventDefault();
    void add(files);
  }

  function onDragOver(event: DragEvent) {
    if (!event.dataTransfer.types.includes("Files")) return;
    event.preventDefault();
    event.dataTransfer.dropEffect = editable ? "copy" : "none";
    setDragging(editable);
  }

  function onDragLeave(event: DragEvent) {
    if (
      event.relatedTarget instanceof Node &&
      event.currentTarget.contains(event.relatedTarget)
    )
      return;
    setDragging(false);
  }

  function onDrop(event: DragEvent) {
    setDragging(false);
    const files = transferredFiles(event.dataTransfer);
    if (!files.length && !event.dataTransfer.types.includes("Files")) return;
    event.preventDefault();
    if (files.length) void add(files);
    else setError("请拖放本地图片文件。");
  }

  const picker = onImagesChange && (
    <FileButton
      key={imageScope}
      multiple
      accept={acceptedImages}
      disabled={!editable || full}
      resetRef={resetPicker}
      onChange={(files) => {
        resetPicker.current?.();
        void add(files);
      }}
    >
      {(props) => (
        <button
          {...props}
          type="button"
          className={styles.toolButton}
          aria-label="添加图片"
          aria-describedby="composer-hints"
          title={full ? "已达图片上限" : "添加图片，也可粘贴或拖放"}
          disabled={!editable || full}
        >
          <svg
            aria-hidden="true"
            width="21"
            height="21"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="1.7"
            strokeLinejoin="round"
          >
            <rect x="3" y="3" width="18" height="18" rx="3" />
            <circle cx="8.5" cy="8.5" r="1.5" />
            <path d="M3 17l5-5 4 4 5-6 4 5" />
          </svg>
        </button>
      )}
    </FileButton>
  );

  const previews = images.length > 0 && (
    <div className={styles.thumbnails} role="group" aria-label="待发送图片">
      {images.map((image, index) => (
        <div key={index} className={styles.thumbnail}>
          {Number.isFinite(sizes[index]) ? (
            <img src={image} alt={`图片 ${index + 1}`} draggable={false} />
          ) : (
            <Icon name="alert" />
          )}
          <ActionIcon
            type="button"
            className={styles.removeImage}
            aria-label={`移除第 ${index + 1} 张图片`}
            title="移除图片"
            variant="transparent"
            size="var(--chat-target-sm)"
            disabled={pending || !editable}
            onClick={() => {
              setError(null);
              onImagesChange?.(images.filter((_, i) => i !== index));
            }}
          >
            <Icon name="close" />
          </ActionIcon>
        </div>
      ))}
    </div>
  );

  return {
    pending,
    dragging,
    valid,
    error,
    dismiss: () => setError(null),
    events: onImagesChange ? { onPaste, onDragOver, onDragLeave, onDrop } : {},
    picker,
    previews,
  };
}
