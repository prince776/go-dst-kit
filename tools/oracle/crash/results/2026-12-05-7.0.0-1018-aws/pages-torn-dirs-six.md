kernel: 7.0.0-1018-aws
date: 2026-12-05

Workload pages:

| shape | ext4-ordered (natural) | ext4-ordered (range) | ext4-ordered (commit) | ext4-writeback (natural) | ext4-writeback (range) | ext4-writeback (commit) | ext4-nodelalloc (natural) | ext4-nodelalloc (range) | ext4-nodelalloc (commit) | ext4-writeback-nodelalloc (natural) | ext4-writeback-nodelalloc (range) | ext4-writeback-nodelalloc (commit) | xfs (natural) | xfs (range) | xfs (commit) | btrfs (natural) | btrfs (range) | btrfs (commit) |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| crash points checked | 44 | 55 | 53 | 44 | 55 | 59 | 44 | 54 | 54 | 44 | 54 | 45 | 17 | 27 | 24 | 22 | 34 | 28 |
| (some overwrites) | - | 9 | - | - | 9 | - | - | 9 | - | - | 9 | - | - | 9 | - | - | - | - |
| (some appends) | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| (names) | 1 | 1 | 43 | 1 | 1 | 49 | 1 | 1 | 41 | 1 | 1 | 34 | 1 | 1 | 11 | 1 | 1 | 1 |
| overwrite-reorder | - | 9 | - | - | 9 | - | - | 9 | - | - | 9 | - | - | 9 | - | - | - | - |
| append-hole | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| append-not-data | - | - | - | - | - | - | - | - | - | - | - | 34 | - | - | - | - | - | - |
| append-not-prefix | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| write-torn | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| dir-reorder | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| dir-rename-split | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| synced-lost | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| mount-failed | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |

Workload torn:

| shape | ext4-ordered (natural) | ext4-ordered (range) | ext4-ordered (commit) | ext4-writeback (natural) | ext4-writeback (range) | ext4-writeback (commit) | ext4-nodelalloc (natural) | ext4-nodelalloc (range) | ext4-nodelalloc (commit) | ext4-writeback-nodelalloc (natural) | ext4-writeback-nodelalloc (range) | ext4-writeback-nodelalloc (commit) | xfs (natural) | xfs (range) | xfs (commit) | btrfs (natural) | btrfs (range) | btrfs (commit) |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| crash points checked | 56 | 58 | 61 | 56 | 57 | 65 | 61 | 61 | 69 | 61 | 62 | 69 | 33 | 35 | 37 | 34 | 39 | 42 |
| torn-overwrite | 15 | 19 | 15 | 15 | 18 | 15 | 17 | 48 | 17 | 17 | 20 | 17 | 15 | 18 | 15 | - | - | - |
| torn-overwrite-not-prefix | - | 19 | - | - | 18 | - | - | 48 | - | - | 20 | - | - | 18 | - | - | - | - |
| torn-append | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| torn-append-not-data | - | - | - | - | - | - | - | - | - | - | - | 52 | - | - | - | - | - | - |
| torn-in-page | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| torn-append-mid-page | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| synced-lost | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| mount-failed | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |

Workload dirs:

| shape | ext4-ordered (natural) | ext4-ordered (commit) | ext4-writeback (natural) | ext4-writeback (commit) | ext4-nodelalloc (natural) | ext4-nodelalloc (commit) | ext4-writeback-nodelalloc (natural) | ext4-writeback-nodelalloc (commit) | xfs (natural) | xfs (commit) | btrfs (natural) | btrfs (commit) |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| crash points checked | 72 | 83 | 72 | 83 | 73 | 84 | 73 | 84 | 52 | 55 | 36 | 44 |
| dir-reorder | - | - | - | - | - | - | - | - | - | - | 10 | 10 |
| dir-reorder-fsync | - | - | - | - | - | - | - | - | - | - | 10 | 10 |
| dir-rename-split | - | - | - | - | - | - | - | - | - | - | 10 | 10 |
| dir-data-lost | - | - | - | - | - | - | - | - | - | - | - | - |
| synced-lost | - | - | - | - | - | - | - | - | - | - | - | - |
| mount-failed | - | - | - | - | - | - | - | - | - | - | - | - |


Each cell: how many crash points (prefixes of the block writes, in submission order) recovered to a tree with that shape.
Rows in brackets say how far the crash points got, not shapes: a shape row means little where they are empty.
Not covered: a drive cache reordering or dropping writes between flushes.

The recovered trees, in crash-point order:

```

ext4-ordered pages (natural):
  from entry 47: ow=oooooooo ap=a tw=tttttttt names=
  from entry 64: ow=oABCDEFo ap=a tw=tttttttt names=
  from entry 66: ow=oABCDEFo ap=a tw=ttWWWttt names=
  from entry 90: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-ordered pages (range):
  from entry 47: ow=oooooooo ap=a tw=tttttttt names=
  from entry 49: ow=ooooooFo ap=a tw=tttttttt names=
  from entry 51: ow=ooooDoFo ap=a tw=tttttttt names=
  from entry 53: ow=ooBoDoFo ap=a tw=tttttttt names=
  from entry 55: ow=ooBoDEFo ap=a tw=tttttttt names=
  from entry 57: ow=oABoDEFo ap=a tw=tttttttt names=
  from entry 58: ow=oABCDEFo ap=a tw=tttttttt names=
  from entry 61: ow=oABCDEFo ap=a tw=ttWWWttt names=
  from entry 101: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-ordered pages (commit):
  from entry 47: ow=oooooooo ap=a tw=tttttttt names=
  from entry 57: ow=oooooooo ap=a tw=tttttttt names=r1,c2
  from entry 87: ow=oABCDEFo ap=a tw=tttttttt names=r1,c2
  from entry 89: ow=oABCDEFo ap=a tw=ttWWWttt names=r1,c2
  from entry 99: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-ordered torn (natural):
  from entry 291: big=t*1024 frag=f*16 grow=g
  from entry 293: big=W*1024 frag=f*16 grow=g
  from entry 294: big=W*1024 frag=Ff*15 grow=g
  from entry 295: big=W*1024 frag=F*2f*14 grow=g
  from entry 296: big=W*1024 frag=F*3f*13 grow=g
  from entry 297: big=W*1024 frag=F*4f*12 grow=g
  from entry 298: big=W*1024 frag=F*5f*11 grow=g
  from entry 299: big=W*1024 frag=F*6f*10 grow=g
  from entry 300: big=W*1024 frag=F*7f*9 grow=g
  from entry 301: big=W*1024 frag=F*8f*8 grow=g
  from entry 302: big=W*1024 frag=F*9f*7 grow=g
  from entry 303: big=W*1024 frag=F*10f*6 grow=g
  from entry 304: big=W*1024 frag=F*11f*5 grow=g
  from entry 305: big=W*1024 frag=F*12f*4 grow=g
  from entry 306: big=W*1024 frag=F*13f*3 grow=g
  from entry 307: big=W*1024 frag=F*14f*2 grow=g
  from entry 308: big=W*1024 frag=F*15f grow=g
  from entry 309: big=W*1024 frag=F*16 grow=g
  from entry 346: big=W*1024 frag=F*16 grow=gG*512

ext4-ordered torn (range):
  from entry 291: big=t*1024 frag=f*16 grow=g
  from entry 293: big=t*512W*512 frag=f*16 grow=g
  from entry 296: big=t*512W*512 frag=Ff*15 grow=g
  from entry 297: big=t*512W*512 frag=F*2f*14 grow=g
  from entry 298: big=t*512W*512 frag=F*3f*13 grow=g
  from entry 299: big=t*512W*512 frag=F*4f*12 grow=g
  from entry 300: big=t*512W*512 frag=F*5f*11 grow=g
  from entry 301: big=t*512W*512 frag=F*6f*10 grow=g
  from entry 302: big=t*512W*512 frag=F*7f*9 grow=g
  from entry 303: big=t*512W*512 frag=F*8f*8 grow=g
  from entry 304: big=t*512W*512 frag=F*9f*7 grow=g
  from entry 305: big=t*512W*512 frag=F*10f*6 grow=g
  from entry 306: big=t*512W*512 frag=F*11f*5 grow=g
  from entry 307: big=t*512W*512 frag=F*12f*4 grow=g
  from entry 308: big=t*512W*512 frag=F*13f*3 grow=g
  from entry 309: big=t*512W*512 frag=F*14f*2 grow=g
  from entry 310: big=t*512W*512 frag=F*15f grow=g
  from entry 311: big=t*512W*512 frag=F*16 grow=g
  from entry 312: big=W*1024 frag=F*16 grow=g
  from entry 348: big=W*1024 frag=F*16 grow=gG*512

ext4-ordered torn (commit):
  from entry 291: big=t*1024 frag=f*16 grow=g
  from entry 327: big=W*1024 frag=f*16 grow=g
  from entry 328: big=W*1024 frag=Ff*15 grow=g
  from entry 329: big=W*1024 frag=F*2f*14 grow=g
  from entry 330: big=W*1024 frag=F*3f*13 grow=g
  from entry 331: big=W*1024 frag=F*4f*12 grow=g
  from entry 332: big=W*1024 frag=F*5f*11 grow=g
  from entry 333: big=W*1024 frag=F*6f*10 grow=g
  from entry 334: big=W*1024 frag=F*7f*9 grow=g
  from entry 335: big=W*1024 frag=F*8f*8 grow=g
  from entry 336: big=W*1024 frag=F*9f*7 grow=g
  from entry 337: big=W*1024 frag=F*10f*6 grow=g
  from entry 338: big=W*1024 frag=F*11f*5 grow=g
  from entry 339: big=W*1024 frag=F*12f*4 grow=g
  from entry 340: big=W*1024 frag=F*13f*3 grow=g
  from entry 341: big=W*1024 frag=F*14f*2 grow=g
  from entry 342: big=W*1024 frag=F*15f grow=g
  from entry 343: big=W*1024 frag=F*16 grow=g
  from entry 351: big=W*1024 frag=F*16 grow=gG*512

ext4-ordered dirs (natural):
  from entry 56: . . . . . . . | 
  from entry 68: x y . . . . . | d1/x:0 d2/y:100
  from entry 80: x y z sub mv w . | d2/y:100 d3/z:0 d3/x2:0 d1/w:0
  from entry 127: x y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100

ext4-ordered dirs (commit):
  from entry 56: . . . . . . . | 
  from entry 68: x y . . . . . | d1/x:0 d2/y:100
  from entry 80: x y z sub mv w . | d2/y:100 d3/z:0 d3/x2:0 d1/w:0
  from entry 90: x y z sub mv w v | d2/y:100 d3/z:0 d3/x2:0 d1/w:0 d2/v:0
  from entry 138: x y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100

ext4-writeback pages (natural):
  from entry 47: ow=oooooooo ap=a tw=tttttttt names=
  from entry 49: ow=oABCDEFo ap=a tw=tttttttt names=
  from entry 51: ow=oABCDEFo ap=a tw=ttWWWttt names=
  from entry 90: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-writeback pages (range):
  from entry 47: ow=oooooooo ap=a tw=tttttttt names=
  from entry 49: ow=ooooooFo ap=a tw=tttttttt names=
  from entry 51: ow=ooooDoFo ap=a tw=tttttttt names=
  from entry 53: ow=ooBoDoFo ap=a tw=tttttttt names=
  from entry 55: ow=ooBoDEFo ap=a tw=tttttttt names=
  from entry 57: ow=oABoDEFo ap=a tw=tttttttt names=
  from entry 58: ow=oABCDEFo ap=a tw=tttttttt names=
  from entry 61: ow=oABCDEFo ap=a tw=ttWWWttt names=
  from entry 101: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-writeback pages (commit):
  from entry 47: ow=oooooooo ap=a tw=tttttttt names=
  from entry 57: ow=oooooooo ap=a tw=tttttttt names=r1,c2
  from entry 87: ow=oABCDEFo ap=a tw=tttttttt names=r1,c2
  from entry 89: ow=oABCDEFo ap=a tw=ttWWWttt names=r1,c2
  from entry 95: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-writeback torn (natural):
  from entry 291: big=t*1024 frag=f*16 grow=g
  from entry 301: big=W*1024 frag=f*16 grow=g
  from entry 302: big=W*1024 frag=Ff*15 grow=g
  from entry 303: big=W*1024 frag=F*2f*14 grow=g
  from entry 304: big=W*1024 frag=F*3f*13 grow=g
  from entry 305: big=W*1024 frag=F*4f*12 grow=g
  from entry 306: big=W*1024 frag=F*5f*11 grow=g
  from entry 307: big=W*1024 frag=F*6f*10 grow=g
  from entry 308: big=W*1024 frag=F*7f*9 grow=g
  from entry 309: big=W*1024 frag=F*8f*8 grow=g
  from entry 310: big=W*1024 frag=F*9f*7 grow=g
  from entry 311: big=W*1024 frag=F*10f*6 grow=g
  from entry 312: big=W*1024 frag=F*11f*5 grow=g
  from entry 313: big=W*1024 frag=F*12f*4 grow=g
  from entry 314: big=W*1024 frag=F*13f*3 grow=g
  from entry 315: big=W*1024 frag=F*14f*2 grow=g
  from entry 316: big=W*1024 frag=F*15f grow=g
  from entry 317: big=W*1024 frag=F*16 grow=g
  from entry 346: big=W*1024 frag=F*16 grow=gG*512

ext4-writeback torn (range):
  from entry 291: big=t*1024 frag=f*16 grow=g
  from entry 293: big=t*512W*512 frag=f*16 grow=g
  from entry 296: big=t*512W*512 frag=Ff*15 grow=g
  from entry 297: big=t*512W*512 frag=F*2f*14 grow=g
  from entry 298: big=t*512W*512 frag=F*3f*13 grow=g
  from entry 299: big=t*512W*512 frag=F*4f*12 grow=g
  from entry 300: big=t*512W*512 frag=F*5f*11 grow=g
  from entry 301: big=t*512W*512 frag=F*7f*9 grow=g
  from entry 302: big=t*512W*512 frag=F*8f*8 grow=g
  from entry 303: big=t*512W*512 frag=F*9f*7 grow=g
  from entry 304: big=t*512W*512 frag=F*10f*6 grow=g
  from entry 305: big=t*512W*512 frag=F*11f*5 grow=g
  from entry 306: big=t*512W*512 frag=F*12f*4 grow=g
  from entry 307: big=t*512W*512 frag=F*13f*3 grow=g
  from entry 308: big=t*512W*512 frag=F*14f*2 grow=g
  from entry 309: big=t*512W*512 frag=F*15f grow=g
  from entry 310: big=t*512W*512 frag=F*16 grow=g
  from entry 311: big=W*1024 frag=F*16 grow=g
  from entry 347: big=W*1024 frag=F*16 grow=gG*512

ext4-writeback torn (commit):
  from entry 291: big=t*1024 frag=f*16 grow=g
  from entry 331: big=W*1024 frag=f*16 grow=g
  from entry 332: big=W*1024 frag=Ff*15 grow=g
  from entry 333: big=W*1024 frag=F*2f*14 grow=g
  from entry 334: big=W*1024 frag=F*3f*13 grow=g
  from entry 335: big=W*1024 frag=F*4f*12 grow=g
  from entry 336: big=W*1024 frag=F*5f*11 grow=g
  from entry 337: big=W*1024 frag=F*6f*10 grow=g
  from entry 338: big=W*1024 frag=F*7f*9 grow=g
  from entry 339: big=W*1024 frag=F*8f*8 grow=g
  from entry 340: big=W*1024 frag=F*9f*7 grow=g
  from entry 341: big=W*1024 frag=F*10f*6 grow=g
  from entry 342: big=W*1024 frag=F*11f*5 grow=g
  from entry 343: big=W*1024 frag=F*12f*4 grow=g
  from entry 344: big=W*1024 frag=F*13f*3 grow=g
  from entry 345: big=W*1024 frag=F*14f*2 grow=g
  from entry 346: big=W*1024 frag=F*15f grow=g
  from entry 347: big=W*1024 frag=F*16 grow=g
  from entry 355: big=W*1024 frag=F*16 grow=gG*512

ext4-writeback dirs (natural):
  from entry 56: . . . . . . . | 
  from entry 90: x y . . . . . | d1/x:0 d2/y:100
  from entry 102: x y z sub mv w . | d2/y:100 d3/z:0 d3/x2:0 d1/w:0
  from entry 127: x y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100

ext4-writeback dirs (commit):
  from entry 56: . . . . . . . | 
  from entry 68: x y . . . . . | d1/x:0 d2/y:100
  from entry 80: x y z sub mv w . | d2/y:100 d3/z:0 d3/x2:0 d1/w:0
  from entry 90: x y z sub mv w v | d2/y:100 d3/z:0 d3/x2:0 d1/w:0 d2/v:0
  from entry 138: x y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100

ext4-nodelalloc pages (natural):
  from entry 47: ow=oooooooo ap=a tw=tttttttt names=
  from entry 49: ow=oABCDEFo ap=a tw=tttttttt names=
  from entry 51: ow=oABCDEFo ap=a tw=ttWWWttt names=
  from entry 90: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-nodelalloc pages (range):
  from entry 47: ow=oooooooo ap=a tw=tttttttt names=
  from entry 49: ow=ooooooFo ap=a tw=tttttttt names=
  from entry 51: ow=ooooDoFo ap=a tw=tttttttt names=
  from entry 53: ow=ooBoDoFo ap=a tw=tttttttt names=
  from entry 55: ow=ooBoDEFo ap=a tw=tttttttt names=
  from entry 57: ow=oABoDEFo ap=a tw=tttttttt names=
  from entry 58: ow=oABCDEFo ap=a tw=tttttttt names=
  from entry 61: ow=oABCDEFo ap=a tw=ttWWWttt names=
  from entry 100: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-nodelalloc pages (commit):
  from entry 47: ow=oooooooo ap=a tw=tttttttt names=
  from entry 60: ow=oooooooo ap=aABCDEF tw=tttttttt names=r1,c2
  from entry 90: ow=oABCDEFo ap=aABCDEF tw=tttttttt names=r1,c2
  from entry 91: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-nodelalloc torn (natural):
  from entry 292: big=t*1024 frag=f*16 grow=g
  from entry 294: big=W*16t*1008 frag=f*16 grow=g
  from entry 295: big=W*256t*768 frag=f*16 grow=g
  from entry 296: big=W*1024 frag=f*16 grow=g
  from entry 297: big=W*1024 frag=Ff*15 grow=g
  from entry 298: big=W*1024 frag=F*2f*14 grow=g
  from entry 299: big=W*1024 frag=F*3f*13 grow=g
  from entry 300: big=W*1024 frag=F*4f*12 grow=g
  from entry 301: big=W*1024 frag=F*5f*11 grow=g
  from entry 302: big=W*1024 frag=F*6f*10 grow=g
  from entry 303: big=W*1024 frag=F*7f*9 grow=g
  from entry 304: big=W*1024 frag=F*8f*8 grow=g
  from entry 305: big=W*1024 frag=F*9f*7 grow=g
  from entry 306: big=W*1024 frag=F*10f*6 grow=g
  from entry 307: big=W*1024 frag=F*11f*5 grow=g
  from entry 308: big=W*1024 frag=F*12f*4 grow=g
  from entry 309: big=W*1024 frag=F*13f*3 grow=g
  from entry 310: big=W*1024 frag=F*14f*2 grow=g
  from entry 311: big=W*1024 frag=F*15f grow=g
  from entry 312: big=W*1024 frag=F*16 grow=g
  from entry 352: big=W*1024 frag=F*16 grow=gG*512

ext4-nodelalloc torn (range):
  from entry 292: big=t*1024 frag=f*16 grow=g
  from entry 294: big=t*512W*512 frag=f*16 grow=g
  from entry 296: big=t*512W*512 frag=Ff*15 grow=g
  from entry 297: big=t*512W*512 frag=F*2f*14 grow=g
  from entry 298: big=t*512W*512 frag=F*3f*13 grow=g
  from entry 299: big=t*512W*512 frag=F*4f*12 grow=g
  from entry 300: big=t*512W*512 frag=F*5f*11 grow=g
  from entry 301: big=t*512W*512 frag=F*6f*10 grow=g
  from entry 302: big=t*512W*512 frag=F*7f*9 grow=g
  from entry 303: big=t*512W*512 frag=F*8f*8 grow=g
  from entry 304: big=t*512W*512 frag=F*9f*7 grow=g
  from entry 305: big=t*512W*512 frag=F*10f*6 grow=g
  from entry 306: big=t*512W*512 frag=F*11f*5 grow=g
  from entry 307: big=t*512W*512 frag=F*12f*4 grow=g
  from entry 308: big=t*512W*512 frag=F*13f*3 grow=g
  from entry 309: big=t*512W*512 frag=F*14f*2 grow=g
  from entry 310: big=t*512W*512 frag=F*16 grow=g
  from entry 340: big=W*16t*496W*512 frag=F*16 grow=g
  from entry 341: big=W*256t*256W*512 frag=F*16 grow=g
  from entry 342: big=W*1024 frag=F*16 grow=g
  from entry 352: big=W*1024 frag=F*16 grow=gG*512

ext4-nodelalloc torn (commit):
  from entry 292: big=t*1024 frag=f*16 grow=g
  from entry 305: big=t*1024 frag=f*16 grow=gG*512
  from entry 335: big=W*16t*1008 frag=f*16 grow=gG*512
  from entry 336: big=W*256t*768 frag=f*16 grow=gG*512
  from entry 337: big=W*1024 frag=f*16 grow=gG*512
  from entry 338: big=W*1024 frag=Ff*15 grow=gG*512
  from entry 339: big=W*1024 frag=F*2f*14 grow=gG*512
  from entry 340: big=W*1024 frag=F*3f*13 grow=gG*512
  from entry 341: big=W*1024 frag=F*4f*12 grow=gG*512
  from entry 342: big=W*1024 frag=F*5f*11 grow=gG*512
  from entry 343: big=W*1024 frag=F*6f*10 grow=gG*512
  from entry 344: big=W*1024 frag=F*7f*9 grow=gG*512
  from entry 345: big=W*1024 frag=F*8f*8 grow=gG*512
  from entry 346: big=W*1024 frag=F*9f*7 grow=gG*512
  from entry 347: big=W*1024 frag=F*10f*6 grow=gG*512
  from entry 348: big=W*1024 frag=F*11f*5 grow=gG*512
  from entry 349: big=W*1024 frag=F*12f*4 grow=gG*512
  from entry 350: big=W*1024 frag=F*13f*3 grow=gG*512
  from entry 351: big=W*1024 frag=F*14f*2 grow=gG*512
  from entry 352: big=W*1024 frag=F*15f grow=gG*512
  from entry 353: big=W*1024 frag=F*16 grow=gG*512

ext4-nodelalloc dirs (natural):
  from entry 56: . . . . . . . | 
  from entry 69: x y . . . . . | d1/x:100 d2/y:100
  from entry 84: x y z sub mv w . | d2/y:100 d3/z:100 d3/x2:100 d1/w:100
  from entry 128: x y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100

ext4-nodelalloc dirs (commit):
  from entry 56: . . . . . . . | 
  from entry 69: x y . . . . . | d1/x:100 d2/y:100
  from entry 84: x y z sub mv w . | d2/y:100 d3/z:100 d3/x2:100 d1/w:100
  from entry 96: x y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100

ext4-writeback-nodelalloc pages (natural):
  from entry 47: ow=oooooooo ap=a tw=tttttttt names=
  from entry 49: ow=oABCDEFo ap=a tw=tttttttt names=
  from entry 51: ow=oABCDEFo ap=a tw=ttWWWttt names=
  from entry 90: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-writeback-nodelalloc pages (range):
  from entry 47: ow=oooooooo ap=a tw=tttttttt names=
  from entry 49: ow=ooooooFo ap=a tw=tttttttt names=
  from entry 51: ow=ooooDoFo ap=a tw=tttttttt names=
  from entry 53: ow=ooBoDoFo ap=a tw=tttttttt names=
  from entry 55: ow=ooBoDEFo ap=a tw=tttttttt names=
  from entry 57: ow=oABoDEFo ap=a tw=tttttttt names=
  from entry 58: ow=oABCDEFo ap=a tw=tttttttt names=
  from entry 61: ow=oABCDEFo ap=a tw=ttWWWttt names=
  from entry 100: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-writeback-nodelalloc pages (commit):
  from entry 47: ow=oooooooo ap=a tw=tttttttt names=
  from entry 58: ow=oooooooo ap=a000000 tw=tttttttt names=r1,c2

ext4-writeback-nodelalloc torn (natural):
  from entry 292: big=t*1024 frag=f*16 grow=g
  from entry 294: big=W*16t*1008 frag=f*16 grow=g
  from entry 295: big=W*256t*768 frag=f*16 grow=g
  from entry 296: big=W*1024 frag=f*16 grow=g
  from entry 297: big=W*1024 frag=Ff*15 grow=g
  from entry 298: big=W*1024 frag=F*2f*14 grow=g
  from entry 299: big=W*1024 frag=F*3f*13 grow=g
  from entry 300: big=W*1024 frag=F*4f*12 grow=g
  from entry 301: big=W*1024 frag=F*5f*11 grow=g
  from entry 302: big=W*1024 frag=F*6f*10 grow=g
  from entry 303: big=W*1024 frag=F*7f*9 grow=g
  from entry 304: big=W*1024 frag=F*8f*8 grow=g
  from entry 305: big=W*1024 frag=F*9f*7 grow=g
  from entry 306: big=W*1024 frag=F*10f*6 grow=g
  from entry 307: big=W*1024 frag=F*11f*5 grow=g
  from entry 308: big=W*1024 frag=F*12f*4 grow=g
  from entry 309: big=W*1024 frag=F*13f*3 grow=g
  from entry 310: big=W*1024 frag=F*14f*2 grow=g
  from entry 311: big=W*1024 frag=F*15f grow=g
  from entry 312: big=W*1024 frag=F*16 grow=g
  from entry 352: big=W*1024 frag=F*16 grow=gG*512

ext4-writeback-nodelalloc torn (range):
  from entry 292: big=t*1024 frag=f*16 grow=g
  from entry 294: big=t*512W*512 frag=f*16 grow=g
  from entry 296: big=t*512W*512 frag=Ff*15 grow=g
  from entry 297: big=t*512W*512 frag=F*2f*14 grow=g
  from entry 298: big=t*512W*512 frag=F*3f*13 grow=g
  from entry 299: big=t*512W*512 frag=F*4f*12 grow=g
  from entry 300: big=t*512W*512 frag=F*5f*11 grow=g
  from entry 301: big=t*512W*512 frag=F*6f*10 grow=g
  from entry 302: big=t*512W*512 frag=F*7f*9 grow=g
  from entry 303: big=t*512W*512 frag=F*8f*8 grow=g
  from entry 304: big=t*512W*512 frag=F*9f*7 grow=g
  from entry 305: big=t*512W*512 frag=F*10f*6 grow=g
  from entry 306: big=t*512W*512 frag=F*11f*5 grow=g
  from entry 307: big=t*512W*512 frag=F*12f*4 grow=g
  from entry 308: big=t*512W*512 frag=F*13f*3 grow=g
  from entry 309: big=t*512W*512 frag=F*14f*2 grow=g
  from entry 310: big=t*512W*512 frag=F*15f grow=g
  from entry 311: big=t*512W*512 frag=F*16 grow=g
  from entry 312: big=W*16t*496W*512 frag=F*16 grow=g
  from entry 313: big=W*256t*256W*512 frag=F*16 grow=g
  from entry 314: big=W*1024 frag=F*16 grow=g
  from entry 353: big=W*1024 frag=F*16 grow=gG*512

ext4-writeback-nodelalloc torn (commit):
  from entry 292: big=t*1024 frag=f*16 grow=g
  from entry 301: big=t*1024 frag=f*16 grow=g0*512
  from entry 331: big=W*16t*1008 frag=f*16 grow=g0*512
  from entry 332: big=W*256t*768 frag=f*16 grow=g0*512
  from entry 333: big=W*1024 frag=f*16 grow=g0*512
  from entry 334: big=W*1024 frag=Ff*15 grow=g0*512
  from entry 335: big=W*1024 frag=F*2f*14 grow=g0*512
  from entry 336: big=W*1024 frag=F*3f*13 grow=g0*512
  from entry 337: big=W*1024 frag=F*4f*12 grow=g0*512
  from entry 338: big=W*1024 frag=F*5f*11 grow=g0*512
  from entry 339: big=W*1024 frag=F*6f*10 grow=g0*512
  from entry 340: big=W*1024 frag=F*7f*9 grow=g0*512
  from entry 341: big=W*1024 frag=F*8f*8 grow=g0*512
  from entry 342: big=W*1024 frag=F*9f*7 grow=g0*512
  from entry 343: big=W*1024 frag=F*10f*6 grow=g0*512
  from entry 344: big=W*1024 frag=F*11f*5 grow=g0*512
  from entry 345: big=W*1024 frag=F*12f*4 grow=g0*512
  from entry 346: big=W*1024 frag=F*13f*3 grow=g0*512
  from entry 347: big=W*1024 frag=F*14f*2 grow=g0*512
  from entry 348: big=W*1024 frag=F*15f grow=g0*512
  from entry 349: big=W*1024 frag=F*16 grow=g0*512
  from entry 350: big=W*1024 frag=F*16 grow=gG*150*497
  from entry 351: big=W*1024 frag=F*16 grow=gG*1270*385
  from entry 352: big=W*1024 frag=F*16 grow=gG*2550*257
  from entry 353: big=W*1024 frag=F*16 grow=gG*512

ext4-writeback-nodelalloc dirs (natural):
  from entry 56: . . . . . . . | 
  from entry 68: x y . . . . . | d1/x:100 d2/y:100
  from entry 81: x y z sub mv w . | d2/y:100 d3/z:100 d3/x2:100 d1/w:100
  from entry 128: x y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100

ext4-writeback-nodelalloc dirs (commit):
  from entry 56: . . . . . . . | 
  from entry 68: x y . . . . . | d1/x:100 d2/y:100
  from entry 81: x y z sub mv w . | d2/y:100 d3/z:100 d3/x2:100 d1/w:100
  from entry 92: x y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100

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
  from entry 109: big=t*1024 frag=f*16 grow=g
  from entry 122: big=W*1024 frag=f*16 grow=g
  from entry 123: big=W*1024 frag=Ff*15 grow=g
  from entry 124: big=W*1024 frag=F*2f*14 grow=g
  from entry 125: big=W*1024 frag=F*3f*13 grow=g
  from entry 126: big=W*1024 frag=F*4f*12 grow=g
  from entry 127: big=W*1024 frag=F*5f*11 grow=g
  from entry 128: big=W*1024 frag=F*6f*10 grow=g
  from entry 129: big=W*1024 frag=F*7f*9 grow=g
  from entry 130: big=W*1024 frag=F*8f*8 grow=g
  from entry 131: big=W*1024 frag=F*9f*7 grow=g
  from entry 132: big=W*1024 frag=F*10f*6 grow=g
  from entry 133: big=W*1024 frag=F*11f*5 grow=g
  from entry 134: big=W*1024 frag=F*12f*4 grow=g
  from entry 135: big=W*1024 frag=F*13f*3 grow=g
  from entry 136: big=W*1024 frag=F*14f*2 grow=g
  from entry 137: big=W*1024 frag=F*15f grow=g
  from entry 138: big=W*1024 frag=F*16 grow=g
  from entry 141: big=W*1024 frag=F*16 grow=gG*512

xfs torn (range):
  from entry 109: big=t*1024 frag=f*16 grow=g
  from entry 122: big=t*512W*512 frag=f*16 grow=g
  from entry 124: big=t*512W*512 frag=f*8Ff*7 grow=g
  from entry 125: big=t*512W*512 frag=f*8F*2f*6 grow=g
  from entry 126: big=t*512W*512 frag=f*8F*3f*5 grow=g
  from entry 127: big=t*512W*512 frag=f*8F*4f*4 grow=g
  from entry 128: big=t*512W*512 frag=f*8F*5f*3 grow=g
  from entry 129: big=t*512W*512 frag=f*8F*6f*2 grow=g
  from entry 130: big=t*512W*512 frag=f*8F*7f grow=g
  from entry 131: big=t*512W*512 frag=f*8F*8 grow=g
  from entry 132: big=W*1024 frag=f*8F*8 grow=g
  from entry 133: big=W*1024 frag=Ff*7F*8 grow=g
  from entry 134: big=W*1024 frag=F*2f*6F*8 grow=g
  from entry 135: big=W*1024 frag=F*3f*5F*8 grow=g
  from entry 136: big=W*1024 frag=F*4f*4F*8 grow=g
  from entry 137: big=W*1024 frag=F*5f*3F*8 grow=g
  from entry 138: big=W*1024 frag=F*6f*2F*8 grow=g
  from entry 139: big=W*1024 frag=F*7fF*8 grow=g
  from entry 140: big=W*1024 frag=F*16 grow=g
  from entry 143: big=W*1024 frag=F*16 grow=gG*512

xfs torn (commit):
  from entry 109: big=t*1024 frag=f*16 grow=g
  from entry 126: big=W*1024 frag=f*16 grow=g
  from entry 127: big=W*1024 frag=Ff*15 grow=g
  from entry 128: big=W*1024 frag=F*2f*14 grow=g
  from entry 129: big=W*1024 frag=F*3f*13 grow=g
  from entry 130: big=W*1024 frag=F*4f*12 grow=g
  from entry 131: big=W*1024 frag=F*5f*11 grow=g
  from entry 132: big=W*1024 frag=F*6f*10 grow=g
  from entry 133: big=W*1024 frag=F*7f*9 grow=g
  from entry 134: big=W*1024 frag=F*8f*8 grow=g
  from entry 135: big=W*1024 frag=F*9f*7 grow=g
  from entry 136: big=W*1024 frag=F*10f*6 grow=g
  from entry 137: big=W*1024 frag=F*11f*5 grow=g
  from entry 138: big=W*1024 frag=F*12f*4 grow=g
  from entry 139: big=W*1024 frag=F*13f*3 grow=g
  from entry 140: big=W*1024 frag=F*14f*2 grow=g
  from entry 141: big=W*1024 frag=F*15f grow=g
  from entry 142: big=W*1024 frag=F*16 grow=g
  from entry 145: big=W*1024 frag=F*16 grow=gG*512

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

btrfs pages (natural):
  from entry 51: ow=oooooooo ap=a tw=tttttttt names=
  from entry 72: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

btrfs pages (range):
  from entry 51: ow=oooooooo ap=a tw=tttttttt names=
  from entry 84: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

btrfs pages (commit):
  from entry 51: ow=oooooooo ap=a tw=tttttttt names=
  from entry 78: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

btrfs torn (natural):
  from entry 280: big=t*1024 frag=f*16 grow=g
  from entry 313: big=W*1024 frag=F*16 grow=gG*512

btrfs torn (range):
  from entry 277: big=t*1024 frag=f*16 grow=g
  from entry 315: big=W*1024 frag=F*16 grow=gG*512

btrfs torn (commit):
  from entry 280: big=t*1024 frag=f*16 grow=g
  from entry 321: big=W*1024 frag=F*16 grow=gG*512

btrfs dirs (natural):
  from entry 46: . . . . . . . | 
  from entry 54: . y . . . . . | d2/y:100
  from entry 64: x y z sub mv w . | d2/y:100 d3/z:0 d3/x2:0 d1/w:0
  from entry 81: x y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100

btrfs dirs (commit):
  from entry 46: . . . . . . . | 
  from entry 54: . y . . . . . | d2/y:100
  from entry 64: x y z sub mv w . | d2/y:100 d3/z:0 d3/x2:0 d1/w:0
  from entry 89: x y z sub mv w v | d2/y:100 d3/z:100 d3/x2:100 d1/w:100 d2/v:100
```

