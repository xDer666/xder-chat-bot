const MiB = 1024 * 1024;
const maxImageBytes = 512 * 1024;
const maxSide = 2048;
const maxPixels = 4_000_000;
export const maxImageCount = 4;
export const maxTotalImageBytes = 2 * MiB;
export const acceptedImages =
  "image/png,image/jpeg,image/jpg,.jpg,.jpeg,image/webp,image/gif";

export class ChatImageError extends Error {}

function rasterMime(header: string) {
  if (header.startsWith("\x89PNG\r\n\x1a\n")) return "image/png";
  if (header.startsWith("\xff\xd8\xff")) return "image/jpeg";
  if (header.startsWith("RIFF") && header.slice(8, 12) === "WEBP")
    return "image/webp";
  if (/^GIF8[79]a/.test(header)) return "image/gif";
  return undefined;
}

// Only local raster bytes reach the decoder, never clipboard HTML, URLs or SVG.
async function rasterFile(file: File) {
  if (file.size > 20 * MiB)
    throw new ChatImageError("原图不能超过 20 MiB，请先缩小图片。");
  const header = await file.slice(0, 12).arrayBuffer();
  const bytes = String.fromCharCode(...new Uint8Array(header));
  // Trust the file signature over the browser-provided MIME. Mobile browsers
  // may report image/jpg, an empty type, or another non-standard JPEG type.
  const mime = rasterMime(bytes);
  if (!mime)
    throw new ChatImageError(
      "请选择 PNG、JPEG、WebP 或 GIF 图片。HEIC/HEIF 等格式请先在相册中导出为 JPEG，仅修改扩展名无效。",
    );
  return { blob: file.slice(0, file.size, mime), mime };
}

// Count decoded bytes including the final partial base64 group. Invalid input
// must never become an <img> URL, even if a caller supplied a bad draft.
export function imageBytes(data: string) {
  const length = data.length - data.indexOf(",") - 1;
  if (
    length > Math.ceil(maxImageBytes / 3) * 4 ||
    length % 4 !== 0 ||
    !/^data:image\/(?:png|jpeg);base64,[A-Za-z0-9+/]+={0,2}$/.test(data)
  )
    return Infinity;
  const padding = data.endsWith("==") ? 2 : data.endsWith("=") ? 1 : 0;
  const size = (length / 4) * 3 - padding;
  return size <= maxImageBytes ? size : Infinity;
}

function encode(canvas: HTMLCanvasElement, mime: string) {
  return new Promise<Blob>((resolve, reject) => {
    canvas.toBlob(
      (blob) => (blob?.size ? resolve(blob) : reject(new Error())),
      mime,
      0.74,
    );
  });
}

async function asDataURL(blob: Blob, mime: "image/jpeg" | "image/png") {
  const result = await new Promise<string>((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => {
      if (typeof reader.result === "string") resolve(reader.result);
      else reject(new Error());
    };
    reader.onerror = reader.onabort = () => reject(new Error());
    reader.readAsDataURL(blob);
  });
  // Mobile encoders may supply a MIME alias or no MIME at all. Check the
  // actual encoded bytes before replacing the prefix (canvas can fall back to PNG).
  const payload = result.slice(result.indexOf(",") + 1);
  const data = `data:${mime};base64,${payload}`;
  if (
    imageBytes(data) !== blob.size ||
    rasterMime(atob(payload.slice(0, 16))) !== mime
  )
    throw new ChatImageError("图片编码失败，请换用其他浏览器或图片重试。");
  return data;
}

export async function prepareChatImage(file: File) {
  const source = await rasterFile(file);
  const image = new Image();
  const canvas = document.createElement("canvas");
  const url = URL.createObjectURL(source.blob);
  try {
    // Check intrinsic dimensions before explicitly decoding into a bitmap.
    await new Promise<void>((resolve, reject) => {
      image.decoding = "async";
      image.onload = () => resolve();
      image.onerror = () => reject(new Error());
      image.src = url;
    });
    const { naturalWidth: width, naturalHeight: height } = image;
    if (!width || !height || width * height > 50_000_000)
      throw new ChatImageError("原图尺寸过大或无效，请先缩小图片。");
    await image.decode();
    let scale = Math.min(
      1,
      maxSide / Math.max(width, height),
      Math.sqrt(maxPixels / (width * height)),
    );
    // Redraw even small files to remove embedded metadata. Prefer lossless
    // screenshots, then shrink JPEGs from the original rather than recompressing.
    for (let attempt = 0; attempt < 4; attempt++) {
      canvas.width = Math.max(1, Math.floor(width * scale));
      canvas.height = Math.max(1, Math.floor(height * scale));
      const context = canvas.getContext("2d");
      if (!context) throw new Error();
      context.imageSmoothingQuality = "high";
      context.drawImage(image, 0, 0, canvas.width, canvas.height);
      if (attempt === 0 && source.mime !== "image/jpeg") {
        const png = await encode(canvas, "image/png");
        if (png.size <= maxImageBytes) return asDataURL(png, "image/png");
      }
      // JPEG has no alpha channel; keep transparent areas white, not black.
      context.globalCompositeOperation = "destination-over";
      context.fillStyle = "white";
      context.fillRect(0, 0, canvas.width, canvas.height);
      const jpeg = await encode(canvas, "image/jpeg");
      if (jpeg.size <= maxImageBytes) return asDataURL(jpeg, "image/jpeg");
      scale *= Math.min(0.85, Math.sqrt(maxImageBytes / jpeg.size) * 0.9);
    }
    throw new ChatImageError("压缩后仍超过 512 KiB，请尝试更小的图片。");
  } finally {
    URL.revokeObjectURL(url);
    canvas.width = canvas.height = 0;
  }
}
