// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import CorporateLicensingConsole from "./CorporateLicensingConsole";
import OnboardingFlow from "@/components/OnboardingFlow";
import { validateSignedLicenseKeyFormat } from "@/lib/onboardingLicenseTypes";

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });

function makeValidFplicToken(): string {
  const claimsJson = JSON.stringify({
    license_id: "LIC-ENT-2026-01",
    tenant_id: "org-acme-prod",
    organization: "Acme Enterprise AI",
    plan_tier: "FaultPlane Enterprise Metered",
    quota_loops: 5_000_000,
    expires_at: "2027-12-31T23:59:59Z",
    hardware_fingerprint: "*",
  });
  const payload = Buffer.from(claimsJson, "utf8").toString("base64url");
  const sig = Buffer.alloc(64, 7).toString("base64url");
  return `FPLIC1.${payload}.${sig}`;
}

function makeLockedSnapshot(overrides?: Record<string, unknown>) {
  return {
    license: {
      verified: false,
      status: "UNPROVISIONED_FREE_CORE",
      issuer_key_configured: true,
      pinned_public_key_hash: "deadbeef12345678",
      verification_mode: "software_ed25519_server_pinned_key",
      enclave_attested: false,
      plan_tier: "FaultPlane Free Core",
      quota_loops: 1_000_000,
      crypto_engine: "Software Ed25519 (crypto/ed25519 via pkg/crypto)",
      hardware_fingerprint: "abcdef0123456789abcdef0123456789",
      verified_packets: 0,
      message: "No signed enterprise license verified on this node.",
      ...(overrides?.license as object | undefined),
    },
    data_plane: {
      deployment_locked: true,
      hooks_initialized: false,
      lock_reason: "UNPROVISIONED_FREE_CORE",
      license_status: "UNPROVISIONED_FREE_CORE",
      runtime_platform: "linux/amd64",
      kernel_monitor_hooks: 0,
      hooks: [
        {
          id: "l4_cas_wire_tap",
          name: "Layer 4 CAS Wire Metering & Shunt Guard",
          subsystem: "go_l4_dataplane",
          initialized: false,
          locked: true,
          status: "LOCKED",
          note: "Blocked until corporate Ed25519 license verifies.",
        },
      ],
      recent_events: [],
      ...(overrides?.data_plane as object | undefined),
    },
    observed_at: "2026-12-30T15:00:00Z",
  };
}

let container: HTMLDivElement;
let root: Root;

function setInputValue(selector: string, value: string) {
  const el = container.querySelector<HTMLInputElement | HTMLTextAreaElement>(selector);
  if (!el) throw new Error(`Element not found: ${selector}`);
  const proto = el.tagName === "TEXTAREA" ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
  const setter = Object.getOwnPropertyDescriptor(proto, "value")?.set;
  setter?.call(el, value);
  el.dispatchEvent(new Event("input", { bubbles: true }));
}

function clickButton(label: string) {
  const btn = Array.from(container.querySelectorAll("button")).find((b) =>
    b.textContent?.includes(label),
  );
  if (!btn) throw new Error(`Button not found: ${label}`);
  btn.click();
}

beforeEach(() => {
  window.localStorage.clear();
  document.documentElement.dataset.theme = "light";
  container = document.createElement("div");
  document.body.appendChild(container);
  root = createRoot(container);
});

afterEach(() => {
  act(() => root.unmount());
  container.remove();
  window.localStorage.clear();
  vi.unstubAllGlobals();
});

describe("CorporateLicensingConsole & Onboarding integration", () => {
  it("verifies Ed25519 key asynchronously and unlocks sub-kernel hooks only on verified success", async () => {
    const fetchMock = vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
      if (!init?.method || init.method === "GET") {
        return Response.json({ connected: true, snapshot: makeLockedSnapshot() });
      }
      const parsed = JSON.parse(String(init.body)) as { action: string };
      if (parsed.action === "verify") {
        return Response.json(
          makeLockedSnapshot({
            license: {
              verified: true,
              status: "ACTIVE_VERIFIED",
              license_id: "LIC-ENT-2026-01",
              organization: "Acme Enterprise AI",
              tenant_id: "org-acme-prod",
              verified_packets: 1,
            },
          }),
        );
      }
      if (parsed.action === "initialize_hooks") {
        return Response.json(
          makeLockedSnapshot({
            license: {
              verified: true,
              status: "ACTIVE_VERIFIED",
              license_id: "LIC-ENT-2026-01",
              organization: "Acme Enterprise AI",
            },
            data_plane: {
              deployment_locked: false,
              hooks_initialized: true,
              lock_reason: "",
              license_status: "ACTIVE_VERIFIED",
              hooks: [
                {
                  id: "l4_cas_wire_tap",
                  name: "Layer 4 CAS Wire Metering & Shunt Guard",
                  subsystem: "go_l4_dataplane",
                  initialized: true,
                  locked: false,
                  status: "INITIALIZED_ACTIVE",
                  note: "Active under verified corporate license.",
                },
              ],
            },
          }),
        );
      }
      return Response.json({ error: "unexpected action" }, { status: 400 });
    });
    vi.stubGlobal("fetch", fetchMock);

    await act(async () => {
      root.render(<CorporateLicensingConsole />);
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(container.textContent).toContain("DEPLOYMENT LOCKED");
    expect(container.textContent).toContain("Software Ed25519");

    await act(async () => {
      setInputValue("#fp-console-org", "Acme Enterprise AI");
      setInputValue("#fp-console-tenant", "org-acme-prod");
      setInputValue("#fp-console-key-string", makeValidFplicToken());
    });

    await act(async () => {
      clickButton("Verify License & Unlock Hooks");
      await Promise.resolve();
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(container.textContent).toContain("VERIFIED · HOOKS ACTIVE");
    expect(container.textContent).toContain("INITIALIZED_ACTIVE");
    expect(container.textContent).toContain("Corporate Ed25519 License Active");
  });

  it("blocks malformed keys and displays clear invalid/expired/revoked/timeout errors with retry while keeping hooks locked", async () => {
    let attempt = 0;
    const fetchMock = vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
      if (!init?.method || init.method === "GET") {
        return Response.json({ connected: true, snapshot: makeLockedSnapshot() });
      }
      attempt++;
      if (attempt === 1) {
        return Response.json(
          {
            error: "license has expired",
            ...makeLockedSnapshot({
              license: { verified: false, status: "EXPIRED", message: "License expired before current timestamp." },
            }),
          },
          { status: 401 },
        );
      }
      if (attempt === 2) {
        return Response.json(
          { error: "Verification timed out waiting for the Go daemon." },
          { status: 504 },
        );
      }
      return Response.json(
        {
          error: "license has been revoked",
          ...makeLockedSnapshot({
            license: { verified: false, status: "REVOKED", revoked: true, message: "Key revoked by security." },
          }),
        },
        { status: 403 },
      );
    });
    vi.stubGlobal("fetch", fetchMock);

    await act(async () => {
      root.render(<CorporateLicensingConsole />);
      await Promise.resolve();
      await Promise.resolve();
    });

    // Malformed key fails client pre-check immediately without contacting daemon
    await act(async () => {
      setInputValue("#fp-console-org", "Acme Enterprise AI");
      setInputValue("#fp-console-tenant", "org-acme-prod");
      setInputValue("#fp-console-key-string", "bad-key-format");
    });
    await act(async () => {
      clickButton("Verify License & Unlock Hooks");
    });
    expect(container.querySelector('[role="alert"]')?.textContent).toContain("Malformed license key");
    expect(container.textContent).toContain("LOCKED");

    // Attempt 1 -> Expired (401) + Retry button visible
    await act(async () => {
      setInputValue("#fp-console-key-string", makeValidFplicToken());
    });
    await act(async () => {
      clickButton("Verify License & Unlock Hooks");
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(container.querySelector('[role="alert"]')?.textContent).toContain("EXPIRED");
    expect(container.textContent).toContain("Retry Verification");

    // Attempt 2 -> Retry hits 504 Timeout
    await act(async () => {
      clickButton("Retry Verification");
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(container.querySelector('[role="alert"]')?.textContent).toContain("Timed Out");

    // Attempt 3 -> Retry hits Revoked (403)
    await act(async () => {
      clickButton("Retry Verification");
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(container.textContent).toContain("REVOKED");
    expect(container.textContent).not.toContain("VERIFIED · HOOKS ACTIVE");
    expect(container.textContent).toContain("LOCKED");
  });

  it("shows loading state during async verification and enforces deployment locks inside OnboardingFlow Step 3 across themes", async () => {
    let resolveVerify: ((res: Response) => void) | undefined;
    const pendingVerify = new Promise<Response>((resolve) => {
      resolveVerify = resolve;
    });

    vi.stubGlobal(
      "fetch",
      vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
        if (!init?.method || init.method === "GET") {
          return Response.json({ connected: true, snapshot: makeLockedSnapshot() });
        }
        const parsed = JSON.parse(String(init.body)) as { action: string };
        if (parsed.action === "verify") {
          return pendingVerify;
        }
        return Response.json(
          makeLockedSnapshot({
            license: {
              verified: true,
              status: "ACTIVE_VERIFIED",
              license_id: "LIC-ENT-2026-01",
              organization: "Acme Enterprise AI",
              tenant_id: "org-acme-prod",
            },
            data_plane: {
              deployment_locked: false,
              hooks_initialized: true,
              lock_reason: "",
              license_status: "ACTIVE_VERIFIED",
              hooks: [
                {
                  id: "l4_cas_wire_tap",
                  name: "Layer 4 CAS Wire Metering & Shunt Guard",
                  subsystem: "go_l4_dataplane",
                  initialized: true,
                  locked: false,
                  status: "INITIALIZED_ACTIVE",
                  note: "Active",
                },
              ],
            },
          }),
        );
      }),
    );

    document.documentElement.dataset.theme = "dark";
    const onComplete = vi.fn();

    await act(async () => {
      root.render(<OnboardingFlow userId="org-acme-prod" onComplete={onComplete} />);
    });

    // Step 1: Role
    await act(async () => {
      clickButton("Platform / Infra");
    });
    await act(async () => {
      clickButton("Continue");
    });

    // Step 2: Workspace
    await act(async () => {
      setInputValue('input[placeholder*="acme.ai"]', "Acme Enterprise AI");
    });
    await act(async () => {
      clickButton("Continue to License Lock");
    });

    // Step 3: Modal is wide & responsive with dark theme applied; Launch Enterprise disabled while locked
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(document.documentElement.dataset.theme).toBe("dark");
    expect(container.querySelector(".fp-onboarding-modal")?.classList.contains("is-wide")).toBe(true);

    const launchBtn = Array.from(container.querySelectorAll("button")).find((b) =>
      b.textContent?.includes("Launch Enterprise Workspace"),
    ) as HTMLButtonElement | undefined;
    expect(launchBtn?.disabled).toBe(true);

    // Start async verification -> loading indicator appears
    await act(async () => {
      setInputValue("#fp-console-key-string", makeValidFplicToken());
    });
    act(() => {
      clickButton("Verify License & Unlock Hooks");
    });
    expect(container.textContent).toContain("VERIFYING ASYNC");
    expect(container.textContent).toContain("Verifying Corporate License...");

    // Resolve verification + hook initialization -> Enterprise launch button unlocks
    await act(async () => {
      resolveVerify?.(
        Response.json(
          makeLockedSnapshot({
            license: {
              verified: true,
              status: "ACTIVE_VERIFIED",
              license_id: "LIC-ENT-2026-01",
              organization: "Acme Enterprise AI",
              tenant_id: "org-acme-prod",
            },
          }),
        ),
      );
      await Promise.resolve();
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(launchBtn?.disabled).toBe(false);
    // While hooks are initialized on the daemon, Free Core (Hooks Locked) must remain disabled
    const freeCoreBtnBeforeRevoke = Array.from(container.querySelectorAll("button")).find((b) =>
      b.textContent?.includes("Continue in Free Core"),
    ) as HTMLButtonElement | undefined;
    expect(freeCoreBtnBeforeRevoke?.disabled).toBe(true);

    await act(async () => {
      launchBtn?.click();
    });
    expect(onComplete).toHaveBeenCalledWith("Acme Enterprise AI Workspace");
    expect(window.localStorage.getItem("faultplane:enterprise-hooks-unlocked:org-acme-prod")).toBe("true");
  });

  it("completes unverified Free Core continuation cleanly with enterprise hooks locked across light mode", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
        if (!init?.method || init.method === "GET") {
          return Response.json({ connected: true, snapshot: makeLockedSnapshot() });
        }
        return Response.json(makeLockedSnapshot());
      }),
    );

    document.documentElement.dataset.theme = "light";
    const onComplete = vi.fn();

    await act(async () => {
      root.render(<OnboardingFlow userId="org-free-user" onComplete={onComplete} />);
    });

    await act(async () => {
      clickButton("Platform / Infra");
    });
    await act(async () => {
      clickButton("Continue");
    });
    await act(async () => {
      setInputValue('input[placeholder*="acme.ai"]', "Free Stack");
    });
    await act(async () => {
      clickButton("Continue to License Lock");
    });
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });

    const launchBtn = Array.from(container.querySelectorAll("button")).find((b) =>
      b.textContent?.includes("Launch Enterprise Workspace"),
    ) as HTMLButtonElement | undefined;
    const freeCoreBtn = Array.from(container.querySelectorAll("button")).find((b) =>
      b.textContent?.includes("Continue in Free Core"),
    ) as HTMLButtonElement | undefined;
    expect(launchBtn?.disabled).toBe(true);
    expect(freeCoreBtn?.disabled).toBe(false);

    await act(async () => {
      freeCoreBtn?.click();
    });

    expect(onComplete).toHaveBeenCalledWith("Free Stack Workspace");
    expect(window.localStorage.getItem("faultplane:enterprise-hooks-unlocked:org-free-user")).toBe("false");
    expect(document.documentElement.dataset.theme).toBe("light");
  });

  it("preserves issued_at in structured mode, guards stale status races, shows standby message without auto-init, and invalidates unlocks on timeout", async () => {
    let resolveInitialGet: ((res: Response) => void) | undefined;
    const initialGetPromise = new Promise<Response>((resolve) => {
      resolveInitialGet = resolve;
    });
    const fetchMock = vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
      if (!init?.method || init.method === "GET") {
        return initialGetPromise;
      }
      const parsed = JSON.parse(String(init.body)) as {
        action: string;
        payload?: { claims?: { issued_at?: string } };
      };
      if (parsed.action === "verify") {
        expect(parsed.payload?.claims?.issued_at).toBe("2026-12-01T10:00:00Z");
        return Response.json(
          makeLockedSnapshot({
            license: {
              verified: true,
              status: "ACTIVE_VERIFIED",
              license_id: "LIC-STRUCT-01",
              organization: "Acme Enterprise AI",
              tenant_id: "org-acme-prod",
            },
          }),
        );
      }
      if (parsed.action === "initialize_hooks") {
        return Response.json({ error: "timed out during hook init" }, { status: 504 });
      }
      return Response.json(makeLockedSnapshot());
    });
    vi.stubGlobal("fetch", fetchMock);

    const onVerificationChange = vi.fn();

    await act(async () => {
      root.render(
        <CorporateLicensingConsole
          defaultOrganization="Acme Enterprise AI"
          defaultTenantId="org-acme-prod"
          onVerificationChange={onVerificationChange}
        />,
      );
    });

    // Switch to structured mode and uncheck auto-init before initial GET resolves
    await act(async () => {
      clickButton("Claims + Signature Hex");
    });
    const autoCheckbox = container.querySelector<HTMLInputElement>('input[type="checkbox"]');
    if (!autoCheckbox) throw new Error("Auto-init checkbox not found");
    await act(async () => {
      autoCheckbox.click();
    });
    await act(async () => {
      setInputValue("#fp-console-lic-id", "LIC-STRUCT-01");
      setInputValue("#fp-console-issued-at", "2026-12-01T10:00:00Z");
      setInputValue("#fp-console-sig", "a".repeat(128));
    });

    await act(async () => {
      clickButton("Verify License & Unlock Hooks");
      await Promise.resolve();
      await Promise.resolve();
    });

    // Verified standby notice renders even though step3Done is false
    expect(container.textContent).toContain("Ed25519 License Verified — Hooks Standby");

    // Late initial GET settling now must NOT wipe verified snapshot
    await act(async () => {
      resolveInitialGet?.(Response.json({ connected: true, snapshot: makeLockedSnapshot() }));
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(container.textContent).toContain("VERIFIED · HOOKS STANDBY");

    // Reject non-canonical trailing Base64URL signature bits (last char "Z" sets unused bits)
    expect(validateSignedLicenseKeyFormat(`FPLIC1.e30.${"Z".repeat(86)}`).validFormat).toBe(false);

    // Explicit hook initialization timing out (504) clears verified permission
    await act(async () => {
      clickButton("Initialize Sub-Kernel Hooks");
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(container.querySelector('[role="alert"]')?.textContent).toContain("Timed Out");
    expect(onVerificationChange).toHaveBeenCalledWith(null);
    const lastNotified = onVerificationChange.mock.calls.at(-1)?.[0] as
      | { license?: { verified?: boolean }; data_plane?: { hooks_initialized?: boolean } }
      | null
      | undefined;
    expect(Boolean(lastNotified?.license?.verified && lastNotified?.data_plane?.hooks_initialized)).toBe(false);
    expect(container.textContent).not.toContain("VERIFIED · HOOKS ACTIVE");

    const calls = fetchMock.mock.calls;
    expect(calls.length).toBeGreaterThanOrEqual(2);
    expect(onVerificationChange).toHaveBeenCalledWith(expect.objectContaining({ license: expect.objectContaining({ verified: true }) }));
  });

  it("invalidates enterprise launch unlock if operator returns to Step 2 and changes workspace organization", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
        if (!init?.method || init.method === "GET") {
          return Response.json({ connected: true, snapshot: makeLockedSnapshot() });
        }
        return Response.json(
          makeLockedSnapshot({
            license: {
              verified: true,
              status: "ACTIVE_VERIFIED",
              license_id: "LIC-ENT-2026-01",
              organization: "Acme Enterprise AI",
              tenant_id: "org-acme-prod",
            },
            data_plane: {
              deployment_locked: false,
              hooks_initialized: true,
              lock_reason: "",
              license_status: "ACTIVE_VERIFIED",
              hooks: [
                {
                  id: "l4_cas_wire_tap",
                  name: "Layer 4 CAS Wire Metering & Shunt Guard",
                  subsystem: "go_l4_dataplane",
                  initialized: true,
                  locked: false,
                  status: "INITIALIZED_ACTIVE",
                  note: "Active",
                },
              ],
            },
          }),
        );
      }),
    );

    await act(async () => {
      root.render(<OnboardingFlow userId="org-acme-prod" />);
    });
    await act(async () => {
      clickButton("Platform / Infra");
    });
    await act(async () => {
      clickButton("Continue");
    });
    await act(async () => {
      setInputValue('input[placeholder*="acme.ai"]', "Acme Enterprise AI");
    });
    await act(async () => {
      clickButton("Continue to License Lock");
    });
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });

    await act(async () => {
      setInputValue("#fp-console-key-string", makeValidFplicToken());
    });
    await act(async () => {
      clickButton("Verify License & Unlock Hooks");
      await Promise.resolve();
      await Promise.resolve();
      await Promise.resolve();
    });

    const getLaunchBtn = () =>
      Array.from(container.querySelectorAll("button")).find((b) =>
        b.textContent?.includes("Launch Enterprise Workspace"),
      ) as HTMLButtonElement | undefined;
    expect(getLaunchBtn()?.disabled).toBe(false);

    // Go back to Step 2 and change company name -> returning to Step 3 keeps Enterprise Launch locked
    await act(async () => {
      clickButton("Back");
    });
    await act(async () => {
      setInputValue('input[placeholder*="acme.ai"]', "Different Org LLC");
    });
    await act(async () => {
      clickButton("Continue to License Lock");
    });
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(getLaunchBtn()?.disabled).toBe(true);
  });

  it("reports hook-initialization abort distinctly from cryptographic verification timeout", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
        if (!init?.method || init.method === "GET") {
          return Response.json({ connected: true, snapshot: makeLockedSnapshot() });
        }
        const parsed = JSON.parse(String(init.body)) as { action: string };
        if (parsed.action === "verify") {
          return Response.json(
            makeLockedSnapshot({
              license: {
                verified: true,
                status: "ACTIVE_VERIFIED",
                license_id: "LIC-ENT-2026-01",
                organization: "Acme Enterprise AI",
                tenant_id: "org-acme-prod",
              },
            }),
          );
        }
        if (parsed.action === "initialize_hooks") {
          throw new DOMException("The operation was aborted", "AbortError");
        }
        return Response.json(makeLockedSnapshot());
      }),
    );

    await act(async () => {
      root.render(
        <CorporateLicensingConsole
          defaultOrganization="Acme Enterprise AI"
          defaultTenantId="org-acme-prod"
        />,
      );
      await Promise.resolve();
      await Promise.resolve();
    });

    await act(async () => {
      setInputValue("#fp-console-key-string", makeValidFplicToken());
    });
    await act(async () => {
      clickButton("Verify License & Unlock Hooks");
      await Promise.resolve();
      await Promise.resolve();
      await Promise.resolve();
    });

    const alertText = container.querySelector('[role="alert"]')?.textContent ?? "";
    expect(alertText).toContain("Sub-kernel hook initialization timed out");
    expect(alertText).not.toContain("Cryptographic verification timed out");
  });
});
