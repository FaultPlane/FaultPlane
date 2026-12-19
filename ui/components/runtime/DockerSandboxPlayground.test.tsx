// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import DockerSandboxPlayground from "./DockerSandboxPlayground";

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

describe("DockerSandboxPlayground", () => {
  it("hot-swaps active descriptor from primary:8080 to fallback:8080 when terminated and restores on reset", () => {
    act(() => {
      root.render(<DockerSandboxPlayground />);
    });

    expect(container.textContent).toContain("Active descriptor: primary:8080");
    const button = container.querySelector("button");
    expect(button?.textContent).toContain("Terminate Primary Container");

    act(() => {
      button?.click();
    });

    expect(container.textContent).toContain("Active descriptor: fallback:8080");
    expect(container.textContent).toContain("Hot-swap completed in");
    expect(button?.textContent).toContain("Restore Primary Container");

    act(() => {
      button?.click();
    });

    expect(container.textContent).toContain("Active descriptor: primary:8080");
    expect(button?.textContent).toContain("Terminate Primary Container");
  });
});
