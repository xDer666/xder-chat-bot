import { Button, Skeleton } from "@mantine/core";
import type { Session } from "@xder/contracts";
import { Icon } from "./Icon";
import styles from "./History.module.css";

const historyDate = new Intl.DateTimeFormat("zh-CN", {
  month: "numeric",
  day: "numeric",
});

interface HistoryProps {
  sessions: readonly Session[];
  sessionId: string | null;
  creating: boolean;
  loading: boolean;
  error: boolean;
  onRetry: () => void;
  onNew: () => void;
  onSelect: (id: string) => void;
}

export function History({
  sessions,
  sessionId,
  creating,
  loading,
  error,
  onRetry,
  onNew,
  onSelect,
}: HistoryProps) {
  return (
    <div className={styles.history}>
      <Button
        variant="default"
        classNames={{ root: styles.newChat, inner: styles.newChatInner }}
        leftSection={<Icon name="plus" width="18" height="18" />}
        aria-label="新对话"
        disabled={creating}
        onClick={onNew}
      >
        新对话
      </Button>
      <nav className={styles.navigation} aria-label="聊天记录">
        <div className={styles.historyList} aria-busy={loading}>
          {loading && (
            <div
              className={styles.skeletons}
              role="status"
              aria-label="正在读取聊天记录"
            >
              <Skeleton height={52} radius="lg" />
              <Skeleton height={52} radius="lg" />
              <Skeleton height={52} radius="lg" />
            </div>
          )}
          {error && (
            <div className={styles.historyError}>
              <p>无法读取聊天记录。</p>
              <Button variant="subtle" size="compact-sm" onClick={onRetry}>
                重试
              </Button>
            </div>
          )}
          {!loading && !error && !sessions.length && (
            <div className={styles.emptyHistory}>
              <span className={styles.emptyIcon} aria-hidden="true">
                <Icon name="message" width="22" height="22" />
              </span>
              <strong>还没有聊天记录</strong>
              <p>和大肥鱼说的第一句话，会留在这里。</p>
            </div>
          )}
          {!!sessions.length && (
            <ul className={styles.sessions}>
              {sessions.map(({ id, title, updatedAt }) => {
                const date = new Date(updatedAt);
                return (
                  <li key={id}>
                    <Button
                      variant="subtle"
                      classNames={{
                        root: styles.session,
                        inner: styles.sessionInner,
                        label: styles.sessionLabel,
                      }}
                      aria-current={id === sessionId ? "page" : undefined}
                      onClick={() => onSelect(id)}
                      leftSection={
                        <Icon name="message" width="16" height="16" />
                      }
                      title={title}
                      rightSection={
                        Number.isFinite(date.getTime()) ? (
                          <time aria-hidden="true" dateTime={updatedAt}>
                            {historyDate.format(date)}
                          </time>
                        ) : undefined
                      }
                    >
                      {title || "未命名对话"}
                    </Button>
                  </li>
                );
              })}
            </ul>
          )}
        </div>
      </nav>
      <p className={styles.footnote}>
        <Icon name="storage" width="14" height="14" />
        聊天记录只保存在这台设备上
      </p>
    </div>
  );
}
