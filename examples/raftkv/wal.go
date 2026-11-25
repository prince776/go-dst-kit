package raftkv

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io/fs"

	"google.golang.org/protobuf/proto"

	"github.com/prince776/go-dst-kit/platform"
	pb "go.etcd.io/raft/v3/raftpb"
)

// This file replaces etcd's server/storage/wal and api/snap packages, which
// raftexample used. Those talk to *os.File directly (plus fileutil, flock,
// preallocation), so they cannot run against a simulated disk. The format
// here is deliberately simple:
//
//	record := len:u32 | crc32c(type|payload):u32 | type:u8 | payload
//
// The WAL file holds a sequence of entry and hardstate records. The snapshot
// file holds one snapshot record. Replay stops at the first short or corrupt
// record and truncates the tail there (a torn write from a crash).

const (
	walName     = "wal"
	walTmpName  = "wal.tmp"
	snapName    = "snap"
	snapTmpName = "snap.tmp"

	recEntry     byte = 1
	recHardState byte = 2
	recSnapshot  byte = 3
)

var crcTable = crc32.MakeTable(crc32.Castagnoli)

func appendRecord(buf []byte, typ byte, m proto.Message) []byte {
	payload, err := proto.MarshalOptions{Deterministic: true}.Marshal(m)
	if err != nil {
		panic(err)
	}
	var hdr [9]byte
	binary.LittleEndian.PutUint32(hdr[0:4], uint32(1+len(payload)))
	c := crc32.Update(0, crcTable, []byte{typ})
	c = crc32.Update(c, crcTable, payload)
	binary.LittleEndian.PutUint32(hdr[4:8], c)
	hdr[8] = typ
	buf = append(buf, hdr[:]...)
	return append(buf, payload...)
}

type record struct {
	typ     byte
	payload []byte
}

// readRecords parses records and returns them along with the byte length of
// the valid prefix.
func readRecords(data []byte) (recs []record, valid int) {
	off := 0
	for {
		if len(data)-off < 8 {
			return recs, off
		}
		n := int(binary.LittleEndian.Uint32(data[off : off+4]))
		want := binary.LittleEndian.Uint32(data[off+4 : off+8])
		if n < 1 || len(data)-off-8 < n {
			return recs, off
		}
		body := data[off+8 : off+8+n]
		if crc32.Checksum(body, crcTable) != want {
			return recs, off
		}
		recs = append(recs, record{typ: body[0], payload: body[1:]})
		off += 8 + n
	}
}

// diskState is what a node recovers on startup.
type diskState struct {
	snap    *pb.Snapshot // nil if none
	hs      *pb.HardState
	entries []*pb.Entry
	fresh   bool // nothing durable at all: bootstrap
	tornAt  int  // >0 if a torn WAL tail was truncated (coverage)
}

func loadDisk(fsys platform.FS) (*diskState, platform.File, error) {
	st := &diskState{hs: &pb.HardState{}}
	if b, err := fsys.ReadFile(snapName); err == nil {
		recs, _ := readRecords(b)
		if len(recs) != 1 || recs[0].typ != recSnapshot {
			return nil, nil, fmt.Errorf("corrupt snapshot file (%d records)", len(recs))
		}
		st.snap = &pb.Snapshot{}
		if err := proto.Unmarshal(recs[0].payload, st.snap); err != nil {
			return nil, nil, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
	}

	var w platform.File
	b, err := fsys.ReadFile(walName)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if w, err = fsys.Create(walName); err != nil {
			return nil, nil, err
		}
		if err := fsys.SyncDir(); err != nil {
			return nil, nil, err
		}
	case err != nil:
		return nil, nil, err
	default:
		recs, valid := readRecords(b)
		if w, err = fsys.OpenAppend(walName); err != nil {
			return nil, nil, err
		}
		if valid < len(b) {
			st.tornAt = valid
			if err := w.Truncate(int64(valid)); err != nil {
				return nil, nil, err
			}
			if err := w.Sync(); err != nil {
				return nil, nil, err
			}
		}
		for _, r := range recs {
			switch r.typ {
			case recEntry:
				e := &pb.Entry{}
				if err := proto.Unmarshal(r.payload, e); err != nil {
					return nil, nil, err
				}
				st.entries = appendEntry(st.entries, e)
			case recHardState:
				hs := &pb.HardState{}
				if err := proto.Unmarshal(r.payload, hs); err != nil {
					return nil, nil, err
				}
				st.hs = hs
			default:
				return nil, nil, fmt.Errorf("unknown wal record type %d", r.typ)
			}
		}
	}
	st.fresh = st.snap == nil && len(st.entries) == 0 && st.hs.GetTerm() == 0
	return st, w, nil
}

// appendEntry applies raft's log-overwrite rule during replay: an entry at
// index i replaces everything from i onwards.
func appendEntry(ents []*pb.Entry, e *pb.Entry) []*pb.Entry {
	if len(ents) > 0 {
		first := ents[0].GetIndex()
		if e.GetIndex() <= first {
			return []*pb.Entry{e}
		}
		// A gap means a leader snapshot was installed between these records
		// (it is durable before the entries after it are written). The
		// snapshot covers everything below the gap, so restart the log here.
		// Open asserts that the snapshot really does. Found by vopr seed 2891.
		if e.GetIndex() > ents[len(ents)-1].GetIndex()+1 {
			return []*pb.Entry{e}
		}
		if e.GetIndex() <= ents[len(ents)-1].GetIndex() {
			ents = ents[:e.GetIndex()-first]
		}
	}
	return append(ents, e)
}

// writeAtomic writes name via a temp file, fsync, rename, and directory fsync.
func writeAtomic(fsys platform.FS, tmp, name string, data []byte, sync bool) error {
	f, err := fsys.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	if sync {
		if err := f.Sync(); err != nil {
			return err
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := fsys.Rename(tmp, name); err != nil {
		return err
	}
	if sync {
		return fsys.SyncDir()
	}
	return nil
}
