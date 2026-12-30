import RoutePage from "@/components/layout/RoutePage";
import AccountSettings from "@/components/settings/AccountSettings";
import PasswordUpdateForm from "@/components/settings/PasswordUpdateForm";
import CorporateLicensingConsole from "@/components/onboarding/CorporateLicensingConsole";

export default function SettingsPage() {
  return (
    <RoutePage
      eyebrow="Control"
      title="Settings"
      description="Manage your account, appearance, sign-in credentials, and corporate Ed25519 deployment licensing."
    >
      <div className="space-y-6">
        <AccountSettings />
        <CorporateLicensingConsole />
        <PasswordUpdateForm />
      </div>
    </RoutePage>
  );
}
