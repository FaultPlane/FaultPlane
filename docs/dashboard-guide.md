# FaultPlane Dashboard Guide for Beginners

Welcome to the **FaultPlane Control Plane**! This guide explains the core concepts, dashboard sections, and navigation so new developers can get started quickly.

![FaultPlane Dashboard](./faultplane-dashboard.png)

---

## Core Terminology

Before exploring the dashboard, it helps to understand three foundational concepts in FaultPlane:

- **Cluster:** A logical group of compute nodes or runtime environments managed together under a workspace. Clusters isolate environments (such as development, staging, or production) and group the workers running inside them.
- **Worker:** An individual runtime process or node responsible for executing tasks and handling traffic. FaultPlane tracks both **active (primary)** workers and **standby** workers that can take over automatically during failover.
- **Workload:** A running AI agent, streaming job, or service executing on a worker. FaultPlane monitors workload health, stream offsets, and recovery events so interrupted jobs can resume without losing progress.
- **Checkpoint:** A saved stream-offset snapshot for an active workload. If a worker fails, a standby worker uses the latest checkpoint to replay or resume from the exact offset where the failure occurred.

---

## Running the Dashboard Locally

1. Navigate to the UI directory and install dependencies:
   ```sh
   cd ui
   npm install
   ```
2. Start the Next.js development server:
   ```sh
   npm run dev
   ```
3. Open [http://127.0.0.1:3000/dashboard](http://127.0.0.1:3000/dashboard) in your browser.

> For production or OAuth configuration details, see the [Control Plane OAuth Setup](../README.md#control-plane-oauth-setup) and [Deployment Guide](./deployment.md).

---

## Dashboard Sections & Navigation

The left sidebar organizes the Control Plane into two main groups (**RUNTIME** and **PLATFORM**), along with a workspace switcher at the top.

### RUNTIME

| Section | Route | Purpose |
| :--- | :--- | :--- |
| **Dashboard** | `/dashboard` | High-level overview of workspace health, active workloads, recent recovery events, and quick actions. |
| **Clusters & Workers** | `/clusters` | View registered clusters, inspect worker status (active vs. standby), and monitor node health. |
| **Checkpoints & Events** | `/checkpoints` | Inspect saved stream-offset checkpoints, recovery history, and failover events. |

### PLATFORM

| Section | Route | Purpose |
| :--- | :--- | :--- |
| **API Keys** | `/api-keys` | Create and manage API keys used by data-plane agents and CLI tools to authenticate with the Control Plane. |
| **Pro Estimator** | `/pro` | Estimate commercial FaultPlane Shield™ savings and explore upgrade options. |
| **Settings** | `/settings` | Configure workspace preferences, environment defaults, and account settings. |
| **Billing & Plan** | `/billing` | View your current workspace plan and billing details. |
| **Settings** | `/settings` | Configure workspace preferences, profile details, and runtime defaults. |

### Additional Views

You can also navigate directly to dedicated resource views from dashboard cards and tables:

- **Workloads** (`/workloads`) — Detailed list and status of running workloads.
- **Workers** (`/workers`) — Individual worker health and standby configuration (standby setup at `/installer`).
- **Events & Incidents** (`/events`, `/incidents`) — Chronological log of system events and incident timelines.
- **Recovery & Metrics** (`/recovery`, `/metrics`) — Failover recovery state and runtime telemetry metrics.

---

## Next Steps

- [Architecture & Design](./design.md) — Understand how the Go transport runtime, ring buffer, and Control Plane fit together.
- [Checkpointing](./checkpoint.md) — Deep dive into stream-offset checkpointing.
- [Telemetry](./telemetry.md) — Learn how metrics and recovery logs are collected.
- [Topology HUD](./topology-hud.md) — Explore the real-time topology visualization.
- [FAQ](./faq.md) & [Troubleshooting](./TROUBLESHOOTING.md) — Common questions and fixes.
