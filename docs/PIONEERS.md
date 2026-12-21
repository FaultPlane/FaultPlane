# FaultPlane Pioneers & Top Contributors

Meet the builders, open-source contributors, and early engineering teams testing **FaultPlane** across real-world AI agent workloads and helping shape zero-code crash recovery.

> **Website Spotlight:** The **Top 5 verified pioneers and demo contributors** are featured directly on **[faultplane.io](https://faultplane.io)** with links to their GitHub and LinkedIn profiles.

---

## Verified Pioneers Wall

| Pioneer | GitHub | LinkedIn | Tested Environment & Contribution | Status |
| :--- | :--- | :--- | :--- | :--- |
| **Devesh Chauhan** | [@devloperdevesh](https://github.com/devloperdevesh) | [LinkedIn](https://linkedin.com) | Linux / Windows · Core Go Runtime & Socket Failover (`agent_sim`) | Maintainer |
| **Mayank (YoddhaX)** | [@YoddhaX](https://github.com/YoddhaX) | — | Python / CLI · Developer Onboarding & Quickstart Verification | Pioneer |
| **Your Name Here** | [Join via Issue #443](https://github.com) | Your LinkedIn | OpenAI / LangGraph / Ollama / Claude Code Failover Test | Open Slot |

---

## How to Get Featured (2 Minutes — No PR Required)

You do **not** need to write a complex Pull Request to get listed here:

1. **Run FaultPlane locally:**
   * Start the runtime: `go run ./cmd/daemon`
   * Run the recovery test: `go run ./data-plane/agent_sim` *(or route any OpenAI, LangGraph, or Ollama client through `http://localhost:9090/v1`)*
2. **Submit your proof (Choose either option):**
   * **Option A (Fastest — 30 Seconds):** Comment your **terminal output/screenshot, OS, and LinkedIn URL** directly on **[Issue #443](https://github.com)** and we will add you here.
   * **Option B (Pull Request):** Fork the repo and add a row to the table above using the template below.

### Copy-Paste Row Template

```markdown

| **Your Name** | [@your-github](https://github.com) | [LinkedIn](https://linkedin.com) | OS & Stack Tested (e.g., Ubuntu 24.04 · LangGraph) | Pioneer |
```

---

## Pioneer Profile Badge

Once your test run is listed above, add the official **FaultPlane Pioneer** badge to your GitHub profile or project README:

```markdown
[![FaultPlane Pioneer](https://shields.io)](https://faultplane.io)
```

---

**Build. Test. Share Proof. Get Featured.**
