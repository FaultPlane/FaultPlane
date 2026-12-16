// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import IngressRoutingShuntCanvas from "./IngressRoutingShuntCanvas";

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

describe("IngressRoutingShuntCanvas", () => {
  it("snaps upstream nodes into primary and standby boundary channels and detaches them", () => {
    act(() => {
      root.render(<IngressRoutingShuntCanvas />);
    });

    const standbyZone = container.querySelector('[data-channel="standby"]');
    expect(standbyZone?.textContent).toContain("Drop an upstream node here");

    const snapStandbyButtons = Array.from(container.querySelectorAll("button"))
      .filter((b) => b.textContent?.includes("Snap to Standby"));
    act(() => {
      snapStandbyButtons[1]?.click();
    });

    expect(standbyZone?.textContent).toContain("Emergent Cluster West");
    expect(container.textContent).toContain("Boundary shunt updated in");

    const detachBtn = standbyZone?.querySelector("button");
    act(() => {
      detachBtn?.click();
    });

    expect(standbyZone?.textContent).toContain("Drop an upstream node here");
  });
});
