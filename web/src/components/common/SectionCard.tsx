import type { ReactNode } from "react";
import { Card } from "../ui";
import "./section-card.css";

export function SectionCard({
  id,
  headingId,
  icon,
  title,
  description,
  actions,
  children,
  className = "",
  bodyClassName = "",
  embedded = false,
  compact = false,
  flush = false,
}: {
  id?: string;
  headingId?: string;
  icon?: ReactNode;
  title: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  children?: ReactNode;
  className?: string;
  bodyClassName?: string;
  embedded?: boolean;
  compact?: boolean;
  flush?: boolean;
}) {
  const classes = [
    "sectionCard",
    embedded ? "isEmbedded" : "",
    compact ? "isCompact" : "",
    className,
  ]
    .filter(Boolean)
    .join(" ");
  const bodyClasses = ["sectionCardBody", flush ? "isFlush" : "", bodyClassName]
    .filter(Boolean)
    .join(" ");
  const hasBody =
    children !== null && children !== undefined && children !== false;

  return (
    <Card id={id} className={classes} aria-labelledby={headingId}>
      <header className="sectionCardHead">
        {icon && (
          <span className="sectionCardIcon" aria-hidden="true">
            {icon}
          </span>
        )}
        <div className="sectionCardTitleGroup">
          <h2 id={headingId}>{title}</h2>
          {description && <p className="sectionCardDesc">{description}</p>}
        </div>
        {actions && <div className="sectionCardActions">{actions}</div>}
      </header>
      {hasBody && <div className={bodyClasses}>{children}</div>}
    </Card>
  );
}
