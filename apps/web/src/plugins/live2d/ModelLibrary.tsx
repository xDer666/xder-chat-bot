import { Alert, Badge, Button, Skeleton } from "@mantine/core";
import { useEffect, useRef, useState } from "react";
import {
  fetchCharacterCredit,
  fetchLive2DModels,
  openLive2DFolder,
  selectLive2DModel,
  uploadLive2DModel,
  type CharacterCredit,
  type Live2DModelEntry,
  type Live2DModelList,
} from "../../character/live2d";
import { QPanelSection } from "../../ui/PanelPrimitives";
import styles from "./ModelLibrary.module.css";
import ui from "../panels/Panel.module.css";

function describeProblem(problem: unknown) {
  return problem instanceof Error ? problem.message : String(problem);
}

function formatModelSize(bytes: number) {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(0)} KB`;
  return `${(bytes / 1024 / 1024).toFixed(1)} MB`;
}

type LibrarySnapshot = { list: Live2DModelList | null; error?: string };
type Action = "upload" | "select" | "folder";

// 每次读列表、切换或上传都会得到新的快照。即使来回切换同名模型，也不复用上一份署名。
function useModelCredit(snapshot: LibrarySnapshot | undefined) {
  const [result, setResult] = useState<{ snapshot: LibrarySnapshot; credit: CharacterCredit | null }>();

  useEffect(() => {
    if (!snapshot || result?.snapshot === snapshot) return;
    let cancelled = false;
    void fetchCharacterCredit()
      .catch(() => null)
      .then((credit) => {
        if (!cancelled) setResult({ snapshot, credit });
      });
    return () => {
      cancelled = true;
    };
  }, [snapshot, result?.snapshot]);

  return result && result.snapshot === snapshot ? result.credit : undefined;
}

function normalizedName(name: string) {
  return name.trim().replace(/\s+/g, " ");
}

function matchCreditModel(
  models: Live2DModelEntry[],
  current: Live2DModelEntry | undefined,
  credit: CharacterCredit | null | undefined,
) {
  if (!current || !credit) return current;
  const name = normalizedName(credit.name);
  if (normalizedName(current.name) !== name) return undefined;

  // 列表 ID 来自文件名，未必等于文件内的 id。若有同名项，不能仅凭名称认定归属。
  if (current.id === credit.id) return current;
  const ambiguous = models.some((model) => model !== current && normalizedName(model.name) === name);
  return ambiguous ? undefined : current;
}

function ModelCredit({
  credit,
  model,
}: {
  credit: CharacterCredit | null | undefined;
  model: Live2DModelEntry | undefined;
}) {
  if (credit === undefined) {
    return <p className={ui.note} role="status">正在读取署名与许可…</p>;
  }
  if (credit === null) {
    return (
      <p className={ui.note} role="status">
        暂时无法读取模型署名与许可。若是新上传的模型或资料不全，请补齐描述文件中的作者、模型来源、来源链接和授权后再刷新。
      </p>
    );
  }

  return (
    <dl className={styles.credit}>
      {!model && (
        <>
          <dt>模型名</dt>
          <dd>{credit.name}（来自当前描述文件，无法确认对应的列表项，请刷新模型库。）</dd>
        </>
      )}
      <dt>作者署名</dt>
      <dd>{credit.author}</dd>
      <dt>来源</dt>
      <dd>
        {credit.source}
        {credit.sourceUrl && (
          <>
            {" "}
            <a href={credit.sourceUrl} target="_blank" rel="noreferrer noopener">
              作者发布页
            </a>
          </>
        )}
      </dd>
      <dt>授权</dt>
      <dd>{credit.licenseText}</dd>
      {credit.attributionNote && (
        <>
          <dt>署名备注</dt>
          <dd>{credit.attributionNote}</dd>
        </>
      )}
      <dt>使用与分发</dt>
      <dd>
        {credit.redistributable
          ? "可再分发，具体条件以作者说明为准。"
          : "禁止再分发，仅限本机加载，必须显示署名。更换机器时请自行向作者获取模型。"}
      </dd>
      {model?.id !== credit.id && (
        <>
          <dt>描述文件 ID</dt>
          <dd>{credit.id}</dd>
        </>
      )}
    </dl>
  );
}

/**
 * 模型库：打开模型目录、上传自定义模型、切换当前立绘。
 *
 * 这里唯一会写盘的地方，写的是使用者自己机器上的 <数据目录>/live2d/models/；
 * 模型素材依旧不进仓库、不随插件分发。上传整包 zip 会保留子目录（贴图与动作
 * 通常放在子文件夹里），零散文件按平铺处理。
 */
export function ModelLibrarySection() {
  const [snapshot, setSnapshot] = useState<LibrarySnapshot>();
  const [notice, setNotice] = useState<{ tone: "ok" | "error"; text: string } | null>(null);
  const [busy, setBusy] = useState<Action | null>(null);
  const locked = useRef(false);
  const [attempt, setAttempt] = useState(0);
  const input = useRef<HTMLInputElement>(null);

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    void fetchLive2DModels(signal).then(
      (list) => {
        if (!signal.aborted) setSnapshot({ list });
      },
      (problem: unknown) => {
        if (!signal.aborted) setSnapshot({ list: null, error: describeProblem(problem) });
      },
    );
    return () => controller.abort();
  }, [attempt]);

  const list = snapshot?.list;
  const current = list?.models.find((model) => model.current && model.id === list.current);
  // 写入期间服务端的当前文件可能已经改变，但新列表还未返回。
  const changingModel = busy === "select" || busy === "upload";
  const credit = useModelCredit(changingModel ? undefined : snapshot);
  const creditedModel = matchCreditModel(list?.models ?? [], current, credit);
  const details = <ModelCredit model={creditedModel} credit={credit} />;
  const disabled = !snapshot || busy !== null;

  function refresh() {
    if (locked.current) return;
    setNotice(null);
    setSnapshot(undefined);
    setAttempt((value) => value + 1);
  }

  async function run(action: Action, perform: () => Promise<string>) {
    if (locked.current) return;
    locked.current = true;
    setBusy(action);
    setNotice(null);
    try {
      const text = await perform();
      setNotice({ tone: "ok", text });
    } catch (problem) {
      setNotice({ tone: "error", text: describeProblem(problem) });
    } finally {
      locked.current = false;
      setBusy(null);
    }
  }

  async function openFolder() {
    const directory = await openLive2DFolder();
    return `已在服务器那台机器上打开：${directory}`;
  }

  async function upload() {
    const files = Array.from(input.current?.files ?? []);
    if (files.length === 0) throw new Error("先选择模型 zip 或模型文件。");
    const next = await uploadLive2DModel(files);
    setSnapshot({ list: next });
    if (input.current) input.current.value = "";
    const name = next.models.find((model) => model.current)?.name ?? next.current;
    return `已导入并设为当前立绘：${name}。刷新聊天页即可看到。`;
  }

  async function selectModel(id: string) {
    const next = await selectLive2DModel(id);
    setSnapshot({ list: next });
    return "已切换当前立绘，刷新聊天页即可看到。";
  }

  return (
    <QPanelSection
      title="模型库"
      actions={
        current ? (
          <Badge size="sm" variant="light" color="teal">
            当前：{current.name}
          </Badge>
        ) : list && credit === null ? (
          <span className={ui.note}>尚未选择模型</span>
        ) : null
      }
    >
      <div className={styles.actions}>
        <Button
          size="compact-sm"
          variant="default"
          loading={busy === "folder"}
          disabled={busy !== null}
          onClick={() => void run("folder", openFolder)}
        >
          打开模型目录
        </Button>
        <Button
          size="compact-sm"
          variant="default"
          disabled={busy !== null}
          onClick={() => input.current?.click()}
        >
          选择模型文件
        </Button>
        <Button
          size="compact-sm"
          loading={busy === "upload"}
          disabled={disabled}
          onClick={() => void run("upload", upload)}
        >
          上传并启用
        </Button>
        <Button
          size="compact-sm"
          variant="subtle"
          disabled={disabled || (!snapshot?.error && credit === undefined)}
          onClick={refresh}
        >
          {snapshot?.error ? "重试" : "立即刷新"}
        </Button>
      </div>
      <input
        ref={input}
        type="file"
        accept=".zip,.json,.moc3,.png,.webp,.jpg"
        multiple
        hidden
        onChange={() => setNotice(null)}
      />
      <p className={ui.note}>
        推荐上传整包 zip（会保留贴图与动作的子目录）；也可以直接选模型文件。
        模型只放在本机数据目录，不进仓库、不随插件分发。
      </p>
      {notice ? (
        <Alert color={notice.tone === "ok" ? "teal" : "red"} variant="light">
          {notice.text}
        </Alert>
      ) : null}
      {!snapshot && <Skeleton height={44} radius="sm" />}
      {snapshot?.error && (
        <p className={ui.note} data-tone="error" role="alert">{snapshot.error}</p>
      )}
      {list?.models.length === 0 ? (
        <p className={ui.note}>模型目录里还没有模型，点「打开模型目录」放进去，或直接上传。</p>
      ) : null}
      {snapshot && !creditedModel ? details : null}
      {list && list.models.length > 0 ? (
        <div className={styles.modelList}>
          {list.models.map((model) => (
            <div key={model.id} className={styles.modelRow} data-current={model.current || undefined}>
              <div className={styles.modelInfo}>
                <strong>{model.name}</strong>
                <span className={styles.meta}>
                  {model.id} · {model.files} 个文件 · {formatModelSize(model.bytes)}
                  {model.manifest ? ` · ${model.manifest}` : ""}
                </span>
              </div>
              <Button
                size="compact-sm"
                variant={model.current ? "light" : "default"}
                disabled={model.current || disabled}
                onClick={() => void run("select", () => selectModel(model.id))}
              >
                {model.current ? "使用中" : "使用"}
              </Button>
              {model === creditedModel && <div className={styles.modelCredit}>{details}</div>}
            </div>
          ))}
        </div>
      ) : null}
      {list?.directory ? (
        <p className={ui.note}>模型目录：{list.directory}</p>
      ) : null}
    </QPanelSection>
  );
}

export default ModelLibrarySection;
