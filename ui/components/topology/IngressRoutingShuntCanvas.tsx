"use client";

import { useState, type DragEvent } from "react";
import { ArrowRight, GripVertical, Network, ShieldCheck, Unlink } from "lucide-react";

type UpstreamNode = {
  id: string;
  label: string;
  endpoint: string;
  kind: "vLLM" | "Emergent" | "Agent";
};

type BoundaryChannelId = "primary" | "standby";

const UPSTREAM_NODES: UpstreamNode[] = [
  { id: "vllm-node-a", label: "vLLM Local Instance", endpoint: "127.0.0.1:9090", kind: "vLLM" },
  { id: "emergent-west", label: "Emergent Cluster West", endpoint: "10.24.8.12:8080", kind: "Emergent" },
  { id: "agent-worker-1", label: "Autonomous Agent Pool", endpoint: "10.24.9.4:8080", kind: "Agent" },
];

export default function IngressRoutingShuntCanvas() {
  const [draggingId, setDraggingId] = useState<string | null>(null);
  const [dragOverChannel, setDragOverChannel] = useState<BoundaryChannelId | null>(null);
  const [assignments, setAssignments] = useState<Record<BoundaryChannelId, string | null>>({
    primary: "vllm-node-a",
    standby: null,
  });
  const [lastSnapMs, setLastSnapMs] = useState<number | null>(null);

  function snapNodeToChannel(nodeId: string, channel: BoundaryChannelId) {
    const startedAt = performance.now();
    setAssignments((prev) => {
      const other: BoundaryChannelId = channel === "primary" ? "standby" : "primary";
      return {
        ...prev,
        [channel]: nodeId,
        [other]: prev[other] === nodeId ? null : prev[other],
      };
    });
    setLastSnapMs(Math.max(0.1, performance.now() - startedAt));
  }

  function detachChannel(channel: BoundaryChannelId) {
    setAssignments((prev) => ({ ...prev, [channel]: null }));
  }

  function handleDragStart(event: DragEvent<HTMLElement>, nodeId: string) {
    setDraggingId(nodeId);
    event.dataTransfer?.setData("text/plain", nodeId);
  }

  function handleDrop(event: DragEvent<HTMLElement>, channel: BoundaryChannelId) {
    event.preventDefault();
    const droppedId = event.dataTransfer?.getData("text/plain") || draggingId;
    setDragOverChannel(null);
    setDraggingId(null);
    if (droppedId && UPSTREAM_NODES.some((n) => n.id === droppedId)) {
      snapNodeToChannel(droppedId, channel);
    }
  }

  const assignedSet = new Set(Object.values(assignments).filter(Boolean) as string[]);

  return (
    <section className="fp-shunt-card" aria-labelledby="fp-shunt-title">
      <header className="fp-runtime-card-heading">
        <div>
          <span className="fp-runtime-eyebrow">NO-CODE INGRESS CANVAS · SIMULATION</span>
          <h2 id="fp-shunt-title">Network Ingress Cluster Routing Shunts</h2>
          <p className="fp-shunt-subtitle">
            Drag an upstream node (or use the snap buttons) to bind it into FaultPlane&apos;s sub-2ms failover boundary channels.
          </p>
        </div>
        <Network size={18} aria-hidden="true" />
      </header>

      <div className="fp-shunt-canvas">
        <div className="fp-shunt-column" aria-label="Available upstream nodes">
          <h3>Upstream Nodes</h3>
          {UPSTREAM_NODES.map((node) => {
            const isBound = assignedSet.has(node.id);
            return (
              <div
                key={node.id}
                draggable
                onDragStart={(e) => handleDragStart(e, node.id)}
                onDragEnd={() => {
                  setDraggingId(null);
                  setDragOverChannel(null);
                }}
                className={`fp-shunt-node${draggingId === node.id ? " is-dragging" : ""}`}
              >
                <div className="fp-shunt-node-head">
                  <GripVertical size={14} aria-hidden="true" />
                  <strong>{node.label}</strong>
                  <span className="fp-status-label">{isBound ? "Bound" : node.kind}</span>
                </div>
                <small>{node.endpoint}</small>
                <div className="fp-shunt-node-actions">
                  <button
                    type="button"
                    className="fp-secondary-button"
                    onClick={() => snapNodeToChannel(node.id, "primary")}
                  >
                    Snap to Primary <ArrowRight size={13} />
                  </button>
                  <button
                    type="button"
                    className="fp-secondary-button"
                    onClick={() => snapNodeToChannel(node.id, "standby")}
                  >
                    Snap to Standby <ArrowRight size={13} />
                  </button>
                </div>
              </div>
            );
          })}
        </div>

        <div className="fp-shunt-column" aria-label="Failover boundary channels">
          <h3>Failover Boundary Channels</h3>
          {(
            [
              ["primary", "Primary Ingress Boundary"],
              ["standby", "Standby Failover Boundary"],
            ] as const
          ).map(([channelId, label]) => {
            const boundNode = UPSTREAM_NODES.find((n) => n.id === assignments[channelId]) ?? null;
            return (
              <div
                key={channelId}
                data-channel={channelId}
                onDragOver={(e) => {
                  e.preventDefault();
                  setDragOverChannel(channelId);
                }}
                onDragLeave={() => setDragOverChannel(null)}
                onDrop={(e) => handleDrop(e, channelId)}
                className={`fp-shunt-dropzone${dragOverChannel === channelId ? " is-over" : ""}${boundNode ? " is-bound" : ""}`}
              >
                <div className="fp-shunt-dropzone-head">
                  <ShieldCheck size={15} aria-hidden="true" />
                  <strong>{label}</strong>
                </div>
                {boundNode ? (
                  <div className="fp-shunt-bound">
                    <div>
                      <strong>{boundNode.label}</strong>
                      <small>{boundNode.endpoint}</small>
                    </div>
                    <button
                      type="button"
                      className="fp-secondary-button"
                      onClick={() => detachChannel(channelId)}
                      aria-label={`Detach ${boundNode.label} from ${label}`}
                    >
                      <Unlink size={13} /> Detach
                    </button>
                  </div>
                ) : (
                  <p className="fp-shunt-placeholder">Drop an upstream node here to bind this boundary channel.</p>
                )}
              </div>
            );
          })}
          {lastSnapMs !== null && (
            <p className="fp-shunt-latency" role="status">
              Boundary shunt updated in {lastSnapMs.toFixed(2)} ms
            </p>
          )}
        </div>
      </div>
    </section>
  );
}
