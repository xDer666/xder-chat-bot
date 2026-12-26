import { Alert, Button, Group, Modal } from "@mantine/core";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { companionName } from "../WhaleCompanion";
import { pluginApi } from "./api";
import { DEFAULT_CHARACTER_ID } from "./scope";
import styles from "./ToolApprovalDialog.module.css";

export function ToolApprovalDialog({
  enabled,
  characterId = DEFAULT_CHARACTER_ID,
}: {
  enabled: boolean;
  characterId?: string;
}) {
  const queryClient = useQueryClient();
  const queryKey = ["tool-approvals", characterId] as const;
  const approvals = useQuery({
    queryKey,
    queryFn: ({ signal }) => pluginApi.approvals(characterId, signal),
    enabled,
    refetchInterval: enabled ? 700 : false,
    staleTime: 0,
  });
  const mutation = useMutation({
    mutationFn: ({
      id,
      decision,
    }: {
      id: string;
      decision: "approve" | "deny";
    }) => pluginApi.decideApproval(id, decision, characterId),
    onSuccess: (_data, variables) => {
      queryClient.setQueryData<{ approvals: { id: string }[] }>(
        queryKey,
        (old) =>
          old
            ? {
                approvals: old.approvals.filter(
                  (item) => item.id !== variables.id,
                ),
              }
            : old,
      );
      void queryClient.invalidateQueries({ queryKey });
    },
  });
  const pending = approvals.data?.approvals ?? [];
  const current = pending[0];
  const decide = (decision: "approve" | "deny") => {
    if (current && !mutation.isPending)
      mutation.mutate({ id: current.id, decision });
  };
  return (
    <Modal
      opened={Boolean(current)}
      onClose={() => undefined}
      title="工具执行审批"
      centered
      size="36rem"
      radius="var(--chat-radius-lg)"
      zIndex={1200}
      closeOnClickOutside={false}
      closeOnEscape={false}
      withCloseButton={false}
      classNames={{ body: styles.body }}
    >
      {current && (
        <div className={styles.stack}>
          <p className={styles.warning}>
            {characterId === DEFAULT_CHARACTER_ID ? companionName : "当前人物"}
            请求调用终端。仅允许执行以下一条命令，它将以当前系统用户权限运行，不在沙箱内。
          </p>
          <p className={styles.meta}>
            {current.shell} · 最多 {current.timeoutSeconds} 秒
            <br />
            请求于 <time dateTime={current.expiresAt}>{current.expiresAt}</time> 到期
          </p>
          <div>
            <span className={styles.label}>工作目录</span>
            <code className={styles.cwd}>{current.workingDirectory}</code>
          </div>
          <div>
            <span className={styles.label}>将要执行的命令</span>
            <pre className={styles.command}>{current.command}</pre>
          </div>
          {mutation.isError && mutation.variables.id === current.id && (
            <Alert color="red">审批未能提交：{mutation.error.message}</Alert>
          )}
          {pending.length > 1 && (
            <p className={styles.more}>
              还有 {pending.length - 1} 个请求排队等待。
            </p>
          )}
          <Group justify="flex-end" gap="var(--chat-space-2)" className={styles.actions}>
            <Button
              variant="default"
              disabled={mutation.isPending}
              loading={mutation.isPending && mutation.variables.decision === "deny"}
              onClick={() => decide("deny")}
            >
              拒绝
            </Button>
            <Button
              disabled={mutation.isPending}
              loading={mutation.isPending && mutation.variables.decision === "approve"}
              onClick={() => decide("approve")}
            >
              允许本次执行
            </Button>
          </Group>
        </div>
      )}
    </Modal>
  );
}
