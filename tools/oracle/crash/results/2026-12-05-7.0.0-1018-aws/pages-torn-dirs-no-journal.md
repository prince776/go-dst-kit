kernel: 7.0.0-1018-aws
date: 2026-12-05

Workload pages:

| shape | ext4-nojournal (natural) | ext4-nojournal (range) | ext4-nojournal (commit) | ext2 (natural) | ext2 (range) | ext2 (commit) |
|---|---|---|---|---|---|---|
| crash points checked | 19 | 35 | 13 | 2 | 2 | 5 |
| (some overwrites) | - | 16 | - | - | - | - |
| (some appends) | - | - | - | - | - | - |
| (names) | 13 | 20 | - | - | - | - |
| overwrite-reorder | - | 16 | - | - | - | - |
| append-hole | - | 10 | - | - | - | - |
| append-not-data | - | 13 | - | - | - | 2 |
| append-not-prefix | - | 10 | - | - | - | - |
| write-torn | - | - | - | - | - | - |
| dir-reorder | - | - | - | - | - | - |
| dir-rename-split | - | - | - | - | - | - |
| synced-lost | - | 3 | - | - | - | - |
| mount-failed | - | - | - | - | - | - |

Workload torn:

| shape | ext4-nojournal (natural) | ext4-nojournal (range) | ext4-nojournal (commit) | ext2 (natural) | ext2 (range) | ext2 (commit) |
|---|---|---|---|---|---|---|
| crash points checked | 33 | 34 | 13 | 2 | 2 | 5 |
| torn-overwrite | 15 | 22 | - | - | - | - |
| torn-overwrite-not-prefix | - | 22 | - | - | - | - |
| torn-append | - | - | - | - | - | - |
| torn-append-not-data | - | 11 | - | - | - | 2 |
| torn-in-page | - | - | - | - | - | - |
| torn-append-mid-page | - | - | - | - | - | - |
| synced-lost | - | - | - | - | - | - |
| mount-failed | - | - | - | - | - | - |

Workload dirs:

| shape | ext4-nojournal (natural) | ext4-nojournal (commit) | ext2 (natural) | ext2 (commit) |
|---|---|---|---|---|
| crash points checked | 34 | 20 | 9 | 12 |
| dir-reorder | 12 | 16 | 5 | 8 |
| dir-reorder-fsync | 12 | 16 | 5 | 8 |
| dir-rename-split | 12 | 16 | 5 | 8 |
| dir-data-lost | - | - | - | - |
| synced-lost | - | - | - | - |
| mount-failed | - | - | - | - |


Each cell: how many crash points (prefixes of the block writes, in submission order) recovered to a tree with that shape.
Rows in brackets say how far the crash points got, not shapes: a shape row means little where they are empty.
Not covered: a drive cache reordering or dropping writes between flushes.

The recovered trees, in crash-point order:

```

ext4-nojournal pages (natural):
  from entry 24: ow=oooooooo ap=a tw=tttttttt names=
  from entry 30: ow=oooooooo ap=a tw=tttttttt names=r1,c2
  from entry 31: ow=oABCDEFo ap=a tw=tttttttt names=r1,c2
  from entry 33: ow=oABCDEFo ap=a tw=ttWWWttt names=r1,c2

ext4-nojournal pages (range):
  from entry 24: ow=oooooooo ap=a tw=tttttttt names=
  from entry 26: ow=ooooooFo ap=a tw=tttttttt names=
  from entry 28: ow=ooooDoFo ap=a tw=tttttttt names=
  from entry 30: ow=ooBoDoFo ap=a tw=tttttttt names=
  from entry 32: ow=ooBoDEFo ap=a tw=tttttttt names=
  from entry 37: ow=ooBoDEFo ap=0000000 tw=tttttttt names=
  from entry 39: ow=ooBoDEFo ap=0000000 tw=tttttttt names=r1,c2
  from entry 40: ow=ooBoDEFo ap=a0B0DEF tw=tttttttt names=r1,c2
  from entry 41: ow=oABoDEFo ap=a0B0DEF tw=tttttttt names=r1,c2
  from entry 42: ow=oABCDEFo ap=a0B0DEF tw=tttttttt names=r1,c2
  from entry 45: ow=oABCDEFo ap=a0B0DEF tw=ttWWWttt names=r1,c2
  from entry 50: ow=oABCDEFo ap=aABCDEF tw=ttWWWttt names=r1,c2

ext4-nojournal pages (commit):
  from entry 24: ow=oooooooo ap=a tw=tttttttt names=

ext4-nojournal torn (natural):
  from entry 142: big=t*1024 frag=f*16 grow=g
  from entry 145: big=W*1024 frag=f*16 grow=g
  from entry 146: big=W*1024 frag=Ff*15 grow=g
  from entry 147: big=W*1024 frag=F*2f*14 grow=g
  from entry 148: big=W*1024 frag=F*3f*13 grow=g
  from entry 149: big=W*1024 frag=F*4f*12 grow=g
  from entry 150: big=W*1024 frag=F*5f*11 grow=g
  from entry 151: big=W*1024 frag=F*6f*10 grow=g
  from entry 152: big=W*1024 frag=F*7f*9 grow=g
  from entry 153: big=W*1024 frag=F*8f*8 grow=g
  from entry 154: big=W*1024 frag=F*9f*7 grow=g
  from entry 155: big=W*1024 frag=F*10f*6 grow=g
  from entry 156: big=W*1024 frag=F*11f*5 grow=g
  from entry 157: big=W*1024 frag=F*12f*4 grow=g
  from entry 158: big=W*1024 frag=F*13f*3 grow=g
  from entry 159: big=W*1024 frag=F*14f*2 grow=g
  from entry 160: big=W*1024 frag=F*15f grow=g
  from entry 161: big=W*1024 frag=F*16 grow=g
  from entry 166: big=W*1024 frag=F*16 grow=gG*512

ext4-nojournal torn (range):
  from entry 142: big=t*1024 frag=f*16 grow=g
  from entry 144: big=t*512W*512 frag=f*16 grow=g
  from entry 147: big=t*512W*512 frag=Ff*15 grow=g
  from entry 148: big=t*512W*512 frag=F*2f*14 grow=g
  from entry 149: big=t*512W*512 frag=F*3f*13 grow=g
  from entry 150: big=t*512W*512 frag=F*4f*12 grow=g
  from entry 151: big=t*512W*512 frag=F*5f*11 grow=g
  from entry 152: big=t*512W*512 frag=F*6f*10 grow=g
  from entry 153: big=t*512W*512 frag=F*7f*9 grow=g
  from entry 154: big=t*512W*512 frag=F*8f*8 grow=g
  from entry 155: big=t*512W*512 frag=F*9f*7 grow=g
  from entry 156: big=t*512W*512 frag=F*10f*6 grow=g
  from entry 157: big=t*512W*512 frag=F*11f*5 grow=g
  from entry 158: big=t*512W*512 frag=F*12f*4 grow=g
  from entry 159: big=t*512W*512 frag=F*13f*3 grow=g
  from entry 160: big=t*512W*512 frag=F*14f*2 grow=g
  from entry 161: big=t*512W*512 frag=F*15f grow=g
  from entry 162: big=t*512W*512 frag=F*16 grow=g
  from entry 165: big=t*512W*512 frag=F*16 grow=g0*255G*257
  from entry 166: big=W*1024 frag=F*16 grow=g0*255G*257

ext4-nojournal torn (commit):
  from entry 142: big=t*1024 frag=f*16 grow=g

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

ext2 pages (natural):
  from entry 24: ow=oooooooo ap=a tw=tttttttt names=

ext2 pages (range):
  from entry 24: ow=oooooooo ap=a tw=tttttttt names=

ext2 pages (commit):
  from entry 24: ow=oooooooo ap=a tw=tttttttt names=
  from entry 27: ow=oooooooo ap=a000000 tw=tttttttt names=

ext2 torn (natural):
  from entry 131: big=t*1024 frag=f*16 grow=g

ext2 torn (range):
  from entry 131: big=t*1024 frag=f*16 grow=g

ext2 torn (commit):
  from entry 131: big=t*1024 frag=f*16 grow=g
  from entry 134: big=t*1024 frag=f*16 grow=g0*512

ext2 dirs (natural):
  from entry 28: . . . . . . . | 
  from entry 32: . y . . . . . | d2/y:100
  from entry 35: . y . . . w . | d2/y:100 d1/w:100

ext2 dirs (commit):
  from entry 28: . . . . . . . | 
  from entry 32: . y . . . . . | d2/y:100
  from entry 35: . y . . . w . | d2/y:100 d1/w:100
```
