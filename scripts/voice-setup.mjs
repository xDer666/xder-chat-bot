import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { createReadStream, cpSync, existsSync, mkdirSync, readdirSync, rmSync, statSync } from "node:fs";
import { basename, dirname, join } from "node:path";
import { dataDirectory } from "./lib/paths.mjs";

const voiceRoot =
  process.env.XDER_VOICE_DIR?.trim() || join(dataDirectory(), "voice");
const downloads = join(voiceRoot, "downloads");
const breezeDir = join(voiceRoot, "breeze");
const serverDir = join(breezeDir, "server");
const modelDir = join(breezeDir, "models");
const modelPath = join(modelDir, "breeze-tts-2-q8_0.gguf");
const asrDir = join(voiceRoot, "asr");
const asrPackage =
  "sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2025-09-09";
const asrModel = join(asrDir, asrPackage, "model.int8.onnx");
const asrTokens = join(asrDir, asrPackage, "tokens.txt");
const speakerDir = join(voiceRoot, "speaker");
const speakerFile = "3dspeaker_speech_campplus_sv_zh-cn_16k-common.onnx";
const speakerModel = join(speakerDir, speakerFile);
const voicesDir = join(breezeDir, "voices");
const defaultVoiceId = "dafeiyu";
const defaultVoiceRefText =
  "你好呀，我是大肥鱼。今天也想和你好好说说话，不管说什么都可以。";
const defaultVoiceInstruction =
  "A soft, youthful, slightly playful young woman's voice, gentle and a little shy, warm and natural, speaking Mandarin like a close friend on a phone call.";

const asset =
  process.platform === "win32"
    ? {
        file: "breeze-tts-2-v0.1.7-windows-x64-vulkan.zip",
        sha256:
          "63fb117e5c6b04e33ac513d6ca80c621d01bdbdebcf7a8486f872d181ae3c88f",
        serverName: "breeze-server.exe",
      }
    : process.platform === "linux"
      ? {
          file: "breeze-tts-2-v0.1.7-linux-x64-vulkan.tar.gz",
          sha256:
            "fafde710eee91909a09ab90a36c0d31c86a7742a088258e5c49d50e1d849f376",
          serverName: "breeze-server",
        }
      : null;
if (!asset) {
  console.error("voice:setup 目前支持 Windows x64 与 Linux x64。");
  process.exit(1);
}
const githubMirror = (
  process.env.XDER_GITHUB_MIRROR?.trim() || "https://gh-proxy.com/"
).replace(/\/?$/, "/");
const hfMirror = (
  process.env.XDER_HF_MIRROR?.trim() || "https://hf-mirror.com"
).replace(/\/$/, "");
const breezeUrl =
  githubMirror +
  "https://github.com/HoppouAI/Breeze-TTS-2.cpp/releases/download/v0.1.7/" +
  asset.file;
const modelUrl =
  hfMirror +
  "/HoppouAI/Breeze-TTS-2.cpp/resolve/main/breeze-tts-2-q8_0.gguf?download=true";
const asrUrl =
  githubMirror +
  "https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/" +
  asrPackage +
  ".tar.bz2";
const speakerUrl =
  githubMirror +
  "https://github.com/k2-fsa/sherpa-onnx/releases/download/speaker-recongition-models/" +
  speakerFile;
const curlCommand = process.platform === "win32" ? "curl.exe" : "curl";

function run(command, args, label) {
  const result = spawnSync(command, args, { stdio: "inherit", windowsHide: false });
  if (result.error) throw new Error(`${label}：${result.error.message}`);
  if (result.status !== 0)
    throw new Error(`${label}失败（exit ${result.status}）`);
}

async function hashFile(path) {
  const hash = createHash("sha256");
  for await (const chunk of createReadStream(path)) hash.update(chunk);
  return hash.digest("hex");
}

function download(url, destination) {
  mkdirSync(dirname(destination), { recursive: true });
  console.log(`↓ ${basename(destination)}`);
  run(
    curlCommand,
    [
      "-L",
      "--fail",
      "--retry",
      "5",
      "--retry-all-errors",
      "--retry-delay",
      "3",
      "-C",
      "-",
      "-o",
      destination,
      url,
    ],
    `下载 ${basename(destination)}`,
  );
}

function extract(archive, destination) {
  mkdirSync(destination, { recursive: true });
  run(
    process.platform === "win32" ? "tar.exe" : "tar",
    ["-xf", archive, "-C", destination],
    `解压 ${basename(archive)}`,
  );
}

function findFile(directory, name, depth = 0) {
  if (depth > 5 || !existsSync(directory)) return null;
  for (const entry of readdirSync(directory, { withFileTypes: true })) {
    const full = join(directory, entry.name);
    if (entry.isFile() && entry.name === name) return full;
    if (entry.isDirectory()) {
      const found = findFile(full, name, depth + 1);
      if (found) return found;
    }
  }
  return null;
}

async function installBreezeServer() {
  const serverExe = join(serverDir, asset.serverName);
  if (existsSync(serverExe)) {
    console.log(`✓ Breeze-TTS 已安装：${serverExe}`);
    return;
  }
  const archive = join(downloads, asset.file);
  const wrongSize =
    process.platform === "win32" &&
    existsSync(archive) &&
    statSync(archive).size !== 72930161;
  if (!existsSync(archive) || wrongSize) {
    if (existsSync(archive)) rmSync(archive, { force: true });
    download(breezeUrl, archive);
  }
  if (process.platform === "win32") {
    const size = statSync(archive).size;
    if (size !== 72930161) throw new Error(`Breeze 安装包大小不对：${size}`);
  }
  const digest = await hashFile(archive);
  if (digest !== asset.sha256)
    throw new Error(`Breeze 安装包 sha256 不匹配：${digest}`);
  const staging = join(downloads, "breeze-extract");
  rmSync(staging, { recursive: true, force: true });
  extract(archive, staging);
  const extracted = findFile(staging, asset.serverName);
  if (!extracted) throw new Error("Breeze 安装包里没有找到 breeze-server");
  rmSync(serverDir, { recursive: true, force: true });
  mkdirSync(serverDir, { recursive: true });
  cpSync(dirname(extracted), serverDir, { recursive: true });
  rmSync(staging, { recursive: true, force: true });
  console.log(`✓ Breeze-TTS 已安装：${join(serverDir, asset.serverName)}`);
}

async function installBreezeModel() {
  const expectedSize = 3568844480;
  const expectedSha =
    "a02bcc4b69b0601032727f8040c4942149b1b73aa0f69022fe5aaa6a8f0ef879";
  if (existsSync(modelPath)) {
    if (statSync(modelPath).size === expectedSize) {
      console.log(`✓ Breeze q8_0 模型已存在：${modelPath}`);
      return;
    }
    rmSync(modelPath, { force: true });
  }
  download(modelUrl, modelPath);
  const size = statSync(modelPath).size;
  if (size !== expectedSize) throw new Error(`Breeze 模型大小不对：${size}`);
  console.log("… 校验 q8_0 模型 sha256（3.4GB，稍等）");
  const digest = await hashFile(modelPath);
  if (digest !== expectedSha)
    throw new Error(`Breeze 模型 sha256 不匹配：${digest}`);
  console.log(`✓ Breeze q8_0 模型已下载并校验：${modelPath}`);
}

async function installAsr() {
  if (existsSync(asrModel) && existsSync(asrTokens)) {
    console.log(`✓ SenseVoice 已安装：${asrModel}`);
    return;
  }
  const archive = join(downloads, asrPackage + ".tar.bz2");
  if (!existsSync(archive) || statSync(archive).size !== 165783878) {
    if (existsSync(archive)) rmSync(archive, { force: true });
    download(asrUrl, archive);
  }
  extract(archive, asrDir);
  if (!existsSync(asrModel) || !existsSync(asrTokens))
    throw new Error("SenseVoice 解压后没有找到 model.int8.onnx / tokens.txt");
  console.log(`✓ SenseVoice 已安装：${asrModel}`);
}

async function installSpeakerModel() {
  const expectedSize = 28281139;
  if (existsSync(speakerModel) && statSync(speakerModel).size === expectedSize) {
    console.log(`✓ CAM++ 说话人向量模型已存在：${speakerModel}`);
    return;
  }
  rmSync(speakerModel, { force: true });
  download(speakerUrl, speakerModel);
  const size = statSync(speakerModel).size;
  if (size !== expectedSize) throw new Error(`CAM++ 模型大小不对：${size}`);
  console.log(`✓ CAM++ 说话人向量模型已下载并校验：${speakerModel}`);
}

async function installDefaultVoice() {
  const voiceFile = join(voicesDir, `${defaultVoiceId}.breeze`);
  if (existsSync(voiceFile)) {
    console.log(`✓ 固定音色已存在：${voiceFile}`);
    return;
  }
  mkdirSync(voicesDir, { recursive: true });
  const cli = join(
    serverDir,
    process.platform === "win32" ? "breeze-cli.exe" : "breeze-cli",
  );
  if (!existsSync(cli))
    throw new Error("缺少 breeze-cli，无法生成默认固定音色");
  const refWav = join(downloads, "dafeiyu-ref.wav");
  console.log("… 生成默认固定音色（需要加载 Breeze 模型，约 20–30 秒）");
  run(
    cli,
    [
      modelPath,
      "--text",
      defaultVoiceRefText,
      "--instruction",
      defaultVoiceInstruction,
      "--seed",
      "42",
      "--output",
      refWav,
    ],
    "生成默认音色参考音频",
  );
  run(
    cli,
    [
      modelPath,
      "--ref-audio",
      refWav,
      "--ref-text",
      defaultVoiceRefText,
      "--save-voice",
      defaultVoiceId,
      "--voices-dir",
      voicesDir,
      "--description",
      "大肥鱼默认固定音色（文字描述 + seed 42 生成的参考音频）",
    ],
    "保存默认固定音色",
  );
  rmSync(refWav, { force: true });
  if (!existsSync(voiceFile))
    throw new Error("默认固定音色文件生成失败");
  console.log(`✓ 默认固定音色已保存：${voiceFile}`);
}

try {
  mkdirSync(voiceRoot, { recursive: true });
  await installBreezeServer();
  await installBreezeModel();
  await installAsr();
  await installSpeakerModel();
  await installDefaultVoice();
  console.log("");
  console.log("本地语音已就绪。重新打开通话页即可；Breeze 会由服务端按需启动。");
  console.log(`语音目录：${voiceRoot}`);
} catch (error) {
  console.error(`voice:setup 失败：${error instanceof Error ? error.message : String(error)}`);
  console.error("可用 XDER_GITHUB_MIRROR / XDER_HF_MIRROR 指定镜像后重试。");
  process.exitCode = 1;
}
