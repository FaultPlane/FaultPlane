// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import InterceptorLogs from "./InterceptorLogs";

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });

let container: HTMLDivElement;
let root: Root;

beforeEach(() => {
  container = document.createElement("div");
  document.body.appendChild(container);
  root = createRoot(container);
});

afterEach(() => {
  act(() => root.unmount());
  container.remove();
});

describe("InterceptorLogs", () => {
  it("renders tcp_set_state alarms and filters by quick filter and search query", () => {
    act(() => {
      root.render(<InterceptorLogs />);
    });

    expect(container.textContent).toContain("tcp_set_state");
    expect(container.textContent).toContain("ebpf_redirect");
    expect(container.textContent).toContain("sockmap_ingress");

    const alarmsBtn = Array.from(container.querySelectorAll("button"))
      .find((btn) => btn.textContent === "Alarms only");
    act(() => {
      alarmsBtn?.click();
    });

    expect(container.textContent).toContain("tcp_set_state");
    expect(container.textContent).not.toContain("ebpf_redirect");
    expect(container.textContent).not.toContain("sockmap_ingress");

    const input = container.querySelector('input[type="search"]') as HTMLInputElement;
    const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")?.set;
    act(() => {
      setter?.call(input, "0xffff9b08");
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });

    expect(container.textContent).toContain("TIME_WAIT");
    expect(container.textContent).not.toContain("CLOSE_WAIT");
  });

  it("shows empty message when no logs match", () => {
    act(() => {
      root.render(<InterceptorLogs logs={[]} />);
    });

    expect(container.textContent).toContain("No kernel call logs match the current filter.");
  });
});
