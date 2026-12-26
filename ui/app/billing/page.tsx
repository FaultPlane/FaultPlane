import ShieldProUpgrade from "@/components/billing/ShieldProUpgrade";
import MeteredBillingLedgerView from "@/components/billing/MeteredBillingLedger";

export default function BillingPage() {
  return (
    <div>
      <ShieldProUpgrade />
      <MeteredBillingLedgerView />
    </div>
  );
}
