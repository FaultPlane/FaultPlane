"use client";

import { useMemo, useState } from "react";
import { Search, ShieldAlert, Terminal } from "lucide-react";

export type KernelCallLogEntry = {
  id: string;
  timestamp: string;
  hook: "tcp_set_state" | "sockmap_ingress" | "ebpf_redirect";
  severity: "alarm" | "warn" | "info";
  socket: string;
  detail: string;
};

const SAMPLE_KERNEL_LOGS: KernelCallLogEntry[] = [
  {
    id: "klog-1",
    timestamp: "14:02:11.104",
    hook: "tcp_set_state",
    severity: "alarm",
    socket: "sock:0xffff9a21:8080",
    detail: "ESTABLISHED → CLOSE_WAIT (upstream primary stall detected)",
  },
  {
    id: "klog-2",
    timestamp: "14:02:11.105",
    hook: "ebpf_redirect",
    severity: "info",
    socket: "sock:0xffff9a21:8080",
    detail: "sk_msg_redirect_hash → standby fallback:8080 (0.38 ms)",
  },
  {
    id: "klog-3",
    timestamp: "14:02:11.420",
    hook: "tcp_set_state",
    severity: "alarm",
    socket: "sock:0xffff9b08:8080",
    detail: "SYN_SENT → TIME_WAIT (retransmit threshold exceeded)",
  },
  {
    id: "klog-4",
    timestamp: "14:02:12.012",
    hook: "sockmap_ingress",
    severity: "warn",
    socket: "sock:0xffff9c44:9090",
    detail: "ingress ring-buffer pressure 78% on agent stream",
  },
];

type FilterMode = "all" | "tcp_set_state" | "alarms";

export default function InterceptorLogs({
  logs,
}: {
  logs?: KernelCallLogEntry[];
} = {}) {
  const [query, setQuery] = useState("");
  const [mode, setMode] = useState<FilterMode>("all");

  const entries = logs ?? SAMPLE_KERNEL_LOGS;
  const isSample = logs === undefined;

  const filtered = useMemo(() => {
    const normalized = query.trim().toLowerCase();
    return entries.filter((entry) => {
      if (mode === "tcp_set_state" && entry.hook !== "tcp_set_state") return false;
      if (mode === "alarms" && entry.severity !== "alarm") return false;
      if (!normalized) return true;
      return (
        entry.hook.toLowerCase().includes(normalized)
        || entry.socket.toLowerCase().includes(normalized)
        || entry.detail.toLowerCase().includes(normalized)
        || entry.severity.toLowerCase().includes(normalized)
      );
    });
  }, [entries, mode, query]);

  return (
    <section
      className="rounded-2xl border border-white/10 bg-zinc-950/80 p-6 backdrop-blur-xl"
      aria-label="Live kernel call log sniffer"
    >
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <div className="flex items-center gap-2">
            <Terminal size={16} className="text-blue-400" aria-hidden="true" />
            <h2 className="text-lg font-semibold text-white">
              Transport Interceptor
            </h2>
            {isSample && (
              <span className="rounded-full border border-white/10 bg-zinc-900 px-2 py-0.5 text-[10px] font-semibold uppercase tracking-wider text-zinc-400">
                Sample Telemetry
              </span>
            )}
          </div>
          <p className="mt-1 text-sm text-zinc-500">
            eBPF sockmap ingress &amp; <code>tcp_set_state</code> kernel transition sniffer
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label="Kernel log quick filters">
          {(
            [
              ["all", "All"],
              ["tcp_set_state", "tcp_set_state"],
              ["alarms", "Alarms only"],
            ] as const
          ).map(([value, label]) => (
            <button
              key={value}
              type="button"
              onClick={() => setMode(value)}
              aria-pressed={mode === value}
              className={`rounded-lg border px-2.5 py-1 text-xs font-medium transition ${
                mode === value
                  ? "border-blue-500/60 bg-blue-500/15 text-blue-300"
                  : "border-white/10 bg-zinc-900/70 text-zinc-400 hover:text-zinc-200"
              }`}
            >
              {label}
            </button>
          ))}
        </div>
      </div>

      <label className="mt-4 flex items-center gap-2 rounded-xl border border-white/10 bg-zinc-900/70 px-3 py-2 text-sm text-zinc-300">
        <Search size={15} className="text-zinc-500" aria-hidden="true" />
        <input
          type="search"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          placeholder="Filter tcp_set_state, socket ID, or transition..."
          aria-label="Filter kernel call logs"
          className="w-full bg-transparent text-xs text-zinc-100 placeholder:text-zinc-500 focus:outline-none"
        />
      </label>

      {filtered.length === 0 ? (
        <div className="mt-4 rounded-xl border border-white/10 bg-zinc-900/60 p-4 text-sm text-zinc-500">
          No kernel call logs match the current filter.
        </div>
      ) : (
        <ul className="mt-4 space-y-2" role="list">
          {filtered.map((entry) => (
            <li
              key={entry.id}
              className={`rounded-xl border px-3.5 py-2.5 text-xs ${
                entry.severity === "alarm"
                  ? "border-red-500/30 bg-red-500/10 text-red-100"
                  : "border-white/10 bg-zinc-900/60 text-zinc-300"
              }`}
            >
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="inline-flex items-center gap-1.5 font-mono font-semibold">
                  {entry.severity === "alarm" && <ShieldAlert size={13} className="text-red-400" aria-hidden="true" />}
                  {entry.hook}
                </span>
                <span className="font-mono text-[11px] text-zinc-400">
                  {entry.socket} · {entry.timestamp}
                </span>
              </div>
              <p className="mt-1 font-mono text-[11px] opacity-90">{entry.detail}</p>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}
