// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import MemoryGridTelemetryHud from "./MemoryGridTelemetryHud";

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

describe("MemoryGridTelemetryHud", () => {
  it("renders ring buffer canvas, filters by tenant fence, and toggles stream pause", () => {
    act(() => {
      root.render(<MemoryGridTelemetryHud />);
    });

    expect(container.querySelector("canvas")).not.toBeNull();
    expect(container.textContent).toContain("Ring Buffer Memory Grid HUD");
    expect(container.textContent).toContain("Visible Pool Slots16");

    const tenantABtn = Array.from(container.querySelectorAll("button"))
      .find((btn) => btn.textContent === "Tenant A");
    act(() => {
      tenantABtn?.click();
    });

    expect(container.textContent).toContain("Visible Pool Slots8");

    const pauseBtn = Array.from(container.querySelectorAll("button"))
      .find((btn) => btn.textContent?.includes("Pause Stream"));
    act(() => {
      pauseBtn?.click();
    });

    expect(container.textContent).toContain("Resume Stream");
  });
});
