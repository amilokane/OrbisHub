import { useMutation } from "@tanstack/react-query";
import { Plus } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useSearchParams } from "react-router-dom";
import { toast } from "sonner";
import { type Certificate, api, client, useResource } from "../api";
import {
  ConfirmDialog,
  EmptyState,
  ErrorState,
  PageHeader,
} from "../components/common";
import { SearchBox } from "../components/common/ManagementTools";
import {
  Badge,
  Button,
  Card,
  Dialog,
  Label,
  Select,
  Skeleton,
  Switch,
} from "../components/ui";
import { CertificateForm } from "../features/certificates/CertificateForm";
import { expiry, providers } from "../features/certificates/model";
type Modal = { kind: "form" | "delete"; item?: Certificate };
export default function CertificatesPage() {
  const { t } = useTranslation();
  const q = useResource<Certificate[]>("certificates");
  const [params, setParams] = useSearchParams();
  const focused = q.data?.find(
    (cert) => String(cert.id) === params.get("certificate"),
  );
  const [search, setSearch] = useState<string>();
  const term = search ?? focused?.domain ?? "";
  const [source, setSource] = useState("");
  const [modal, setModal] = useState<Modal>();
  const [force, setForce] = useState(false);
  const refresh = () => {
    void client.invalidateQueries({ queryKey: ["certificates"] });
    void client.invalidateQueries({ queryKey: ["dashboard"] });
  };
  const done = (message: "saved" | "deleted" = "saved") => {
    refresh();
    setModal(undefined);
    toast.success(t(message));
  };
  const renew = useMutation({
    mutationFn: (id: number) =>
      api<Certificate>(`certificates/${id}/renew`, "POST"),
    onSuccess: () => {
      refresh();
      toast.success(t("renewed"));
    },
    onError: (e) => {
      refresh();
      toast.error(e.message);
    },
  });
  const remove = useMutation({
    mutationFn: ({ id, force }: { id: number; force: boolean }) =>
      api<{ status: "ok" }>(
        `certificates/${id}${force ? "?force=1" : ""}`,
        "DELETE",
      ),
    onSuccess: () => done("deleted"),
    onError: (e) => {
      refresh();
      toast.error(e.message);
    },
  });
  const items = q.data?.filter(
    (c) =>
      (search !== undefined || !focused || c.id === focused.id) &&
      (!source || source === c.provider) &&
      [c.name, c.domain, ...(c.san_domains ?? [])].some((v) =>
        v.toLowerCase().includes(term.trim().toLowerCase()),
      ),
  );
  const target = q.data?.find((c) => c.id === modal?.item?.id) ?? modal?.item;
  return (
    <>
      <PageHeader title={t("certificates")} desc={t("certificatesDesc")}>
        <Button className="primary" onClick={() => setModal({ kind: "form" })}>
          <Plus size={15} aria-hidden="true" />
          {t("newCert")}
        </Button>
      </PageHeader>
      <div className="managementToolbar">
        <div className="toolbarGroup" style={{ flex: 1, minWidth: 0 }}>
          <SearchBox
            label={t("certSearch")}
            value={term}
            onChange={setSearch}
          />
          <Select
            aria-label={t("source")}
            value={source}
            onChange={(e) => setSource(e.target.value)}
          >
            <option value="">{t("allSources")}</option>
            {providers.map((p) => (
              <option key={p} value={p}>
                {t(p)}
              </option>
            ))}
          </Select>
        </div>
      </div>
      {q.error ? (
        <ErrorState error={q.error} retry={q.refetch} />
      ) : q.isLoading ? (
        <Skeleton />
      ) : !items?.length ? (
        q.data?.length ? (
          <EmptyState
            title={t("noMatchingCertificates")}
            desc={t("filterHint")}
          >
            <Button
              onClick={() => {
                setSearch(undefined);
                setSource("");
                const next = new URLSearchParams(params);
                next.delete("certificate");
                setParams(next, { replace: true });
              }}
            >
              {t("usersUI.clear")}
            </Button>
          </EmptyState>
        ) : (
          <EmptyState title={t("noCert")} desc={t("certHint")}>
            <Button
              className="primary"
              onClick={() => setModal({ kind: "form" })}
            >
              <Plus size={15} aria-hidden="true" />
              {t("newCert")}
            </Button>
          </EmptyState>
        )
      ) : (
        <div className="nodeGrid">
          {items.map((c) => {
            const status = expiry(c);
            return (
              <Card key={c.id} className="stack certCard">
                <div className="row spread wrap">
                  <h2>{c.name}</h2>
                  <Badge>
                    {t(c.provider)}
                    {c.acme_challenge && ` · ${c.acme_challenge}`}
                  </Badge>
                </div>
                <strong className="font-mono">{c.domain}</strong>
                <div className="row wrap">
                  {c.san_domains?.map((d) => (
                    <Badge key={d} className="font-mono">
                      {d}
                    </Badge>
                  ))}
                  <Badge className={status.tone}>{status.label}</Badge>
                </div>
                <small>
                  {t(c.auto_renew ? "renewOn" : "renewOff")} ·{" "}
                  {t("references", { n: c.in_use_count })}
                </small>
                {c.last_error && (
                  <p className="certAlert" role="alert">
                    {c.last_error}
                  </p>
                )}
                <div className="row wrap">
                  {c.provider !== "manual" && (
                    <Button
                      disabled={renew.isPending}
                      onClick={() => renew.mutate(c.id)}
                    >
                      {t(
                        renew.isPending && renew.variables === c.id
                          ? "loading"
                          : "renewNow",
                      )}
                    </Button>
                  )}
                  <Button onClick={() => setModal({ kind: "form", item: c })}>
                    {t("editCert")}
                  </Button>
                  <Button
                    className="danger"
                    onClick={() => {
                      setForce(false);
                      setModal({ kind: "delete", item: c });
                    }}
                  >
                    {t("deleteCert")}
                  </Button>
                </div>
              </Card>
            );
          })}
        </div>
      )}
      {modal?.kind === "form" && (
        <Dialog
          title={t(modal.item ? "editCert" : "newCert")}
          onClose={() => setModal(undefined)}
        >
          <CertificateForm
            item={modal.item}
            done={() => done()}
            onCancel={() => setModal(undefined)}
          />
        </Dialog>
      )}
      {modal?.kind === "delete" && target && (
        <ConfirmDialog
          variant="danger"
          title={t("deleteCert")}
          confirmLabel={t("deleteCert")}
          message={t("confirmCert", { name: target.name })}
          busy={remove.isPending}
          disabled={target.in_use_count > 0 && !force}
          onConfirm={() =>
            remove.mutate({
              id: target.id,
              force: force && target.in_use_count > 0,
            })
          }
          onClose={() => setModal(undefined)}
        >
          <div className="stack">
            {target.in_use_count > 0 && (
              <>
                <p className="certAlert">
                  {t("inUseWarn", { n: target.in_use_count })}
                </p>
                <Label>
                  {t("forceDelete")}
                  <Switch
                    checked={force}
                    onChange={(e) => setForce(e.target.checked)}
                  />
                </Label>
              </>
            )}
          </div>
        </ConfirmDialog>
      )}
    </>
  );
}
