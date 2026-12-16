"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { Cpu, Pause, Play } from "lucide-react";

type TenantFilter = "all" | "tenant-a" | "tenant-b";

type RingBufferSlot = {
  id: number;
  tenant: "tenant-a" | "tenant-b";
  utilization: number;
  casOps: number;
  contended: boolean;
};

const INITIAL_SLOTS: RingBufferSlot[] = Array.from({ length: 16 }, (_, index) => ({
  id: index,
  tenant: index < 8 ? "tenant-a" : "tenant-b",
  utilization: 35 + ((index * 17) % 55),
  casOps: 120 + index * 24,
  contended: index === 3 || index === 11,
}));

export default function MemoryGridTelemetryHud() {
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const [running, setRunning] = useState(true);
  const [tenantFilter, setTenantFilter] = useState<TenantFilter>("all");
  const [slots, setSlots] = useState<RingBufferSlot[]>(INITIAL_SLOTS);

  const visibleSlots = useMemo(
    () => slots.filter((slot) => tenantFilter === "all" || slot.tenant === tenantFilter),
    [slots, tenantFilter],
  );

  useEffect(() => {
    if (!running) return;
    const timer = window.setInterval(() => {
      setSlots((prev) =>
        prev.map((slot) => {
          const delta = ((slot.id * 7 + Date.now()) % 11) - 5;
          const utilization = Math.min(98, Math.max(12, slot.utilization + delta));
          return {
            ...slot,
            utilization,
            casOps: slot.casOps + Math.max(1, Math.abs(delta)),
            contended: utilization > 84,
          };
        }),
      );
    }, 250);
    return () => window.clearInterval(timer);
  }, [running]);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    let ctx: CanvasRenderingContext2D | null = null;
    try {
      ctx = canvas.getContext("2d");
    } catch {
      ctx = null;
    }
    if (!ctx) return;

    const width = canvas.width;
    const height = canvas.height;
    ctx.clearRect(0, 0, width, height);
    ctx.fillStyle = "#09090b";
    ctx.fillRect(0, 0, width, height);

    const cols = 4;
    const cellW = 110;
    const cellH = 38;
    const startX = 48;
    const startY = 26;

    visibleSlots.forEach((slot, idx) => {
      const col = idx % cols;
      const row = Math.floor(idx / cols);
      const skewX = row * 12;
      const x = startX + col * (cellW + 14) + skewX;
      const y = startY + row * (cellH + 14);
      const barHeight = Math.round((slot.utilization / 100) * 18);

      ctx.strokeStyle = slot.contended
        ? "#f59e0b"
        : slot.tenant === "tenant-a"
        ? "#38bdf8"
        : "#34d399";
      ctx.lineWidth = 1.5;
      ctx.fillStyle = "rgba(24, 24, 27, 0.9)";
      ctx.fillRect(x, y, cellW, cellH);
      ctx.strokeRect(x, y, cellW, cellH);

      ctx.fillStyle = ctx.strokeStyle;
      ctx.fillRect(x + 8, y + cellH - 6 - barHeight, 14, barHeight);

      ctx.fillStyle = "#e4e4e7";
      ctx.font = "11px monospace";
      ctx.fillText(`S${slot.id.toString().padStart(2, "0")} ${slot.utilization}%`, x + 28, y + 17);
      ctx.fillStyle = "#a1a1aa";
      ctx.font = "10px monospace";
      ctx.fillText(`CAS ${slot.casOps}`, x + 28, y + 31);
    });
  }, [visibleSlots]);

  const totalCas = visibleSlots.reduce((sum, slot) => sum + slot.casOps, 0);
  const contendedCount = visibleSlots.filter((slot) => slot.contended).length;

  return (
    <section
      className="rounded-2xl border border-white/10 bg-zinc-950/80 p-6 backdrop-blur-xl"
      aria-labelledby="fp-memory-hud-title"
    >
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <div className="flex items-center gap-2">
            <Cpu size={16} className="text-cyan-400" aria-hidden="true" />
            <h2 id="fp-memory-hud-title" className="text-lg font-semibold text-white">
              Ring Buffer Memory Grid HUD
            </h2>
            <span className="rounded-full border border-white/10 bg-zinc-900 px-2 py-0.5 text-[10px] font-semibold uppercase tracking-wider text-zinc-400">
              Simulation · CAS Telemetry
            </span>
          </div>
          <p className="mt-1 text-sm text-zinc-500">
            Isometric circular ring-buffer pool monitor with multi-tenant fencing boundaries (Tenant A cyan, Tenant B emerald).
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {(
            [
              ["all", "All Tenants"],
              ["tenant-a", "Tenant A"],
              ["tenant-b", "Tenant B"],
            ] as const
          ).map(([value, label]) => (
            <button
              key={value}
              type="button"
              onClick={() => setTenantFilter(value)}
              aria-pressed={tenantFilter === value}
              className={`rounded-lg border px-2.5 py-1 text-xs font-medium transition ${
                tenantFilter === value
                  ? "border-cyan-500/60 bg-cyan-500/15 text-cyan-300"
                  : "border-white/10 bg-zinc-900/70 text-zinc-400 hover:text-zinc-200"
              }`}
            >
              {label}
            </button>
          ))}

          <button
            type="button"
            onClick={() => setRunning((prev) => !prev)}
            className="inline-flex items-center gap-1.5 rounded-lg border border-white/10 bg-zinc-900 px-2.5 py-1 text-xs font-medium text-zinc-200 hover:border-white/20"
          >
            {running ? <Pause size={13} /> : <Play size={13} />}
            {running ? "Pause Stream" : "Resume Stream"}
          </button>
        </div>
      </div>

      <div className="mt-4 overflow-x-auto rounded-xl border border-white/10 bg-zinc-950 p-2">
        <canvas
          ref={canvasRef}
          width={580}
          height={230}
          aria-label="Ring buffer memory grid canvas"
          className="mx-auto block max-w-full"
        />
      </div>

      <div className="mt-4 grid gap-3 sm:grid-cols-3">
        <div className="rounded-lg border border-white/10 bg-zinc-900/60 p-3">
          <p className="text-xs text-zinc-500">Visible Pool Slots</p>
          <p className="mt-1 text-base font-semibold text-white">{visibleSlots.length}</p>
        </div>
        <div className="rounded-lg border border-white/10 bg-zinc-900/60 p-3">
          <p className="text-xs text-zinc-500">Atomic CAS Operations</p>
          <p className="mt-1 text-base font-semibold text-cyan-300">{totalCas.toLocaleString()}</p>
        </div>
        <div className="rounded-lg border border-white/10 bg-zinc-900/60 p-3">
          <p className="text-xs text-zinc-500">Contended Slots (&gt;84%)</p>
          <p className="mt-1 text-base font-semibold text-amber-300">{contendedCount}</p>
        </div>
      </div>
    </section>
  );
}
