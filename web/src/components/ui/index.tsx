import { X } from "lucide-react";
export { SlideDrawer } from "./SlideDrawer";
import {
  type ComponentProps,
  type ReactNode,
  useId,
  useLayoutEffect,
  useRef,
} from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";
export function Button({
  className = "",
  type = "button",
  ...props
}: ComponentProps<"button">) {
  return <button type={type} className={`btn ${className}`} {...props} />;
}
export function Card(p: ComponentProps<"section">) {
  return <section {...p} className={`card ${p.className ?? ""}`} />;
}
export function Badge(p: ComponentProps<"span">) {
  return <span {...p} className={`badge ${p.className ?? ""}`} />;
}
export function Input(p: ComponentProps<"input">) {
  return <input {...p} />;
}
export function Label(p: ComponentProps<"label">) {
  return (
    <label {...p} htmlFor={p.htmlFor}>
      {p.children}
    </label>
  );
}
export function Select(p: ComponentProps<"select">) {
  return <select {...p} />;
}
export function Switch(p: ComponentProps<"input">) {
  return (
    <input
      {...p}
      type="checkbox"
      role={p.role ?? "switch"}
      className={`switch ${p.className ?? ""}`.trim()}
    />
  );
}
export function Skeleton() {
  const { t } = useTranslation();
  return <output className="skeleton">{t("loading")}</output>;
}
const dialogStack: string[] = [];

export function Dialog({
  title,
  onClose,
  children,
  className,
  size = "md",
  variant = "modal",
  footer,
}: {
  title: string;
  onClose: () => void;
  children: ReactNode;
  className?: string;
  size?: "sm" | "md" | "lg" | "xl";
  variant?: "modal" | "drawer";
  footer?: ReactNode;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  const close = useRef(onClose);
  const titleId = useId();
  const { t } = useTranslation();
  useLayoutEffect(() => {
    close.current = onClose;
  }, [onClose]);
  useLayoutEffect(() => {
    const dialog = ref.current;
    if (!dialog) return;
    const previous = document.activeElement;
    dialogStack.push(titleId);
    dialog.focus();
    function onKey(event: KeyboardEvent) {
      if (!dialog || dialogStack[dialogStack.length - 1] !== titleId) return;
      if (event.key === "Escape") {
        if (event.defaultPrevented || document.querySelector(":popover-open")) {
          return;
        }
        event.preventDefault();
        event.stopPropagation();
        close.current();
      } else if (event.key === "Tab") {
        const stops = Array.from(
          dialog.querySelectorAll<HTMLElement>(
            'a[href], button, input, select, textarea, [tabindex], [contenteditable="true"]',
          ),
        ).filter(
          (el) =>
            el.tabIndex >= 0 &&
            !el.matches(":disabled") &&
            el.getClientRects().length,
        );
        const index = stops.indexOf(document.activeElement as HTMLElement);
        if (
          index === -1 ||
          (event.shiftKey ? index === 0 : index === stops.length - 1)
        ) {
          event.preventDefault();
          (stops[event.shiftKey ? stops.length - 1 : 0] ?? dialog).focus();
        }
      }
    }
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("keydown", onKey);
      const wasTop = dialogStack[dialogStack.length - 1] === titleId;
      const idx = dialogStack.indexOf(titleId);
      if (idx >= 0) dialogStack.splice(idx, 1);
      if (wasTop && previous instanceof HTMLElement && previous.isConnected)
        previous.focus();
    };
  }, [titleId]);
  const classes = [
    "uiDialog",
    `uiDialog-${size}`,
    variant === "drawer" ? "uiDrawer" : "",
    className ?? "",
  ]
    .filter(Boolean)
    .join(" ");
  return createPortal(
    <div className="modalBackdrop" role="presentation">
      <dialog
        ref={ref}
        open
        aria-modal="true"
        aria-labelledby={titleId}
        className={classes}
        tabIndex={-1}
      >
        <div className="row spread uiDialogHead">
          <h2 id={titleId}>{title}</h2>
          <Button
            className="ghost iconBtn"
            aria-label={t("close")}
            onClick={onClose}
          >
            <X size={16} />
          </Button>
        </div>
        <div className="uiDialogBody">{children}</div>
        {footer && <footer className="uiDialogFoot">{footer}</footer>}
      </dialog>
    </div>,
    document.body,
  );
}
export function Tabs<T extends string>({
  items,
  value,
  set,
  label,
}: {
  items: readonly T[];
  value: T;
  set: (v: T) => void;
  label: (v: T) => string;
}) {
  return (
    <div className="row tabs" role="tablist">
      {items.map((i, index) => (
        <Button
          className={i === value ? "selected" : ""}
          key={i}
          role="tab"
          aria-selected={i === value}
          tabIndex={i === value ? 0 : -1}
          onKeyDown={(event) => {
            const destinations: Record<string, number> = {
              Home: 0,
              End: items.length - 1,
              ArrowLeft: (index + items.length - 1) % items.length,
              ArrowRight: (index + 1) % items.length,
            };
            const next = destinations[event.key];
            if (typeof next !== "number") return;
            event.preventDefault();
            set(items[next]);
            event.currentTarget.parentElement
              ?.querySelectorAll<HTMLButtonElement>('[role="tab"]')
              [next]?.focus();
          }}
          onClick={() => set(i)}
        >
          {label(i)}
        </Button>
      ))}
    </div>
  );
}
