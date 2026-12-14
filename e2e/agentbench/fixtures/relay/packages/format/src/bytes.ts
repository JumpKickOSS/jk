// Sizes for people, in binary units: 512 B, 1.5 KiB, 64 KiB, 3.2 MiB.
const UNITS = ["B", "KiB", "MiB", "GiB"];

export function bytes(n: number): string {
  if (!Number.isInteger(n) || n < 0) {
    throw new RangeError(`not a size: ${n}`);
  }
  let v = n;
  let u = 0;
  while (v >= 1024 && u < UNITS.length - 1) {
    v /= 1024;
    u++;
  }
  return u === 0 ? `${v} B` : `${v < 10 && v % 1 !== 0 ? v.toFixed(1) : Math.round(v)} ${UNITS[u]}`;
}
