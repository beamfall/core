// Mirrors Core's SmartRewindPosition. The shared vectors cover the boundaries.
export function smartRewindPosition(positionSeconds: number, pausedMS: number): number {
  const rewind =
    pausedMS >= 3_600_000
      ? 30
      : pausedMS >= 300_000
        ? 15
        : pausedMS >= 10_000
          ? 5
          : pausedMS > 0
            ? 2
            : 0;
  return Math.max(0, positionSeconds - rewind);
}
