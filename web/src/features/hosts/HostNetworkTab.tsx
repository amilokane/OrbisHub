import { useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useLocation } from "react-router-dom";
import { toast } from "sonner";
import { type Node, api, client } from "../../api";
import { UnsavedBar } from "../../components/common";
import { updateNodeCaches } from "../latency/latencyModel";
import {
  type DDNSFormState,
  HostDDNSCard,
  buildDDNSPayload,
  initialDDNS,
} from "./HostDDNSCard";
import { HostRoutingCard } from "./HostRoutingCard";
import {
  type RoutingDraft,
  routingDraft,
  routingPayload,
} from "./routingModel";
import "./routing.css";

export function HostNetworkTab({
  node,
  routingDraftState,
  setRoutingDraftState,
  ddnsDraftState,
  setDdnsDraftState,
}: {
  node: Node;
  routingDraftState: RoutingDraft | null;
  setRoutingDraftState: React.Dispatch<
    React.SetStateAction<RoutingDraft | null>
  >;
  ddnsDraftState: DDNSFormState | null;
  setDdnsDraftState: React.Dispatch<React.SetStateAction<DDNSFormState | null>>;
}) {
  const { t } = useTranslation();
  const location = useLocation();
  const formRef = useRef<HTMLFormElement>(null);
  const [attempted, setAttempted] = useState(false);
  const [saving, setSaving] = useState(false);

  const baseRouting = useMemo(() => routingDraft(node.routing), [node.routing]);
  const baseDdns = useMemo(() => initialDDNS(node.ddns), [node.ddns]);
  const routingValues = routingDraftState ?? baseRouting;
  const ddnsValues = ddnsDraftState ?? baseDdns;
  const { routing, errors } = useMemo(
    () => routingPayload(routingValues),
    [routingValues],
  );

  const routingDirty = routingDraftState !== null;
  const ddnsDirty = ddnsDraftState !== null;
  const dirty = routingDirty || ddnsDirty;

  useEffect(() => {
    if (location.hash === "#ddns") {
      document
        .getElementById("ddns")
        ?.scrollIntoView({ behavior: "smooth", block: "start" });
    }
  }, [location.hash]);

  function changeRouting(patch: Partial<RoutingDraft>) {
    setRoutingDraftState((cur) => ({ ...(cur ?? routingValues), ...patch }));
  }

  function changeDdns(patch: Partial<DDNSFormState>) {
    setDdnsDraftState((cur) => ({ ...(cur ?? ddnsValues), ...patch }));
  }

  async function handleSubmit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!dirty || saving) return;

    if (routingDirty) {
      setAttempted(true);
      const invalid = Object.keys(errors)[0];
      if (invalid) {
        const input = formRef.current?.elements.namedItem(invalid);
        if (input instanceof HTMLElement) input.focus();
        return;
      }
    }

    setSaving(true);
    let routingSaved = false;
    let ddnsSaved = false;
    const failedMessages: string[] = [];

    try {
      if (routingDirty) {
        try {
          const updated = await api<Node>(
            `nodes/${node.id}/routing`,
            "PUT",
            routing,
          );
          await updateNodeCaches(updated, (current) => ({
            ...current,
            routing: updated.routing,
          }));
          void client.invalidateQueries({ queryKey: ["dashboard"] });
          setRoutingDraftState(null);
          setAttempted(false);
          routingSaved = true;
        } catch (err) {
          failedMessages.push(
            t("routingCard.saveError", {
              detail: err instanceof Error ? err.message : String(err),
            }),
          );
        }
      }

      if (ddnsDirty) {
        try {
          const updated = await api<Node>(
            `nodes/${node.id}/ddns`,
            "PUT",
            buildDDNSPayload(ddnsValues),
          );
          await updateNodeCaches(updated, (current) => ({
            ...current,
            host: updated.host,
            ddns: updated.ddns,
          }));
          setDdnsDraftState(null);
          ddnsSaved = true;
        } catch (err) {
          failedMessages.push(err instanceof Error ? err.message : String(err));
        }
      }

      if (failedMessages.length === 0) {
        if (routingSaved && ddnsSaved) {
          toast.success(t("hostDetail.network.savedAll"));
        } else if (routingSaved) {
          toast.success(t("routingCard.saved"));
        } else if (ddnsSaved) {
          toast.success(t("ddns.saved"));
        }
      } else if (routingSaved || ddnsSaved) {
        toast.error(
          t("hostDetail.network.partialSaveError", {
            detail: failedMessages.join("; "),
          }),
        );
      } else {
        toast.error(failedMessages.join("; "));
      }
    } finally {
      setSaving(false);
    }
  }

  return (
    <form
      ref={formRef}
      className="hostRouting"
      aria-label={t("hostDetail.tabs.network")}
      noValidate
      onSubmit={handleSubmit}
    >
      <HostRoutingCard
        node={node}
        values={routingValues}
        dirty={routingDirty}
        attempted={attempted}
        errors={errors}
        disabled={saving}
        onChange={changeRouting}
      />
      <HostDDNSCard
        node={node}
        active
        values={ddnsValues}
        disabled={saving}
        onChange={changeDdns}
      />
      <UnsavedBar
        dirty={dirty}
        busy={saving}
        saveLabel={
          routingDirty && !ddnsDirty ? t("routingCard.save") : undefined
        }
        onDiscard={() => {
          setRoutingDraftState(null);
          setDdnsDraftState(null);
          setAttempted(false);
        }}
      />
    </form>
  );
}
