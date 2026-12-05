Workload nest:

| shape | ext4-ordered (natural) | ext4-writeback (natural) | ext4-nodelalloc (natural) | ext4-writeback-nodelalloc (natural) | xfs (natural) | btrfs (natural) | ext4-nojournal (natural) | ext2 (natural) |
|---|---|---|---|---|---|---|---|---|
| crash points checked | 100 | 129 | 110 | 101 | 41 | 67 | 48 | 46 |
| (synced:a) | 81 | 110 | 91 | 82 | 22 | 52 | 40 | 38 |
| (synced:b) | 67 | 96 | 77 | 68 | 18 | 44 | 33 | 32 |
| (synced:c) | 54 | 83 | 62 | 54 | 15 | 37 | 28 | 27 |
| (synced:d) | 38 | 67 | 46 | 38 | 11 | 29 | 20 | 20 |
| (synced:e) | 24 | 53 | 32 | 24 | 8 | 22 | 13 | 13 |
| (synced:f) | 13 | 42 | 21 | 13 | 5 | 15 | 8 | 8 |
| (synced:g) | 2 | 31 | 10 | 2 | 2 | 2 | 2 | 2 |
| lost:a | - | - | - | - | - | - | - | - |
| lost:b | - | - | - | - | - | - | - | - |
| lost:c | - | - | - | - | - | - | 3 | - |
| lost:d | - | - | - | - | - | - | - | - |
| lost:e | - | - | - | - | - | - | - | - |
| lost:f | - | - | - | - | - | - | - | - |
| lost:g | - | - | - | - | - | - | - | - |
| mount-failed | - | - | - | - | - | - | - | - |


Each cell: how many crash points (prefixes of the block writes, in submission order) recovered to a tree with that shape.

ext4-ordered nest (natural):
  from entry 38: a=early b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 57: a=ok b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 71: a=ok b=ok c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 84: a=ok b=ok c=ok d=early e=early f=there g=there (g's file: src-g)
  from entry 100: a=ok b=ok c=ok d=ok e=early f=there g=there (g's file: src-g)
  from entry 114: a=ok b=ok c=ok d=ok e=ok f=there g=there (g's file: src-g)
  from entry 125: a=ok b=ok c=ok d=ok e=ok f=ok g=there (g's file: src-g)
  from entry 136: a=ok b=ok c=ok d=ok e=ok f=ok g=ok (g's file: g/dst)

ext4-writeback nest (natural):
  from entry 38: a=early b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 57: a=ok b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 71: a=ok b=ok c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 84: a=ok b=ok c=ok d=early e=early f=there g=there (g's file: src-g)
  from entry 100: a=ok b=ok c=ok d=ok e=early f=there g=there (g's file: src-g)
  from entry 114: a=ok b=ok c=ok d=ok e=ok f=there g=there (g's file: src-g)
  from entry 125: a=ok b=ok c=ok d=ok e=ok f=ok g=there (g's file: src-g)
  from entry 136: a=ok b=ok c=ok d=ok e=ok f=ok g=ok (g's file: g/dst)

ext4-nodelalloc nest (natural):
  from entry 38: a=early b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 57: a=ok b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 71: a=ok b=ok c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 86: a=ok b=ok c=ok d=early e=early f=there g=there (g's file: src-g)
  from entry 102: a=ok b=ok c=ok d=ok e=early f=there g=there (g's file: src-g)
  from entry 116: a=ok b=ok c=ok d=ok e=ok f=there g=there (g's file: src-g)
  from entry 127: a=ok b=ok c=ok d=ok e=ok f=ok g=there (g's file: src-g)
  from entry 138: a=ok b=ok c=ok d=ok e=ok f=ok g=ok (g's file: g/dst)

ext4-writeback-nodelalloc nest (natural):
  from entry 38: a=early b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 57: a=ok b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 71: a=ok b=ok c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 85: a=ok b=ok c=ok d=early e=early f=there g=there (g's file: src-g)
  from entry 101: a=ok b=ok c=ok d=ok e=early f=there g=there (g's file: src-g)
  from entry 115: a=ok b=ok c=ok d=ok e=ok f=there g=there (g's file: src-g)
  from entry 126: a=ok b=ok c=ok d=ok e=ok f=ok g=there (g's file: src-g)
  from entry 137: a=ok b=ok c=ok d=ok e=ok f=ok g=ok (g's file: g/dst)

xfs nest (natural):
  from entry 13: a=early b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 32: a=ok b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 36: a=ok b=ok c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 39: a=ok b=ok c=ok d=early e=early f=there g=there (g's file: src-g)
  from entry 43: a=ok b=ok c=ok d=ok e=early f=there g=there (g's file: src-g)
  from entry 46: a=ok b=ok c=ok d=ok e=ok f=there g=there (g's file: src-g)
  from entry 49: a=ok b=ok c=ok d=ok e=ok f=ok g=there (g's file: src-g)
  from entry 52: a=ok b=ok c=ok d=ok e=ok f=ok g=ok (g's file: g/dst)

btrfs nest (natural):
  from entry 45: a=early b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 60: a=ok b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 68: a=ok b=ok c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 75: a=ok b=ok c=ok d=early e=early f=there g=there (g's file: src-g)
  from entry 83: a=ok b=ok c=ok d=ok e=early f=there g=there (g's file: src-g)
  from entry 90: a=ok b=ok c=ok d=ok e=ok f=there g=there (g's file: src-g)
  from entry 97: a=ok b=ok c=ok d=ok e=ok f=ok g=there (g's file: src-g)
  from entry 110: a=ok b=ok c=ok d=ok e=ok f=ok g=ok (g's file: g/dst)

ext4-nojournal nest (natural):
  from entry 20: a=early b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 27: a=there b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 28: a=ok b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 34: a=ok b=there c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 35: a=ok b=ok c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 40: a=ok b=ok c=LOST d=early e=early f=there g=there (g's file: src-g)
  from entry 43: a=ok b=ok c=ok d=early e=early f=there g=there (g's file: src-g)
  from entry 47: a=ok b=ok c=ok d=there e=early f=there g=there (g's file: src-g)
  from entry 48: a=ok b=ok c=ok d=ok e=early f=there g=there (g's file: src-g)
  from entry 54: a=ok b=ok c=ok d=ok e=there f=there g=there (g's file: src-g)
  from entry 55: a=ok b=ok c=ok d=ok e=ok f=there g=there (g's file: src-g)
  from entry 60: a=ok b=ok c=ok d=ok e=ok f=ok g=there (g's file: src-g)
  from entry 65: a=ok b=ok c=ok d=ok e=ok f=ok g=there (g's file: g/dst)
  from entry 66: a=ok b=ok c=ok d=ok e=ok f=ok g=ok (g's file: g/dst)

ext2 nest (natural):
  from entry 20: a=early b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 27: a=there b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 28: a=ok b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 33: a=ok b=there c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 34: a=ok b=ok c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 38: a=ok b=ok c=there d=early e=early f=there g=there (g's file: src-g)
  from entry 39: a=ok b=ok c=ok d=early e=early f=there g=there (g's file: src-g)
  from entry 45: a=ok b=ok c=ok d=there e=early f=there g=there (g's file: src-g)
  from entry 46: a=ok b=ok c=ok d=ok e=early f=there g=there (g's file: src-g)
  from entry 52: a=ok b=ok c=ok d=ok e=there f=there g=there (g's file: src-g)
  from entry 53: a=ok b=ok c=ok d=ok e=ok f=there g=there (g's file: src-g)
  from entry 58: a=ok b=ok c=ok d=ok e=ok f=ok g=there (g's file: src-g)
  from entry 63: a=ok b=ok c=ok d=ok e=ok f=ok g=there (g's file: g/dst)
  from entry 64: a=ok b=ok c=ok d=ok e=ok f=ok g=ok (g's file: g/dst)
