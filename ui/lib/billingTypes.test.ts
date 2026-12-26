import { describe, expect, it } from "vitest";
import { calculateMeteredCostUSD, FREE_INCLUDED_LOOPS, METERED_RATE_USD_PER_1K_LOOPS } from "./billingTypes";

describe("calculateMeteredCostUSD", () => {
  it("calculates exact flat rate at $0.001 per 1,000 failure-masked loops", () => {
    expect(calculateMeteredCostUSD(1000)).toEqual({
      grossUSD: 0.001,
      billableLoops: 0,
      netBillableUSD: 0,
    });

    const overFree = calculateMeteredCostUSD(25_000, METERED_RATE_USD_PER_1K_LOOPS, FREE_INCLUDED_LOOPS);
    expect(overFree.grossUSD).toBeCloseTo(0.025, 9);
    expect(overFree.billableLoops).toBe(15_000);
    expect(overFree.netBillableUSD).toBeCloseTo(0.015, 9);
  });

  it("clamps negative or non-finite inputs to zero", () => {
    expect(calculateMeteredCostUSD(-500)).toEqual({
      grossUSD: 0,
      billableLoops: 0,
      netBillableUSD: 0,
    });
    expect(calculateMeteredCostUSD(Number.NaN)).toEqual({
      grossUSD: 0,
      billableLoops: 0,
      netBillableUSD: 0,
    });
  });
});
