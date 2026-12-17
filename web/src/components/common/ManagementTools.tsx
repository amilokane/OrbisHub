import { Ellipsis, LayoutGrid, Search, Table2 } from "lucide-react";
import {
  Fragment,
  type KeyboardEvent,
  type ReactNode,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { Input } from "../ui";
import "./management.css";

export type ListView = "table" | "cards";

const narrowViewport = matchMedia("(max-width: 640px)");
function subscribeNarrowViewport(update: () => void) {
  narrowViewport.addEventListener("change", update);
  return () => narrowViewport.removeEventListener("change", update);
}
export function useNarrowViewport() {
  return useSyncExternalStore(
    subscribeNarrowViewport,
    () => narrowViewport.matches,
  );
}

export type ActionMenuItem = {
  id: string;
  label: string;
  icon?: ReactNode;
  danger?: boolean;
} & (
  | { to: string; onSelect?: never; disabled?: never }
  | { to?: never; onSelect: () => void; disabled?: boolean }
);

export type ActionMenuProps = {
  "aria-label": string;
  trigger?: ReactNode;
  triggerClassName?: string;
  align?: "start" | "end";
  groups: readonly (readonly ActionMenuItem[])[];
};

function MenuItem({
  item,
  close,
}: { item: ActionMenuItem; close: () => void }) {
  const props = {
    role: "menuitem",
    tabIndex: -1,
    className: item.danger ? "actionMenuItem danger" : "actionMenuItem",
  };
  const content = (
    <>
      {item.icon && <span aria-hidden="true">{item.icon}</span>}
      {item.label}
    </>
  );
  if (item.to !== undefined) {
    return (
      <Link {...props} to={item.to} onClick={close}>
        {content}
      </Link>
    );
  }
  return (
    <button
      {...props}
      type="button"
      disabled={item.disabled}
      onClick={() => {
        close();
        item.onSelect();
      }}
    >
      {content}
    </button>
  );
}

function menuItems(menu: HTMLElement) {
  return Array.from(
    menu.querySelectorAll<HTMLElement>('[role="menuitem"]:not(:disabled)'),
  );
}

function positionMenu(
  menu: HTMLElement,
  button: HTMLElement,
  align: "start" | "end",
) {
  const rect = button.getBoundingClientRect();
  const viewport = document.documentElement;
  if (
    rect.bottom <= 0 ||
    rect.right <= 0 ||
    rect.top >= viewport.clientHeight ||
    rect.left >= viewport.clientWidth
  ) {
    menu.hidePopover();
    return;
  }
  const below = viewport.clientHeight - rect.bottom - 12;
  const above = rect.top - 12;
  const showAbove = menu.scrollHeight + 2 > below && above > below;
  menu.style.maxHeight = `${Math.max(0, showAbove ? above : below)}px`;
  const { width, height } = menu.getBoundingClientRect();
  const desired = align === "start" ? rect.left : rect.right - width;
  const left = Math.min(desired, viewport.clientWidth - width - 8);
  menu.style.left = `${Math.max(8, left)}px`;
  menu.style.top = `${Math.max(8, showAbove ? rect.top - height - 4 : rect.bottom + 4)}px`;
}

export function ActionMenu({
  "aria-label": label,
  trigger,
  triggerClassName,
  align = "end",
  groups,
}: ActionMenuProps) {
  const id = useId();
  const buttonRef = useRef<HTMLButtonElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const startAtEnd = useRef(false);
  const [open, setOpen] = useState(false);

  useLayoutEffect(() => {
    const menu = menuRef.current;
    const button = buttonRef.current;
    if (!open || !menu || !button) return;
    const position = () => positionMenu(menu, button, align);
    position();
    menuItems(menu)
      .at(startAtEnd.current ? -1 : 0)
      ?.focus();
    startAtEnd.current = false;
    const visibility = new IntersectionObserver(([entry]) => {
      if (!entry.isIntersecting) menu.hidePopover();
    });
    visibility.observe(button);
    window.addEventListener("resize", position);
    window.addEventListener("scroll", position, true);
    return () => {
      visibility.disconnect();
      window.removeEventListener("resize", position);
      window.removeEventListener("scroll", position, true);
    };
  }, [open, align]);

  function closeToTrigger() {
    menuRef.current?.hidePopover();
    buttonRef.current?.focus({ preventScroll: true });
  }

  function navigate(event: KeyboardEvent<HTMLDivElement>) {
    if (event.key === "Tab" || event.key === "Escape") {
      if (event.key === "Escape") {
        event.preventDefault();
        event.stopPropagation();
      }
      closeToTrigger();
      return;
    }
    const items = menuItems(event.currentTarget);
    const current = items.findIndex((item) => item === event.target);
    let next: number;
    switch (event.key) {
      case "ArrowDown":
        next = (current + 1) % items.length;
        break;
      case "ArrowUp":
        next = (current - 1 + items.length) % items.length;
        break;
      case "Home":
        next = 0;
        break;
      case "End":
        next = items.length - 1;
        break;
      default:
        return;
    }
    event.preventDefault();
    items[next]?.focus();
  }

  return (
    <>
      <button
        type="button"
        ref={buttonRef}
        className={`btn ${triggerClassName ?? "ghost"} actionMenuTrigger ${trigger == null ? "iconBtn" : "sm"}`}
        aria-label={label}
        title={label}
        popoverTarget={id}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={id}
        disabled={!groups.some((group) => group.some((item) => !item.disabled))}
        onKeyDown={(event) => {
          if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
          event.preventDefault();
          startAtEnd.current = event.key === "ArrowUp";
          if (!menuRef.current?.matches(":popover-open"))
            event.currentTarget.click();
        }}
      >
        {trigger ?? <Ellipsis size={16} aria-hidden="true" />}
      </button>
      <div
        id={id}
        ref={menuRef}
        popover="auto"
        role="menu"
        aria-label={label}
        className="actionMenu"
        tabIndex={-1}
        onToggle={(event) =>
          setOpen(event.currentTarget.matches(":popover-open"))
        }
        onKeyDown={navigate}
        onBlur={(event) => {
          if (
            event.relatedTarget !== buttonRef.current &&
            !event.currentTarget.contains(event.relatedTarget)
          )
            event.currentTarget.hidePopover();
        }}
      >
        {groups
          .filter((group) => group.length > 0)
          .map((group, index) => (
            <Fragment key={group[0].id}>
              {index > 0 && <hr className="actionMenuDivider" />}
              <fieldset>
                {group.map((item) => (
                  <MenuItem key={item.id} item={item} close={closeToTrigger} />
                ))}
              </fieldset>
            </Fragment>
          ))}
      </div>
    </>
  );
}

export function ViewSwitch({
  value,
  onChange,
  cardsFirst = false,
}: {
  value: ListView;
  onChange: (view: ListView) => void;
  cardsFirst?: boolean;
}) {
  const { t } = useTranslation();
  const choices: ListView[] = cardsFirst
    ? ["cards", "table"]
    : ["table", "cards"];
  return (
    <fieldset className="segmented" aria-label={t("management.view")}>
      {choices.map((v) => {
        const Icon = v === "table" ? Table2 : LayoutGrid;
        return (
          <button
            key={v}
            type="button"
            aria-pressed={v === value}
            onClick={() => onChange(v)}
          >
            <Icon size={14} aria-hidden="true" />
            {t(`management.${v}`)}
          </button>
        );
      })}
    </fieldset>
  );
}

export function SearchBox({
  label,
  value,
  onChange,
}: {
  label: string;
  value: string;
  onChange: (query: string) => void;
}) {
  return (
    <div className="managementSearch">
      <Search size={15} aria-hidden="true" />
      <Input
        type="search"
        aria-label={label}
        placeholder={label}
        value={value}
        onChange={(e) => onChange(e.target.value)}
      />
    </div>
  );
}
