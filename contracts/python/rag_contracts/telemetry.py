"""Dependency-free Prometheus-style metrics shared by every Python service."""

from __future__ import annotations

import threading
import time
from collections import defaultdict


class Metrics:
    def __init__(self, service: str) -> None:
        self.service = service
        self._lock = threading.Lock()
        self._counts: dict[str, int] = defaultdict(int)
        self._duration_sum: dict[str, float] = defaultdict(float)
        self._duration_count: dict[str, int] = defaultdict(int)

    def inc(self, name: str, amount: int = 1) -> None:
        with self._lock:
            self._counts[name] += amount

    def observe_ms(self, name: str, value: float) -> None:
        with self._lock:
            self._duration_sum[name] += value
            self._duration_count[name] += 1

    def render(self) -> str:
        with self._lock:
            lines: list[str] = []
            for name, value in sorted(self._counts.items()):
                lines.append(f'{name}{{service="{self.service}"}} {value}')
            for name, total in sorted(self._duration_sum.items()):
                count = self._duration_count[name]
                lines.append(f'{name}_ms_sum{{service="{self.service}"}} {total:.3f}')
                lines.append(f'{name}_ms_count{{service="{self.service}"}} {count}')
            return "\n".join(lines) + "\n"


class Timer:
    """Context manager for measuring a block in milliseconds."""

    def __init__(self) -> None:
        self.elapsed_ms = 0.0
        self._start = 0.0

    def __enter__(self) -> Timer:
        self._start = time.perf_counter()
        return self

    def __exit__(self, *_: object) -> None:
        self.elapsed_ms = (time.perf_counter() - self._start) * 1000.0
