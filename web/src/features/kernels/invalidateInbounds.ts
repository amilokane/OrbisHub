import { useQuery } from "@tanstack/react-query";
import { useEffect } from "react";
import { type InboundDeployment, api, client } from "../../api";

const terminalStatuses = new Set([
  "deployed",
  "failed",
  "partial_failed",
  "cancelled",
  "saved",
  "unverified",
  "skipped",
]);

export function useInboundDeployment(
  nodeId: number,
  deploymentId: number | null,
) {
  const path = `nodes/${nodeId}/inbound-deployments/${deploymentId}`;
  const query = useQuery({
    queryKey: [path],
    queryFn: () => api<InboundDeployment>(path),
    enabled: nodeId > 0 && deploymentId !== null,
    staleTime: 0,
    refetchInterval: ({ state }) =>
      state.error || terminalStatuses.has(state.data?.status ?? "")
        ? false
        : 2000,
  });
  const status = query.data?.status;
  const terminal = terminalStatuses.has(status ?? "");
  useEffect(() => {
    if (deploymentId && status && terminalStatuses.has(status))
      invalidateInbounds(nodeId);
  }, [nodeId, deploymentId, status]);
  return { ...query, terminal };
}

export function invalidateInbounds(id: number) {
  for (const key of [
    "inbounds",
    "relays",
    `nodes/${id}/inbounds`,
    "nodes",
    `nodes/${id}`,
    "dashboard",
  ])
    void client.invalidateQueries({ queryKey: [key] });
}
