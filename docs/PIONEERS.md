# FaultPlane Pioneers & Top Contributors

Meet the builders and open-source engineers testing **FaultPlane** on real AI agent workloads. Every entry below is backed by a verified test log or merged Pull Request.

<p>
  <a href="https://github.com"><img src="https://shields.io" alt="Live Contributors" /></a>
  <a href="https://github.com"><img src="https://shields.io" alt="Merged PRs" /></a>
  <a href="https://github.com"><img src="https://shields.io" alt="GitHub Stars" /></a>
</p>

> **Website Spotlight:** The **Top 5 verified pioneers and demo contributors** are featured directly on **[faultplane.io](https://faultplane.io)** with links to their GitHub and LinkedIn profiles.

---

## Live GitHub Contributors (Auto-Updated from Merged PRs)

<a href="https://github.com">
  <img src="https://contrib.rocks" alt="FaultPlane Contributors" />
</a>

---

## Verified Pioneers Wall (Proof-Backed Only)

*Note: To keep this wall 100% authentic, entries are added only after a verified test log or merged PR.*

| Pioneer | GitHub | LinkedIn | Tested Environment & Stack | Verification Proof |
| :--- | :--- | :--- | :--- | :--- |
| **Devesh Chauhan** | [@devloperdevesh](https://github.com/devloperdevesh) | [LinkedIn](https://linkedin.com) | Linux / Windows · Core Go Runtime & Socket Failover | Maintainer |
| **Vihaan Patel** | [@v1h44n17](https://github.com/v1h44n17) | — | macOS 27.3 (arm64) · Go 1.26.4 · Node 26 — `go test -race ./...`, cross-build for linux/windows/darwin on amd64 + arm64, and the Next.js UI suite | [5 merged PRs](https://github.com/FaultPlane/FaultPlane/pulls?q=is%3Apr+author%3Av1h44n17+is%3Amerged) |
| **Open Slot** | [Join via Issue #443](https://github.com) | Your LinkedIn | OpenAI / LangGraph / Ollama / Claude Code | [Submit Proof](https://github.com) |

---

## How to Get Listed (2 Minutes — Zero Friction)

1. **Run FaultPlane locally:**
   * Start the runtime: `go run ./cmd/daemon`
   * Run the recovery simulator: `go run ./data-plane/agent_sim` *(or connect any OpenAI, LangGraph, or Ollama client to `http://localhost:9090/v1`)*
2. **Share your proof (Choose whichever is easiest for you):**
   * **No-PR Option:** Paste your **terminal output/screenshot, OS, and LinkedIn link** in **[Issue #443](https://github.com)** and a maintainer will add your verified row.
   * **PR Option:** Fork the repo and add your row using the template below (include your terminal output in the PR description).

```markdown

| **Your Name** | [@your-github](https://github.com) | [LinkedIn](https://linkedin.com) | OS & Stack (e.g., Ubuntu 24.04 · LangGraph) | [Issue #443](https://github.com) |
```

---

## Stay Connected & Pioneer Badge

* **Follow updates:** [FaultPlane on LinkedIn](https://linkedin.com) · [Star on GitHub](https://github.com)
* **Add the Pioneer Badge to your profile/README once verified:**

```markdown
[![FaultPlane Pioneer](https://shields.io)](https://faultplane.io)
```

## Windows Quickstart Demo

A recorded demonstration of the FaultPlane daemon and AgentMesh recovery simulator running on Windows.

- **Demo Video:** [windows-quickstart.mp4](media/windows-quickstart.mp4)
- **Environment:** Windows 11 Home Single Language (23H2, Build 22631.6199)
- **Go:** 1.27.5 (windows/amd64)
- **Python:** 3.13.3
- **Verification:** Daemon started successfully and the simulator completed its recovery workflow.

