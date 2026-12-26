#!/usr/bin/env node
// 把 plugins/writing-style 安装到 XDerChatBot 的 plugin-packages 目录，
// 并生成带绝对路径的 plugin.json（宿主不解析相对路径，也不执行安装脚本）。
//
// 安装方式是「原地覆盖」，不再 rm(target, {recursive:true})：宿主的 MCP 子进程
// 工作目录就在目标包里，Windows 会锁住那个目录，删整棵目录必然 EBUSY。
// 代价是源目录里已经删掉的旧文件会残留在目标里，所以最后用 pruneOrphans 清孤儿条目。
import { cp, mkdir, readdir, rename, rm, writeFile } from 'node:fs/promises';
import { existsSync } from 'node:fs';
import path from 'node:path';
import process from 'node:process';
import { fileURLToPath } from 'node:url';

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const source = path.join(repoRoot, 'plugins', 'writing-style');
const localAppData = process.env.LOCALAPPDATA || path.join(process.env.USERPROFILE || '', 'AppData', 'Local');
const dataDir = process.env.XDER_DATA_DIR || path.join(localAppData, 'XDerChatBot');
const target = path.join(dataDir, 'plugin-packages', 'writing-style');
const cacheDir = path.join(dataDir, 'writing-style', 'cache');
const manifestPath = path.join(target, 'plugin.json');
const manifestTempPath = path.join(target, '.plugin.json.tmp');

// 由本脚本生成、源目录里没有、也不算孤儿。
const generatedEntries = new Set(['plugin.json']);

function errorText(error) {
  return error && error.message ? error.message : String(error);
}

// 收集源目录里的全部相对路径（文件与目录），用来判断目标里的同名条目是否还有源。
async function collectSourceEntries(relative = '') {
  const entries = await readdir(relative ? path.join(source, relative) : source, { withFileTypes: true });
  const found = new Set();
  for (const entry of entries) {
    const child = relative ? path.join(relative, entry.name) : entry.name;
    found.add(child);
    if (entry.isDirectory()) {
      for (const nested of await collectSourceEntries(child)) found.add(nested);
    }
  }
  return found;
}

// 原地覆盖不会删除源目录里已经没有的条目，这里按「源目录有没有同路径条目」清掉；
// 删除失败只警告并跳过，不让整个安装失败。
async function pruneOrphans() {
  const keep = await collectSourceEntries();
  const removed = [];
  const failures = [];

  async function walk(relative) {
    const dir = relative ? path.join(target, relative) : target;
    let entries;
    try {
      entries = await readdir(dir, { withFileTypes: true });
    } catch (error) {
      failures.push({ path: relative || '.', reason: errorText(error) });
      return;
    }
    for (const entry of entries) {
      const child = relative ? path.join(relative, entry.name) : entry.name;
      if (!relative && generatedEntries.has(entry.name)) continue;
      if (keep.has(child)) {
        if (entry.isDirectory()) await walk(child);
        continue;
      }
      try {
        await rm(path.join(target, child), { recursive: true, force: true });
        removed.push(child);
      } catch (error) {
        failures.push({ path: child, reason: errorText(error) });
      }
    }
  }

  await walk('');
  return { removed, failures };
}

// 先写临时文件再 rename，避免宿主读到半截 plugin.json。
async function writeManifestAtomic(manifest) {
  await writeFile(manifestTempPath, JSON.stringify(manifest, null, 2) + '\n', 'utf8');
  try {
    await rename(manifestTempPath, manifestPath);
  } catch (error) {
    // rename 万一被占用挡下，退回直接覆盖，但仍要告警。
    await cp(manifestTempPath, manifestPath, { force: true });
    await rm(manifestTempPath, { force: true });
    console.warn('  警告：plugin.json 原子替换失败，已改为直接覆盖（' + errorText(error) + '）');
  }
}

async function main() {
  await mkdir(target, { recursive: true });

  const copied = [];
  for (const directory of ['mcp', 'skills']) {
    await cp(path.join(source, directory), path.join(target, directory), { recursive: true, force: true });
    copied.push(directory + '/');
  }
  await cp(path.join(source, 'NOTICE.md'), path.join(target, 'NOTICE.md'), { force: true });
  copied.push('NOTICE.md');

  const uiSource = path.join(source, 'ui');
  const hasUI = existsSync(path.join(uiSource, 'index.html'));
  if (hasUI) {
    await cp(uiSource, path.join(target, 'ui'), { recursive: true, force: true });
    copied.push('ui/');
  }

  const manifest = {
    id: 'writing-style',
    name: '文笔与网感',
    version: '1.0.0',
    description: '让大肥鱼学会像真人说话：内置中文网络热梗库（10808 条）与真实对话语气样本，自动从 GitHub 更新。',
    kind: 'bundle',
    mcpServers: [
      {
        id: 'corpus',
        command: process.execPath,
        args: [path.join(target, 'mcp', 'server.mjs')],
        cwd: target,
        env: { XDER_WRITING_CACHE: cacheDir },
      },
    ],
    skills: [
      { name: 'human-tone', description: '怎么写得像真人在打字：句子结构、标点习惯、要避免的模型腔、真人接话方式与对照示例。', path: 'skills/human-tone/SKILL.md' },
      { name: 'meme-usage', description: '网络热梗的使用规范：什么场合用、什么场合别用、频率上限，以及查梗/刷梗工具怎么调用。', path: 'skills/meme-usage/SKILL.md' },
    ],
  };
  if (hasUI) {
    manifest.ui = {
      entry: 'ui/index.html',
      title: '文笔与网感',
      description: '语料库说明与使用方式。',
      slots: ['plugin.detail.view'],
    };
  }
  await writeManifestAtomic(manifest);

  const { removed, failures } = await pruneOrphans();

  console.log('已安装到 ' + target);
  console.log('  node   : ' + process.execPath);
  console.log('  server : ' + path.join(target, 'mcp', 'server.mjs'));
  console.log('  cache  : ' + cacheDir);
  console.log('  复制   : ' + copied.join(' '));
  console.log('  清单   : plugin.json 已原子写入（临时文件 + rename）');
  console.log('  清理   : ' + (removed.length === 0 ? '没有孤儿文件' : '已清理 ' + removed.length + ' 项 → ' + removed.join(' ')));
  if (failures.length > 0) {
    console.warn('  清理警告：' + failures.length + ' 项没删掉（已跳过，安装继续） → ' + failures.map((item) => item.path + '（' + item.reason + '）').join(' '));
  }
  console.log('');
  console.log('提示：如果插件正在运行，技能改动需要停用再启用（或重启宿主）才生效。');
}

main().catch((error) => {
  console.error('安装失败：' + errorText(error));
  process.exit(1);
});
