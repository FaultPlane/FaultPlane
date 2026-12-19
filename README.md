<div align="center">
  <img src="https://githubusercontent.com" alt="FaultPlane Logo" width="84" height="84" />

  <h1>FaultPlane</h1>

  <p><strong>The Crash Recovery Layer for Long-Running AI Agents</strong></p>

  <p>Preserve <strong>verified execution progress</strong> and resume interrupted AI workloads on a healthy backup when servers or APIs fail — with <strong>zero code rewrites</strong>.</p>

  <p>
    <img src="https://shields.io" alt="License: Apache 2.0" />
    <img src="https://shields.io" alt="Runtime: Go 1.23+" />
    <img src="https://shields.io" alt="Integration: 1-Line base_url" />
    <img src="https://shields.io" alt="Contributors" />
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

## Why FaultPlane Exists

Autonomous coding and research agents frequently run for **20 to 60 minutes per task**. When an upstream model API drops or a worker crashes mid-stream, the session breaks and the agent loses its progress.

> **Core Advantage:** FaultPlane acts as a drop-in proxy that preserves **acknowledged stream progress** and switches interrupted tasks to a **healthy standby worker** — without rewriting your agent logic.

---

## Quickstart (60 Seconds)

### Option A: Setup With Your Coding Agent (Claude Code / Cursor / Codex)

Paste this prompt into your coding agent inside your project repository:

```text
Install FaultPlane locally (curl -fsSL https://faultplane.io | bash on macOS/Linux or irm https://faultplane.io | iex on Windows), start the local proxy, and configure my OpenAI-compatible client to route through base_url="http://localhost:9090/v1" without changing any agent logic.
```

### Option B: Manual Terminal Setup

* **1. Install Runtime:**
  * **macOS / Linux:** `curl -fsSL https://faultplane.io | bash`
  * **Windows (PowerShell):** `irm https://faultplane.io | iex`
* **2. Connect Your Client:** Point **`base_url`** to **`http://localhost:9090/v1`** in OpenAI, Anthropic, LangGraph, or Claude Code.
* **3. Run Local Failure Simulator:** Execute **`go run ./data-plane/agent_sim`** to verify checkpoint preservation and standby recovery.

---

## Early Adopters, Issue Reports & Pioneers Wall

We are actively onboarding our **first cohort of open-source builders and production pilot teams**. Every developer or team can participate in three ways:

* **1. Verify Locally & Join Pioneers Wall:** Run the local recovery test on your machine and submit your verified test log via Pull Request to **[docs/PIONEERS.md](./docs/PIONEERS.md)** to earn the official **FaultPlane Pioneer** badge.
* **2. Report & Solve Issues:** Hit a bug, provider edge case, or setup error while testing? Open a ticket on **[GitHub Issues](https://github.com)** or submit a fix PR for direct maintainer review.
* **3. Start a 14-Day Production Pilot:** Running multi-step coding or research agents in production? Request hands-on failover setup and team policies at **[faultplane.io](https://faultplane.io)** (free self-hosted core; **14-day free trial** for Pro team pilots).

### Built With FaultPlane Badge

Add this badge to your project README after verifying FaultPlane in your workflow:

```markdown
[![Built with FaultPlane](https://shields.io)](https://faultplane.io)
```

---

## Clear Engineering Boundaries

* **What Is Preserved:** **Acknowledged response stream progress** and active session continuity across worker drops.
* **What Requires Application Idempotency:** External side-effect actions (such as **payments or database writes**) are never blindly replayed; pass standard **`Idempotency-Key`** headers from your application.
* **Supported vs. Roadmap:** **OpenAI-compatible HTTP/SSE clients**, **LangGraph**, and **vLLM** are **Supported** today; kernel eBPF guards and distributed GPU KV-cache recovery are on the **Roadmap**.

---

## Contributors

<a href="https://github.com/FaultPlane/FaultPlane/graphs/contributors">
  <img src="https://contrib.rocks/image?repo=FaultPlane/FaultPlane" alt="FaultPlane Contributors" />
</a>

---

## Security, Contributing & License

* **Security:** Review **[SECURITY.md](./SECURITY.md)** for responsible disclosure and self-hosted VPC data boundaries.
* **Contributing:** See **[CONTRIBUTING.md](./CONTRIBUTING.md)** and open issues to contribute.
* **License:** Core runtime is licensed under **[Apache-2.0](./LICENSE)**.
