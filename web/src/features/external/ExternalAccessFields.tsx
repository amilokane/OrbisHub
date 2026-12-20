import { useTranslation } from "react-i18next";
import { type ExternalAccess, type User, useResource } from "../../api";
import { Badge, Label, Select } from "../../components/ui";

export function initialAccess(item?: ExternalAccess): ExternalAccess {
  return {
    scope: item ? item.scope || "" : "private",
    owner_id: item?.owner_id ?? 0,
  };
}

export function AccessBadge({ access }: { access: ExternalAccess }) {
  const { t } = useTranslation();
  return (
    <Badge>
      {access.scope && !access.owner_id && access.scope !== "paused"
        ? t("externalNodes.unbound")
        : t(`externalNodes.scopes.${access.scope || "legacy"}`)}
    </Badge>
  );
}

export function ExternalAccessFields({
  value,
  set,
}: { value: ExternalAccess; set: (v: ExternalAccess) => void }) {
  const { t } = useTranslation();
  const users = useResource<User[]>("users");
  const bound = value.scope === "private" || value.scope === "shared";
  return (
    <div className="stack">
      <div className="formGrid">
        <Label>
          {t("externalNodes.scope")}
          <Select
            value={value.scope}
            onChange={(e) => {
              const scope = e.target.value as ExternalAccess["scope"];
              set({ scope, owner_id: scope ? value.owner_id : 0 });
            }}
          >
            {(["private", "shared", "paused", ""] as const).map((scope) => (
              <option key={scope} value={scope}>
                {t(`externalNodes.scopes.${scope || "legacy"}`)}
              </option>
            ))}
          </Select>
        </Label>
        {bound && (
          <Label>
            {t("externalNodes.owner")}
            <Select
              value={value.owner_id}
              onChange={(e) =>
                set({ ...value, owner_id: Number(e.target.value) })
              }
            >
              <option value={0}>{t("externalNodes.unbound")}</option>
              {users.data?.map((u) => (
                <option key={u.id} value={u.id}>
                  {u.username}
                  {u.personal_access_disabled &&
                    t("externalNodes.personalDisabled")}
                </option>
              ))}
            </Select>
          </Label>
        )}
      </div>
      {users.error && <p role="alert">{users.error.message}</p>}
      <small>
        {bound && !value.owner_id
          ? t("externalNodes.bindingHint")
          : t(`externalNodes.hints.${value.scope || "legacy"}`)}
      </small>
    </div>
  );
}
