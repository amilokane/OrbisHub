import {
  queryOptions,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { Box, Megaphone, RefreshCw, Waypoints } from "lucide-react";
import { Fragment, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useLocation, useSearchParams } from "react-router-dom";
import { toast } from "sonner";
import type { PublicSubInfo } from "../api";
import { appPath } from "../appPath";
import { Controls } from "../components/Controls";
import {
  Brand,
  ConfirmDialog,
  EmptyState,
  ErrorState,
} from "../components/common";
import { Button, Card, Skeleton } from "../components/ui";
import { AccountCard } from "../features/portal/AccountCard";
import { EndpointDirectory } from "../features/portal/EndpointDirectory";
import {
  SubscriptionCard,
  SubscriptionQRCard,
} from "../features/portal/SubscriptionCard";
import { TelegramBindCard } from "../features/portal/TelegramBindCard";
import "../features/portal/portal.css";

function portalQuery(segment: string, relay: string, loadError: string) {
  return queryOptions({
    queryKey: ["public-sub", segment, relay],
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    queryFn: async ({ signal }) => {
      let token: string;
      try {
        token = decodeURIComponent(segment);
      } catch {
        return null;
      }
      const relayQuery = relay ? `?${new URLSearchParams({ relay })}` : "";
      const response = await fetch(
        appPath(`/api/public/sub/${encodeURIComponent(token)}${relayQuery}`),
        {
          signal,
          credentials: "omit",
          cache: "no-store",
        },
      );
      if (response.status === 401 || response.status === 404) return null;
      if (!response.ok) throw new Error(loadError);
      return (await response.json()) as PublicSubInfo;
    },
  });
}

function RelayBinding({
  segment,
  relay,
  blocked,
  candidates,
}: {
  segment: string;
  relay: string;
  blocked: boolean;
  candidates: string[];
}) {
  const { t } = useTranslation();
  const id = useId();
  const listId = `${id}-candidates`;
  const [, setParams] = useSearchParams();
  const client = useQueryClient();
  const [draft, setDraft] = useState(relay);
  const [invalid, setInvalid] = useState(false);
  const binding = useMutation({
    mutationFn: (name: string) =>
      client.fetchQuery({
        ...portalQuery(segment, name, t("portalUI.loadError")),
        staleTime: 0,
      }),
  });

  function apply(name: string) {
    if (name === relay || binding.isPending) return;
    if (Array.from(name).length > 128 || /[\p{Cc}\u2028\u2029]/u.test(name)) {
      setInvalid(true);
      return;
    }
    setInvalid(false);
    binding.mutate(name, {
      onSuccess: (info) => {
        setParams(
          (prev) => {
            const params = new URLSearchParams(prev);
            if (name) params.set("relay", name);
            else params.delete("relay");
            return params;
          },
          { replace: true, preventScrollReset: true },
        );
        if (info)
          toast.success(
            t(name ? "portalUI.relayApplied" : "portalUI.relayCleared", {
              name,
            }),
          );
      },
      onError: () => toast.error(t("portalUI.relayFailed")),
    });
  }

  return (
    <form
      className="portalRelayBinding"
      aria-labelledby={id}
      aria-busy={binding.isPending}
      onSubmit={(event) => {
        event.preventDefault();
        apply(draft.trim());
      }}
    >
      <h3 id={id}>
        <Waypoints size={16} aria-hidden="true" />
        {t("portalUI.relayTitle")}
      </h3>
      <p id={`${id}-hint`}>
        {t(
          blocked
            ? "portalUI.relayBindingBlocked"
            : "portalUI.relayBindingHint",
        )}
      </p>
      <div className="portalRelayControls">
        <input
          aria-label={t("portalUI.relayName")}
          aria-describedby={invalid ? `${id}-error` : `${id}-hint`}
          aria-invalid={invalid}
          placeholder={t("portalUI.relayExample")}
          list={listId}
          value={draft}
          disabled={binding.isPending}
          onChange={(event) => {
            setDraft(event.target.value);
            setInvalid(false);
          }}
        />
        <Button
          type="submit"
          disabled={binding.isPending || draft.trim() === relay}
        >
          {t(
            binding.isPending
              ? "portalUI.relayUpdating"
              : "portalUI.relayApply",
          )}
        </Button>
        <Button
          className="ghost"
          disabled={binding.isPending || (!draft && !relay)}
          onClick={() => {
            if (relay) apply("");
            else {
              setDraft("");
              setInvalid(false);
            }
          }}
        >
          {t("portalUI.relayClear")}
        </Button>
      </div>
      <datalist id={listId}>
        {candidates.map((name) => (
          <option key={name} value={name} />
        ))}
      </datalist>
      {candidates.length > 0 && (
        <fieldset
          className="hostPills portalRelayCandidates"
          aria-label={t("portalUI.relayName")}
        >
          {candidates.slice(0, 6).map((name) => (
            <button
              type="button"
              key={name}
              aria-pressed={draft.trim() === name}
              disabled={binding.isPending}
              onClick={() => {
                setDraft(name);
                setInvalid(false);
                apply(name);
              }}
            >
              <span>{name}</span>
            </button>
          ))}
        </fieldset>
      )}
      {invalid && (
        <p className="danger" id={`${id}-error`} role="alert">
          {t("portalUI.invalidRelay")}
        </p>
      )}
    </form>
  );
}

export default function SubPortalPage() {
  const { t } = useTranslation();
  const { pathname, search } = useLocation();
  const segment = pathname.split("/").filter(Boolean).at(-1) ?? "";
  const relay = new URLSearchParams(search).get("relay")?.trim() ?? "";
  const query = useQuery(portalQuery(segment, relay, t("portalUI.loadError")));
  const [confirmReset, setConfirmReset] = useState(false);
  const resetToken = useMutation({
    mutationFn: async () => {
      const token = decodeURIComponent(segment);
      const res = await fetch(
        appPath(`/api/public/sub/${encodeURIComponent(token)}/reset-token`),
        { method: "POST", credentials: "omit", cache: "no-store" },
      );
      if (!res.ok) {
        const err = await res.json().catch(() => ({}));
        throw new Error(err.error || t("failed"));
      }
      return (await res.json()) as { sub_token: string; portal_url: string };
    },
    onSuccess: (res) => {
      setConfirmReset(false);
      toast.success(t("portalUI.tokenResetSuccess"));
      if (res.portal_url) {
        window.location.replace(res.portal_url);
      }
    },
    onError: (e) => toast.error(e.message),
  });
  async function refresh() {
    const result = await query.refetch({ cancelRefetch: false });
    if (result.isError) toast.error(t("portalUI.loadError"));
    else if (result.data) toast.success(t("portalUI.refreshed"));
  }
  const info = query.data;
  const endpoints = info?.endpoints ?? [];
  const residential = endpoints.filter((endpoint) => endpoint.relay_required);
  const candidates = Array.from(
    new Set(
      endpoints
        .filter((endpoint) => !endpoint.relay_required)
        .map((endpoint) => endpoint.name.trim())
        .filter(Boolean),
    ),
  );
  const monitoredCount = endpoints.filter(
    (endpoint) => endpoint.online !== null,
  ).length;
  const onlineCount = endpoints.filter((endpoint) => endpoint.online).length;
  const refreshLabel = t(query.isFetching ? "portalUI.refreshing" : "refresh");

  return (
    <div className="portal">
      <header className="portalHeader">
        <div className="portalBar">
          <Brand />
          <div className="portalTools">
            <Button
              className="portalRefresh ghost sm"
              disabled={query.isFetching}
              aria-busy={query.isFetching}
              aria-label={refreshLabel}
              title={refreshLabel}
              onClick={refresh}
            >
              <RefreshCw size={15} aria-hidden="true" />
              <span>{refreshLabel}</span>
            </Button>
            <Controls />
          </div>
        </div>
      </header>
      <main className="portalContent" aria-label={t("portal")}>
        {info ? (
          <Fragment key={segment}>
            {info.announcement?.trim() && (
              <Card className="portalAnnouncement" role="note">
                <Megaphone size={16} aria-hidden="true" />
                <div>
                  <strong>{t("portalUI.announcement")}</strong>
                  <p>{info.announcement}</p>
                </div>
              </Card>
            )}
            <div className="portalMainGrid">
              <div className="portalPrimaryCol">
                <AccountCard
                  info={info}
                  online={onlineCount}
                  total={monitoredCount}
                  onResetToken={
                    info.allow_token_reset && info.status !== "disabled"
                      ? () => setConfirmReset(true)
                      : undefined
                  }
                />
                <SubscriptionCard info={info} hideQR>
                  {residential.length > 0 && (
                    <RelayBinding
                      key={relay}
                      segment={segment}
                      relay={relay}
                      candidates={candidates}
                      blocked={residential.every(
                        (endpoint) => endpoint.block_cn_inbound,
                      )}
                    />
                  )}
                </SubscriptionCard>
              </div>
              <aside className="portalSideRail">
                <SubscriptionQRCard
                  urls={{ ...info.urls, auto: info.urls.auto || info.sub_url }}
                  profileName={info.username}
                  disabled={info.status !== "active"}
                />
                <TelegramBindCard
                  segment={segment}
                  info={info}
                  onRefresh={async () => {
                    const res = await query.refetch({ cancelRefetch: false });
                    return res.data;
                  }}
                />
              </aside>
            </div>
            <EndpointDirectory
              endpoints={endpoints}
              accountStatus={info.status}
              onlineCount={onlineCount}
              monitoredCount={monitoredCount}
              relay={relay}
            />
          </Fragment>
        ) : query.error ? (
          <ErrorState error={query.error} retry={refresh} />
        ) : query.isPending ? (
          <Skeleton />
        ) : localStorage.getItem("token") ? (
          <Card className="empty">
            <Box aria-hidden="true" />
            <h2>{t("missingSub")}</h2>
            <p>
              {t(
                "portalUI.adminFallbackHint",
                "You’re signed in as an administrator. Return to the console to manage subscriptions.",
              )}
            </p>
            <Link className="btn primary" to="/">
              {t("portalUI.backToConsole", "Back to console")}
            </Link>
          </Card>
        ) : (
          <EmptyState title={t("missingSub")} desc={t("missingHint")} />
        )}
        {confirmReset && (
          <ConfirmDialog
            variant="danger"
            title={t("portalUI.resetTokenTitle")}
            message={t("portalUI.resetTokenConfirm")}
            confirmLabel={t("portalUI.resetTokenButton")}
            busy={resetToken.isPending}
            onClose={() => setConfirmReset(false)}
            onConfirm={() => resetToken.mutate()}
          />
        )}
      </main>
    </div>
  );
}
