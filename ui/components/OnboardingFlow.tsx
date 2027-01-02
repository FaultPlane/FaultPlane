"use client";

import { useState } from "react";
import { ArrowLeft, ArrowRight, Check, Lock, ShieldCheck } from "lucide-react";
import CorporateLicensingConsole from "@/components/onboarding/CorporateLicensingConsole";
import type { OnboardingLicenseSnapshot } from "@/lib/onboardingLicenseTypes";
import { notifyWorkspaceChange, workspaceStorageKey } from "@/lib/workspacePreference";

const roles = ["Founder", "Software Engineering", "Data or ML", "Platform / Infra", "Student", "Other"];

export default function OnboardingFlow({
  userId,
  onComplete,
}: {
  userId: string;
  onComplete?: (workspaceName: string) => void;
}) {
  const [step, setStep] = useState<1 | 2 | 3>(1);
  const [role, setRole] = useState("");
  const [projectName, setProjectName] = useState("");
  const [licenseSnapshot, setLicenseSnapshot] = useState<OnboardingLicenseSnapshot | null>(null);
  const [error, setError] = useState("");

  const hooksInitializedOnDaemon = Boolean(licenseSnapshot?.data_plane.hooks_initialized);
  const snapshotOrg = (licenseSnapshot?.license.organization ?? "").trim().toLowerCase();
  const snapshotTenant = (licenseSnapshot?.license.tenant_id ?? "").trim();
  const matchesCurrentRegistration =
    Boolean(projectName.trim()) &&
    snapshotOrg === projectName.trim().toLowerCase() &&
    snapshotTenant === userId.trim();
  const enterpriseHooksUnlocked = Boolean(
    licenseSnapshot?.license.verified && hooksInitializedOnDaemon && matchesCurrentRegistration,
  );

  function complete(workspaceName: string, enterpriseVerified: boolean) {
    try {
      const storageKey = workspaceStorageKey(userId);
      const saved = window.localStorage.getItem(storageKey);
      let workspaces: Array<{ id: string; name: string }> = [];
      if (saved !== null) {
        const parsed: unknown = JSON.parse(saved);
        if (
          !parsed
          || typeof parsed !== "object"
          || !("workspaces" in parsed)
          || !Array.isArray(parsed.workspaces)
          || !parsed.workspaces.every((workspace) =>
            workspace !== null
            && typeof workspace === "object"
            && "id" in workspace
            && typeof workspace.id === "string"
            && "name" in workspace
            && typeof workspace.name === "string",
          )
        ) {
          throw new Error("Saved workspace data is invalid.");
        }
        workspaces = parsed.workspaces;
      }

      const primary = workspaces.find((workspace) => workspace.id === "primary");
      if (primary) primary.name = workspaceName;
      else workspaces.unshift({ id: "primary", name: workspaceName });
      window.localStorage.setItem(storageKey, JSON.stringify({
        workspaces,
        activeWorkspaceId: "primary",
      }));
      window.localStorage.setItem(`faultplane:onboarding-complete:${userId}`, "true");
      window.localStorage.setItem(`faultplane:onboarding-role:${userId}`, role);
      window.localStorage.setItem(
        `faultplane:enterprise-hooks-unlocked:${userId}`,
        enterpriseVerified ? "true" : "false",
      );
      notifyWorkspaceChange(userId, { id: "primary", name: workspaceName });
      setError("");
      onComplete?.(workspaceName);
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : "Could not save your workspace.");
    }
  }

  function finishEnterprise() {
    if (!enterpriseHooksUnlocked) {
      setError("Verify a valid corporate Ed25519 license and initialize hooks first, or continue in Free Core mode.");
      return;
    }
    const name = projectName.trim() || "Enterprise";
    complete(`${name} Workspace`, true);
  }

  function finishFreeCore() {
    const name = projectName.trim();
    complete(name ? `${name} Workspace` : "My Workspace", false);
  }

  function skip() {
    complete("My Workspace", false);
  }

  return (
    <div className="fp-onboarding-backdrop" role="presentation">
      <section
        className={`fp-onboarding-modal ${step === 3 ? "is-wide" : ""}`}
        role="dialog"
        aria-modal="true"
        aria-labelledby="fp-onboarding-title"
      >
        <header>
          <span>Step {step} of 3</span>
          <button type="button" onClick={skip}>Skip</button>
        </header>
        {step === 1 ? (
          <div className="fp-onboarding-step">
            <h2 id="fp-onboarding-title">What best describes your role?</h2>
            <div className="fp-role-pills">
              {roles.map((choice) => (
                <button
                  type="button"
                  key={choice}
                  className={role === choice ? "is-active" : ""}
                  onClick={() => setRole(choice)}
                >
                  {role === choice && <Check size={13} />}
                  {choice}
                </button>
              ))}
            </div>
            <div className="fp-onboarding-actions">
              <button type="button" className="fp-control-primary fp-cta-solid" disabled={!role} onClick={() => setStep(2)}>
                Continue <ArrowRight size={14} />
              </button>
            </div>
          </div>
        ) : step === 2 ? (
          <div className="fp-onboarding-step">
            <h2 id="fp-onboarding-title">Which project or company is this for?</h2>
            <label>
              <span>Project or workspace name</span>
              <input
                value={projectName}
                onChange={(event) => {
                  setProjectName(event.target.value);
                  setLicenseSnapshot(null);
                  setError("");
                }}
                placeholder="acme.ai or My Agent Stack"
                autoFocus
              />
            </label>
            <div className="fp-onboarding-actions">
              <button
                type="button"
                onClick={() => setStep(1)}
                className="inline-flex items-center gap-1.5 rounded-lg border border-zinc-300 bg-white px-3 py-2 text-xs font-semibold text-slate-700 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200 dark:hover:bg-slate-700"
              >
                <ArrowLeft size={14} /> Back
              </button>
              <button type="button" className="fp-control-primary fp-cta-solid" disabled={!projectName.trim()} onClick={() => setStep(3)}>
                Continue to License Lock <ArrowRight size={14} />
              </button>
            </div>
          </div>
        ) : (
          <div className="fp-onboarding-step">
            <h2 id="fp-onboarding-title">Enterprise Ed25519 Deployment Lock</h2>
            <CorporateLicensingConsole
              embeddedInModal
              defaultOrganization={projectName.trim()}
              defaultTenantId={userId}
              onVerificationChange={setLicenseSnapshot}
            />
            <div className="fp-onboarding-actions flex-wrap">
              <button
                type="button"
                onClick={() => setStep(2)}
                className="inline-flex items-center gap-1.5 rounded-lg border border-zinc-300 bg-white px-3 py-2 text-xs font-semibold text-slate-700 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200 dark:hover:bg-slate-700"
              >
                <ArrowLeft size={14} /> Back
              </button>
              <div className="flex flex-wrap items-center gap-2">
                <button
                  type="button"
                  onClick={finishFreeCore}
                  disabled={hooksInitializedOnDaemon}
                  title={
                    hooksInitializedOnDaemon
                      ? "Sub-kernel hooks are initialized; revoke the active license before continuing in Free Core (Hooks Locked) mode."
                      : undefined
                  }
                  className="inline-flex items-center gap-1.5 rounded-lg border border-zinc-300 bg-slate-50 px-3 py-2 text-xs font-semibold text-slate-700 hover:bg-slate-100 disabled:cursor-not-allowed disabled:opacity-50 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200 dark:hover:bg-slate-700"
                >
                  <Lock size={12} aria-hidden="true" />
                  Continue in Free Core (Hooks Locked)
                </button>
                <button
                  type="button"
                  className="fp-control-primary fp-cta-solid"
                  disabled={!enterpriseHooksUnlocked}
                  onClick={finishEnterprise}
                >
                  <ShieldCheck size={14} aria-hidden="true" />
                  Launch Enterprise Workspace
                </button>
              </div>
            </div>
          </div>
        )}
        {error && <p className="fp-control-error" role="alert">{error}</p>}
      </section>
    </div>
  );
}
