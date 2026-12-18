import { useMutation } from "@tanstack/react-query";
import {
  ArrowUpCircle,
  Boxes,
  Layers,
  Radar,
  RefreshCw,
  RotateCw,
} from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type FleetOpResult,
  type InboundBlueprint,
  type Node,
  api,
  client,
  useResource,
} from "../../api";
import {
  Badge,
  Button,
  Dialog,
  Input,
  Label,
  Select,
  Switch,
} from "../../components/ui";
import { localizedBlueprint } from "../kernels/BlueprintModal";
import { profiles } from "./TuningProfiles";
import "./hosts.css";
import "./routing.css";

type FleetAction =
  | "tuning"
  | "upgrade_agents"
  | "upgrade_kernels"
  | "sync_kernels"
  | "restart_kernels"
  | "unlock_probe"
  | "apply_blueprint";

export function FleetModal({
  hosts,
  onClose,
}: {
  hosts: Node[];
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const blueprints = useResource<InboundBlueprint[]>("blueprints");
  const [selectedIds, setSelectedIds] = useState<number[]>(() =>
    hosts.filter((h) => h.online).map((h) => h.id),
  );
  const [action, setAction] = useState<FleetAction>("sync_kernels");
  const [profile, setProfile] = useState("smart");
  const [kernelType, setKernelType] = useState("singbox");
  const [version, setVersion] = useState("latest");
  const [onlyOutdated, setOnlyOutdated] = useState(true);
  const [probeVia, setProbeVia] = useState<"direct" | "unlock">("direct");
  const [blueprintId, setBlueprintId] = useState("reality_only");
  const [results, setResults] = useState<FleetOpResult[] | null>(null);

  const toggle = (id: number) =>
    setSelectedIds((prev) =>
      prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id],
    );

  const run = useMutation({
    mutationFn: async () => {
      if (action === "tuning") {
        const pending = hosts.filter((h) => selectedIds.includes(h.id));
        const completed: FleetOpResult[] = [];
        setResults([]);
        const worker = async () => {
          for (let host = pending.shift(); host; host = pending.shift()) {
            const item: FleetOpResult = {
              node_id: host.id,
              node_name: host.name,
              status: "failed",
            };
            try {
              const path = `nodes/${host.id}/tuning`;
              const plan = await api<{
                plan_id: string;
                changes: unknown[] | null;
              }>(
                `${path}/preview`,
                "POST",
                profile === "bbr"
                  ? { mode: "congestion", algorithm: "bbr" }
                  : { mode: profile },
              );
              if (!plan.changes?.length) {
                item.status = "skipped";
                item.message = t("tuning.state.unchanged");
              } else {
                type Operation = {
                  id: string;
                  state: string;
                  message?: string;
                };
                const job = await api<Operation>(`${path}/apply-plan`, "POST", {
                  plan_id: plan.plan_id,
                });
                const end = Date.now() + 125000;
                let record = job;
                while (
                  [
                    "queued",
                    "running",
                    "awaiting_confirm",
                    "unconfirmed",
                  ].includes(record.state) &&
                  Date.now() < end
                ) {
                  await new Promise((resolve) => setTimeout(resolve, 2000));
                  const history = await api<Operation[]>(`${path}/history`);
                  record = history.find((r) => r.id === job.id) ?? record;
                }
                item.status = ["applied", "unchanged"].includes(record.state)
                  ? "ok"
                  : "failed";
                item.message = record.message || record.state;
                void client.invalidateQueries({ queryKey: [path] });
                void client.invalidateQueries({
                  queryKey: [`${path}/history`],
                });
              }
            } catch (error) {
              item.message = (error as Error).message;
            }
            completed.push(item);
            setResults([...completed]);
          }
        };
        await Promise.all([worker(), worker()]);
        return completed;
      }
      if (action === "upgrade_agents") {
        const res = await api<{ results: FleetOpResult[] }>(
          "fleet/upgrade-agents",
          "POST",
          {
            node_ids: selectedIds,
            version: version.trim() || "latest",
            force: !onlyOutdated,
          },
        );
        return res.results;
      }
      if (action === "upgrade_kernels") {
        const res = await api<{ results: FleetOpResult[] }>(
          "fleet/kernels/upgrade",
          "POST",
          {
            node_ids: selectedIds,
            kernel_type: kernelType || "singbox",
            version: version.trim() || "latest",
          },
        );
        return res.results;
      }
      if (action === "sync_kernels") {
        const res = await api<{ results: FleetOpResult[] }>(
          "fleet/kernels/sync",
          "POST",
          { node_ids: selectedIds, kernel_type: kernelType || undefined },
        );
        return res.results;
      }
      if (action === "restart_kernels") {
        const res = await api<{ results: FleetOpResult[] }>(
          "fleet/kernels/restart",
          "POST",
          { node_ids: selectedIds, kernel_type: kernelType || undefined },
        );
        return res.results;
      }
      if (action === "unlock_probe") {
        const res = await api<{ results: FleetOpResult[] }>(
          "fleet/unlock-probe",
          "POST",
          { node_ids: selectedIds, via: probeVia },
        );
        return res.results;
      }
      const res = await api<{
        results: {
          node_id: number;
          node_name: string;
          created: unknown[];
          skipped?: string[];
          error?: string;
        }[];
      }>("fleet/blueprints/apply", "POST", {
        node_ids: selectedIds,
        blueprint_id: blueprintId,
        auto_sni: true,
        skip_tls_without_cert: true,
      });
      return res.results.map(
        (r): FleetOpResult => ({
          node_id: r.node_id,
          node_name: r.node_name,
          status: r.error ? "failed" : r.skipped?.length ? "partial" : "ok",
          message:
            r.error ||
            (r.skipped?.length
              ? t("blueprints.partial", {
                  count: r.created.length,
                  reasons: r.skipped.join(", "),
                })
              : t("fleet.blueprintCreated", { count: r.created.length })),
        }),
      );
    },
    onSuccess: (res) => {
      setResults(res);
      void client.invalidateQueries({ queryKey: ["nodes"] });
      void client.invalidateQueries({ queryKey: ["inbounds"] });
      const failed = res.filter((r) => r.status === "failed").length;
      const partial = res.filter((r) => r.status === "partial").length;
      if (failed || partial)
        toast.warning(t("fleet.incomplete", { failed, partial }));
      else toast.success(t("fleet.completed"));
    },
    onError: (e) => toast.error(e.message),
  });

  const tone = (s: FleetOpResult["status"]) =>
    s === "ok" ? "success" : s === "failed" ? "danger" : "";

  return (
    <Dialog
      title={t("fleet.title")}
      onClose={() => {
        if (!run.isPending) onClose();
      }}
    >
      <div className="stack" style={{ gap: 14 }}>
        <p className="muted" style={{ margin: 0 }}>
          {t("fleet.desc")}
        </p>

        <div className="stack" style={{ gap: 6 }}>
          <div className="row spread">
            <Label>
              {t("fleet.selectHosts", { count: selectedIds.length })}
            </Label>
            <div className="row" style={{ gap: 6 }}>
              <Button
                className="ghost sm"
                disabled={run.isPending}
                onClick={() => setSelectedIds(hosts.map((h) => h.id))}
              >
                {t("fleet.selectAll")}
              </Button>
              <Button
                className="ghost sm"
                disabled={run.isPending}
                onClick={() =>
                  setSelectedIds(hosts.filter((h) => h.online).map((h) => h.id))
                }
              >
                {t("fleet.selectOnline")}
              </Button>
              <Button
                className="ghost sm"
                disabled={run.isPending}
                onClick={() => setSelectedIds([])}
              >
                {t("fleet.clearSelection")}
              </Button>
            </div>
          </div>
          <div className="fleetHostGrid">
            {hosts.map((h) => (
              <label key={h.id} className="fleetHostItem">
                <input
                  type="checkbox"
                  disabled={run.isPending}
                  checked={selectedIds.includes(h.id)}
                  onChange={() => toggle(h.id)}
                />
                <span
                  className={h.online ? "statusDot isOnline" : "statusDot"}
                />
                <span className="fleetHostName" title={h.name}>
                  {h.name}
                </span>
                {h.agent_version && (
                  <span className="fleetHostVer">
                    v{h.agent_version.replace(/^v/, "")}
                  </span>
                )}
              </label>
            ))}
          </div>
        </div>

        <div className="stack" style={{ gap: 6 }}>
          <Label>{t("fleet.actionLabel")}</Label>
          <Select
            disabled={run.isPending}
            value={action}
            onChange={(e) => {
              const next = e.target.value as FleetAction;
              setAction(next);
              if (next === "upgrade_kernels" && !kernelType) {
                setKernelType("singbox");
              }
              setResults(null);
            }}
          >
            <option value="tuning">{t("tuning.batch")}</option>
            <option value="sync_kernels">{t("fleet.actionSync")}</option>
            <option value="restart_kernels">{t("fleet.actionRestart")}</option>
            <option value="unlock_probe">{t("fleet.actionUnlockProbe")}</option>
            <option value="upgrade_agents">
              {t("fleet.actionUpgradeAgents")}
            </option>
            <option value="upgrade_kernels">
              {t("fleet.actionUpgradeKernels")}
            </option>
            <option value="apply_blueprint">
              {t("fleet.actionBlueprint")}
            </option>
          </Select>
        </div>

        {(action === "upgrade_kernels" ||
          action === "sync_kernels" ||
          action === "restart_kernels") && (
          <div className="routingFields">
            <div className="routingField">
              <Label>{t("kernel")}</Label>
              <Select
                value={kernelType}
                onChange={(e) => setKernelType(e.target.value)}
              >
                {action !== "upgrade_kernels" && (
                  <option value="">{t("allKernels")}</option>
                )}
                <option value="singbox">sing-box</option>
                <option value="xray">Xray-core</option>
              </Select>
            </div>
            {action === "upgrade_kernels" && (
              <div className="routingField">
                <Label>{t("version")}</Label>
                <Input
                  value={version}
                  placeholder="latest"
                  onChange={(e) => setVersion(e.target.value)}
                />
              </div>
            )}
          </div>
        )}

        {action === "upgrade_agents" && (
          <div className="stack" style={{ gap: 8 }}>
            <div className="stack" style={{ gap: 4 }}>
              <Label>{t("version")}</Label>
              <Input
                value={version}
                placeholder="latest"
                onChange={(e) => setVersion(e.target.value)}
              />
            </div>
            <Label className="row spread">
              <span>{t("fleet.onlyOutdated")}</span>
              <Switch
                checked={onlyOutdated}
                onChange={(e) => setOnlyOutdated(e.target.checked)}
              />
            </Label>
          </div>
        )}

        {action === "unlock_probe" && (
          <div className="stack" style={{ gap: 4 }}>
            <Label>{t("fleet.probeVia")}</Label>
            <Select
              value={probeVia}
              onChange={(e) =>
                setProbeVia(e.target.value as "direct" | "unlock")
              }
            >
              <option value="direct">{t("unlockProbe.viaDirect")}</option>
              <option value="unlock">{t("unlockProbe.viaUnlock")}</option>
            </Select>
          </div>
        )}

        {action === "apply_blueprint" && (
          <div className="stack" style={{ gap: 4 }}>
            <Label>{t("blueprints.choose")}</Label>
            <Select
              value={blueprintId}
              onChange={(e) => setBlueprintId(e.target.value)}
            >
              {(blueprints.data ?? []).map((bp) => (
                <option key={bp.id} value={bp.id}>
                  {localizedBlueprint(t, bp).name}
                </option>
              ))}
            </Select>
          </div>
        )}

        {action === "tuning" && (
          <div className="stack">
            <Select
              aria-label={t("tuning.profile")}
              value={profile}
              disabled={run.isPending}
              onChange={(e) => {
                setProfile(e.target.value);
                setResults(null);
              }}
            >
              <option value="bbr">{t("tuning.bbrOn")}</option>
              {profiles.map((id) => (
                <option key={id} value={id}>
                  {t(`tuning.mode_${id}`)}
                </option>
              ))}
            </Select>
            <small className="muted">{t("tuning.batchHint")}</small>
          </div>
        )}
        {results && (
          <div className="fleetResultList">
            {results.map((r, i) => (
              <div
                key={`${r.node_id}-${r.kernel_type ?? i}`}
                className="fleetResultRow"
              >
                <span>
                  <strong>{r.node_name}</strong>
                  {r.kernel_type ? ` (${r.kernel_type})` : ""}
                </span>
                <div className="row" style={{ gap: 6 }}>
                  <small className="muted">{r.message || "—"}</small>
                  <Badge className={tone(r.status)}>{r.status}</Badge>
                </div>
              </div>
            ))}
          </div>
        )}

        <div className="row" style={{ justifyContent: "flex-end", gap: 8 }}>
          <Button className="ghost" onClick={onClose} disabled={run.isPending}>
            {t("close")}
          </Button>
          <Button
            className="primary"
            disabled={!selectedIds.length || run.isPending}
            onClick={() => run.mutate()}
          >
            {action === "upgrade_agents" ? (
              <ArrowUpCircle size={14} aria-hidden="true" />
            ) : action === "upgrade_kernels" ? (
              <Boxes size={14} aria-hidden="true" />
            ) : action === "restart_kernels" ? (
              <RotateCw size={14} aria-hidden="true" />
            ) : action === "unlock_probe" ? (
              <Radar size={14} aria-hidden="true" />
            ) : action === "apply_blueprint" ? (
              <Layers size={14} aria-hidden="true" />
            ) : (
              <RefreshCw size={14} aria-hidden="true" />
            )}
            {t(run.isPending ? "loading" : "fleet.execute")}
          </Button>
        </div>
      </div>
    </Dialog>
  );
}
