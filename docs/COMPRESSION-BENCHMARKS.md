# Compression benchmarks

LZ4 levels 3, 6, and 9 tied for the smallest executable on the SFPG Go workload. The Perl corpus produced its smallest executable with Zstd `best`. The size of the linked decoder matters when the asset set is small.

## Reproduce the measurements

Run the optional benchmark from the repository root with Go 1.26 or newer. It downloads the pinned corpora, builds the compressor and standalone `go:embed` harnesses, and verifies that every mode reads back the original files. It prints JSON to stdout, prints progress to stderr, and stages files in a temporary directory.

```sh
go run ./cmd/assetbench
```

Use `-archives /path/to/archives` to read cached copies named `sfpg-go.tar.gz` and `perl-5.16.3.tar.gz`. Use `-samples 1` for a quick run. Starting the CI workflow manually runs the command with `-samples 1`.

The "before tuning" rows below are the recorded baseline. To measure another version of cfsread, pass `-repo /path/to/checkout`. The command builds the compressor and the reader from that checkout and uses its own harness. Add `-baseline-only` to measure only the plain and default modes.

- SFPG Go uses its embedded static assets and templates from commit `c3daf41026756c68ef47f77f71a20d56e4c48264`. The runner verifies the digest of the selected files. [Source archive](https://codeload.github.com/lbe/sfpg-go/tar.gz/c3daf41026756c68ef47f77f71a20d56e4c48264)
- Perl uses the upstream 5.16.3 release's regular module files from the core and bundled library directories. The files keep their comments and documentation. The ZeroPerl WASI build trims these files and adds ExifTool modules, so this corpus differs from ZeroPerl's embedded files. The runner verifies the archive digest. [Source archive](https://www.cpan.org/src/5.0/perl-5.16.3.tar.gz)

The results below are medians of three fresh processes per configuration on macOS 27.0.1 arm64, Go 1.27.1, and `GOMAXPROCS=4`. The stripped harness links the selected decoder and embeds just that mode's assets. Its cold reads cycle across files with a one-entry cache. Warm reads use prefilled entries. Concurrent reads start with distinct invalidated keys and use eight callers. Downloads, builds, verification, and cache preparation take place outside timed reads. The recorded results used fixed counts: at least 3,000 cold reads, 30,000 warm reads, and five concurrent rounds. The runner now repeats each timed phase until it lasts at least 100 ms. On Windows the harness times reads with `QueryPerformanceCounter`, because Go's monotonic clock there advances only at timer interrupts.

Peak RSS is the child process high-water mark from `wait4` on macOS, Linux, and FreeBSD. FreeBSD samples it at clock ticks, so the 100 ms minimum keeps each workload running across many samples. On Windows it is the peak working set from `K32GetProcessMemoryInfo`, which is comparable only with other Windows runs. Other platforms report no peak RSS.

## Results

### SFPG Go

| Mode                       | Asset bytes | Binary bytes | Skipped | Cold µs/read | Cold B/read | Cold allocs/read | Warm ns/read | Concurrent reads/s | Peak RSS MiB |
| -------------------------- | ----------: | -----------: | ------: | -----------: | ----------: | ---------------: | -----------: | -----------------: | -----------: |
| LZ4 default before tuning  |     189,253 |    2,966,226 |       1 |         5.20 |      27,674 |             19.9 |         43.5 |             41,337 |         31.9 |
| Zstd default before tuning |     131,232 |    3,305,602 |       0 |         6.95 |      13,346 |             16.2 |         45.8 |             58,352 |         12.1 |
| Plain                      |     517,368 |    3,210,802 |       0 |         1.79 |      12,511 |              9.9 |         45.7 |            178,041 |         12.0 |
| LZ4 default                |     189,785 |    2,966,226 |       3 |         5.03 |      22,308 |             20.6 |         44.6 |             45,962 |         29.2 |
| Zstd default               |     131,232 |    3,305,602 |       0 |         6.70 |      13,353 |             16.2 |         44.2 |             58,655 |         12.3 |
| LZ4 3                      |     161,136 |    2,949,714 |       1 |         5.08 |      19,998 |             20.9 |         44.9 |             45,872 |         24.8 |
| LZ4 6                      |     161,133 |    2,949,714 |       1 |         4.78 |      19,998 |             20.9 |         43.5 |             54,876 |         27.5 |
| LZ4 9                      |     161,133 |    2,949,714 |       1 |         4.98 |      18,598 |             20.9 |         43.6 |             49,178 |         20.7 |
| Zstd fastest               |     138,789 |    3,322,114 |       1 |         6.99 |      13,727 |             16.2 |         44.8 |             49,032 |         12.0 |
| Zstd better                |     125,301 |    3,305,602 |       0 |         6.64 |      13,596 |             16.2 |         46.4 |             52,974 |         12.3 |
| Zstd best                  |     120,192 |    3,289,090 |       0 |         7.21 |      13,059 |             16.2 |         45.4 |             68,532 |         12.5 |

### Perl 5.16.3

| Mode                       | Asset bytes | Binary bytes | Skipped | Cold µs/read | Cold B/read | Cold allocs/read | Warm ns/read | Concurrent reads/s | Peak RSS MiB |
| -------------------------- | ----------: | -----------: | ------: | -----------: | ----------: | ---------------: | -----------: | -----------------: | -----------: |
| LZ4 default before tuning  |   4,523,874 |    7,415,106 |       5 |        16.43 |      63,388 |             19.6 |         48.3 |             34,641 |         43.1 |
| Zstd default before tuning |   3,084,606 |    6,350,946 |       2 |        15.66 |      31,768 |             15.8 |         48.6 |             80,422 |         26.0 |
| Plain                      |  10,426,257 |   13,257,234 |       0 |         3.26 |      27,179 |              9.5 |         50.6 |            237,684 |         32.3 |
| LZ4 default                |   4,528,383 |    7,415,106 |       6 |        13.59 |      43,295 |             20.5 |         47.2 |             54,914 |         37.3 |
| Zstd default               |   3,084,606 |    6,350,946 |       2 |        15.24 |      31,753 |             15.8 |         46.1 |             97,215 |         25.9 |
| LZ4 3                      |   3,899,537 |    6,787,650 |       4 |        16.23 |      42,858 |             20.6 |         46.5 |             39,391 |         39.3 |
| LZ4 6                      |   3,898,436 |    6,787,650 |       4 |        16.35 |      42,858 |             20.6 |         45.8 |             56,775 |         39.6 |
| LZ4 9                      |   3,898,427 |    6,787,650 |       4 |        15.90 |      44,253 |             20.6 |         48.1 |             54,133 |         40.6 |
| Zstd fastest               |   3,236,709 |    6,499,554 |       4 |        15.73 |      31,987 |             15.8 |         48.6 |             92,477 |         25.8 |
| Zstd better                |   3,008,942 |    6,268,386 |       2 |        15.42 |      32,055 |             15.9 |         45.0 |             81,653 |         26.7 |
| Zstd best                  |   2,834,157 |    6,103,266 |       2 |        15.43 |      31,379 |             15.8 |         47.7 |             86,549 |         25.9 |

## Tuning decisions

- The new CLI writes LZ4 content sizes. The reader uses validated hints up to 8 MiB to reduce buffer growth and checks the bound before using a declared size. Unsized LZ4 frames continue to decode, and the deprecated command retains its original writer settings. The extra frame metadata can make files close to break-even stay uncompressed.
- The LZ4 experiment compared reader reuse, a direct writer path, and bounded size hints on 2 KiB, 32 KiB, and 2 MiB text frames. The direct writer path was faster on the single-frame fixtures. The selected path keeps the library's `Read` handling of concatenated frames with different block sizes. On the 2 MiB fixture, bounded preallocation through that path used about 2.12 MB per read, down from about 4.73 MB in the baseline probe.
- Both encoder defaults remain available. LZ4 level 3 captured nearly all measured size savings from higher LZ4 levels. Zstd `best` gave the smallest Zstd payloads, and the default applies less compression effort. Warm-cache timings were in the same range for both codecs.
- Zstd retains low-memory decoding, the 64 MiB output and window limits, and up to four slots by default. More slots improved throughput at the cost of memory in the synthetic workload. `zstd.Options{Concurrency: 2}` can cap parallel decoding for applications with a smaller memory budget.

## Synthetic Zstd memory and queueing

The stress workload uses sixteen distinct paths containing deterministic 8 MiB text files. The single-file runs also cover 32 MiB and the 64 MiB default output boundary. These runs measure process memory and queueing. The real corpora supply the asset and binary size comparisons.

| Single decoded file | Cold latency | Peak RSS |
| ------------------: | -----------: | -------: |
|               8 MiB |      1.03 ms | 14.5 MiB |
|              32 MiB |      3.78 ms | 38.5 MiB |
|              64 MiB |      7.30 ms | 70.7 MiB |

| Slots | Callers | Low memory | Reads/s | P95 latency |  Peak RSS |
| ----: | ------: | ---------- | ------: | ----------: | --------: |
|     1 |       8 | On         |   1,502 |     5.92 ms |  39.8 MiB |
|     1 |       8 | Off        |   1,444 |     6.44 ms |  47.6 MiB |
|     1 |      16 | On         |   1,612 |    10.24 ms |  40.1 MiB |
|     1 |      16 | Off        |   1,559 |    10.87 ms |  50.3 MiB |
|     2 |       8 | On         |   2,335 |     4.00 ms |  63.9 MiB |
|     2 |       8 | Off        |   2,438 |     4.03 ms |  64.3 MiB |
|     2 |      16 | On         |   2,503 |     6.34 ms |  72.2 MiB |
|     2 |      16 | Off        |   2,758 |     6.23 ms |  64.2 MiB |
|     4 |       8 | On         |   3,068 |     2.95 ms |  88.8 MiB |
|     4 |       8 | Off        |   3,131 |     2.83 ms | 104.5 MiB |
|     4 |      16 | On         |   3,265 |     5.17 ms | 112.8 MiB |
|     4 |      16 | Off        |   3,424 |     4.77 ms | 128.6 MiB |

Peak RSS includes the process, decoded outputs, and Go runtime memory. Low-memory mode did not consistently reduce the observed peak under queueing load. The benchmark compares complete process configurations, including garbage collection.
