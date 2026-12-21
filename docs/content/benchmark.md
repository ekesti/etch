+++
title = "Benchmarks"
nav_title = "Benchmark"
description = "Etch measured beside NSH, MyGo, zgui, GPUI and egui under real input in GUI Bench on DGX Spark (ARM64, Vulkan 1.4.341, 144 Hz)."
layout = "landing"
+++

# Etch Benchmarks

The same dashboard built in Etch and seven other frameworks, driven by real input in [GUI Bench](https://github.com/huacnlee/gui-bench).

Run on DGX Spark (`ARM64` · `NVIDIA Vulkan 1.4.341` · 1280×800 @ 144 Hz). [Test conditions and driver notes ↓](#conditions)

::benchmark
+++
source = "benchmarks/gui-bench.json"
highlight = ["etch", "nsh", "mygo"]
colors = { etch = "accent", mygo = "blue", nsh = "green" }
details = "#conditions"
default_size = "3000"
default_scale = "linear"
+++
::

## All numbers

Medians at the selected size. Best value in each column is green, worst is red; ↓ lower is better, ↑ higher is better.

::benchmark-table
+++
source = "benchmarks/gui-bench.json"
section = "metrics"
colors = { etch = "accent", mygo = "blue", nsh = "green" }
default_size = "3000"
+++
::

## Frame headroom and budget

Per-frame CPU cost, vblank slack, GPU fence latency, and partial damage inside the 144 Hz (6.94 ms) ceiling at the selected size.

::benchmark-table
+++
source = "benchmarks/gui-bench.json"
section = "headroom"
colors = { etch = "accent", mygo = "blue", nsh = "green" }
default_size = "3000"
+++
::

## Test conditions and run notes {#conditions}

::benchmark-meta
+++
source = "benchmarks/gui-bench.json"
colors = { etch = "accent", mygo = "blue", nsh = "green" }
+++
::

- **2026-12-19 run (Etch refreshed 2026-12-20):** `iterations: 1`, `launches: 3` on DGX Spark (`fakeland`, 1280×800 at 144 Hz, Vulkan 1.4.341).
- **etch** (`ekesti.dev/etch @ 7686549b`, Model C API) is pure Go (`CGO_ENABLED=0`) on native Wayland + Vulkan 1.3 with explicit sync and partial damage (`1.79%` nav, `10%` row hover, `22.8%` sort at 3,000 rows vs `100%` for every other framework). In *app* it sets `ForVirtualizeNever` to build every order row and message card eagerly; in *list* it uses `ui.ForN` (`UniformExtent: 52`, `Overscan: 208`).
- **NSH (`nsh`, `nsh-rs`):** `nsh` (`0.10.1`, prebuilt runner) and `nsh-rs` (`v0.10.1`, built without `js`/`updater`) carry two structural differences in *app*:
  - **Content culling:** only ~32 rows near the viewport are instantiated at 3,000 (not switchable on Linux at v0.8.1), so NSH is excluded from full-tree *app* rankings. The *list* sizes (`List 10K`, `List 1M`) use each framework's virtual list for like-for-like comparison ([NSH-CULLING.md](https://github.com/huacnlee/gui-bench/blob/main/NSH-CULLING.md)).
  - **OpenGL on NVIDIA:** `nsh-platform-linux` checks `/proc/driver/nvidia/version` and forces `GSK_RENDERER=ngl` (OpenGL instead of Vulkan) to avoid NVIDIA's Vulkan main-thread cost, and calls `skip_idle_portal()` at startup to skip synchronous D-Bus portal queries. Every other framework stays on NVIDIA Vulkan.
- **mygo** (`v1.0.0-beta.14`) was rebuilt with `GOARCH=arm64`. It stacks GTK 3 startup with NVIDIA Vulkan init (`762 ms` at 3,000 rows), builds the full tree with `100%` full-frame repaints (no partial damage), incurs higher runtime/loop wakeup rates, and pays `15.8 ms/frame` CPU on resize (vs `6.02 ms` for `etch`, `3.79 ms` for `nsh`). It also reports `0/147` explicit-sync frames, so its near-zero GPU fence timings aren't directly comparable.
- **gpui** and **gpui-fast** use [gpui-kit](https://github.com/longbridge/gpui-component) (`apps/gpui-kit`). `gpui-fast` timed out 6/6 on `app/30` `click-menu`, so `app` 300/1000/3000 did not run.
- **`List 1M` sort time:** At 1,000,000 rows, `click-sort` is dominated by each language's in-app 1M-row sort rather than virtual-list rendering — both Go frameworks (`etch` `129 ms`, `mygo` `125 ms`) spend ~122 ms in Go's non-inlined closure comparator (`slices.SortFunc` / `sort.Slice`) and cache/GC-barrier overhead, whereas Rust (`gpui-kit` `14.1 ms`, `egui` `14.5 ms`) and Zig (`zgui` `19.3 ms`) monomorphize and inline the comparator (and `nsh` in JS takes `978 ms` vs `nsh-rs` in Rust at `40.7 ms`). At `List 10K`, `etch`'s `ui.ForN` sort I→C is `2.42 ms` (`6.33 ms` total).
- **Response time** is the median from input event to finished frame (commit plus GPU), excluding the wait for the next refresh. **"skipped"** means the runner's budget rule (any response over 1 s, or hover over 250 ms) aborted the rest of the cell, or the step did not measure.

### Reading DGX Spark fairly: UMA silicon vs NVIDIA driver

For GUI benchmarks, split **hardware topology** from **driver stack**:

| Metric group | Behaves like | Why |
| --- | --- | --- |
| Steady-state runtime (`scroll`, `fling`, `live`, `resize`, partial damage) | **iGPU / UMA** (like Apple Silicon) | GB10 shares 121 GB unified LPDDR5x with Grace — no PCIe bus separating RAM and VRAM. |
| Cold-start and GPU memory footprint | **NVIDIA desktop dGPU** | Proprietary driver `580.173.02` adds heavier Vulkan device/pipeline init and baseline driver memory than Intel/AMD Mesa (`ANV`/`RADV`) or Metal. |
| `nsh` / `nsh-rs` vs Vulkan frameworks (startup and GPU mem) | **OpenGL (`ngl`) vs Vulkan** | `nsh-platform-linux` forces `GSK_RENDERER=ngl` on NVIDIA, while `etch`, `mygo`, `zgui`, `gpui`, and `egui` run on NVIDIA Vulkan. |

Compare **steady-state runtime** freely within this run. Treat **startup** (`193–207 ms` GL vs `484–762 ms` Vulkan at 3,000 rows) and **GPU memory** as reflecting the NVIDIA GL/Vulkan split rather than framework overhead alone, and avoid comparing absolute startup or RSS directly with Intel/AMD Mesa runs such as the [original article](https://blog.zortax.de/posts/benchmarking-gui-frameworks).
