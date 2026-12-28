#!/usr/bin/env node
// 声明式插件包校验器（只读；不联网、不修改文件、不执行包内任何代码）。
//
// 用法：node scripts/validate-plugin.mjs <包目录>
// 退出码：0 = 没有错误（可能有警告）；1 = 有错误，或用法不对。
//
// 规则来源是宿主当前实现，而不是文档愿望：
//   apps/server/internal/pluginhost/packages.go   清单字段、id 规则、kind、ui.entry、skills/mcpServers 基本约束
//   apps/server/internal/plugin/config.go         config 字段类型、默认值、min/max、select 选项
//   apps/server/internal/pluginhost/declarative.go 技能 128 KiB 上限与越界检查
//   apps/server/internal/api/plugins.go           ui 资产扩展名白名单与路径解析
//
// 关键前提：一个写错的包会让**整个** plugin-packages 目录加载失败（启动时应用起不来），
// 所以这里宁可提前报错，也不要让宿主在运行时才发现。

import { readFileSync, readdirSync, statSync } from "node:fs";
import path from "node:path";
import process from "node:process";

const MAX_SKILL_BYTES = 128 * 1024;
const MAX_ASSET_BYTES = 5 * 1024 * 1024;
const ID_PATTERN = /^[a-z][a-z0-9_-]{1,31}$/;
const RESERVED_IDS = new Set(["voice", "terminal", "proactive", "iterative-persona", "mcp-bridge"]);
const KINDS = new Set(["mcp", "skills", "bundle"]);
const CONFIG_TYPES = new Set(["boolean", "string", "number", "select", "secret"]);
const UI_ASSET_TYPES = new Set([".html", ".css", ".js", ".mjs", ".json", ".svg", ".png", ".webp", ".jpg", ".jpeg", ".woff2", ".ico"]);
const DANGEROUS_EXT = new Set([".exe", ".dll", ".so", ".dylib", ".node", ".bat", ".cmd", ".com", ".msi", ".scr", ".vbs", ".ps1", ".sh", ".jar"]);
const SCRIPT_EXT = new Set([".html", ".htm", ".js", ".mjs", ".css"]);
const PLACEHOLDER = /__[A-Z][A-Z0-9_]*__/;

// plugin.json 允许的字段，与 pluginhost.Package / DeclarativeMCPServer / DeclarativeSkill / PackageUI / plugin.ConfigField
// 的 json tag 一一对应。DisallowUnknownFields 对嵌套对象同样生效，所以每一层都要查。
const MANIFEST_FIELDS = new Set(["id", "name", "version", "description", "kind", "official", "native", "config", "mcpServers", "skills", "systemPrompt", "diagnostics", "ui"]);
const CONFIG_FIELDS = new Set(["key", "label", "description", "type", "default", "options", "group", "advanced", "secret", "restartRequired", "min", "max", "placeholder"]);
const OPTION_FIELDS = new Set(["value", "label"]);
const SERVER_FIELDS = new Set(["id", "command", "args", "env", "cwd", "hiddenTools", "toolRules"]);
const TOOL_RULE_FIELDS = new Set(["tool", "exposeAs", "hidden", "requireConfig"]);
const DIAGNOSTICS_FIELDS = new Set(["tool", "timeoutMs", "cacheSeconds"]);
const SYSTEM_PROMPT_FIELDS = new Set(["sections"]);
const PROMPT_SECTION_FIELDS = new Set(["name", "order", "tool", "timeoutMs", "maxChars", "cacheSeconds"]);
const SKILL_FIELDS = new Set(["name", "description", "path"]);
const UI_FIELDS = new Set(["entry", "title", "description", "slots"]);
// 宿主真正渲染的命名槽位，与 apps/web/src/plugins/slots/types.ts 的 SlotName 一一对应，
// 改这里时要一起改那一处。plugin.detail.view 不在列表里：它是插件详情页的 iframe 通道，
// 由 ui.entry 本身触发，不是槽位名，写进 ui.slots 会被宿主当未知槽位跳过。
const KNOWN_SLOTS = ["chat.stage", "chat.background"];

const findings = [];
const pass = (text) => findings.push({ tier: "ok", text });
const warn = (text) => findings.push({ tier: "warn", text });
const fail = (text) => findings.push({ tier: "error", text });

const BACKSLASH = 92;
const SLASH = 47;

function isObject(value) {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isAbsoluteish(target) {
  if (path.isAbsolute(target)) return true;
  // Windows 盘符只有 C:/... 或 C:\\... 是绝对路径；C:foo 是相对路径。
  if (/^[A-Za-z]:[\\/]/.test(target)) return true;
  // POSIX / UNC paths.
  const first = target.charCodeAt(0);
  const second = target.charCodeAt(1);
  return (first === BACKSLASH || first === SLASH) && (second === BACKSLASH || second === SLASH);
}

function toSlash(target) {
  return String(target).split(String.fromCharCode(BACKSLASH)).join("/");
}

// 把清单里的包内相对路径解析成绝对路径，并给出「绝对路径」「越界」两个判断。
function resolveInside(root, rel) {
  const slashed = toSlash(rel);
  const full = path.resolve(root, slashed.split("/").join(path.sep));
  const rootAbs = path.resolve(root);
  const inside = full === rootAbs || full.toLowerCase().startsWith(rootAbs.toLowerCase() + path.sep);
  return { full, absolute: isAbsoluteish(slashed), escapes: !inside };
}

function unknownKeys(value, allowed, label) {
  const extra = Object.keys(value).filter((key) => !allowed.has(key));
  if (extra.length > 0) {
    fail(label + " 出现未知字段：" + extra.join("、") + "（宿主用 DisallowUnknownFields 严格解码，多一个字段就拒绝整个插件目录）");
  }
  return extra;
}

function walkPackage(root, visit) {
  const stack = [""];
  let guard = 0;
  while (stack.length > 0 && guard < 4000) {
    const rel = stack.pop();
    guard += 1;
    const abs = rel === "" ? root : path.join(root, rel.split("/").join(path.sep));
    let entries;
    try {
      entries = readdirSync(abs, { withFileTypes: true });
    } catch (error) {
      warn("无法读取目录 " + (rel || ".") + "：" + (error && error.message ? error.message : String(error)));
      continue;
    }
    for (const entry of entries) {
      const childRel = rel === "" ? entry.name : rel + "/" + entry.name;
      const childAbs = path.join(abs, entry.name);
      visit(childRel, childAbs, entry);
      if (entry.isDirectory() && childRel.split("/").length < 8) stack.push(childRel);
    }
  }
}

// ───────────────────────────── 清单结构 ─────────────────────────────

function checkManifestShape(manifest) {
  if (!isObject(manifest)) {
    fail("plugin.json 顶层必须是 JSON 对象");
    return false;
  }
  // core 单独报一条更具体的错误，不再混进通用「未知字段」列表。
  const manifestFields = new Set([...MANIFEST_FIELDS, "core"]);
  const extra = unknownKeys(manifest, manifestFields, "plugin.json");
  if (extra.length === 0) pass("plugin.json 没有未知字段（含嵌套对象）");
  if ("core" in manifest) {
    fail("core 不是清单字段：它是宿主内部的只读标记（Go 结构体上为 json:\"-\"），写进 plugin.json 会被当成未知字段，整个目录加载失败");
  }
  if ("official" in manifest || "native" in manifest) {
    warn("official / native 由宿主写死（声明式包一律为 false），写在这里没有效果，可以删掉");
  }
  return true;
}

function checkIdentity(manifest, root) {
  const id = manifest.id;
  if (typeof id !== "string" || id === "") {
    fail("id 必填，且必须是字符串");
  } else if (!ID_PATTERN.test(id)) {
    fail("id \"" + id + "\" 不合法：必须是 ^[a-z][a-z0-9_-]{1,31}$（2–32 位，首字符小写字母，其余小写字母/数字/下划线/连字符）");
  } else if (RESERVED_IDS.has(id)) {
    fail("id \"" + id + "\" 是官方保留 id（" + [...RESERVED_IDS].join("、") + "），声明式包不能用");
  } else {
    pass("id 合法且不在保留列表：" + id);
  }

  if (typeof manifest.name !== "string" || manifest.name.trim() === "") {
    warn("name 为空：插件中心会用 id 代替显示名");
  } else {
    pass("name：" + manifest.name);
  }

  if (typeof manifest.version !== "string" || manifest.version.trim() === "") {
    fail("version 必填，且必须是非空字符串（宿主不解析语义化版本，但缺了直接拒绝）");
  } else {
    if (/^\d+\.\d+\.\d+/.test(manifest.version)) pass("version：" + manifest.version);
    else warn("version \"" + manifest.version + "\" 不是 x.y.z 形式；宿主只要求非空，但建议用语义化版本，方便自己排查");
  }

  if (typeof manifest.description !== "string" || manifest.description.trim() === "") {
    warn("description 为空：插件中心列表会显示空白简介");
  }

  if (typeof id === "string" && id !== "") {
    const dirName = path.basename(path.resolve(root));
    if (dirName !== id) {
      warn("目录名 \"" + dirName + "\" 与 id \"" + id + "\" 不一致：宿主以 plugin.json 的 id 为准。复制模板创建新包时请改用唯一 id，建议目录同名");
    }
  }
}

function checkKind(manifest) {
  const servers = Array.isArray(manifest.mcpServers) ? manifest.mcpServers.length : 0;
  const skills = Array.isArray(manifest.skills) ? manifest.skills.length : 0;
  const hasUi = isObject(manifest.ui);
  const hasSystemPrompt = isObject(manifest.systemPrompt);

  if (servers === 0 && skills === 0 && !hasUi && !hasSystemPrompt) {
    fail("包没有任何贡献：mcpServers / skills / systemPrompt / ui 至少要声明一个，否则宿主拒绝加载");
    return;
  }

  let inferred = null;
  if (servers > 0 && skills > 0) inferred = "bundle";
  else if (servers > 0) inferred = "mcp";
  else inferred = "skills";

  const declared = manifest.kind;
  if (declared === undefined || declared === null || declared === "") {
    pass("kind 省略，由宿主推断为 " + inferred);
    return;
  }
  if (typeof declared !== "string" || !KINDS.has(declared)) {
    fail("kind \"" + String(declared) + "\" 不合法：只能是 mcp / skills / bundle");
    return;
  }
  if (declared !== inferred) {
    warn("kind=\"" + declared + "\" 与声明的贡献不一致（按 mcpServers / skills 应为 \"" + inferred + "\"）：宿主不校验，只影响插件中心的分类展示");
    return;
  }
  pass("kind 与贡献一致：" + declared);
}

function validToolName(value) {
  if (typeof value !== "string" || value.length === 0 || value.length > 64) return false;
  return /^[A-Za-z_-][A-Za-z0-9_-]*$/.test(value);
}

// The host expands these four namespaces in command/args/env/cwd. Unknown
// placeholders are left literal by the host, so report them before publishing.
function checkTemplateVariables(label, value, configKeys) {
  if (typeof value !== "string") return true;
  let clean = true;
  for (const match of value.matchAll(/\$\{([^}]+)\}/g)) {
    const token = match[1];
    if (token === "character.id" || token === "character.dir" || token === "package.dir") continue;
    if (token.startsWith("config.")) {
      const key = token.slice("config.".length);
      if (!configKeys.includes(key)) {
        fail(label + " 引用了未声明的配置项 ${" + token + "}：宿主会把它原样传给子进程");
        clean = false;
      }
      continue;
    }
    fail(label + " 含未知变量 ${" + token + "}：仅支持 ${character.id}、${character.dir}、${package.dir} 与 ${config.<key>}");
    clean = false;
  }
  return clean;
}

// ───────────────────────────── config ─────────────────────────────

function checkConfig(manifest) {
  if (manifest.config === undefined || manifest.config === null) {
    pass("没有 config 字段（无配置项）");
    return [];
  }
  if (!Array.isArray(manifest.config)) {
    fail("config 必须是数组");
    return [];
  }
  const keys = [];
  let clean = true;
  manifest.config.forEach((field, index) => {
    const label = "config[" + index + "]";
    if (!isObject(field)) {
      fail(label + " 必须是对象");
      clean = false;
      return;
    }
    if (unknownKeys(field, CONFIG_FIELDS, label).length > 0) clean = false;

    const key = field.key;
    if (typeof key !== "string" || key === "") {
      fail(label + " 缺少 key");
      clean = false;
    } else if (keys.includes(key)) {
      fail("config key 重复：" + key + "（宿主会按最后一个覆盖，配置页会出现两条同键）");
      clean = false;
    } else {
      keys.push(key);
    }
    if (typeof field.label !== "string" || field.label.trim() === "") {
      warn(label + " 缺少 label：配置页会显示一个没有标题的输入框");
    }
    const type = field.type;
    if (typeof type !== "string" || !CONFIG_TYPES.has(type)) {
      fail(label + " 的 type \"" + String(type) + "\" 不受支持：只能是 boolean / string / number / select（secret 等价 string）");
      clean = false;
      return;
    }

    const hasDefault = Object.prototype.hasOwnProperty.call(field, "default") && field.default !== null && field.default !== undefined;
    if (!hasDefault) {
      fail(label + (typeof key === "string" ? "（" + key + "）" : "") + " 没有 default：安装时会先用空配置校验一遍，缺值直接报 config ... is required，插件装不上。如确实要用户填，也请写 \"default\": \"\"");
      clean = false;
    } else {
      const value = field.default;
      if (type === "boolean" && typeof value !== "boolean") {
        fail(label + " 的 default 必须是布尔值");
        clean = false;
      }
      if ((type === "string" || type === "secret") && typeof value !== "string") {
        fail(label + " 的 default 必须是字符串");
        clean = false;
      }
      if (type === "number") {
        if (typeof value !== "number") {
          fail(label + " 的 default 必须是数字");
          clean = false;
        } else {
          if (typeof field.min === "number" && value < field.min) fail(label + " 的 default " + value + " 小于 min " + field.min);
          if (typeof field.max === "number" && value > field.max) fail(label + " 的 default " + value + " 大于 max " + field.max);
        }
      }
      if (type === "select") {
        const options = Array.isArray(field.options) ? field.options : [];
        if (options.length === 0) {
          fail(label + " 是 select 但没有 options：任何值都会被宿主拒绝");
          clean = false;
        } else if (typeof value === "string" && !options.some((option) => isObject(option) && option.value === value)) {
          fail(label + " 的 default \"" + value + "\" 不在 options 里：宿主保存配置时会拒绝");
          clean = false;
        }
      }
    }

    if (type === "select") {
      const options = field.options;
      if (options !== undefined && !Array.isArray(options)) {
        fail(label + " 的 options 必须是数组");
        clean = false;
      } else if (Array.isArray(options)) {
        options.forEach((option, optionIndex) => {
          const optionLabel = label + ".options[" + optionIndex + "]";
          if (!isObject(option)) {
            fail(optionLabel + " 必须是对象 {\"value\",\"label\"}");
            clean = false;
            return;
          }
          unknownKeys(option, OPTION_FIELDS, optionLabel);
          if (typeof option.value !== "string" || option.value === "") fail(optionLabel + " 缺少 value");
          if (typeof option.label !== "string" || option.label === "") warn(optionLabel + " 缺少 label：下拉框会显示空选项");
        });
      }
    }
    if (field.min !== undefined && typeof field.min !== "number") {
      fail(label + " 的 min 必须是数字");
      clean = false;
    }
    if (field.max !== undefined && typeof field.max !== "number") {
      fail(label + " 的 max 必须是数字");
      clean = false;
    }
    if (type === "number" && typeof field.min === "number" && typeof field.max === "number" && field.min > field.max) {
      fail(label + " 的 min 大于 max");
      clean = false;
    }
    if (typeof field.key === "string" && type === "number" && !/threshold|scale/i.test(field.key) && typeof field.default === "number" && !Number.isInteger(field.default)) {
      warn(label + "（" + field.key + "）是小数，但 key 里没有 threshold/scale：配置页按整数步进显示，小数会被四舍五入");
    }
  });
  if (clean && keys.length > 0) pass("config：" + keys.length + " 个字段，类型/默认值/选项通过检查");
  return keys;
}

// ───────────────────────────── mcpServers ─────────────────────────────

function checkServers(manifest, configKeys) {
  if (manifest.mcpServers === undefined || manifest.mcpServers === null) return;
  if (!Array.isArray(manifest.mcpServers)) {
    fail("mcpServers 必须是数组");
    return;
  }
  if (manifest.mcpServers.length === 0) {
    warn("mcpServers 是空数组，可以删掉");
    return;
  }
  const ids = [];
  let clean = true;
  manifest.mcpServers.forEach((server, index) => {
    const label = "mcpServers[" + index + "]";
    if (!isObject(server)) {
      fail(label + " 必须是对象");
      clean = false;
      return;
    }
    if (unknownKeys(server, SERVER_FIELDS, label).length > 0) clean = false;

    const id = server.id;
    if (typeof id !== "string" || id === "") {
      fail(label + " 缺少 id（它进入工具名前缀 mcp__<包 id>__<server id>__）");
      clean = false;
    } else if (ids.includes(id)) {
      fail("mcpServers id 重复：" + id);
      clean = false;
    } else {
      ids.push(id);
    }

    const command = server.command;
    if (typeof command !== "string" || command.trim() === "") {
      fail(label + " 的 command 为空：宿主拒绝启动");
      clean = false;
    } else {
      const slashedCommand = toSlash(command.trim());
      if (!checkTemplateVariables(label + ".command", command, configKeys)) clean = false;
      if (PLACEHOLDER.test(slashedCommand)) {
        warn(label + " 的 command 含占位符，记得替换成真实可执行文件：" + command);
      } else if (slashedCommand.includes("/") && !/\$\{[^}]+\}/.test(slashedCommand)) {
        if (!isAbsoluteish(slashedCommand)) {
          fail(label + " 的 command 看起来是路径但不是绝对路径（\"" + command + "\"）。宿主不经过 shell、也不解析包内相对路径，请写绝对路径或 PATH 里的可执行名");
          clean = false;
        }
      }
    }

    if (server.args !== undefined) {
      if (!Array.isArray(server.args) || server.args.some((arg) => typeof arg !== "string")) {
        fail(label + " 的 args 必须是字符串数组（不支持命令替换）");
        clean = false;
      } else {
        server.args.forEach((arg, argIndex) => {
          const value = String(arg);
          if (PLACEHOLDER.test(value)) {
            warn(label + ".args[" + argIndex + "] 含占位符，记得替换：" + value);
          } else if (isAbsoluteish(toSlash(value))) {
            // 绝对路径没问题。
          } else if (toSlash(value).includes("/")) {
            warn(label + ".args[" + argIndex + "] 是相对路径（\"" + value + "\"）：它按 cwd 解析，确认 cwd 写了包目录的绝对路径");
          }
           if (!checkTemplateVariables(label + ".args[" + argIndex + "]", value, configKeys)) clean = false;
        });
      }
    }

    if (server.env !== undefined) {
      if (!isObject(server.env)) {
        fail(label + " 的 env 必须是对象 {\"NAME\": \"value\"}");
        clean = false;
      } else {
        for (const [envKey, envValue] of Object.entries(server.env)) {
          if (typeof envValue !== "string") {
            fail(label + ".env." + envKey + " 的值必须是字符串");
            clean = false;
          }
          if (!checkTemplateVariables(label + ".env." + envKey, envValue, configKeys)) clean = false;
          if (/secret|token|password|key/i.test(envKey) && typeof envValue === "string" && envValue !== "" && !PLACEHOLDER.test(envValue) && !envValue.includes("${config.")) {
            warn(label + ".env." + envKey + " 看起来是密钥，却明文写在清单里；改用 \"${config.<key>}\" 插值，让密钥只留在人物配置里");
          }
        }
      }
    }

      if (server.cwd !== undefined && server.cwd !== null) {
      if (typeof server.cwd !== "string") {
        fail(label + " 的 cwd 必须是字符串");
        clean = false;
      } else if (PLACEHOLDER.test(server.cwd)) {
        warn(label + " 的 cwd 还是占位符 \"" + server.cwd + "\"：请填最终部署的包目录绝对路径（含包名，用正斜杠），不是草稿目录或 plugin-packages 父目录");
      } else if (!checkTemplateVariables(label + ".cwd", server.cwd, configKeys)) {
        clean = false;
      } else if (!/\$\{[^}]+\}/.test(server.cwd) && !isAbsoluteish(toSlash(server.cwd))) {
        fail(label + " 的 cwd 必须是绝对路径（\"" + server.cwd + "\"）；相对路径会按宿主进程的工作目录解析");
        clean = false;
      }
    }

    if (server.hiddenTools !== undefined) {
      if (!Array.isArray(server.hiddenTools) || server.hiddenTools.some((name) => typeof name !== "string" || name.trim() === "")) {
        fail(label + " 的 hiddenTools 必须是非空工具名字符串数组");
        clean = false;
      } else if (new Set(server.hiddenTools).size !== server.hiddenTools.length) {
        fail(label + " 的 hiddenTools 不能有重复名称");
        clean = false;
      } else {
        pass(label + " 的 hiddenTools 仅供宿主提示词调用，不会暴露给模型");
      }
    }

    if (server.toolRules !== undefined) {
      if (!Array.isArray(server.toolRules)) {
        fail(label + " 的 toolRules 必须是数组");
        clean = false;
      } else {
        const ruleNames = new Set();
        server.toolRules.forEach((rule, ruleIndex) => {
          const ruleLabel = label + ".toolRules[" + ruleIndex + "]";
          if (!isObject(rule)) { fail(ruleLabel + " 必须是对象"); clean = false; return; }
          if (unknownKeys(rule, TOOL_RULE_FIELDS, ruleLabel).length > 0) clean = false;
          if (typeof rule.tool !== "string" || rule.tool.trim() === "") {
            fail(ruleLabel + " 缺少非空 tool（tools/list 返回的原始工具名）"); clean = false;
          } else if (ruleNames.has(rule.tool)) {
            fail(label + " 的 toolRules 不能重复 tool：" + rule.tool); clean = false;
          } else ruleNames.add(rule.tool);
          if (rule.exposeAs !== undefined && (typeof rule.exposeAs !== "string" || !validToolName(rule.exposeAs))) {
            fail(ruleLabel + " 的 exposeAs 必须是 1–64 字符、以字母/下划线/连字符开头的工具名"); clean = false;
          }
          if (rule.hidden !== undefined && typeof rule.hidden !== "boolean") {
            fail(ruleLabel + " 的 hidden 必须是布尔值"); clean = false;
          }
          if (rule.requireConfig !== undefined) {
            if (!isObject(rule.requireConfig)) {
              fail(ruleLabel + " 的 requireConfig 必须是对象"); clean = false;
            } else {
              for (const key of Object.keys(rule.requireConfig)) {
                if (!configKeys.includes(key)) { fail(ruleLabel + " requireConfig 引用了未声明配置项：" + key); clean = false; }
              }
            }
          }
        });
      }
    }
  });
  if (clean) pass("mcpServers：" + manifest.mcpServers.length + " 个 stdio 服务声明通过检查");
}

// ───────────────────────────── skills ─────────────────────────────

function checkSkills(manifest, root) {
  if (manifest.skills === undefined || manifest.skills === null) return;
  if (!Array.isArray(manifest.skills)) {
    fail("skills 必须是数组");
    return;
  }
  if (manifest.skills.length === 0) {
    warn("skills 是空数组，可以删掉");
    return;
  }
  const names = [];
  let clean = true;
  manifest.skills.forEach((skill, index) => {
    const label = "skills[" + index + "]";
    if (!isObject(skill)) {
      fail(label + " 必须是对象");
      clean = false;
      return;
    }
    if (unknownKeys(skill, SKILL_FIELDS, label).length > 0) clean = false;

    if (typeof skill.name !== "string" || skill.name === "") {
      fail(label + " 缺少 name（模型用它选择技能）");
      clean = false;
    } else if (names.includes(skill.name)) {
      fail("技能 name 重复：" + skill.name);
      clean = false;
    } else {
      names.push(skill.name);
    }
    if (typeof skill.description !== "string" || skill.description.trim() === "") {
      warn(label + " 的 description 为空：模型只靠它判断要不要加载技能，空着基本不会被调用");
    }

    const rel = skill.path;
    if (typeof rel !== "string" || rel.trim() === "") {
      fail(label + " 缺少 path");
      clean = false;
      return;
    }
    if (isAbsoluteish(rel)) {
      fail(label + " 的 path 必须是包内相对路径（\"" + rel + "\"）");
      clean = false;
      return;
    }
    if (toSlash(rel).includes("\\")) warn(label + " 的 path 用了反斜杠，建议改成正斜杠以保持一致");
    const resolved = resolveInside(root, rel);
    if (resolved.escapes) {
      fail(label + " 的 path 越出包目录：" + rel);
      clean = false;
      return;
    }
    let info;
    try {
      info = statSync(resolved.full);
    } catch {
      fail(label + " 的 path 指向的文件不存在：" + rel);
      clean = false;
      return;
    }
    if (!info.isFile()) {
      fail(label + " 的 path 不是文件：" + rel);
      clean = false;
      return;
    }
    if (info.size > MAX_SKILL_BYTES) {
      fail(label + " 的技能文件 " + info.size + " 字节，超过 128 KiB 上限（宿主启动实例时会失败）：" + rel);
      clean = false;
    }
    if (path.extname(resolved.full).toLowerCase() !== ".md") {
      warn(label + " 的 path 不是 .md 文件；宿主只把正文当纯文本，建议用 SKILL.md 约定：" + rel);
    }
  });
  if (clean) pass("skills：" + manifest.skills.length + " 个技能文件存在、未越界、未超过 128 KiB");
}

// ───────────────────────────── 动态 systemPrompt ─────────────────────────────

function checkSystemPrompt(manifest) {
  if (manifest.systemPrompt === undefined || manifest.systemPrompt === null) return;
  if (!isObject(manifest.systemPrompt)) {
    fail("systemPrompt 必须是对象 {\"sections\": [...] }");
    return;
  }
  if (unknownKeys(manifest.systemPrompt, SYSTEM_PROMPT_FIELDS, "systemPrompt").length > 0) return;
  const sections = manifest.systemPrompt.sections;
  if (!Array.isArray(sections) || sections.length === 0) {
    fail("systemPrompt.sections 必须是非空数组");
    return;
  }
  const names = new Set();
  let clean = true;
  sections.forEach((section, index) => {
    const label = "systemPrompt.sections[" + index + "]";
    if (!isObject(section)) {
      fail(label + " 必须是对象");
      clean = false;
      return;
    }
    if (unknownKeys(section, PROMPT_SECTION_FIELDS, label).length > 0) clean = false;
    if (typeof section.name !== "string" || section.name.trim() === "") {
      fail(label + " 缺少非空 name");
      clean = false;
    } else if (names.has(section.name)) {
      fail("systemPrompt section name 重复：" + section.name);
      clean = false;
    } else names.add(section.name);
    if (typeof section.tool !== "string" || section.tool.trim() === "") {
      fail(label + " 缺少非空 tool（tools/list 返回的原始 MCP 工具名）");
      clean = false;
    }
    if (section.order !== undefined && !Number.isInteger(section.order)) {
      fail(label + " 的 order 必须是整数");
      clean = false;
    }
    for (const [key, max] of [["timeoutMs", 120000], ["maxChars", 1000000], ["cacheSeconds", 86400]]) {
      if (section[key] !== undefined && (!Number.isInteger(section[key]) || section[key] < 0 || section[key] > max)) {
        fail(label + " 的 " + key + " 必须是 0 到 " + max + " 的整数");
        clean = false;
      }
    }
  });
  if (clean) pass("systemPrompt：" + sections.length + " 个动态 section 声明通过检查");
}

function checkDiagnostics(manifest, hiddenTools, hiddenRuleTools) {
  if (manifest.diagnostics === undefined || manifest.diagnostics === null) return;
  if (!isObject(manifest.diagnostics)) {
    fail("diagnostics 必须是对象 {\"tool\",\"timeoutMs\",\"cacheSeconds\"}");
    return;
  }
  if (unknownKeys(manifest.diagnostics, DIAGNOSTICS_FIELDS, "diagnostics").length > 0) return;
  const tool = manifest.diagnostics.tool;
  if (typeof tool !== "string" || tool.trim() === "") fail("diagnostics.tool 必须是非空的 MCP 原始工具名");
  for (const [key, max] of [["timeoutMs", 120000], ["cacheSeconds", 86400]]) {
    if (manifest.diagnostics[key] !== undefined && (!Number.isInteger(manifest.diagnostics[key]) || manifest.diagnostics[key] < 0 || manifest.diagnostics[key] > max)) {
      fail("diagnostics." + key + " 必须是 0 到 " + max + " 的整数");
    }
  }
  if (typeof tool === "string" && Array.isArray(hiddenTools) && Array.isArray(hiddenRuleTools) && !hiddenTools.includes(tool) && !hiddenRuleTools.includes(tool)) {
    warn("diagnostics.tool \"" + tool + "\" 没有列在 hiddenTools；它会同时暴露给模型，除非 toolRules 另行隐藏");
  }
  pass("diagnostics：工具与超时/缓存范围通过检查");
}

// ───────────────────────────── ui ─────────────────────────────

// 只取 HTML 里 <script> 之间的内容再查禁用 API：页面正文里提到 localStorage 不算问题。
function scriptTextOf(abs, text) {
  const ext = path.extname(abs).toLowerCase();
  if (ext !== ".html" && ext !== ".htm") return text;
  const lower = text.toLowerCase();
  let out = "";
  let index = 0;
  while (index < text.length) {
    const open = lower.indexOf("<script", index);
    if (open < 0) break;
    const start = lower.indexOf(">", open);
    if (start < 0) break;
    const close = lower.indexOf("</script", start);
    if (close < 0) break;
    out += text.slice(start + 1, close) + "\n";
    index = close + 1;
  }
  return out;
}

function scanUiSources(entryDir) {
  const risky = ["fetch(", "fetch (", "XMLHttpRequest", "localStorage", "sessionStorage", "indexedDB", "document.cookie"];
  const hits = [];
  walkDir(entryDir, (rel, abs, entry) => {
    if (!entry.isFile()) return;
    const ext = path.extname(abs).toLowerCase();
    if (!SCRIPT_EXT.has(ext)) return;
    let text;
    try {
      const info = statSync(abs);
      if (info.size > 512 * 1024) return;
      text = readFileSync(abs, "utf8");
    } catch {
      return;
    }
    const found = risky.filter((marker) => scriptTextOf(abs, text).includes(marker));
    if (text.includes("http://") || text.includes("https://")) found.push("远程 URL");
    if (found.length > 0) hits.push({ rel, found });
  });
  return hits;
}

function walkDir(root, visit) {
  const stack = [""];
  let guard = 0;
  while (stack.length > 0 && guard < 2000) {
    const rel = stack.pop();
    guard += 1;
    const abs = rel === "" ? root : path.join(root, rel.split("/").join(path.sep));
    let entries;
    try {
      entries = readdirSync(abs, { withFileTypes: true });
    } catch {
      continue;
    }
    for (const entry of entries) {
      const childRel = rel === "" ? entry.name : rel + "/" + entry.name;
      const childAbs = path.join(abs, entry.name);
      visit(childRel, childAbs, entry);
      if (entry.isDirectory() && childRel.split("/").length < 6) stack.push(childRel);
    }
  }
}

function checkUi(manifest, root) {
  if (manifest.ui === undefined || manifest.ui === null) return;
  if (!isObject(manifest.ui)) {
    fail("ui 必须是对象 {\"entry\",\"title\",\"description\",\"slots\"}");
    return;
  }
  if (unknownKeys(manifest.ui, UI_FIELDS, "ui").length > 0) return;
  const entry = manifest.ui.entry;
  if (typeof entry !== "string" || entry.trim() === "") {
    fail("ui.entry 必填：请指定包内相对 .html 路径（如 ui/index.html），ui.slots 不能替代入口");
    return;
  }
  if (isAbsoluteish(entry)) {
    fail("ui.entry 必须是包内相对路径，不能是绝对路径：" + entry);
    return;
  }
  const resolved = resolveInside(root, entry);
  if (resolved.escapes) {
    fail("ui.entry 越出包目录（不能出现 ..）：" + entry);
    return;
  }
  if (path.extname(resolved.full).toLowerCase() !== ".html") {
    fail("ui.entry 必须以 .html 结尾：" + entry);
    return;
  }
  let info;
  try {
    info = statSync(resolved.full);
  } catch {
    fail("ui.entry 指向的文件不存在：" + entry);
    return;
  }
  if (!info.isFile()) {
    fail("ui.entry 必须是文件，不能是目录：" + entry);
    return;
  }
  pass("ui.entry 存在且是包内 .html 文件：" + toSlash(entry));

  const slots = manifest.ui.slots;
  if (slots !== undefined) {
    if (!Array.isArray(slots) || slots.some((slot) => typeof slot !== "string")) {
      fail("ui.slots 必须是字符串数组");
    } else {
      const unknownSlots = slots.filter((slot) => !KNOWN_SLOTS.includes(slot));
      if (slots.length === 0) warn("ui.slots 是空数组；不需要这个字段就整个删掉");
      else if (unknownSlots.length > 0)
        warn("ui.slots 里的 " + unknownSlots.join("、") + " 会被跳过；当前可用槽位：" + KNOWN_SLOTS.join("、") + "。仅在详情页展示时可省略 ui.slots");
      else pass("ui.slots 都是宿主已知的槽位：" + slots.join("、"));
    }
  }

  const entryDir = path.dirname(resolved.full);
  const badAssets = [];
  walkDir(entryDir, (rel, abs, dirent) => {
    if (!dirent.isFile()) return;
    const ext = path.extname(abs).toLowerCase();
    if (UI_ASSET_TYPES.has(ext)) return;
    badAssets.push(rel);
  });
  if (badAssets.length > 0) {
    warn("ui.entry 目录里有不在白名单里的文件（宿主会返回 415）：" + badAssets.slice(0, 6).join("、") + (badAssets.length > 6 ? " 等 " + badAssets.length + " 个" : ""));
  } else {
    pass("ui 目录里的静态资产扩展名都在白名单内");
  }
  // entry 目录之外的「界面资产」是死文件：宿主只从 entry 所在目录往下发文件。
  const entryDirRel = toSlash(path.relative(root, entryDir));
  const insidePrefix = entryDirRel === "" ? "" : entryDirRel + "/";
  const FRONTEND_EXT = new Set([".html", ".htm", ".css", ".js", ".mjs", ".svg", ".png", ".webp", ".jpg", ".jpeg", ".woff2", ".ico"]);
  const outside = [];
  walkPackage(root, (rel, abs, dirent) => {
    if (!dirent.isFile()) return;
    if (!FRONTEND_EXT.has(path.extname(abs).toLowerCase())) return;
    if (insidePrefix !== "" && !rel.startsWith(insidePrefix)) outside.push(rel);
  });
  if (outside.length > 0) {
    warn("这些前端资产不在 ui.entry 所在目录里，界面端点访问不到（只能通过 ../ 引用，而那是被拒绝的）：" + outside.slice(0, 6).join("、"));
  }
  const hits = scanUiSources(entryDir);
  for (const hit of hits) {
    warn("界面文件 " + hit.rel + " 里出现 " + hit.found.join("、") + "：沙箱 iframe 是不透明源，这些调用会失败（${...} 除外请自查）");
  }
  if (hits.length === 0) pass("界面源码没有出现 fetch / localStorage / document.cookie / 远程 URL 等沙箱禁用调用");
}

// ───────────────────────────── 目录卫生 ─────────────────────────────

function checkHygiene(root) {
  let symlinks = 0;
  let dangerous = [];
  let big = [];
  let junk = [];
  let total = 0;
  walkPackage(root, (rel, abs, dirent) => {
    total += 1;
    if (dirent.isSymbolicLink()) {
      symlinks += 1;
      fail("发现符号链接/目录联接 " + rel + "：宿主只按路径字符串判断越界，不解析链接目标，包外内容可能被间接读到。请改成真实文件。");
      return;
    }
    if (dirent.isDirectory()) {
      if (rel === ".git" || rel === "node_modules" || rel === "__pycache__" || rel.endsWith("/.git")) junk.push(rel);
      return;
    }
    const ext = path.extname(abs).toLowerCase();
    if (DANGEROUS_EXT.has(ext)) dangerous.push(rel);
    try {
      const info = statSync(abs);
      if (info.size > MAX_ASSET_BYTES) big.push(rel + "（" + Math.round(info.size / 1024) + " KiB）");
    } catch {
      // 读不到就跳过：前面的规则已经会报更具体的问题。
    }
  });
  if (symlinks === 0) pass("没有符号链接");
  if (dangerous.length > 0) warn("包里有可执行文件或脚本（宿主不会执行它们，只有 mcpServers.command 会被启动）：" + dangerous.slice(0, 6).join("、"));
  if (junk.length > 0) warn("包里有版本库/依赖目录，建议删掉再分发：" + junk.slice(0, 4).join("、"));
  if (big.length > 0) warn("有超过 5 MiB 的文件，确认确实需要随包分发：" + big.slice(0, 4).join("、"));
  if (total > 300) warn("包内条目数 " + total + "，偏多；技能与界面资产尽量精简");
  try {
    statSync(path.join(root, "README.md"));
  } catch {
    warn("没有 README.md：别人拿到这个包不知道它做什么、怎么装");
  }
}

// ───────────────────────────── 入口 ─────────────────────────────

function usage() {
  process.stdout.write([
    "用法：node scripts/validate-plugin.mjs <包目录>",
    '示例：node scripts/validate-plugin.mjs "$HOME/my-notes"',
    "请传入包含 plugin.json 的副本目录，不是清单文件或 plugin-packages 父目录。",
    "",
    "校验一个声明式插件包（plugin.json 所在目录）。只读，不联网，不执行包内代码。",
    "有错误时退出码为 1；只有警告时为 0。",
    "",
  ].join("\n"));
}

function printReport(root, manifest) {
  const errors = findings.filter((item) => item.tier === "error");
  const warnings = findings.filter((item) => item.tier === "warn");
  const passes = findings.filter((item) => item.tier === "ok");
  const out = [];
  out.push("插件包校验：" + root);
  if (isObject(manifest)) {
    const show = (value) => (value === undefined || value === null || value === "" ? "(缺失)" : String(value));
    out.push("  id=" + show(manifest.id) + "  version=" + show(manifest.version) + "  kind=" + show(manifest.kind ?? "(推断)") + "  name=" + show(manifest.name));
  }
  out.push("");
  out.push("通过（" + passes.length + "）");
  if (passes.length === 0) out.push("  - 没有通过的检查项");
  for (const item of passes) out.push("  ✓ " + item.text);
  out.push("");
  out.push("警告（" + warnings.length + "）");
  if (warnings.length === 0) out.push("  - 没有警告");
  for (const item of warnings) out.push("  ! " + item.text);
  out.push("");
  out.push("错误（" + errors.length + "）");
  if (errors.length === 0) out.push("  - 没有错误");
  for (const item of errors) out.push("  ✗ " + item.text);
  out.push("");
  if (errors.length > 0) {
    out.push("结果：不通过（" + errors.length + " 个错误，" + warnings.length + " 个警告）。宿主遇到这类问题会直接拒绝加载整个 plugin-packages 目录。");
  } else if (warnings.length > 0) {
    out.push("结果：通过（0 个错误，" + warnings.length + " 个警告）。警告不阻止加载，但建议逐条确认。");
  } else {
    out.push("结果：通过（0 个错误，0 个警告）。");
  }
  process.stdout.write(out.join("\n") + "\n");
  return errors.length;
}

function main() {
  const args = process.argv.slice(2);
  if (args.length === 0) {
    usage();
    process.exitCode = 1;
    return;
  }
  if (args[0] === "-h" || args[0] === "--help") {
    usage();
    process.exitCode = 0;
    return;
  }
  if (args.length > 1) {
    process.stderr.write("一次只校验一个包目录；收到 " + args.length + " 个参数。路径含空格时请用双引号包住整个路径。\n");
    usage();
    process.exitCode = 1;
    return;
  }

  const root = path.resolve(args[0]);
  let stats;
  try {
    stats = statSync(root);
  } catch {
    fail("目录不存在：" + root);
    printReport(root, null);
    process.exitCode = 1;
    return;
  }
  if (!stats.isDirectory()) {
    if (path.basename(root) === "plugin.json") {
      fail("请传入 plugin.json 所在的目录，而不是清单文件：" + path.dirname(root));
    } else {
      fail("不是目录：" + root);
    }
    printReport(root, null);
    process.exitCode = 1;
    return;
  }

  const manifestPath = path.join(root, "plugin.json");
  let raw;
  try {
    raw = readFileSync(manifestPath);
  } catch (error) {
    if (error.code === "ENOENT") {
      fail("缺少 plugin.json。请直接选择包含 plugin.json 的包目录，检查是否多套了一层模板目录；plugin.json.template 不会被读取");
    } else {
      fail("无法读取 plugin.json，请检查文件类型与读取权限：" + error.message);
    }
    printReport(root, null);
    process.exitCode = 1;
    return;
  }

  if (raw.length >= 3 && raw[0] === 0xef && raw[1] === 0xbb && raw[2] === 0xbf) {
    fail("plugin.json 带 UTF-8 BOM：宿主用 encoding/json 解码，BOM 会导致解析失败。请存成不带 BOM 的 UTF-8");
  } else {
    pass("plugin.json 存在，且没有 UTF-8 BOM");
  }

  let manifest;
  try {
    manifest = JSON.parse(raw.toString("utf8").replace(/^\uFEFF/, ""));
  } catch (error) {
    fail("plugin.json 不是合法 JSON：" + (error && error.message ? error.message : String(error)));
    printReport(root, null);
    process.exitCode = 1;
    return;
  }
  if (isObject(manifest) && !(raw.length >= 3 && raw[0] === 0xef)) pass("plugin.json 是合法 JSON");

  if (!checkManifestShape(manifest)) {
    printReport(root, manifest);
    process.exitCode = 1;
    return;
  }
  checkIdentity(manifest, root);
  checkKind(manifest);
  const configKeys = checkConfig(manifest);
  checkServers(manifest, configKeys);
  checkSkills(manifest, root);
  checkSystemPrompt(manifest);
  const hiddenTools = Array.isArray(manifest.mcpServers) ? manifest.mcpServers.flatMap((server) => Array.isArray(server.hiddenTools) ? server.hiddenTools : []) : [];
  const hiddenRuleTools = Array.isArray(manifest.mcpServers) ? manifest.mcpServers.flatMap((server) => Array.isArray(server.toolRules) ? server.toolRules.filter((rule) => isObject(rule) && rule.hidden === true && typeof rule.tool === "string").map((rule) => rule.tool) : []) : [];
  checkDiagnostics(manifest, hiddenTools, hiddenRuleTools);
  checkUi(manifest, root);
  checkHygiene(root);

  const errors = printReport(root, manifest);
  process.exitCode = errors > 0 ? 1 : 0;
}

main();
