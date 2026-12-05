Workload torn:

| shape | ext4-ordered (natural) | ext4-ordered (range) | ext4-ordered (commit) | ext4-writeback (natural) | ext4-writeback (range) | ext4-writeback (commit) | ext4-nodelalloc (natural) | ext4-nodelalloc (range) | ext4-nodelalloc (commit) | ext4-writeback-nodelalloc (natural) | ext4-writeback-nodelalloc (range) | ext4-writeback-nodelalloc (commit) | xfs (natural) | xfs (range) | xfs (commit) | btrfs (natural) | btrfs (range) | btrfs (commit) | ext4-nojournal (natural) | ext4-nojournal (range) | ext4-nojournal (commit) | ext2 (natural) | ext2 (range) | ext2 (commit) |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| crash points checked | 63 | 65 | 70 | 62 | 65 | 70 | 66 | 66 | 77 | 66 | 66 | 77 | 34 | 36 | 38 | 92 | 50 | 17 | 10 | 45 | 13 | 2 | 2 | 5 |
| torn-overwrite | 15 | 19 | 15 | 14 | 19 | 15 | 17 | 19 | 17 | 17 | 19 | 17 | 15 | 18 | 15 | - | - | - | - | 22 | - | - | - | - |
| torn-overwrite-not-prefix | - | 19 | - | - | 19 | - | - | 19 | - | - | 19 | - | - | 18 | - | - | - | - | - | 22 | - | - | - | - |
| torn-append | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| torn-append-not-data | - | - | - | - | - | - | - | - | - | - | - | 56 | - | - | - | - | - | - | - | 13 | - | - | - | - |
| torn-in-page | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| torn-append-mid-page | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| synced-lost | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |
| mount-failed | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - | - |


Each cell: how many crash points (prefixes of the block writes, in submission order) recovered to a tree with that shape.
Rows in brackets say how far the crash points got, not shapes: a shape row means little where they are empty.
Not covered: a drive cache reordering or dropping writes between flushes.

The recovered trees, in crash-point order:

```

ext4-ordered torn (natural):
  from entry 302: big=t*1024 frag=f*16 grow=g huge=h
  from entry 304: big=W*1024 frag=f*16 grow=g huge=h
  from entry 305: big=W*1024 frag=Ff*15 grow=g huge=h
  from entry 306: big=W*1024 frag=F*2f*14 grow=g huge=h
  from entry 307: big=W*1024 frag=F*3f*13 grow=g huge=h
  from entry 308: big=W*1024 frag=F*4f*12 grow=g huge=h
  from entry 309: big=W*1024 frag=F*5f*11 grow=g huge=h
  from entry 310: big=W*1024 frag=F*6f*10 grow=g huge=h
  from entry 311: big=W*1024 frag=F*7f*9 grow=g huge=h
  from entry 312: big=W*1024 frag=F*8f*8 grow=g huge=h
  from entry 313: big=W*1024 frag=F*9f*7 grow=g huge=h
  from entry 314: big=W*1024 frag=F*10f*6 grow=g huge=h
  from entry 315: big=W*1024 frag=F*11f*5 grow=g huge=h
  from entry 316: big=W*1024 frag=F*12f*4 grow=g huge=h
  from entry 317: big=W*1024 frag=F*13f*3 grow=g huge=h
  from entry 318: big=W*1024 frag=F*14f*2 grow=g huge=h
  from entry 319: big=W*1024 frag=F*15f grow=g huge=h
  from entry 320: big=W*1024 frag=F*16 grow=g huge=h
  from entry 364: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

ext4-ordered torn (range):
  from entry 302: big=t*1024 frag=f*16 grow=g huge=h
  from entry 304: big=t*512W*512 frag=f*16 grow=g huge=h
  from entry 307: big=t*512W*512 frag=Ff*15 grow=g huge=h
  from entry 308: big=t*512W*512 frag=F*2f*14 grow=g huge=h
  from entry 309: big=t*512W*512 frag=F*3f*13 grow=g huge=h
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

ext4-ordered torn (commit):
  from entry 302: big=t*1024 frag=f*16 grow=g huge=h
  from entry 339: big=W*1024 frag=f*16 grow=g huge=h
  from entry 340: big=W*1024 frag=Ff*15 grow=g huge=h
  from entry 341: big=W*1024 frag=F*2f*14 grow=g huge=h
  from entry 342: big=W*1024 frag=F*3f*13 grow=g huge=h
  from entry 343: big=W*1024 frag=F*4f*12 grow=g huge=h
  from entry 344: big=W*1024 frag=F*5f*11 grow=g huge=h
  from entry 345: big=W*1024 frag=F*6f*10 grow=g huge=h
  from entry 346: big=W*1024 frag=F*7f*9 grow=g huge=h
  from entry 347: big=W*1024 frag=F*8f*8 grow=g huge=h
  from entry 348: big=W*1024 frag=F*9f*7 grow=g huge=h
  from entry 349: big=W*1024 frag=F*10f*6 grow=g huge=h
  from entry 350: big=W*1024 frag=F*11f*5 grow=g huge=h
  from entry 351: big=W*1024 frag=F*12f*4 grow=g huge=h
  from entry 352: big=W*1024 frag=F*13f*3 grow=g huge=h
  from entry 353: big=W*1024 frag=F*14f*2 grow=g huge=h
  from entry 354: big=W*1024 frag=F*15f grow=g huge=h
  from entry 355: big=W*1024 frag=F*16 grow=g huge=h
  from entry 371: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

ext4-writeback torn (natural):
  from entry 301: big=t*1024 frag=f*16 grow=g huge=h
  from entry 303: big=W*1024 frag=f*16 grow=g huge=h
  from entry 304: big=W*1024 frag=Ff*15 grow=g huge=h
  from entry 305: big=W*1024 frag=F*2f*14 grow=g huge=h
  from entry 306: big=W*1024 frag=F*3f*13 grow=g huge=h
  from entry 307: big=W*1024 frag=F*4f*12 grow=g huge=h
  from entry 308: big=W*1024 frag=F*5f*11 grow=g huge=h
  from entry 309: big=W*1024 frag=F*6f*10 grow=g huge=h
  from entry 310: big=W*1024 frag=F*7f*9 grow=g huge=h
  from entry 311: big=W*1024 frag=F*8f*8 grow=g huge=h
  from entry 312: big=W*1024 frag=F*9f*7 grow=g huge=h
  from entry 313: big=W*1024 frag=F*10f*6 grow=g huge=h
  from entry 314: big=W*1024 frag=F*11f*5 grow=g huge=h
  from entry 315: big=W*1024 frag=F*12f*4 grow=g huge=h
  from entry 316: big=W*1024 frag=F*13f*3 grow=g huge=h
  from entry 317: big=W*1024 frag=F*14f*2 grow=g huge=h
  from entry 318: big=W*1024 frag=F*16 grow=g huge=h
  from entry 362: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

ext4-writeback torn (range):
  from entry 302: big=t*1024 frag=f*16 grow=g huge=h
  from entry 304: big=t*512W*512 frag=f*16 grow=g huge=h
  from entry 307: big=t*512W*512 frag=Ff*15 grow=g huge=h
  from entry 308: big=t*512W*512 frag=F*2f*14 grow=g huge=h
  from entry 309: big=t*512W*512 frag=F*3f*13 grow=g huge=h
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
  from entry 302: big=t*1024 frag=f*16 grow=g huge=h
  from entry 339: big=W*1024 frag=f*16 grow=g huge=h
  from entry 340: big=W*1024 frag=Ff*15 grow=g huge=h
  from entry 341: big=W*1024 frag=F*2f*14 grow=g huge=h
  from entry 342: big=W*1024 frag=F*3f*13 grow=g huge=h
  from entry 343: big=W*1024 frag=F*4f*12 grow=g huge=h
  from entry 344: big=W*1024 frag=F*5f*11 grow=g huge=h
  from entry 345: big=W*1024 frag=F*6f*10 grow=g huge=h
  from entry 346: big=W*1024 frag=F*7f*9 grow=g huge=h
  from entry 347: big=W*1024 frag=F*8f*8 grow=g huge=h
  from entry 348: big=W*1024 frag=F*9f*7 grow=g huge=h
  from entry 349: big=W*1024 frag=F*10f*6 grow=g huge=h
  from entry 350: big=W*1024 frag=F*11f*5 grow=g huge=h
  from entry 351: big=W*1024 frag=F*12f*4 grow=g huge=h
  from entry 352: big=W*1024 frag=F*13f*3 grow=g huge=h
  from entry 353: big=W*1024 frag=F*14f*2 grow=g huge=h
  from entry 354: big=W*1024 frag=F*15f grow=g huge=h
  from entry 355: big=W*1024 frag=F*16 grow=g huge=h
  from entry 371: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

ext4-nodelalloc torn (natural):
  from entry 303: big=t*1024 frag=f*16 grow=g huge=h
  from entry 334: big=W*16t*1008 frag=f*16 grow=g huge=h
  from entry 335: big=W*256t*768 frag=f*16 grow=g huge=h
  from entry 336: big=W*1024 frag=f*16 grow=g huge=h
  from entry 337: big=W*1024 frag=Ff*15 grow=g huge=h
  from entry 338: big=W*1024 frag=F*2f*14 grow=g huge=h
  from entry 339: big=W*1024 frag=F*3f*13 grow=g huge=h
  from entry 340: big=W*1024 frag=F*4f*12 grow=g huge=h
  from entry 341: big=W*1024 frag=F*5f*11 grow=g huge=h
  from entry 342: big=W*1024 frag=F*6f*10 grow=g huge=h
  from entry 343: big=W*1024 frag=F*7f*9 grow=g huge=h
  from entry 344: big=W*1024 frag=F*8f*8 grow=g huge=h
  from entry 345: big=W*1024 frag=F*9f*7 grow=g huge=h
  from entry 346: big=W*1024 frag=F*10f*6 grow=g huge=h
  from entry 347: big=W*1024 frag=F*11f*5 grow=g huge=h
  from entry 348: big=W*1024 frag=F*12f*4 grow=g huge=h
  from entry 349: big=W*1024 frag=F*13f*3 grow=g huge=h
  from entry 350: big=W*1024 frag=F*14f*2 grow=g huge=h
  from entry 351: big=W*1024 frag=F*15f grow=g huge=h
  from entry 352: big=W*1024 frag=F*16 grow=g huge=h
  from entry 368: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

ext4-nodelalloc torn (range):
  from entry 302: big=t*1024 frag=f*16 grow=g huge=h
  from entry 304: big=t*512W*512 frag=f*16 grow=g huge=h
  from entry 306: big=t*512W*512 frag=Ff*15 grow=g huge=h
  from entry 307: big=t*512W*512 frag=F*3f*13 grow=g huge=h
  from entry 308: big=t*512W*512 frag=F*4f*12 grow=g huge=h
  from entry 309: big=t*512W*512 frag=F*5f*11 grow=g huge=h
  from entry 310: big=t*512W*512 frag=F*6f*10 grow=g huge=h
  from entry 311: big=t*512W*512 frag=F*7f*9 grow=g huge=h
  from entry 312: big=t*512W*512 frag=F*8f*8 grow=g huge=h
  from entry 313: big=t*512W*512 frag=F*9f*7 grow=g huge=h
  from entry 314: big=t*512W*512 frag=F*10f*6 grow=g huge=h
  from entry 315: big=t*512W*512 frag=F*11f*5 grow=g huge=h
  from entry 316: big=t*512W*512 frag=F*12f*4 grow=g huge=h
  from entry 317: big=t*512W*512 frag=F*13f*3 grow=g huge=h
  from entry 318: big=t*512W*512 frag=F*14f*2 grow=g huge=h
  from entry 319: big=t*512W*512 frag=F*15f grow=g huge=h
  from entry 320: big=t*512W*512 frag=F*16 grow=g huge=h
  from entry 321: big=W*16t*496W*512 frag=F*16 grow=g huge=h
  from entry 322: big=W*256t*256W*512 frag=F*16 grow=g huge=h
  from entry 323: big=W*1024 frag=F*16 grow=g huge=h
  from entry 367: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

ext4-nodelalloc torn (commit):
  from entry 303: big=t*1024 frag=f*16 grow=g huge=h
  from entry 322: big=t*1024 frag=f*16 grow=gG*512 huge=hH*12288
  from entry 352: big=W*16t*1008 frag=f*16 grow=gG*512 huge=hH*12288
  from entry 353: big=W*256t*768 frag=f*16 grow=gG*512 huge=hH*12288
  from entry 354: big=W*1024 frag=f*16 grow=gG*512 huge=hH*12288
  from entry 355: big=W*1024 frag=Ff*15 grow=gG*512 huge=hH*12288
  from entry 356: big=W*1024 frag=F*2f*14 grow=gG*512 huge=hH*12288
  from entry 357: big=W*1024 frag=F*3f*13 grow=gG*512 huge=hH*12288
  from entry 358: big=W*1024 frag=F*4f*12 grow=gG*512 huge=hH*12288
  from entry 359: big=W*1024 frag=F*5f*11 grow=gG*512 huge=hH*12288
  from entry 360: big=W*1024 frag=F*6f*10 grow=gG*512 huge=hH*12288
  from entry 361: big=W*1024 frag=F*7f*9 grow=gG*512 huge=hH*12288
  from entry 362: big=W*1024 frag=F*8f*8 grow=gG*512 huge=hH*12288
  from entry 363: big=W*1024 frag=F*9f*7 grow=gG*512 huge=hH*12288
  from entry 364: big=W*1024 frag=F*10f*6 grow=gG*512 huge=hH*12288
  from entry 365: big=W*1024 frag=F*11f*5 grow=gG*512 huge=hH*12288
  from entry 366: big=W*1024 frag=F*12f*4 grow=gG*512 huge=hH*12288
  from entry 367: big=W*1024 frag=F*13f*3 grow=gG*512 huge=hH*12288
  from entry 368: big=W*1024 frag=F*14f*2 grow=gG*512 huge=hH*12288
  from entry 369: big=W*1024 frag=F*15f grow=gG*512 huge=hH*12288
  from entry 370: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

ext4-writeback-nodelalloc torn (natural):
  from entry 303: big=t*1024 frag=f*16 grow=g huge=h
  from entry 305: big=W*16t*1008 frag=f*16 grow=g huge=h
  from entry 306: big=W*256t*768 frag=f*16 grow=g huge=h
  from entry 307: big=W*1024 frag=f*16 grow=g huge=h
  from entry 308: big=W*1024 frag=Ff*15 grow=g huge=h
  from entry 309: big=W*1024 frag=F*2f*14 grow=g huge=h
  from entry 310: big=W*1024 frag=F*3f*13 grow=g huge=h
  from entry 311: big=W*1024 frag=F*4f*12 grow=g huge=h
  from entry 312: big=W*1024 frag=F*5f*11 grow=g huge=h
  from entry 313: big=W*1024 frag=F*6f*10 grow=g huge=h
  from entry 314: big=W*1024 frag=F*7f*9 grow=g huge=h
  from entry 315: big=W*1024 frag=F*8f*8 grow=g huge=h
  from entry 316: big=W*1024 frag=F*9f*7 grow=g huge=h
  from entry 317: big=W*1024 frag=F*10f*6 grow=g huge=h
  from entry 318: big=W*1024 frag=F*11f*5 grow=g huge=h
  from entry 319: big=W*1024 frag=F*12f*4 grow=g huge=h
  from entry 320: big=W*1024 frag=F*13f*3 grow=g huge=h
  from entry 321: big=W*1024 frag=F*14f*2 grow=g huge=h
  from entry 322: big=W*1024 frag=F*15f grow=g huge=h
  from entry 323: big=W*1024 frag=F*16 grow=g huge=h
  from entry 368: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

ext4-writeback-nodelalloc torn (range):
  from entry 303: big=t*1024 frag=f*16 grow=g huge=h
  from entry 305: big=t*512W*512 frag=f*16 grow=g huge=h
  from entry 307: big=t*512W*512 frag=Ff*15 grow=g huge=h
  from entry 308: big=t*512W*512 frag=F*2f*14 grow=g huge=h
  from entry 309: big=t*512W*512 frag=F*3f*13 grow=g huge=h
  from entry 310: big=t*512W*512 frag=F*4f*12 grow=g huge=h
  from entry 311: big=t*512W*512 frag=F*5f*11 grow=g huge=h
  from entry 312: big=t*512W*512 frag=F*6f*10 grow=g huge=h
  from entry 313: big=t*512W*512 frag=F*8f*8 grow=g huge=h
  from entry 314: big=t*512W*512 frag=F*9f*7 grow=g huge=h
  from entry 315: big=t*512W*512 frag=F*10f*6 grow=g huge=h
  from entry 316: big=t*512W*512 frag=F*11f*5 grow=g huge=h
  from entry 317: big=t*512W*512 frag=F*12f*4 grow=g huge=h
  from entry 318: big=t*512W*512 frag=F*13f*3 grow=g huge=h
  from entry 319: big=t*512W*512 frag=F*14f*2 grow=g huge=h
  from entry 320: big=t*512W*512 frag=F*15f grow=g huge=h
  from entry 321: big=t*512W*512 frag=F*16 grow=g huge=h
  from entry 322: big=W*16t*496W*512 frag=F*16 grow=g huge=h
  from entry 323: big=W*256t*256W*512 frag=F*16 grow=g huge=h
  from entry 324: big=W*1024 frag=F*16 grow=g huge=h
  from entry 368: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

ext4-writeback-nodelalloc torn (commit):
  from entry 303: big=t*1024 frag=f*16 grow=g huge=h
  from entry 314: big=t*1024 frag=f*16 grow=g0*512 huge=h0*12288
  from entry 344: big=W*16t*1008 frag=f*16 grow=g0*512 huge=h0*12288
  from entry 345: big=W*256t*768 frag=f*16 grow=g0*512 huge=h0*12288
  from entry 346: big=W*1024 frag=f*16 grow=g0*512 huge=h0*12288
  from entry 347: big=W*1024 frag=Ff*15 grow=g0*512 huge=h0*12288
  from entry 348: big=W*1024 frag=F*2f*14 grow=g0*512 huge=h0*12288
  from entry 349: big=W*1024 frag=F*3f*13 grow=g0*512 huge=h0*12288
  from entry 350: big=W*1024 frag=F*4f*12 grow=g0*512 huge=h0*12288
  from entry 351: big=W*1024 frag=F*5f*11 grow=g0*512 huge=h0*12288
  from entry 352: big=W*1024 frag=F*6f*10 grow=g0*512 huge=h0*12288
  from entry 353: big=W*1024 frag=F*7f*9 grow=g0*512 huge=h0*12288
  from entry 354: big=W*1024 frag=F*8f*8 grow=g0*512 huge=h0*12288
  from entry 355: big=W*1024 frag=F*9f*7 grow=g0*512 huge=h0*12288
  from entry 356: big=W*1024 frag=F*10f*6 grow=g0*512 huge=h0*12288
  from entry 357: big=W*1024 frag=F*11f*5 grow=g0*512 huge=h0*12288
  from entry 358: big=W*1024 frag=F*12f*4 grow=g0*512 huge=h0*12288
  from entry 359: big=W*1024 frag=F*13f*3 grow=g0*512 huge=h0*12288
  from entry 360: big=W*1024 frag=F*14f*2 grow=g0*512 huge=h0*12288
  from entry 361: big=W*1024 frag=F*15f grow=g0*512 huge=h0*12288
  from entry 362: big=W*1024 frag=F*16 grow=g0*512 huge=h0*12288
  from entry 363: big=W*1024 frag=F*16 grow=gG*150*497 huge=h0*12288
  from entry 364: big=W*1024 frag=F*16 grow=gG*1270*385 huge=h0*12288
  from entry 365: big=W*1024 frag=F*16 grow=gG*2550*257 huge=h0*12288
  from entry 366: big=W*1024 frag=F*16 grow=gG*512 huge=h0*12288
  from entry 367: big=W*1024 frag=F*16 grow=gG*512 huge=hH*150*12273
  from entry 368: big=W*1024 frag=F*16 grow=gG*512 huge=hH*630*12225
  from entry 369: big=W*1024 frag=F*16 grow=gG*512 huge=hH*1270*12161
  from entry 370: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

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

btrfs torn (natural):
  from entry 287: big=t*1024 frag=f*16 grow=g huge=h
  from entry 378: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

btrfs torn (range):
  from entry 285: big=t*1024 frag=f*16 grow=g huge=h
  from entry 334: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

btrfs torn (commit):
  from entry 287: big=t*1024 frag=f*16 grow=g huge=h

ext4-nojournal torn (natural):
  from entry 147: big=t*1024 frag=f*16 grow=g huge=h

ext4-nojournal torn (range):
  from entry 147: big=t*1024 frag=f*16 grow=g huge=h
  from entry 149: big=t*512W*512 frag=f*16 grow=g huge=h
  from entry 152: big=t*512W*512 frag=Ff*15 grow=g huge=h
  from entry 153: big=t*512W*512 frag=F*2f*14 grow=g huge=h
  from entry 154: big=t*512W*512 frag=F*3f*13 grow=g huge=h
  from entry 155: big=t*512W*512 frag=F*4f*12 grow=g huge=h
  from entry 156: big=t*512W*512 frag=F*5f*11 grow=g huge=h
  from entry 157: big=t*512W*512 frag=F*6f*10 grow=g huge=h
  from entry 158: big=t*512W*512 frag=F*7f*9 grow=g huge=h
  from entry 159: big=t*512W*512 frag=F*8f*8 grow=g huge=h
  from entry 160: big=t*512W*512 frag=F*9f*7 grow=g huge=h
  from entry 161: big=t*512W*512 frag=F*10f*6 grow=g huge=h
  from entry 162: big=t*512W*512 frag=F*11f*5 grow=g huge=h
  from entry 163: big=t*512W*512 frag=F*12f*4 grow=g huge=h
  from entry 164: big=t*512W*512 frag=F*13f*3 grow=g huge=h
  from entry 165: big=t*512W*512 frag=F*14f*2 grow=g huge=h
  from entry 166: big=t*512W*512 frag=F*15f grow=g huge=h
  from entry 167: big=t*512W*512 frag=F*16 grow=g huge=h
  from entry 170: big=t*512W*512 frag=F*16 grow=g0*255G*257 huge=h
  from entry 171: big=W*1024 frag=F*16 grow=g0*255G*257 huge=h
  from entry 182: big=W*1024 frag=F*16 grow=gG*512 huge=hH*61430*6145
  from entry 183: big=W*1024 frag=F*16 grow=gG*512 huge=hH*12288

ext4-nojournal torn (commit):
  from entry 147: big=t*1024 frag=f*16 grow=g huge=h

ext2 torn (natural):
  from entry 136: big=t*1024 frag=f*16 grow=g huge=h

ext2 torn (range):
  from entry 136: big=t*1024 frag=f*16 grow=g huge=h

ext2 torn (commit):
  from entry 136: big=t*1024 frag=f*16 grow=g huge=h
```
