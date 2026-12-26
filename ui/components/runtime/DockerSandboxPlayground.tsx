"use client";

import { useState } from "react";
import { Check, Copy, Power, RotateCcw, Server, ShieldAlert } from "lucide-react";
import { announceLiveActivity } from "@/components/LiveActivityIsland";

type SandboxTarget = "primary:8080" | "fallback:8080";

const COMPOSE_UP_CMD = "docker compose -f deployments/docker-compose.yaml up --build";
const COMPOSE_KILL_CMD = "docker compose -f deployments/docker-compose.yaml kill primary";

export default function DockerSandboxPlayground() {
  const [primaryTerminated, setPrimaryTerminated] = useState(false);
  const [activeDescriptor, setActiveDescriptor] = useState<SandboxTarget>("primary:8080");
  const [swapLatencyMs, setSwapLatencyMs] = useState<number | null>(null);
  const [copiedCmd, setCopiedCmd] = useState<"up" | "kill" | null>(null);

  function togglePrimaryKillSwitch() {
    const startedAt = performance.now();
    if (!primaryTerminated) {
      setPrimaryTerminated(true);
      setActiveDescriptor("fallback:8080");
      const elapsed = Math.max(0.1, performance.now() - startedAt);
      setSwapLatencyMs(elapsed);
      announceLiveActivity(
        `Simulated primary container termination; descriptor hot-swapped to fallback:8080 in ${elapsed.toFixed(2)} ms`,
      );
    } else {
      setPrimaryTerminated(false);
      setActiveDescriptor("primary:8080");
      const elapsed = Math.max(0.1, performance.now() - startedAt);
      setSwapLatencyMs(elapsed);
      announceLiveActivity("Simulated primary container restored; descriptor routed to primary:8080");
    }
  }

  async function copyCommand(kind: "up" | "kill", cmd: string) {
    if (!navigator.clipboard?.writeText) return;
    await navigator.clipboard.writeText(cmd);
    setCopiedCmd(kind);
    window.setTimeout(() => setCopiedCmd(null), 1800);
  }

  return (
    <section className="fp-sandbox-card" aria-labelledby="fp-sandbox-title">
      <header className="fp-sandbox-head">
        <div>
          <span className="fp-bento-eyebrow">IN-BROWSER SANDBOX · SIMULATION</span>
          <h2 id="fp-sandbox-title">Local Docker Compose Failure Injection Playground</h2>
          <p>
            Mirroring <code>deployments/docker-compose.yaml</code> (<code>agent</code> → <code>faultplane:8080</code> → <code>primary</code> / <code>fallback</code>).
            Flip the virtual switch to simulate terminating <code>primary</code> and watch the active connection descriptor hot-swap.
          </p>
        </div>
        <button
          type="button"
          className={primaryTerminated ? "fp-secondary-button" : "fp-destructive-button"}
          onClick={togglePrimaryKillSwitch}
        >
          {primaryTerminated ? <RotateCcw size={15} /> : <Power size={15} />}
          {primaryTerminated ? "Restore Primary Container" : "Terminate Primary Container"}
        </button>
      </header>

      <div className="fp-sandbox-grid" role="status" aria-live="polite">
        <div className="fp-sandbox-node">
          <div className="fp-sandbox-node-top">
            <Server size={15} />
            <strong>faultplane (gateway)</strong>
            <span className="fp-status-label">Active</span>
          </div>
          <small>Active descriptor: <code>{activeDescriptor}</code></small>
          {swapLatencyMs !== null && (
            <small className="fp-sandbox-latency">
              Hot-swap completed in <strong>{swapLatencyMs.toFixed(2)} ms</strong>
            </small>
          )}
        </div>

        <div className={`fp-sandbox-node ${primaryTerminated ? "is-terminated" : "is-active-target"}`}>
          <div className="fp-sandbox-node-top">
            <ShieldAlert size={15} />
            <strong>primary:8080</strong>
            <span className="fp-status-label">{primaryTerminated ? "Terminated" : "Serving"}</span>
          </div>
          <small>{primaryTerminated ? "Container killed via virtual switch" : "Primary upstream http-echo container"}</small>
        </div>

        <div className={`fp-sandbox-node ${primaryTerminated ? "is-active-target" : ""}`}>
          <div className="fp-sandbox-node-top">
            <Server size={15} />
            <strong>fallback:8080</strong>
            <span className="fp-status-label">{primaryTerminated ? "Serving" : "Standby"}</span>
          </div>
          <small>{primaryTerminated ? "Hot-swapped active connection target" : "Warm standby upstream container"}</small>
        </div>
      </div>

      <div className="fp-sandbox-commands">
        <div>
          <code>{COMPOSE_UP_CMD}</code>
          <button type="button" className="fp-secondary-button" onClick={() => void copyCommand("up", COMPOSE_UP_CMD)}>
            {copiedCmd === "up" ? <Check size={14} /> : <Copy size={14} />}
            {copiedCmd === "up" ? "Copied" : "Copy start"}
          </button>
        </div>
        <div>
          <code>{COMPOSE_KILL_CMD}</code>
          <button type="button" className="fp-secondary-button" onClick={() => void copyCommand("kill", COMPOSE_KILL_CMD)}>
            {copiedCmd === "kill" ? <Check size={14} /> : <Copy size={14} />}
            {copiedCmd === "kill" ? "Copied" : "Copy kill"}
          </button>
        </div>
      </div>
    </section>
  );
}
