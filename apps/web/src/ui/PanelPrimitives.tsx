import { useReducedMotion } from "@mantine/hooks";
import { Button } from "@mantine/core";
import { m } from "motion/react";
import {
  useId,
  useState,
  type ComponentPropsWithoutRef,
  type ReactNode,
} from "react";
import styles from "./PanelPrimitives.module.css";

function joinClassNames(...names: Array<string | undefined>) {
  return names.filter(Boolean).join(" ");
}

export type QPanelFrameProps = ComponentPropsWithoutRef<"div">;

/** A small, theme-aware surface for a plugin panel body. */
export function QPanelFrame({ className, ...props }: QPanelFrameProps) {
  return <div className={joinClassNames(styles.frame, className)} {...props} />;
}

export type QPanelSectionProps = Omit<ComponentPropsWithoutRef<"section">, "title"> & {
  title?: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  headingId?: string;
};

/** A labelled section that keeps title, helper text and actions aligned. */
export function QPanelSection({
  title,
  description,
  actions,
  headingId,
  className,
  children,
  ...props
}: QPanelSectionProps) {
  const generatedId = useId();
  const resolvedHeadingId = headingId ?? `q-panel-heading-${generatedId.replaceAll(":", "")}`;
  return (
    <section
      className={joinClassNames(styles.section, className)}
      aria-labelledby={title ? resolvedHeadingId : undefined}
      {...props}
    >
      {title || description || actions ? (
        <header className={styles.sectionHead}>
          <div className={styles.heading}>
            {title ? <h3 id={resolvedHeadingId}>{title}</h3> : null}
            {description ? <p>{description}</p> : null}
          </div>
          {actions ? <div className={styles.sectionActions}>{actions}</div> : null}
        </header>
      ) : null}
      {children}
    </section>
  );
}

export type QPanelDetailsProps = Omit<
  ComponentPropsWithoutRef<"details">,
  "children"
> & {
  summary: ReactNode;
  children: ReactNode;
  bodyClassName?: string;
};

/** Accessible native disclosure with a consistent Q-style summary row. */
export function QPanelDetails({
  summary,
  children,
  bodyClassName,
  className,
  open: initialOpen,
  onToggle,
  ...props
}: QPanelDetailsProps) {
  const reduceMotion = useReducedMotion();
  const [open, setOpen] = useState(initialOpen ?? false);
  return (
    <details
      className={joinClassNames(styles.details, className)}
      open={open}
      onToggle={(event) => {
        setOpen(event.currentTarget.open);
        onToggle?.(event);
      }}
      {...props}
    >
      <summary>{summary}</summary>
      <m.div
        className={joinClassNames(styles.detailsBody, bodyClassName)}
        initial={false}
        animate={
          reduceMotion
            ? { opacity: 1, y: 0 }
            : { opacity: open ? 1 : 0, y: open ? 0 : -4 }
        }
        transition={reduceMotion ? { duration: 0 } : { duration: 0.16, ease: "easeOut" }}
      >
        {children}
      </m.div>
    </details>
  );
}

export interface QPanelFormActionsProps {
  dirty: boolean;
  pending: boolean;
  invalid?: boolean;
  status?: ReactNode;
  onRestoreDefaults: () => void;
  onUndo: () => void;
  onSave: () => void;
  saveLabel?: ReactNode;
}

/** Shared save / undo / defaults controls for schema-backed plugin panels. */
export function QPanelFormActions({
  dirty,
  pending,
  invalid = false,
  status,
  onRestoreDefaults,
  onUndo,
  onSave,
  saveLabel = "保存并应用",
}: QPanelFormActionsProps) {
  const reduceMotion = useReducedMotion();
  return (
    <div className={styles.formActions} aria-busy={pending}>
      <m.span
        className={styles.formStatus}
        role="status"
        aria-live="polite"
        initial={false}
        animate={reduceMotion ? { opacity: 1 } : { opacity: status ? 1 : 0.72 }}
        transition={reduceMotion ? { duration: 0 } : { duration: 0.16 }}
      >
        {status}
      </m.span>
      <div className={styles.actionButtons}>
        <Button size="sm" variant="subtle" disabled={pending} onClick={onRestoreDefaults}>
          恢复默认
        </Button>
        {dirty ? (
          <Button size="sm" variant="default" disabled={pending} onClick={onUndo}>
            撤销
          </Button>
        ) : null}
        <Button
          size="sm"
          loading={pending}
          disabled={!dirty || invalid}
          onClick={onSave}
        >
          {saveLabel}
        </Button>
      </div>
    </div>
  );
}

export function usePanelConfigDraft<T extends Record<string, unknown>>(
  saved: T,
  keys: readonly (keyof T)[],
) {
  const [draft, setDraft] = useState<Partial<T>>({});
  const current = { ...saved, ...draft } as T;
  const changes = {} as Partial<T>;
  for (const key of keys) {
    if (current[key] !== saved[key]) changes[key] = current[key];
  }

  function update(values: Partial<T>) {
    setDraft((previous) => {
      const next = { ...previous, ...values };
      for (const key of keys) {
        if (next[key] === saved[key]) delete next[key];
      }
      return next;
    });
  }

  return {
    current,
    changes,
    dirty: Object.keys(changes).length > 0,
    update,
    undo: () => setDraft({}),
    restoreDefaults: (defaults: Partial<T>) => update(defaults),
  };
}
