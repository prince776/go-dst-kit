// Package notes is the docs' quickstart: a store that appends notes to a
// file, one per line, and must keep every note Add acknowledged across a
// crash. It is small on purpose; what it shows is the three things such a
// store needs to survive a crash (sync each note, sync the directory that
// names the file, cut a torn last line before appending) and how a
// simulation finds each one missing.
//
// Verified:
//   - [acked-survive] Every note Add returned nil for is still there, in
//     order, after any crash.
//
//dst:simulated
package notes

import (
	"bufio"
	"bytes"
	"os"

	"github.com/prince776/go-dst-kit/dst"
)

// Bugs are the quickstart's three mistakes.
type Bugs struct {
	NoSync     bool // Add returns before the note is on disk
	NoDirSync  bool // the new file's name is never made durable
	NoTruncate bool // a line torn by a crash stays, and the next note is appended to it
}

// Store is an append-only file of notes.
type Store struct {
	f    dst.File
	bugs Bugs
}

// Open opens the store's file, creating it if needed.
func Open(w *dst.World, name string, bugs Bugs) (*Store, error) {
	_, statErr := w.FS().Stat(name)
	f, err := w.FS().OpenFile(name, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	if statErr != nil && !bugs.NoDirSync {
		// A new file's name is a change to its directory: durable only once
		// the directory is synced.
		if err := dst.SyncDir(w.FS(), "."); err != nil {
			f.Close()
			return nil, err
		}
	}
	if !bugs.NoTruncate {
		// A crash can leave the last line cut short. Appending after it would
		// glue the next note onto the fragment, so cut the file back to its
		// last complete line first.
		data, err := dst.ReadFile(w.FS(), name)
		if err != nil {
			f.Close()
			return nil, err
		}
		if end := bytes.LastIndexByte(data, '\n') + 1; end < len(data) {
			if err := dst.Truncate(w.FS(), name, int64(end)); err != nil {
				f.Close()
				return nil, err
			}
			if err := f.Sync(); err != nil {
				f.Close()
				return nil, err
			}
		}
	}
	return &Store{f: f, bugs: bugs}, nil
}

// Add appends a note. It returns nil only once the note is durable.
func (s *Store) Add(note string) error {
	if _, err := s.f.Write([]byte(note + "\n")); err != nil {
		return err
	}
	if s.bugs.NoSync {
		return nil
	}
	return s.f.Sync()
}

// All returns every complete note in the file, oldest first.
func (s *Store) All(w *dst.World, name string) ([]string, error) {
	data, err := dst.ReadFile(w.FS(), name)
	if err != nil {
		return nil, err
	}
	var notes []string
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		notes = append(notes, sc.Text())
	}
	// A crash can cut the last line short; only complete lines count.
	if len(data) > 0 && data[len(data)-1] != '\n' && len(notes) > 0 {
		notes = notes[:len(notes)-1]
	}
	return notes, nil
}
