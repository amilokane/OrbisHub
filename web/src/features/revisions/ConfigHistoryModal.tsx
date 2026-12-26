import { useMutation } from "@tanstack/react-query";
import { History, RotateCcw } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type ConfigRevision,
  type RevisionRestorePreview,
  api,
  client,
  useResource,
} from "../../api";
import { EmptyState, ErrorState } from "../../components/common";
import { Badge, Button, Skeleton, SlideDrawer } from "../../components/ui";

export function ConfigHistoryModal({
  objectType,
  objectId,
  title,
  invalidateKeys,
  onClose,
}: {
  objectType: "sub_template" | "policy_group" | "node";
  objectId: number;
  title: string;
  invalidateKeys: string[];
  onClose: () => void;
}) {
  const { t, i18n } = useTranslation();
  const listQ = useResource<ConfigRevision[]>(
    `revisions?object_type=${objectType}&object_id=${objectId}&limit=30`,
    { staleTime: 0 },
  );
  const [selectedId, setSelectedId] = useState<number | null>(null);
  const previewQ = useResource<RevisionRestorePreview>(
    selectedId ? `revisions/${selectedId}/preview` : "",
    { enabled: Boolean(selectedId), staleTime: 0 },
  );

  const restoreMut = useMutation({
    mutationFn: (revId: number) =>
      api<{ restored: unknown; task_id?: number }>(
        `revisions/${revId}/restore`,
        "POST",
      ),
    onSuccess: () => {
      for (const key of invalidateKeys) {
        void client.invalidateQueries({ queryKey: [key] });
      }
      void client.invalidateQueries({
        queryKey: [
          `revisions?object_type=${objectType}&object_id=${objectId}&limit=30`,
        ],
      });
      toast.success(t("revisions.restored"));
      onClose();
    },
    onError: (err) => toast.error(err.message),
  });

  return (
    <SlideDrawer
      title={t("revisions.title", { name: title })}
      onClose={onClose}
      width={600}
    >
      {listQ.error ? (
        <ErrorState error={listQ.error} retry={listQ.refetch} />
      ) : !listQ.data ? (
        <Skeleton />
      ) : listQ.data.length === 0 ? (
        <EmptyState title={t("revisions.empty")} desc="" />
      ) : (
        <div className="stack">
          {listQ.data.map((rev) => {
            const isSel = selectedId === rev.id;
            const prev = isSel ? previewQ.data : null;
            return (
              <div key={rev.id} className="panelMuted stack">
                <div className="row spread">
                  <div>
                    <strong>
                      <History size={13} aria-hidden="true" /> v{rev.revision} ·{" "}
                      {rev.summary || rev.source}
                    </strong>
                    <div className="muted">
                      {rev.actor || "system"} ·{" "}
                      {new Date(rev.created_at).toLocaleString(i18n.language)}
                    </div>
                  </div>
                  <div className="row">
                    <Badge>{rev.source}</Badge>
                    <Button
                      className="sm"
                      onClick={() => setSelectedId(isSel ? null : rev.id)}
                    >
                      {isSel ? t("close") : t("revisions.diffPreview")}
                    </Button>
                  </div>
                </div>
                {isSel && (
                  <div className="stack">
                    {previewQ.error ? (
                      <ErrorState
                        error={previewQ.error}
                        retry={previewQ.refetch}
                      />
                    ) : previewQ.isLoading ? (
                      <Skeleton />
                    ) : prev ? (
                      <>
                        {prev.errors && prev.errors.length > 0 && (
                          <div className="stack">
                            {prev.errors.map((e) => (
                              <Badge key={e} className="danger">
                                {e}
                              </Badge>
                            ))}
                          </div>
                        )}
                        {prev.diff.length === 0 ? (
                          <p className="muted">{t("revisions.noDiff")}</p>
                        ) : (
                          <div className="tableWrap">
                            <table>
                              <thead>
                                <tr>
                                  <th>{t("revisions.field")}</th>
                                  <th>{t("revisions.current")}</th>
                                  <th>{t("revisions.target")}</th>
                                </tr>
                              </thead>
                              <tbody>
                                {prev.diff.map((d) => (
                                  <tr key={d.field}>
                                    <td>
                                      <code>{d.field}</code>
                                    </td>
                                    <td>
                                      <code>{d.before.slice(0, 120)}</code>
                                    </td>
                                    <td>
                                      <code>{d.after.slice(0, 120)}</code>
                                    </td>
                                  </tr>
                                ))}
                              </tbody>
                            </table>
                          </div>
                        )}
                        <div className="row spread">
                          <span />
                          <Button
                            className="primary sm"
                            disabled={!prev.valid || restoreMut.isPending}
                            onClick={() => restoreMut.mutate(rev.id)}
                          >
                            <RotateCcw size={13} />
                            {t("revisions.restore")}
                          </Button>
                        </div>
                      </>
                    ) : null}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
    </SlideDrawer>
  );
}
