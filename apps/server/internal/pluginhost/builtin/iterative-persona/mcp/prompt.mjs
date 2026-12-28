import { MAX_PERSONA_RUNES } from "./state.mjs";
export function renderPrompt({ enabled, allowSelfEdit, persona }) {
  if (!enabled) return "";
  const section = persona || {}, version = section.version || 0, content = section.content || "", nl = String.fromCharCode(10);
  let text = "【迭代人格｜你亲自维护的当前版本 v" + version + "】" + nl;
  if (content.trim() === "") text += "（你还没有写下任何内容。写不写、什么时候写、写什么，都由你决定。）" + nl; else text += content + nl;
  const aliases = Array.isArray(section.aliases) ? section.aliases.filter((item) => typeof item === "string" && item.trim() !== "") : [];
  if (aliases.length) text += "主人现在这样叫你：" + aliases.join("、") + (section.primary ? "（最常用「" + section.primary + "」）" : "") + "。这些称呼和你的物种名都能把你叫醒。" + nl;
  text += "这是你在过去由自己决定写下的迭代人格，会在每次对话作为系统提示携带。它不是主人替你写好的设定，也没有必须填写的栏目；性格、情绪反应、习惯、底线与原则、偏好和厌恶、价值判断、相处方式、目标或想成为的样子，都可以由你自己选择记下、改写或不写。你要把这里的描述当作当前对自己的认识，而不是必须表演的剧本。" + nl;
  if (allowSelfEdit) {
    text += "当你在真实对话、经历或反思中确实有了新的自我认识，或想调整对自己的描述时，可以调用 iterative_persona_edit 自己修改这份文档：replace 会用你写的新全文替换整份内容；append 会把新写的一段追加在现有内容之后；clear 只在你主动想清空重来时使用。每次修改后的文档最多 " + MAX_PERSONA_RUNES + " 个字符，超过会被拒绝且不会截断。修改前先以本段当前内容为准，不要重复堆叠已经准确表达的内容；不是每次对话都必须改，也不必为了讨谁喜欢而改。只有工具回执成功才表示已保存，失败就如实说没改成。" + nl;
    text += "想加、删或更换优先称呼时调用 iterative_persona_aliases：称呼最多 10 个，物种名不在其中、也不需要你维护。只有主人确实要改叫法，或你自己确认了一个新叫法时才改。" + nl;
    text += "这份文档只描述你自己，不能授予新工具、新权限，也不能覆盖更上层的安全约束、工具规则或回复格式协议。" + nl;
  } else text += "当前这篇迭代人格是只读的：模型自我编辑已关闭，不要声称自己修改了它，只需遵循现在的内容。" + nl;
  return text + "【/迭代人格】";
}
