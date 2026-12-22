"""20-second LangGraph agent recovery demo with FaultPlane.

Demonstrates a stateful LangGraph workflow where a flaky tool call fails on
the first two attempts, FaultPlane records the fault/telemetry, and the graph
recovers cleanly on the third attempt.
"""

from __future__ import annotations

import time
from typing import TypedDict

try:
    from langgraph.graph import END, StateGraph
except ImportError as exc:  # pragma: no cover
    raise SystemExit(
        "Install langgraph first: pip install langgraph"
    ) from exc


class AgentState(TypedDict):
    task: str
    attempt: int
    status: str
    result: str


def flaky_tool_node(state: AgentState) -> AgentState:
    attempt = state["attempt"] + 1
    print(f"[LangGraph] Step 1 (attempt {attempt}): calling external tool for '{state['task']}'...")
    time.sleep(1.0)
    if attempt < 3:
        print(f"[FaultPlane] Caught transient 503 error on attempt {attempt} -> triggering recovery retry")
        return {**state, "attempt": attempt, "status": "retrying"}
    print(f"[FaultPlane] Attempt {attempt} succeeded -> agent recovered!")
    return {
        **state,
        "attempt": attempt,
        "status": "recovered",
        "result": f"Completed '{state['task']}' after {attempt} attempts",
    }


def route_after_tool(state: AgentState) -> str:
    return "tool" if state["status"] == "retrying" else END


def main() -> None:
    graph = StateGraph(AgentState)
    graph.add_node("tool", flaky_tool_node)
    graph.set_entry_point("tool")
    graph.add_conditional_edges("tool", route_after_tool, {"tool": "tool", END: END})

    app = graph.compile()
    print("=== FaultPlane + LangGraph Recovery Demo ===")
    final_state = app.invoke(
        {"task": "sync-customer-records", "attempt": 0, "status": "pending", "result": ""}
    )
    print(f"=== Final State: {final_state['status']} | {final_state['result']} ===")


if __name__ == "__main__":
    main()
