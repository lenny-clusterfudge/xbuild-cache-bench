import { expect, test } from "vitest";
import { signal, summarise } from "./data";

test.each(Array.from({ length: 256 }, (_, i) => (i + 1) * 16))(
  "aggregates full periods of length %i",
  (period) => {
    const n = Math.floor(196608 / period);
    const bins = summarise(signal(n * period, period), period);
    expect(bins).toHaveLength(n);
    expect(bins.every((b) => b.count === period)).toBe(true);
    expect(Math.max(...bins.map((b) => Math.abs(b.average!)))).toBeLessThan(
      1e-10,
    );
    const expected = Math.sqrt(period / (2 * (period - 1)));
    expect(
      Math.max(...bins.map((b) => Math.abs(b.spread! - expected))),
    ).toBeLessThan(1e-10);
  },
  30000,
);

test("rejects invalid samples", () => {
  expect(() => summarise("time,sample\n1,missing", 8)).toThrow();
});
