# Crash oracle, 2026-12-05, Linux 7.0.0-1018-aws

`tools/oracle/crash/run.sh` on an AWS VM (Ubuntu 24.04, 8 cores), all
workloads. Each file is a run's `result.md`: the table of shapes per
configuration and way of running, then the recovered trees in
crash-point order.

- `pages-torn-dirs-six.md`: the six journalled configurations, workloads
  pages, torn (without the 48 MiB append) and dirs.
- `pages-torn-dirs-no-journal.md`: ext4 without a journal and ext2 (both
  repaired with `e2fsck -fy` before mounting), the same workloads. The
  ext2 driver wrote little back within the run: its rows have 2 to 12
  crash points.
- `nest-eight.md`: the fresh-directory workload on all eight.
- `torn-with-48MiB-append-eight.md`: the torn workload again with the
  48 MiB append added, on all eight.

One thing in `pages-torn-dirs-no-journal.md` is not a classification
artefact: ext4 without a journal, pages workload, writeback asked for
out of order, three crash points where `ap` reads as seven pages of
zeros, its first page included, which was fsynced before the workload.
The appends had grown the file's extent tree by a block; the inode
reached the disk before that block, and `e2fsck` cleared the "invalid
extent node", unmapping the whole file. Without `e2fsck` the file is
unreadable (EIO). No journalled configuration lost anything fsynced.
