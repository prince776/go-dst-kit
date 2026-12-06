kernel: 7.0.0-1018-aws
date: 2026-12-06

Workload pages:

| shape | ext4-ordered (natural) | ext4-ordered (range) | ext4-ordered (commit) | ext4-writeback (natural) | ext4-writeback (range) | ext4-writeback (commit) | ext4-nodelalloc (natural) | ext4-nodelalloc (range) | ext4-nodelalloc (commit) | ext4-writeback-nodelalloc (natural) | ext4-writeback-nodelalloc (range) | ext4-writeback-nodelalloc (commit) | xfs (natural) | xfs (range) | xfs (commit) | btrfs (natural) | btrfs (range) | btrfs (commit) | ext4-nojournal (natural) | ext4-nojournal (range) | ext4-nojournal (commit) | ext2 (natural) | ext2 (range) | ext2 (commit) |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| crash points checked | 44 | 56 | 53 | 44 | 56 | 57 | 44 | 63 | 54 | 44 | 54 | 57 | 17 | 27 | 24 | 22 | 34 | 28 | 22 | 36 | 13 | 2 | 2 | 5 |
| (some overwrites) | - | 9 | - | - | 9 | - | - | 9 | - | - | 38 | - | - | 9 | - | - | - | - | - | 17 | - | - | - | - |
| (some appends) | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| (names) | 1 | 1 | 43 | 1 | 1 | 47 | 1 | 17 | 41 | 1 | 1 | 45 | 1 | 1 | 11 | 1 | 1 | 1 | 16 | 20 | - | - | - | - |
| overwrite-reorder | - | 9 | - | - | 9 | - | - | 9 | - | - | 38 | - | - | 9 | - | - | - | - | - | 17 | - | - | - | - |
| append-hole | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | 10 | - | - | - | - |
| append-not-data | - | - | - | - | - | - | - | - | - | - | - | 32 | - | - | - | - | - | - | - | 13 | - | - | - | 2 |
| append-not-prefix | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | 10 | - | - | - | - |
| write-torn | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| dir-reorder | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| dir-rename-split | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| synced-lost | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | 3 | - | - | - | - |
| mount-failed | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |

Workload torn:

| shape | ext4-ordered (natural) | ext4-ordered (range) | ext4-ordered (commit) | ext4-writeback (natural) | ext4-writeback (range) | ext4-writeback (commit) | ext4-nodelalloc (natural) | ext4-nodelalloc (range) | ext4-nodelalloc (commit) | ext4-writeback-nodelalloc (natural) | ext4-writeback-nodelalloc (range) | ext4-writeback-nodelalloc (commit) | xfs (natural) | xfs (range) | xfs (commit) | btrfs (natural) | btrfs (range) | btrfs (commit) | ext4-nojournal (natural) | ext4-nojournal (range) | ext4-nojournal (commit) | ext2 (natural) | ext2 (range) | ext2 (commit) |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| crash points checked | 62 | 63 | 66 | 63 | 64 | 76 | 59 | 60 | 51 | 61 | 64 | 69 | 34 | 36 | 38 | 71 | 59 | 17 | 40 | 44 | 13 | 2 | 2 | 5 |
| torn-overwrite | 14 | 17 | 11 | 15 | 18 | 21 | 14 | 17 | - | 16 | 19 | 15 | 15 | 18 | 15 | - | - | - | 15 | 22 | - | - | - | - |
| torn-overwrite-not-prefix | - | 17 | - | - | 18 | - | - | 17 | - | - | 19 | - | - | 18 | - | - | - | - | - | 22 | - | - | - | - |
| torn-append | - | - | - | - | - | 20 | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| torn-append-not-data | - | - | - | - | - | 20 | - | - | - | - | - | 52 | - | - | - | - | - | - | - | 12 | - | - | - | - |
| torn-in-page | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| torn-append-mid-page | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| synced-lost | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| mount-failed | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |

Workload dirs:

| shape | ext4-ordered (natural) | ext4-ordered (commit) | ext4-writeback (natural) | ext4-writeback (commit) | ext4-nodelalloc (natural) | ext4-nodelalloc (commit) | ext4-writeback-nodelalloc (natural) | ext4-writeback-nodelalloc (commit) | xfs (natural) | xfs (commit) | btrfs (natural) | btrfs (commit) | ext4-nojournal (natural) | ext4-nojournal (commit) | ext2 (natural) | ext2 (commit) |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| crash points checked | 72 | 83 | 72 | 83 | 73 | 84 | 73 | 70 | 52 | 55 | 32 | 42 | 34 | 20 | 9 | 12 |
| dir-reorder | - | - | - | - | - | - | - | - | - | - | 10 | 10 | 12 | 16 | 5 | 8 |
| dir-reorder-fsync | - | - | - | - | - | - | - | - | - | - | 10 | 10 | 12 | 16 | 5 | 8 |
| dir-rename-split | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| dir-data-lost | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| synced-lost | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| mount-failed | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |

Workload nest:

| shape | ext4-ordered (natural) | ext4-writeback (natural) | ext4-nodelalloc (natural) | ext4-writeback-nodelalloc (natural) | xfs (natural) | btrfs (natural) | ext4-nojournal (natural) | ext2 (natural) |
|---|---|---|---|---|---|---|---|---|
| crash points checked | 101 | 100 | 103 | 101 | 41 | 67 | 48 | 46 |
| (synced:a) | 82 | 81 | 84 | 82 | 22 | 52 | 40 | 38 |
| (synced:b) | 67 | 67 | 69 | 67 | 18 | 44 | 33 | 32 |
| (synced:c) | 54 | 54 | 54 | 54 | 15 | 37 | 28 | 27 |
| (synced:d) | 38 | 38 | 38 | 38 | 11 | 29 | 20 | 20 |
| (synced:e) | 24 | 24 | 24 | 24 | 8 | 22 | 13 | 13 |
| (synced:f) | 13 | 13 | 13 | 13 | 5 | 15 | 8 | 8 |
| (synced:g) | 2 | 2 | 2 | 2 | 2 | 2 | 2 | 2 |
| lost:a | - | - | - | - | - | - | - | - |
| lost:b | - | - | - | - | - | - | - | - |
| lost:c | - | - | - | - | - | - | 3 | - |
| lost:d | - | - | - | - | - | - | - | - |
| lost:e | - | - | - | - | - | - | - | - |
| lost:f | - | - | - | - | - | - | - | - |
| lost:g | - | - | - | - | - | - | - | - |
| mount-failed | - | - | - | - | - | - | - | - |


Each cell: how many crash points (prefixes of the block writes, in submission order) recovered to a tree with that shape.
Rows in brackets say how far the crash points got, not shapes: a shape row means little where they are empty.
Not covered: a drive cache reordering or dropping writes between flushes.

The recovered trees, in crash-point order:

```

ext4-ordered pages (natural):
  from entry 48: ow=oooooooo ap=a tw=tttttttt names=
  from entry 79: ow=oABCDEFo ap=a tw=tttttttt names=
  from entry 81: ow=oABCDEFo ap=a tw=ttWWWttt names=
  from entry 91: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-ordered pages (range):
  from entry 47: ow=oooooooo ap=a tw=tttttttt names=
  from entry 49: ow=ooooooFo ap=a tw=tttttttt names=
  from entry 51: ow=ooooDoFo ap=a tw=tttttttt names=
  from entry 53: ow=ooBoDoFo ap=a tw=tttttttt names=
  from entry 55: ow=ooBoDEFo ap=a tw=tttttttt names=
  from entry 57: ow=oABoDEFo ap=a tw=tttttttt names=
  from entry 58: ow=oABCDEFo ap=a tw=tttttttt names=
  from entry 61: ow=oABCDEFo ap=a tw=ttWWWttt names=
  from entry 102: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-ordered pages (commit):
  from entry 47: ow=oooooooo ap=a tw=tttttttt names=
  from entry 57: ow=oooooooo ap=a tw=tttttttt names=r1,c2
  from entry 87: ow=oABCDEFo ap=a tw=tttttttt names=r1,c2
  from entry 89: ow=oABCDEFo ap=a tw=ttWWWttt names=r1,c2
  from entry 99: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-ordered torn (natural):
  from entry 304: big=t*1024 frag=f*16 grow=g huge=h
  from entry 306: big=W*1024 frag=f*16 grow=g huge=h
  from entry 307: big=W*1024 frag=Ff*15 grow=g huge=h
  from entry 308: big=W*1024 frag=F*2f*14 grow=g huge=h
  from entry 309: big=W*1024 frag=F*3f*13 grow=g huge=h
  from entry 310: big=W*1024 frag=F*4f*12 grow=g huge=h
  from entry 311: big=W*1024 frag=F*5f*11 grow=g huge=h
  from entry 312: big=W*1024 frag=F*7f*9 grow=g huge=h
  from entry 313: big=W*1024 frag=F*8f*8 grow=g huge=h
  from entry 314: big=W*1024 frag=F*9f*7 grow=g huge=h
  from entry 315: big=W*1024 frag=F*10f*6 grow=g huge=h
  from entry 316: big=W*1024 frag=F*11f*5 grow=g huge=h
  from entry 317: big=W*1024 frag=F*12f*4 grow=g huge=h
  from entry 318: big=W*1024 frag=F*13f*3 grow=g huge=h
  from entry 319: big=W*1024 frag=F*14f*2 grow=g huge=h
  from entry 320: big=W*1024 frag=F*15f grow=g huge=h
  from entry 321: big=W*1024 frag=F*16 grow=g huge=h
  from entry 365: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

ext4-ordered torn (range):
  from entry 300: big=t*1024 frag=f*16 grow=g huge=h
  from entry 302: big=t*512W*512 frag=f*16 grow=g huge=h
  from entry 305: big=t*512W*512 frag=Ff*15 grow=g huge=h
  from entry 306: big=t*512W*512 frag=F*4f*12 grow=g huge=h
  from entry 307: big=t*512W*512 frag=F*5f*11 grow=g huge=h
  from entry 308: big=t*512W*512 frag=F*6f*10 grow=g huge=h
  from entry 309: big=t*512W*512 frag=F*7f*9 grow=g huge=h
  from entry 310: big=t*512W*512 frag=F*8f*8 grow=g huge=h
  from entry 311: big=t*512W*512 frag=F*9f*7 grow=g huge=h
  from entry 312: big=t*512W*512 frag=F*10f*6 grow=g huge=h
  from entry 313: big=t*512W*512 frag=F*11f*5 grow=g huge=h
  from entry 314: big=t*512W*512 frag=F*12f*4 grow=g huge=h
  from entry 315: big=t*512W*512 frag=F*13f*3 grow=g huge=h
  from entry 316: big=t*512W*512 frag=F*14f*2 grow=g huge=h
  from entry 317: big=t*512W*512 frag=F*15f grow=g huge=h
  from entry 318: big=t*512W*512 frag=F*16 grow=g huge=h
  from entry 319: big=W*1024 frag=F*16 grow=g huge=h
  from entry 362: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

ext4-ordered torn (commit):
  from entry 303: big=t*1024 frag=f*16 grow=g huge=h
  from entry 340: big=W*1024 frag=f*16 grow=g huge=h
  from entry 341: big=W*1024 frag=F*2f*14 grow=g huge=h
  from entry 342: big=W*1024 frag=F*4f*12 grow=g huge=h
  from entry 343: big=W*1024 frag=F*5f*11 grow=g huge=h
  from entry 344: big=W*1024 frag=F*6f*10 grow=g huge=h
  from entry 345: big=W*1024 frag=F*7f*9 grow=g huge=h
  from entry 346: big=W*1024 frag=F*8f*8 grow=g huge=h
  from entry 347: big=W*1024 frag=F*9f*7 grow=g huge=h
  from entry 348: big=W*1024 frag=F*10f*6 grow=g huge=h
  from entry 349: big=W*1024 frag=F*12f*4 grow=g huge=h
  from entry 350: big=W*1024 frag=F*13f*3 grow=g huge=h
  from entry 351: big=W*1024 frag=F*14f*2 grow=g huge=h
  from entry 352: big=W*1024 frag=F*16 grow=g huge=h
  from entry 368: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

ext4-ordered dirs (natural):
  from entry 55: . . . . . . . | 
  from entry 67: x y . . . . . | d1/x:0 d2/y:100
  from entry 79: x y z sub mv w . | d2/y:100 d3/z:0 d3/x2:0 d1/w:0
  from entry 126: x y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100

ext4-ordered dirs (commit):
  from entry 55: . . . . . . . | 
  from entry 67: x y . . . . . | d1/x:0 d2/y:100
  from entry 79: x y z sub mv w . | d2/y:100 d3/z:0 d3/x2:0 d1/w:0
  from entry 89: x y z sub mv w v | d2/y:100 d3/z:0 d3/x2:0 d1/w:0 d2/v:0
  from entry 137: x y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100

ext4-ordered nest (natural):
  from entry 38: a=early b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 57: a=ok b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 72: a=ok b=ok c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 85: a=ok b=ok c=ok d=early e=early f=there g=there (g's file: src-g)
  from entry 101: a=ok b=ok c=ok d=ok e=early f=there g=there (g's file: src-g)
  from entry 115: a=ok b=ok c=ok d=ok e=ok f=there g=there (g's file: src-g)
  from entry 126: a=ok b=ok c=ok d=ok e=ok f=ok g=there (g's file: src-g)
  from entry 137: a=ok b=ok c=ok d=ok e=ok f=ok g=ok (g's file: g/dst)

ext4-writeback pages (natural):
  from entry 48: ow=oooooooo ap=a tw=tttttttt names=
  from entry 50: ow=oABCDEFo ap=a tw=tttttttt names=
  from entry 52: ow=oABCDEFo ap=a tw=ttWWWttt names=
  from entry 91: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-writeback pages (range):
  from entry 47: ow=oooooooo ap=a tw=tttttttt names=
  from entry 49: ow=ooooooFo ap=a tw=tttttttt names=
  from entry 51: ow=ooooDoFo ap=a tw=tttttttt names=
  from entry 53: ow=ooBoDoFo ap=a tw=tttttttt names=
  from entry 55: ow=ooBoDEFo ap=a tw=tttttttt names=
  from entry 57: ow=oABoDEFo ap=a tw=tttttttt names=
  from entry 58: ow=oABCDEFo ap=a tw=tttttttt names=
  from entry 61: ow=oABCDEFo ap=a tw=ttWWWttt names=
  from entry 102: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-writeback pages (commit):
  from entry 47: ow=oooooooo ap=a tw=tttttttt names=
  from entry 57: ow=oooooooo ap=a tw=tttttttt names=r1,c2
  from entry 91: ow=oABCDEFo ap=a tw=tttttttt names=r1,c2
  from entry 93: ow=oABCDEFo ap=a tw=ttWWWttt names=r1,c2
  from entry 103: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-writeback torn (natural):
  from entry 303: big=t*1024 frag=f*16 grow=g huge=h
  from entry 305: big=W*1024 frag=f*16 grow=g huge=h
  from entry 306: big=W*1024 frag=Ff*15 grow=g huge=h
  from entry 307: big=W*1024 frag=F*2f*14 grow=g huge=h
  from entry 308: big=W*1024 frag=F*3f*13 grow=g huge=h
  from entry 309: big=W*1024 frag=F*4f*12 grow=g huge=h
  from entry 310: big=W*1024 frag=F*5f*11 grow=g huge=h
  from entry 311: big=W*1024 frag=F*6f*10 grow=g huge=h
  from entry 312: big=W*1024 frag=F*7f*9 grow=g huge=h
  from entry 313: big=W*1024 frag=F*8f*8 grow=g huge=h
  from entry 314: big=W*1024 frag=F*9f*7 grow=g huge=h
  from entry 315: big=W*1024 frag=F*10f*6 grow=g huge=h
  from entry 316: big=W*1024 frag=F*11f*5 grow=g huge=h
  from entry 317: big=W*1024 frag=F*12f*4 grow=g huge=h
  from entry 318: big=W*1024 frag=F*13f*3 grow=g huge=h
  from entry 319: big=W*1024 frag=F*14f*2 grow=g huge=h
  from entry 320: big=W*1024 frag=F*15f grow=g huge=h
  from entry 321: big=W*1024 frag=F*16 grow=g huge=h
  from entry 365: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

ext4-writeback torn (range):
  from entry 303: big=t*1024 frag=f*16 grow=g huge=h
  from entry 305: big=t*512W*512 frag=f*16 grow=g huge=h
  from entry 308: big=t*512W*512 frag=Ff*15 grow=g huge=h
  from entry 309: big=t*512W*512 frag=F*2f*14 grow=g huge=h
  from entry 310: big=t*512W*512 frag=F*4f*12 grow=g huge=h
  from entry 311: big=t*512W*512 frag=F*5f*11 grow=g huge=h
  from entry 312: big=t*512W*512 frag=F*6f*10 grow=g huge=h
  from entry 313: big=t*512W*512 frag=F*7f*9 grow=g huge=h
  from entry 314: big=t*512W*512 frag=F*8f*8 grow=g huge=h
  from entry 315: big=t*512W*512 frag=F*9f*7 grow=g huge=h
  from entry 316: big=t*512W*512 frag=F*10f*6 grow=g huge=h
  from entry 317: big=t*512W*512 frag=F*11f*5 grow=g huge=h
  from entry 318: big=t*512W*512 frag=F*12f*4 grow=g huge=h
  from entry 319: big=t*512W*512 frag=F*13f*3 grow=g huge=h
  from entry 320: big=t*512W*512 frag=F*14f*2 grow=g huge=h
  from entry 321: big=t*512W*512 frag=F*15f grow=g huge=h
  from entry 322: big=t*512W*512 frag=F*16 grow=g huge=h
  from entry 323: big=W*1024 frag=F*16 grow=g huge=h
  from entry 366: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

ext4-writeback torn (commit):
  from entry 306: big=t*1024 frag=f*16 grow=g huge=h
  from entry 343: big=W*1024 frag=f*16 grow=g huge=h
  from entry 344: big=W*1024 frag=Ff*15 grow=g huge=h
  from entry 345: big=W*1024 frag=F*2f*14 grow=g huge=h
  from entry 346: big=W*1024 frag=F*3f*13 grow=g huge=h
  from entry 347: big=W*1024 frag=F*4f*12 grow=g huge=h
  from entry 348: big=W*1024 frag=F*5f*11 grow=g huge=h
  from entry 349: big=W*1024 frag=F*6f*10 grow=g huge=h
  from entry 350: big=W*1024 frag=F*7f*9 grow=g huge=h
  from entry 351: big=W*1024 frag=F*8f*8 grow=g huge=h
  from entry 352: big=W*1024 frag=F*9f*7 grow=g huge=h
  from entry 353: big=W*1024 frag=F*10f*6 grow=g huge=h
  from entry 354: big=W*1024 frag=F*11f*5 grow=g huge=h
  from entry 355: big=W*1024 frag=F*12f*4 grow=g huge=h
  from entry 361: big=W*1024 frag=F*12f*4 grow=g0*511 huge=h
  from entry 362: big=W*1024 frag=F*13f*3 grow=g0*511 huge=h
  from entry 363: big=W*1024 frag=F*14f*2 grow=g0*511 huge=h
  from entry 364: big=W*1024 frag=F*15f grow=g0*511 huge=h
  from entry 365: big=W*1024 frag=F*16 grow=g0*511 huge=h
  from entry 381: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

ext4-writeback dirs (natural):
  from entry 55: . . . . . . . | 
  from entry 67: x y . . . . . | d1/x:0 d2/y:100
  from entry 79: x y z sub mv w . | d2/y:100 d3/z:0 d3/x2:0 d1/w:0
  from entry 126: x y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100

ext4-writeback dirs (commit):
  from entry 55: . . . . . . . | 
  from entry 67: x y . . . . . | d1/x:0 d2/y:100
  from entry 79: x y z sub mv w . | d2/y:100 d3/z:0 d3/x2:0 d1/w:0
  from entry 89: x y z sub mv w v | d2/y:100 d3/z:0 d3/x2:0 d1/w:0 d2/v:0
  from entry 137: x y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100

ext4-writeback nest (natural):
  from entry 38: a=early b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 57: a=ok b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 71: a=ok b=ok c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 84: a=ok b=ok c=ok d=early e=early f=there g=there (g's file: src-g)
  from entry 100: a=ok b=ok c=ok d=ok e=early f=there g=there (g's file: src-g)
  from entry 114: a=ok b=ok c=ok d=ok e=ok f=there g=there (g's file: src-g)
  from entry 125: a=ok b=ok c=ok d=ok e=ok f=ok g=there (g's file: src-g)
  from entry 136: a=ok b=ok c=ok d=ok e=ok f=ok g=ok (g's file: g/dst)

ext4-nodelalloc pages (natural):
  from entry 48: ow=oooooooo ap=a tw=tttttttt names=
  from entry 79: ow=oABCDEFo ap=a tw=tttttttt names=
  from entry 81: ow=oABCDEFo ap=a tw=ttWWWttt names=
  from entry 91: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-nodelalloc pages (range):
  from entry 47: ow=oooooooo ap=a tw=tttttttt names=
  from entry 49: ow=ooooooFo ap=a tw=tttttttt names=
  from entry 51: ow=ooooDoFo ap=a tw=tttttttt names=
  from entry 53: ow=ooBoDoFo ap=a tw=tttttttt names=
  from entry 55: ow=ooBoDEFo ap=a tw=tttttttt names=
  from entry 57: ow=oABoDEFo ap=a tw=tttttttt names=
  from entry 58: ow=oABCDEFo ap=a tw=tttttttt names=
  from entry 61: ow=oABCDEFo ap=a tw=ttWWWttt names=
  from entry 93: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-nodelalloc pages (commit):
  from entry 48: ow=oooooooo ap=a tw=tttttttt names=
  from entry 61: ow=oooooooo ap=aABCDEF tw=tttttttt names=r1,c2
  from entry 91: ow=oABCDEFo ap=aABCDEF tw=tttttttt names=r1,c2
  from entry 92: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-nodelalloc torn (natural):
  from entry 303: big=t*1024 frag=f*16 grow=g huge=h
  from entry 305: big=W*16t*1008 frag=f*16 grow=g huge=h
  from entry 306: big=W*1024 frag=f*16 grow=g huge=h
  from entry 307: big=W*1024 frag=Ff*15 grow=g huge=h
  from entry 308: big=W*1024 frag=F*2f*14 grow=g huge=h
  from entry 309: big=W*1024 frag=F*4f*12 grow=g huge=h
  from entry 310: big=W*1024 frag=F*5f*11 grow=g huge=h
  from entry 311: big=W*1024 frag=F*6f*10 grow=g huge=h
  from entry 312: big=W*1024 frag=F*8f*8 grow=g huge=h
  from entry 313: big=W*1024 frag=F*9f*7 grow=g huge=h
  from entry 314: big=W*1024 frag=F*10f*6 grow=g huge=h
  from entry 315: big=W*1024 frag=F*11f*5 grow=g huge=h
  from entry 316: big=W*1024 frag=F*12f*4 grow=g huge=h
  from entry 317: big=W*1024 frag=F*13f*3 grow=g huge=h
  from entry 318: big=W*1024 frag=F*14f*2 grow=g huge=h
  from entry 319: big=W*1024 frag=F*15f grow=g huge=h
  from entry 320: big=W*1024 frag=F*16 grow=g huge=h
  from entry 361: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

ext4-nodelalloc torn (range):
  from entry 303: big=t*1024 frag=f*16 grow=g huge=h
  from entry 305: big=t*512W*512 frag=f*16 grow=g huge=h
  from entry 307: big=t*512W*512 frag=F*2f*14 grow=g huge=h
  from entry 308: big=t*512W*512 frag=F*3f*13 grow=g huge=h
  from entry 309: big=t*512W*512 frag=F*4f*12 grow=g huge=h
  from entry 310: big=t*512W*512 frag=F*5f*11 grow=g huge=h
  from entry 311: big=t*512W*512 frag=F*6f*10 grow=g huge=h
  from entry 312: big=t*512W*512 frag=F*7f*9 grow=g huge=h
  from entry 313: big=t*512W*512 frag=F*8f*8 grow=g huge=h
  from entry 314: big=t*512W*512 frag=F*10f*6 grow=g huge=h
  from entry 315: big=t*512W*512 frag=F*11f*5 grow=g huge=h
  from entry 316: big=t*512W*512 frag=F*12f*4 grow=g huge=h
  from entry 317: big=t*512W*512 frag=F*13f*3 grow=g huge=h
  from entry 318: big=t*512W*512 frag=F*14f*2 grow=g huge=h
  from entry 319: big=t*512W*512 frag=F*15f grow=g huge=h
  from entry 320: big=t*512W*512 frag=F*16 grow=g huge=h
  from entry 321: big=W*16t*496W*512 frag=F*16 grow=g huge=h
  from entry 322: big=W*1024 frag=F*16 grow=g huge=h
  from entry 362: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

ext4-nodelalloc torn (commit):
  from entry 306: big=t*1024 frag=f*16 grow=g huge=h
  from entry 323: big=t*1024 frag=f*16 grow=gG*512 huge=hH*12288

ext4-nodelalloc dirs (natural):
  from entry 55: . . . . . . . | 
  from entry 68: x y . . . . . | d1/x:100 d2/y:100
  from entry 83: x y z sub mv w . | d2/y:100 d3/z:100 d3/x2:100 d1/w:100
  from entry 127: x y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100

ext4-nodelalloc dirs (commit):
  from entry 55: . . . . . . . | 
  from entry 68: x y . . . . . | d1/x:100 d2/y:100
  from entry 83: x y z sub mv w . | d2/y:100 d3/z:100 d3/x2:100 d1/w:100
  from entry 95: x y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100

ext4-nodelalloc nest (natural):
  from entry 39: a=early b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 58: a=ok b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 73: a=ok b=ok c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 88: a=ok b=ok c=ok d=early e=early f=there g=there (g's file: src-g)
  from entry 104: a=ok b=ok c=ok d=ok e=early f=there g=there (g's file: src-g)
  from entry 118: a=ok b=ok c=ok d=ok e=ok f=there g=there (g's file: src-g)
  from entry 129: a=ok b=ok c=ok d=ok e=ok f=ok g=there (g's file: src-g)
  from entry 140: a=ok b=ok c=ok d=ok e=ok f=ok g=ok (g's file: g/dst)

ext4-writeback-nodelalloc pages (natural):
  from entry 48: ow=oooooooo ap=a tw=tttttttt names=
  from entry 50: ow=oABCDEFo ap=a tw=tttttttt names=
  from entry 52: ow=oABCDEFo ap=a tw=ttWWWttt names=
  from entry 91: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-writeback-nodelalloc pages (range):
  from entry 48: ow=oooooooo ap=a tw=tttttttt names=
  from entry 50: ow=ooooooFo ap=a tw=tttttttt names=
  from entry 52: ow=ooooDoFo ap=a tw=tttttttt names=
  from entry 54: ow=ooBoDoFo ap=a tw=tttttttt names=
  from entry 85: ow=ooBoDEFo ap=a tw=tttttttt names=
  from entry 87: ow=oABoDEFo ap=a tw=tttttttt names=
  from entry 88: ow=oABCDEFo ap=a tw=tttttttt names=
  from entry 91: ow=oABCDEFo ap=a tw=ttWWWttt names=
  from entry 101: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-writeback-nodelalloc pages (commit):
  from entry 47: ow=oooooooo ap=a tw=tttttttt names=
  from entry 59: ow=oooooooo ap=a000000 tw=tttttttt names=r1,c2
  from entry 89: ow=oABCDEFo ap=a000000 tw=tttttttt names=r1,c2
  from entry 90: ow=oABCDEFo ap=aA00000 tw=tttttttt names=r1,c2
  from entry 91: ow=oABCDEFo ap=aABCDEF tw=tttttttt names=r1,c2
  from entry 92: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-writeback-nodelalloc torn (natural):
  from entry 306: big=t*1024 frag=f*16 grow=g huge=h
  from entry 308: big=W*16t*1008 frag=f*16 grow=g huge=h
  from entry 309: big=W*1024 frag=f*16 grow=g huge=h
  from entry 310: big=W*1024 frag=Ff*15 grow=g huge=h
  from entry 311: big=W*1024 frag=F*2f*14 grow=g huge=h
  from entry 312: big=W*1024 frag=F*3f*13 grow=g huge=h
  from entry 313: big=W*1024 frag=F*4f*12 grow=g huge=h
  from entry 314: big=W*1024 frag=F*5f*11 grow=g huge=h
  from entry 315: big=W*1024 frag=F*6f*10 grow=g huge=h
  from entry 316: big=W*1024 frag=F*7f*9 grow=g huge=h
  from entry 317: big=W*1024 frag=F*8f*8 grow=g huge=h
  from entry 318: big=W*1024 frag=F*9f*7 grow=g huge=h
  from entry 319: big=W*1024 frag=F*10f*6 grow=g huge=h
  from entry 320: big=W*1024 frag=F*11f*5 grow=g huge=h
  from entry 321: big=W*1024 frag=F*12f*4 grow=g huge=h
  from entry 322: big=W*1024 frag=F*13f*3 grow=g huge=h
  from entry 323: big=W*1024 frag=F*14f*2 grow=g huge=h
  from entry 324: big=W*1024 frag=F*15f grow=g huge=h
  from entry 325: big=W*1024 frag=F*16 grow=g huge=h
  from entry 366: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

ext4-writeback-nodelalloc torn (range):
  from entry 306: big=t*1024 frag=f*16 grow=g huge=h
  from entry 308: big=t*512W*512 frag=f*16 grow=g huge=h
  from entry 310: big=t*512W*512 frag=Ff*15 grow=g huge=h
  from entry 311: big=t*512W*512 frag=F*2f*14 grow=g huge=h
  from entry 312: big=t*512W*512 frag=F*3f*13 grow=g huge=h
  from entry 313: big=t*512W*512 frag=F*4f*12 grow=g huge=h
  from entry 314: big=t*512W*512 frag=F*5f*11 grow=g huge=h
  from entry 315: big=t*512W*512 frag=F*6f*10 grow=g huge=h
  from entry 316: big=t*512W*512 frag=F*7f*9 grow=g huge=h
  from entry 317: big=t*512W*512 frag=F*8f*8 grow=g huge=h
  from entry 318: big=t*512W*512 frag=F*9f*7 grow=g huge=h
  from entry 319: big=t*512W*512 frag=F*10f*6 grow=g huge=h
  from entry 320: big=t*512W*512 frag=F*11f*5 grow=g huge=h
  from entry 321: big=t*512W*512 frag=F*12f*4 grow=g huge=h
  from entry 322: big=t*512W*512 frag=F*13f*3 grow=g huge=h
  from entry 323: big=t*512W*512 frag=F*14f*2 grow=g huge=h
  from entry 324: big=t*512W*512 frag=F*15f grow=g huge=h
  from entry 325: big=t*512W*512 frag=F*16 grow=g huge=h
  from entry 326: big=W*16t*496W*512 frag=F*16 grow=g huge=h
  from entry 327: big=W*1024 frag=F*16 grow=g huge=h
  from entry 369: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

ext4-writeback-nodelalloc torn (commit):
  from entry 304: big=t*1024 frag=f*16 grow=g huge=h
  from entry 313: big=t*1024 frag=f*16 grow=g0*512 huge=h0*12288
  from entry 343: big=W*16t*1008 frag=f*16 grow=g0*512 huge=h0*12288
  from entry 344: big=W*1024 frag=f*16 grow=g0*512 huge=h0*12288
  from entry 345: big=W*1024 frag=Ff*15 grow=g0*512 huge=h0*12288
  from entry 346: big=W*1024 frag=F*2f*14 grow=g0*512 huge=h0*12288
  from entry 347: big=W*1024 frag=F*3f*13 grow=g0*512 huge=h0*12288
  from entry 348: big=W*1024 frag=F*4f*12 grow=g0*512 huge=h0*12288
  from entry 349: big=W*1024 frag=F*5f*11 grow=g0*512 huge=h0*12288
  from entry 350: big=W*1024 frag=F*6f*10 grow=g0*512 huge=h0*12288
  from entry 351: big=W*1024 frag=F*7f*9 grow=g0*512 huge=h0*12288
  from entry 352: big=W*1024 frag=F*8f*8 grow=g0*512 huge=h0*12288
  from entry 353: big=W*1024 frag=F*10f*6 grow=g0*512 huge=h0*12288
  from entry 354: big=W*1024 frag=F*11f*5 grow=g0*512 huge=h0*12288
  from entry 355: big=W*1024 frag=F*12f*4 grow=g0*512 huge=h0*12288
  from entry 356: big=W*1024 frag=F*13f*3 grow=g0*512 huge=h0*12288
  from entry 357: big=W*1024 frag=F*14f*2 grow=g0*512 huge=h0*12288
  from entry 358: big=W*1024 frag=F*15f grow=g0*512 huge=h0*12288
  from entry 359: big=W*1024 frag=F*16 grow=g0*512 huge=h0*12288
  from entry 360: big=W*1024 frag=F*16 grow=gG*150*497 huge=h0*12288
  from entry 361: big=W*1024 frag=F*16 grow=gG*2550*257 huge=h0*12288
  from entry 362: big=W*1024 frag=F*16 grow=gG*512 huge=h0*12288
  from entry 363: big=W*1024 frag=F*16 grow=gG*512 huge=hH*150*12273
  from entry 364: big=W*1024 frag=F*16 grow=gG*512 huge=hH*1270*12161
  from entry 365: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

ext4-writeback-nodelalloc dirs (natural):
  from entry 55: . . . . . . . | 
  from entry 67: x y . . . . . | d1/x:100 d2/y:100
  from entry 80: x y z sub mv w . | d2/y:100 d3/z:100 d3/x2:100 d1/w:100
  from entry 127: x y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100

ext4-writeback-nodelalloc dirs (commit):
  from entry 55: . . . . . . . | 
  from entry 67: x y . . . . . | d1/x:100 d2/y:100
  from entry 80: x y z sub mv w . | d2/y:100 d3/z:100 d3/x2:100 d1/w:100
  from entry 91: x y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100

ext4-writeback-nodelalloc nest (natural):
  from entry 38: a=early b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 57: a=ok b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 72: a=ok b=ok c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 85: a=ok b=ok c=ok d=early e=early f=there g=there (g's file: src-g)
  from entry 101: a=ok b=ok c=ok d=ok e=early f=there g=there (g's file: src-g)
  from entry 115: a=ok b=ok c=ok d=ok e=ok f=there g=there (g's file: src-g)
  from entry 126: a=ok b=ok c=ok d=ok e=ok f=ok g=there (g's file: src-g)
  from entry 137: a=ok b=ok c=ok d=ok e=ok f=ok g=ok (g's file: g/dst)

xfs pages (natural):
  from entry 16: ow=oooooooo ap=a tw=tttttttt names=
  from entry 27: ow=oABCDEFo ap=a tw=tttttttt names=
  from entry 29: ow=oABCDEFo ap=a tw=ttWWWttt names=
  from entry 32: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

xfs pages (range):
  from entry 16: ow=oooooooo ap=a tw=tttttttt names=
  from entry 27: ow=ooooooFo ap=a tw=tttttttt names=
  from entry 29: ow=ooooDoFo ap=a tw=tttttttt names=
  from entry 31: ow=ooBoDoFo ap=a tw=tttttttt names=
  from entry 33: ow=ooBoDEFo ap=a tw=tttttttt names=
  from entry 35: ow=oABoDEFo ap=a tw=tttttttt names=
  from entry 36: ow=oABCDEFo ap=a tw=tttttttt names=
  from entry 39: ow=oABCDEFo ap=a tw=ttWWWttt names=
  from entry 42: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

xfs pages (commit):
  from entry 16: ow=oooooooo ap=a tw=tttttttt names=
  from entry 29: ow=oooooooo ap=a tw=tttttttt names=r1,c2
  from entry 34: ow=oABCDEFo ap=a tw=tttttttt names=r1,c2
  from entry 36: ow=oABCDEFo ap=a tw=ttWWWttt names=r1,c2
  from entry 39: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

xfs torn (natural):
  from entry 112: big=t*1024 frag=f*16 grow=g huge=h
  from entry 125: big=W*1024 frag=f*16 grow=g huge=h
  from entry 126: big=W*1024 frag=Ff*15 grow=g huge=h
  from entry 127: big=W*1024 frag=F*2f*14 grow=g huge=h
  from entry 128: big=W*1024 frag=F*3f*13 grow=g huge=h
  from entry 129: big=W*1024 frag=F*4f*12 grow=g huge=h
  from entry 130: big=W*1024 frag=F*5f*11 grow=g huge=h
  from entry 131: big=W*1024 frag=F*6f*10 grow=g huge=h
  from entry 132: big=W*1024 frag=F*7f*9 grow=g huge=h
  from entry 133: big=W*1024 frag=F*8f*8 grow=g huge=h
  from entry 134: big=W*1024 frag=F*9f*7 grow=g huge=h
  from entry 135: big=W*1024 frag=F*10f*6 grow=g huge=h
  from entry 136: big=W*1024 frag=F*11f*5 grow=g huge=h
  from entry 137: big=W*1024 frag=F*12f*4 grow=g huge=h
  from entry 138: big=W*1024 frag=F*13f*3 grow=g huge=h
  from entry 139: big=W*1024 frag=F*14f*2 grow=g huge=h
  from entry 140: big=W*1024 frag=F*15f grow=g huge=h
  from entry 141: big=W*1024 frag=F*16 grow=g huge=h
  from entry 145: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

xfs torn (range):
  from entry 112: big=t*1024 frag=f*16 grow=g huge=h
  from entry 125: big=t*512W*512 frag=f*16 grow=g huge=h
  from entry 127: big=t*512W*512 frag=f*8Ff*7 grow=g huge=h
  from entry 128: big=t*512W*512 frag=f*8F*2f*6 grow=g huge=h
  from entry 129: big=t*512W*512 frag=f*8F*3f*5 grow=g huge=h
  from entry 130: big=t*512W*512 frag=f*8F*4f*4 grow=g huge=h
  from entry 131: big=t*512W*512 frag=f*8F*5f*3 grow=g huge=h
  from entry 132: big=t*512W*512 frag=f*8F*6f*2 grow=g huge=h
  from entry 133: big=t*512W*512 frag=f*8F*7f grow=g huge=h
  from entry 134: big=t*512W*512 frag=f*8F*8 grow=g huge=h
  from entry 135: big=W*1024 frag=f*8F*8 grow=g huge=h
  from entry 136: big=W*1024 frag=Ff*7F*8 grow=g huge=h
  from entry 137: big=W*1024 frag=F*2f*6F*8 grow=g huge=h
  from entry 138: big=W*1024 frag=F*3f*5F*8 grow=g huge=h
  from entry 139: big=W*1024 frag=F*4f*4F*8 grow=g huge=h
  from entry 140: big=W*1024 frag=F*5f*3F*8 grow=g huge=h
  from entry 141: big=W*1024 frag=F*6f*2F*8 grow=g huge=h
  from entry 142: big=W*1024 frag=F*7fF*8 grow=g huge=h
  from entry 143: big=W*1024 frag=F*16 grow=g huge=h
  from entry 147: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

xfs torn (commit):
  from entry 112: big=t*1024 frag=f*16 grow=g huge=h
  from entry 129: big=W*1024 frag=f*16 grow=g huge=h
  from entry 130: big=W*1024 frag=Ff*15 grow=g huge=h
  from entry 131: big=W*1024 frag=F*2f*14 grow=g huge=h
  from entry 132: big=W*1024 frag=F*3f*13 grow=g huge=h
  from entry 133: big=W*1024 frag=F*4f*12 grow=g huge=h
  from entry 134: big=W*1024 frag=F*5f*11 grow=g huge=h
  from entry 135: big=W*1024 frag=F*6f*10 grow=g huge=h
  from entry 136: big=W*1024 frag=F*7f*9 grow=g huge=h
  from entry 137: big=W*1024 frag=F*8f*8 grow=g huge=h
  from entry 138: big=W*1024 frag=F*9f*7 grow=g huge=h
  from entry 139: big=W*1024 frag=F*10f*6 grow=g huge=h
  from entry 140: big=W*1024 frag=F*11f*5 grow=g huge=h
  from entry 141: big=W*1024 frag=F*12f*4 grow=g huge=h
  from entry 142: big=W*1024 frag=F*13f*3 grow=g huge=h
  from entry 143: big=W*1024 frag=F*14f*2 grow=g huge=h
  from entry 144: big=W*1024 frag=F*15f grow=g huge=h
  from entry 145: big=W*1024 frag=F*16 grow=g huge=h
  from entry 149: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

xfs dirs (natural):
  from entry 13: . . . . . . . | 
  from entry 44: x y . . . . . | d1/x:0 d2/y:100
  from entry 58: x y z sub mv w . | d2/y:100 d3/z:0 d3/x2:0 d1/w:0
  from entry 64: x y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100

xfs dirs (commit):
  from entry 13: . . . . . . . | 
  from entry 44: x y . . . . . | d1/x:0 d2/y:100
  from entry 58: x y z sub mv w . | d2/y:100 d3/z:0 d3/x2:0 d1/w:0
  from entry 61: x y z sub mv w v | d2/y:100 d3/z:0 d3/x2:0 d1/w:0 d2/v:0
  from entry 67: x y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100

xfs nest (natural):
  from entry 13: a=early b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 32: a=ok b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 36: a=ok b=ok c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 39: a=ok b=ok c=ok d=early e=early f=there g=there (g's file: src-g)
  from entry 43: a=ok b=ok c=ok d=ok e=early f=there g=there (g's file: src-g)
  from entry 46: a=ok b=ok c=ok d=ok e=ok f=there g=there (g's file: src-g)
  from entry 49: a=ok b=ok c=ok d=ok e=ok f=ok g=there (g's file: src-g)
  from entry 52: a=ok b=ok c=ok d=ok e=ok f=ok g=ok (g's file: g/dst)

btrfs pages (natural):
  from entry 49: ow=oooooooo ap=a tw=tttttttt names=
  from entry 70: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

btrfs pages (range):
  from entry 49: ow=oooooooo ap=a tw=tttttttt names=
  from entry 82: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

btrfs pages (commit):
  from entry 49: ow=oooooooo ap=a tw=tttttttt names=
  from entry 76: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

btrfs torn (natural):
  from entry 285: big=t*1024 frag=f*16 grow=g huge=h
  from entry 355: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

btrfs torn (range):
  from entry 285: big=t*1024 frag=f*16 grow=g huge=h
  from entry 343: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

btrfs torn (commit):
  from entry 285: big=t*1024 frag=f*16 grow=g huge=h

btrfs dirs (natural):
  from entry 44: . . . . . . . | 
  from entry 52: . y . . . . . | d2/y:100
  from entry 62: x y z sub mv w . | d2/y:100 d3/z:0 d3/x2:0 d1/w:0
  from entry 75: x y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100

btrfs dirs (commit):
  from entry 44: . . . . . . . | 
  from entry 52: . y . . . . . | d2/y:100
  from entry 62: x y z sub mv w . | d2/y:100 d3/z:0 d3/x2:0 d1/w:0
  from entry 85: x y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100

btrfs nest (natural):
  from entry 43: a=early b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 58: a=ok b=early c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 66: a=ok b=ok c=early d=early e=early f=there g=there (g's file: src-g)
  from entry 73: a=ok b=ok c=ok d=early e=early f=there g=there (g's file: src-g)
  from entry 81: a=ok b=ok c=ok d=ok e=early f=there g=there (g's file: src-g)
  from entry 88: a=ok b=ok c=ok d=ok e=ok f=there g=there (g's file: src-g)
  from entry 95: a=ok b=ok c=ok d=ok e=ok f=ok g=there (g's file: src-g)
  from entry 108: a=ok b=ok c=ok d=ok e=ok f=ok g=ok (g's file: g/dst)

ext4-nojournal pages (natural):
  from entry 25: ow=oooooooo ap=a tw=tttttttt names=
  from entry 31: ow=oooooooo ap=a tw=tttttttt names=r1,c2
  from entry 32: ow=oABCDEFo ap=a tw=tttttttt names=r1,c2
  from entry 34: ow=oABCDEFo ap=a tw=ttWWWttt names=r1,c2
  from entry 38: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-nojournal pages (range):
  from entry 25: ow=oooooooo ap=a tw=tttttttt names=
  from entry 27: ow=ooooooFo ap=a tw=tttttttt names=
  from entry 29: ow=ooooDoFo ap=a tw=tttttttt names=
  from entry 31: ow=ooBoDoFo ap=a tw=tttttttt names=
  from entry 33: ow=ooBoDEFo ap=a tw=tttttttt names=
  from entry 39: ow=ooBoDEFo ap=0000000 tw=tttttttt names=
  from entry 41: ow=ooBoDEFo ap=0000000 tw=tttttttt names=r1,c2
  from entry 42: ow=ooBoDEFo ap=a0B0DEF tw=tttttttt names=r1,c2
  from entry 43: ow=oABoDEFo ap=a0B0DEF tw=tttttttt names=r1,c2
  from entry 44: ow=oABCDEFo ap=a0B0DEF tw=tttttttt names=r1,c2
  from entry 47: ow=oABCDEFo ap=a0B0DEF tw=ttWWWttt names=r1,c2
  from entry 52: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-nojournal pages (commit):
  from entry 25: ow=oooooooo ap=a tw=tttttttt names=

ext4-nojournal torn (natural):
  from entry 148: big=t*1024 frag=f*16 grow=g huge=h
  from entry 151: big=W*1024 frag=f*16 grow=g huge=h
  from entry 152: big=W*1024 frag=Ff*15 grow=g huge=h
  from entry 153: big=W*1024 frag=F*2f*14 grow=g huge=h
  from entry 154: big=W*1024 frag=F*3f*13 grow=g huge=h
  from entry 155: big=W*1024 frag=F*4f*12 grow=g huge=h
  from entry 156: big=W*1024 frag=F*5f*11 grow=g huge=h
  from entry 157: big=W*1024 frag=F*6f*10 grow=g huge=h
  from entry 158: big=W*1024 frag=F*7f*9 grow=g huge=h
  from entry 159: big=W*1024 frag=F*8f*8 grow=g huge=h
  from entry 160: big=W*1024 frag=F*9f*7 grow=g huge=h
  from entry 161: big=W*1024 frag=F*10f*6 grow=g huge=h
  from entry 162: big=W*1024 frag=F*11f*5 grow=g huge=h
  from entry 163: big=W*1024 frag=F*12f*4 grow=g huge=h
  from entry 164: big=W*1024 frag=F*13f*3 grow=g huge=h
  from entry 165: big=W*1024 frag=F*14f*2 grow=g huge=h
  from entry 166: big=W*1024 frag=F*15f grow=g huge=h
  from entry 167: big=W*1024 frag=F*16 grow=g huge=h
  from entry 179: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

ext4-nojournal torn (range):
  from entry 148: big=t*1024 frag=f*16 grow=g huge=h
  from entry 150: big=t*512W*512 frag=f*16 grow=g huge=h
  from entry 153: big=t*512W*512 frag=Ff*15 grow=g huge=h
  from entry 154: big=t*512W*512 frag=F*2f*14 grow=g huge=h
  from entry 155: big=t*512W*512 frag=F*3f*13 grow=g huge=h
  from entry 156: big=t*512W*512 frag=F*4f*12 grow=g huge=h
  from entry 157: big=t*512W*512 frag=F*5f*11 grow=g huge=h
  from entry 158: big=t*512W*512 frag=F*6f*10 grow=g huge=h
  from entry 159: big=t*512W*512 frag=F*7f*9 grow=g huge=h
  from entry 160: big=t*512W*512 frag=F*8f*8 grow=g huge=h
  from entry 161: big=t*512W*512 frag=F*9f*7 grow=g huge=h
  from entry 162: big=t*512W*512 frag=F*10f*6 grow=g huge=h
  from entry 163: big=t*512W*512 frag=F*11f*5 grow=g huge=h
  from entry 164: big=t*512W*512 frag=F*12f*4 grow=g huge=h
  from entry 165: big=t*512W*512 frag=F*13f*3 grow=g huge=h
  from entry 166: big=t*512W*512 frag=F*14f*2 grow=g huge=h
  from entry 167: big=t*512W*512 frag=F*15f grow=g huge=h
  from entry 168: big=t*512W*512 frag=F*16 grow=g huge=h
  from entry 171: big=t*512W*512 frag=F*16 grow=g0*255G*257 huge=h
  from entry 172: big=W*1024 frag=F*16 grow=g0*255G*257 huge=h
  from entry 183: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

ext4-nojournal torn (commit):
  from entry 148: big=t*1024 frag=f*16 grow=g huge=h

ext4-nojournal dirs (natural):
  from entry 26: . . . . . . . | 
  from entry 30: . y . . . . . | d2/y:100
  from entry 39: . y . . . w . | d2/y:100 d1/w:0
  from entry 41: . y . . . w v | d2/y:100 d1/w:0 d2/v:0
  from entry 42: x y z sub mv w v | d2/y:100 d3/z:0 d3/x2:0 d1/w:0 d2/v:0
  from entry 50: x y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:0 d2/v:0
  from entry 51: x y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100

ext4-nojournal dirs (commit):
  from entry 26: . . . . . . . | 
  from entry 30: . y . . . . . | d2/y:100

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

ext2 pages (natural):
  from entry 24: ow=oooooooo ap=a tw=tttttttt names=

ext2 pages (range):
  from entry 24: ow=oooooooo ap=a tw=tttttttt names=

ext2 pages (commit):
  from entry 24: ow=oooooooo ap=a tw=tttttttt names=
  from entry 27: ow=oooooooo ap=a000000 tw=tttttttt names=

ext2 torn (natural):
  from entry 136: big=t*1024 frag=f*16 grow=g huge=h

ext2 torn (range):
  from entry 136: big=t*1024 frag=f*16 grow=g huge=h

ext2 torn (commit):
  from entry 136: big=t*1024 frag=f*16 grow=g huge=h

ext2 dirs (natural):
  from entry 28: . . . . . . . | 
  from entry 32: . y . . . . . | d2/y:100
  from entry 35: . y . . . w . | d2/y:100 d1/w:100

ext2 dirs (commit):
  from entry 28: . . . . . . . | 
  from entry 32: . y . . . . . | d2/y:100
  from entry 35: . y . . . w . | d2/y:100 d1/w:100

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
```
