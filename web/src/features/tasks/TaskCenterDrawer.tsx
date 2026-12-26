import { useMutation } from "@tanstack/react-query";
import { RefreshCw, RotateCcw, XCircle } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type AutoUpdatePolicy,
  type BackgroundTask,
  api,
  client,
  useResource,
} from "../../api";
import { EmptyState, ErrorState } from "../../components/common";
import {
  Badge,
  Button,
  Input,
  Label,
  Select,
  Skeleton,
  SlideDrawer,
  Switch,
} from "../../components/ui";

function statusTone(status: string): string {
  switch (status) {
    case "completed":
    case "verified":
      return "success";
    case "failed":
    case "rolled_back":
    case "partial_failed":
      return "danger";
    case "running":
    case "waiting_reconnect":
    case "pending_verify":
      return "warning";
    default:
      return "";
  }
}

export const taskListPath = "tasks?limit=30";

export function TaskCenterDrawer({ onClose }: { onClose: () => void }) {
  const { t, i18n } = useTranslation();
  const [tab, setTab] = useState<"tasks" | "auto">("tasks");
  const [selectedId, setSelectedId] = useState<number | null>(null);
  const tasksQ = useResource<BackgroundTask[]>(taskListPath, {
    enabled: tab === "tasks",
    staleTime: 0,
    refetchInterval: tab === "tasks" ? 4000 : undefined,
  });
  const detailQ = useResource<BackgroundTask>(
    selectedId ? `tasks/${selectedId}` : "",
    {
      enabled: tab === "tasks" && Boolean(selectedId),
      staleTime: 0,
      refetchInterval: tab === "tasks" && selectedId ? 4000 : undefined,
    },
  );
  const policyQ = useResource<AutoUpdatePolicy>("auto-update", {
    enabled: tab === "auto",
  });
  const [draft, setDraft] = useState<AutoUpdatePolicy | null>(null);
  const activePolicy = draft ?? policyQ.data;

  const retryMut = useMutation({
    mutationFn: (id: number) =>
      api<BackgroundTask>(`tasks/${id}/retry`, "POST"),
    onSuccess: (res) => {
      void client.invalidateQueries({ queryKey: [taskListPath] });
      void client.invalidateQueries({ queryKey: [`tasks/${res.id}`] });
      toast.success(t("tasks.retried"));
    },
    onError: (e) => toast.error(e.message),
  });

  const cancelMut = useMutation({
    mutationFn: (id: number) => api(`tasks/${id}/cancel`, "POST"),
    onSuccess: (_, id) => {
      void client.invalidateQueries({ queryKey: [taskListPath] });
      void client.invalidateQueries({ queryKey: [`tasks/${id}`] });
      toast.success(t("tasks.cancelledMsg"));
    },
    onError: (e) => toast.error(e.message),
  });

  const savePolicyMut = useMutation({
    mutationFn: (pol: AutoUpdatePolicy) =>
      api<AutoUpdatePolicy>("auto-update", "PUT", pol),
    onSuccess: (saved) => {
      setDraft(saved);
      void client.invalidateQueries({ queryKey: ["auto-update"] });
      toast.success(t("saved"));
    },
    onError: (e) => toast.error(e.message),
  });

  return (
    <SlideDrawer title={t("tasks.title")} onClose={onClose} width={600}>
      <div className="stack">
        <div className="row spread">
          <fieldset className="segmented">
            <button
              type="button"
              aria-pressed={tab === "tasks"}
              onClick={() => setTab("tasks")}
            >
              {t("tasks.batches")}
            </button>
            <button
              type="button"
              aria-pressed={tab === "auto"}
              onClick={() => setTab("auto")}
            >
              {t("tasks.autoUpdate")}
            </button>
          </fieldset>
          {tab === "tasks" && (
            <Button
              className="sm"
              disabled={tasksQ.isFetching}
              onClick={() => void tasksQ.refetch()}
            >
              <RefreshCw size={13} />
              {t("refresh")}
            </Button>
          )}
        </div>

        {tab === "tasks" ? (
          tasksQ.error ? (
            <ErrorState error={tasksQ.error} retry={tasksQ.refetch} />
          ) : !tasksQ.data ? (
            <Skeleton />
          ) : tasksQ.data.length === 0 ? (
            <EmptyState title={t("tasks.empty")} desc="" />
          ) : (
            <div className="stack">
              {tasksQ.data.map((task) => {
                const isSelected = selectedId === task.id;
                const detail = isSelected ? detailQ.data : null;
                return (
                  <div key={task.id} className="panelMuted stack">
                    <div className="row spread">
                      <div>
                        <strong>
                          #{task.id} ·{" "}
                          {t(`tasks.type.${task.type}`, {
                            defaultValue: task.type,
                          })}
                        </strong>
                        {task.target_version && (
                          <small className="muted">
                            {" "}
                            → {task.target_version}
                          </small>
                        )}
                        <div className="muted">
                          {task.initiator || "system"} ·{" "}
                          {new Date(task.created_at).toLocaleString(
                            i18n.language,
                          )}
                        </div>
                      </div>
                      <div className="row">
                        <Badge className={statusTone(task.status)}>
                          {t(`tasks.status.${task.status}`, {
                            defaultValue: task.status,
                          })}
                        </Badge>
                        <Button
                          className="sm"
                          onClick={() =>
                            setSelectedId(isSelected ? null : task.id)
                          }
                        >
                          {isSelected ? t("close") : t("tasks.details")}
                        </Button>
                      </div>
                    </div>
                    <div className="row">
                      <Badge>
                        {task.completed_items}/{task.total_items}
                      </Badge>
                      {task.failed_items > 0 && (
                        <Badge className="danger">
                          {t("tasks.failedCount", { count: task.failed_items })}
                        </Badge>
                      )}
                      {task.pending_verify_items > 0 && (
                        <Badge className="warning">
                          {t("tasks.pendingVerifyCount", {
                            count: task.pending_verify_items,
                          })}
                        </Badge>
                      )}
                      {task.failed_items > 0 && (
                        <Button
                          className="sm"
                          disabled={retryMut.isPending}
                          onClick={() => retryMut.mutate(task.id)}
                        >
                          <RotateCcw size={13} />
                          {t("tasks.retryFailed")}
                        </Button>
                      )}
                      {(task.status === "queued" ||
                        task.status === "running") && (
                        <Button
                          className="sm"
                          disabled={cancelMut.isPending}
                          onClick={() => cancelMut.mutate(task.id)}
                        >
                          <XCircle size={13} />
                          {t("tasks.cancelQueued")}
                        </Button>
                      )}
                    </div>
                    {isSelected && detailQ.error && (
                      <ErrorState
                        error={detailQ.error}
                        retry={detailQ.refetch}
                      />
                    )}
                    {isSelected && detailQ.isLoading && <Skeleton />}
                    {isSelected && !detailQ.error && detail && (
                      <div className="tableWrap">
                        <table>
                          <thead>
                            <tr>
                              <th>{t("host")}</th>
                              <th>{t("policyGroups.memberStatus")}</th>
                              <th>{t("tasks.versions")}</th>
                              <th>{t("tasks.detail")}</th>
                            </tr>
                          </thead>
                          <tbody>
                            {(detail.items ?? []).map((item) => (
                              <tr key={item.id}>
                                <td>{item.node_name || `#${item.node_id}`}</td>
                                <td>
                                  <Badge className={statusTone(item.status)}>
                                    {t(`tasks.status.${item.status}`, {
                                      defaultValue: item.status,
                                    })}
                                  </Badge>
                                </td>
                                <td>
                                  {item.from_version || "-"} →{" "}
                                  {item.actual_version ||
                                    item.target_version ||
                                    "-"}
                                </td>
                                <td>{item.error || item.detail || "-"}</td>
                              </tr>
                            ))}
                          </tbody>
                        </table>
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          )
        ) : policyQ.error ? (
          <ErrorState error={policyQ.error} retry={policyQ.refetch} />
        ) : !activePolicy ? (
          <Skeleton />
        ) : (
          <form
            className="stack"
            onSubmit={(e) => {
              e.preventDefault();
              savePolicyMut.mutate(activePolicy);
            }}
          >
            <Label className="row spread">
              <span>{t("tasks.autoEnable")}</span>
              <Switch
                checked={activePolicy.enabled}
                onChange={(e) =>
                  setDraft({
                    ...activePolicy,
                    enabled: e.target.checked,
                    paused_reason: "",
                  })
                }
              />
            </Label>
            {activePolicy.paused_reason && (
              <Badge className="danger">{activePolicy.paused_reason}</Badge>
            )}
            <div className="grid2">
              <Label>
                {t("tasks.channel")}
                <Select
                  value={activePolicy.channel}
                  onChange={(e) =>
                    setDraft({
                      ...activePolicy,
                      channel: e.target.value as "stable" | "pinned",
                    })
                  }
                >
                  <option value="stable">{t("tasks.channelStable")}</option>
                  <option value="pinned">{t("tasks.channelPinned")}</option>
                </Select>
              </Label>
              <Label>
                {t("tasks.targetVersion")}
                <Input
                  value={activePolicy.target_version ?? ""}
                  onChange={(e) =>
                    setDraft({
                      ...activePolicy,
                      target_version: e.target.value,
                    })
                  }
                  placeholder="v1.6.0"
                  disabled={activePolicy.channel !== "pinned"}
                />
              </Label>
            </div>
            <div className="grid2">
              <Label>
                {t("tasks.windowStart")}
                <Input
                  value={activePolicy.window_start ?? "03:00"}
                  onChange={(e) =>
                    setDraft({ ...activePolicy, window_start: e.target.value })
                  }
                />
              </Label>
              <Label>
                {t("tasks.windowEnd")}
                <Input
                  value={activePolicy.window_end ?? "05:00"}
                  onChange={(e) =>
                    setDraft({ ...activePolicy, window_end: e.target.value })
                  }
                />
              </Label>
            </div>
            <div className="grid2">
              <Label>
                {t("tasks.canaryCount")}
                <Input
                  type="number"
                  min={1}
                  max={5}
                  value={activePolicy.canary_count}
                  onChange={(e) =>
                    setDraft({
                      ...activePolicy,
                      canary_count: Math.max(1, Number(e.target.value) || 1),
                    })
                  }
                />
              </Label>
              <Label>
                {t("tasks.concurrency")}
                <Input
                  type="number"
                  min={1}
                  max={8}
                  value={activePolicy.concurrency}
                  onChange={(e) =>
                    setDraft({
                      ...activePolicy,
                      concurrency: Math.max(1, Number(e.target.value) || 2),
                    })
                  }
                />
              </Label>
            </div>
            <Label className="row spread">
              <span>{t("tasks.pauseOnFailure")}</span>
              <Switch
                checked={activePolicy.pause_on_failure}
                onChange={(e) =>
                  setDraft({
                    ...activePolicy,
                    pause_on_failure: e.target.checked,
                  })
                }
              />
            </Label>
            <div className="row spread">
              <span />
              <Button
                type="submit"
                className="primary"
                disabled={savePolicyMut.isPending}
              >
                {t("save")}
              </Button>
            </div>
          </form>
        )}
      </div>
    </SlideDrawer>
  );
}
