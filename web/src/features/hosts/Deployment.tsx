import { useState } from "react";
import { useTranslation } from "react-i18next";
import { type Install, useResource } from "../../api";
import { CopyButton, ErrorState } from "../../components/common";
import { Skeleton, Tabs } from "../../components/ui";
export function Deployment({ id }: { id: number }) {
  const { t } = useTranslation();
  const q = useResource<Install>(`nodes/${id}/install`);
  const tabs = [
    "systemd_cmd",
    ...(q.data?.docker_managed_cmd ? (["docker_managed_cmd"] as const) : []),
    "docker_run_cmd",
    "docker_compose",
    "binary_cmd",
  ] as const;
  const [tab, set] = useState<(typeof tabs)[number]>("systemd_cmd");
  return q.error ? (
    <ErrorState error={q.error} retry={q.refetch} />
  ) : !q.data ? (
    <Skeleton />
  ) : (
    <div className="stack">
      <small>{t("token")}</small>
      <code>{q.data.node_token}</code>
      <CopyButton value={q.data.node_token} />
      <Tabs items={tabs} value={tab} set={set} label={(k) => t(k)} />
      {tab === "systemd_cmd" && <small>{t("systemdLocation")}</small>}
      {tab === "docker_managed_cmd" && (
        <small>{t("dockerManagedLocation")}</small>
      )}
      {tab === "docker_run_cmd" && <small>{t("dockerRunLocation")}</small>}
      {tab === "docker_compose" && <small>{t("composeLocation")}</small>}
      <pre>{q.data[tab]}</pre>
      <CopyButton value={q.data[tab] ?? ""} />
    </div>
  );
}
