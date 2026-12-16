import { useTranslation } from "react-i18next";
import { type Settings, type User, useResource } from "../../api";
import { ErrorState } from "../../components/common";
import { Dialog, Skeleton } from "../../components/ui";
import { SubscriptionLinks } from "../portal/SubscriptionCard";
import { subscriptionUrls, userSubscriptionURL } from "../subscriptionLinks";
import "./user-details.css";

export function UserShareModal({
  user,
  onClose,
}: {
  user: User;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const settings = useResource<Settings>("settings");
  const url = settings.data && userSubscriptionURL(settings.data, user);
  return (
    <Dialog
      size="lg"
      title={t("userDetails.shareTitle", { name: user.username })}
      onClose={onClose}
    >
      <div className="userShareDetail">
        {settings.error ? (
          <ErrorState error={settings.error} retry={settings.refetch} />
        ) : settings.isPending ? (
          <Skeleton />
        ) : url ? (
          <SubscriptionLinks
            urls={subscriptionUrls(url)}
            profileName={user.username}
            isShareDialog
          />
        ) : (
          <p>{t("linkUnavailable")}</p>
        )}
      </div>
    </Dialog>
  );
}
