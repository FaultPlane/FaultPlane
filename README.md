<div align="center">
  <img src="./docs/icon.png" alt="FaultPlane Logo" width="84" height="84" />

  <h1>FaultPlane</h1>

  <p><strong>Keep AI Agents Running Through Server Failures.</strong></p>

  <p>Save progress as your AI agent works. When a server or API fails mid-task, FaultPlane resumes on a healthy worker — <strong>without rewriting your code</strong>.</p>

  <p>
    <a href="./LICENSE"><img src="https://shields.io" alt="License: Apache 2.0" /></a>
    <a href="https://go.dev"><img src="https://shields.io" alt="Runtime: Go 1.23+" /></a>
    <a href="https://faultplane.io"><img src="https://shields.io" alt="Setup: 1-Line base_url" /></a>
    <a href="https://github.com/FaultPlane/FaultPlane/graphs/contributors"><img src="https://shields.io" alt="Contributors" /></a>
  </p>

  <p>
    <a href="https://faultplane.io"><strong>Website</strong></a> ·
    <a href="https://faultplane.io"><strong>Control Plane</strong></a> ·
    <a href="https://faultplane.io"><strong>Documentation</strong></a> ·
    <a href="./docs/PIONEERS.md"><strong>Pioneers Wall</strong></a> ·
    <a href="https://linkedin.com"><strong>LinkedIn</strong></a>
  </p>

  <p><strong>Star this repository</strong> to support open-source AI agent reliability and help more builders discover FaultPlane.</p>
</div>

---

## Why FaultPlane?

Autonomous coding and research agents often run for **20 to 60 minutes per task**. When an API drops or a worker crashes mid-response, standard setups lose progress and force the agent to restart from zero.

| Approach | What Happens When a Worker or API Fails | Code Changes Required |
| :--- | :--- | :--- |
| **Standard LLM Clients** | Session breaks; agent restarts from step one and wastes tokens. | None |
| **Durable Workflow Engines** | Recovers state, but forces you to rewrite agents around proprietary SDKs. | High (Full SDK rewrite) |
| **FaultPlane** | **Preserves verified stream progress and resumes on a healthy backup.** | **1-line `base_url` swap** |

---

## Quickstart (60 Seconds)

### Option A: Setup With Your Coding Agent (Claude Code / Cursor / Codex)

Paste this prompt into your coding agent inside your project repository:

```text
Install FaultPlane locally (curl -fsSL https://faultplane.io | bash on macOS/Linux or irm https://faultplane.io | iex on Windows), start the local proxy, and configure my OpenAI-compatible client to route through base_url="http://localhost:9090/v1" without changing any agent logic.
```

### Option B: Manual Terminal Setup

| Step | Action | Command / Configuration |
| :--- | :--- | :--- |
| **1. Install** | Install local runtime (`macOS / Linux`) | `curl -fsSL https://faultplane.io \| bash` |
| **1. Install** | Install local runtime (`Windows PowerShell`) | `irm https://faultplane.io \| iex` |
| **2. Connect** | Route your existing client through the proxy | `base_url="http://localhost:9090/v1"` |
| **3. Verify** | Run the local crash & recovery simulator | `go run ./data-plane/agent_sim` |

---

## Simulated Checkpoint Recovery Demo

Start the daemon with `go run ./cmd/daemon` in one terminal. Once it is listening, run `go run ./data-plane/agent_sim` in another terminal. The built-in simulator saves a checkpoint, simulates a worker crash, restores the checkpoint, and resumes execution until the workflow completes. This is a simulated workflow recovery, not a demonstration of mid-stream token recovery.

[Watch the 18.4-second terminal demo](https://github.com/user-attachments/assets/6d76ab7e-5f61-443e-83d8-92f2b1eab9f2) · [Repository MP4](./docs/media/failover-demo.mp4)

---

## Early Adopters, Issue Reports & Pioneers Wall

We are actively onboarding our **first cohort of open-source developers and production pilot teams** to test FaultPlane on real workloads and build verifiable community benchmarks.

| How to Participate | What to Do | What You Get |
| :--- | :--- | :--- |
| **1. Test & Join Pioneers Wall** | Run FaultPlane on your agent or simulator and open a PR adding your verified test log to **[docs/PIONEERS.md](./docs/PIONEERS.md)**. | Featured on our official **Pioneers Wall** + **FaultPlane Pioneer** badge. |
| **2. Report & Solve Issues** | Hit an error, provider edge case, or setup issue while testing? Open a ticket in **[GitHub Issues](https://github.com)** or submit a fix PR. | Direct maintainer support and credit in release notes. |
| **3. Production Team Pilot** | Running multi-step coding or research agents in production? Request a pilot via **[faultplane.io](https://faultplane.io)**. | Free self-hosted core; **14-day free trial** for Pro team pilots. |

### Built With FaultPlane Badge

Add this badge to your project README after verifying FaultPlane in your workflow:

```markdown
[![Built with FaultPlane](https://shields.io)](https://faultplane.io)
```

---

## Editions: Open-Source Core vs. Pro Team

| Capability | Open-Source Core (`Apache-2.0` · Free) | Pro Team Edition (`$299 / ₹24,999 mo`) |
| :--- | :--- | :--- |
| **1-Line `base_url` Proxy & SSE Checkpointing** | Included (`localhost:9090/v1`) | Included |
| **Local Worker Crash & Failover Simulator** | Included (`data-plane/agent_sim`) | Included |
| **Multi-Worker & Cross-Provider Auto-Failover** | Single local node | **Included** (Automatic failover across backup workers & providers on `429/502/503`) |
| **Hourly Spend Cap & Infinite-Loop Guard** | — | **Included** (`MAX_HOURLY_SPEND_USD` + blocks repeated tool/prompt loops) |
| **Real-Time Slack / Discord Crash & Budget Alerts** | — | **Included** (Instant webhook alerts on failover or spend-cap triggers) |
| **Hosted Control Plane & 1-on-1 Production Setup** | Community GitHub support | **Included** (`app.faultplane.io` + direct founder onboarding) |

> **Want to test Pro on your staging agent?** Start a **14-day free pilot** via **[faultplane.io](https://faultplane.io)** or open a quick setup chat with the maintainer.

---

## Contributors

<a href="https://github.com/FaultPlane/FaultPlane/graphs/contributors">
  <img src="https://contrib.rocks/image?repo=FaultPlane/FaultPlane" alt="FaultPlane Contributors" />
</a>

---

## Security, Contributing & License

| Resource | Details |
| :--- | :--- |
| **Dashboard Guide** | See **[docs/dashboard-guide.md](./docs/dashboard-guide.md)** for a beginner-friendly walkthrough of dashboard sections and terminology. |
| **Security** | Review **[SECURITY.md](./SECURITY.md)** for responsible disclosure and self-hosted VPC data boundaries. |
| **Contributing** | See **[CONTRIBUTING.md](./CONTRIBUTING.md)** and **[open issues](https://github.com)** to contribute. |
| **License** | Core runtime is licensed under **[Apache-2.0](./LICENSE)**. |
