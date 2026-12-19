import { X } from "lucide-react";
import { type ReactNode, useEffect, useRef } from "react";
import { useTranslation } from "react-i18next";

export function SlideDrawer({
  title,
  subtitle,
  onClose,
  footer,
  width = 520,
  children,
}: {
  title: string;
  subtitle?: string;
  onClose: () => void;
  footer?: ReactNode;
  width?: number;
  children: ReactNode;
}) {
  const { t } = useTranslation();
  const ref = useRef<HTMLDialogElement>(null);

  useEffect(() => {
    const dialog = ref.current;
    if (!dialog) return;
    if (!dialog.open) dialog.showModal();
    return () => {
      if (dialog.open) dialog.close();
    };
  }, []);

  return (
    <dialog
      ref={ref}
      className="slideDrawer"
      style={{ ["--drawer-width" as string]: `${width}px` }}
      aria-label={title}
      onClose={onClose}
      onPointerDown={(e) => {
        if (e.target === e.currentTarget) e.currentTarget.close();
      }}
    >
      <div className="slideDrawerInner">
        <header className="slideDrawerHead">
          <div className="slideDrawerTitles">
            <h2>{title}</h2>
            {subtitle && <small>{subtitle}</small>}
          </div>
          <button
            type="button"
            className="shellIcon"
            aria-label={t("close")}
            onClick={onClose}
          >
            <X size={16} aria-hidden="true" />
          </button>
        </header>
        <div className="slideDrawerBody">{children}</div>
        {footer && <footer className="slideDrawerFoot">{footer}</footer>}
      </div>
    </dialog>
  );
}
