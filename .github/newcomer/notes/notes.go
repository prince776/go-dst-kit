// Package notes is the quickstart's store, as a newcomer writes it.
//
//dst:simulated
package notes

import (
	"bufio"
	"bytes"
	"os"

	"github.com/prince776/go-dst-kit/dst"
)

// #region store
type Store struct{ f dst.File }

// #region open
func Open(w *dst.World, name string) (*Store, error) {
	_, statErr := w.FS().Stat(name)
	f, err := w.FS().OpenFile(name, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	if statErr != nil { // we just created it
		if err := dst.SyncDir(w.FS(), "."); err != nil {
			return nil, err
		}
	}
	// #region truncate
	data, err := dst.ReadFile(w.FS(), name)
	if err != nil {
		return nil, err
	}
	if end := bytes.LastIndexByte(data, '\n') + 1; end < len(data) {
		if err := dst.Truncate(w.FS(), name, int64(end)); err != nil {
			return nil, err
		}
		if err := f.Sync(); err != nil {
			return nil, err
		}
	}
	// #endregion truncate
	return &Store{f: f}, nil
}

// #endregion open
// #region add
func (s *Store) Add(note string) error {
	if _, err := s.f.Write([]byte(note + "\n")); err != nil {
		return err
	}
	return s.f.Sync()
}

// #endregion add
// #endregion store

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
	if len(data) > 0 && data[len(data)-1] != '\n' && len(notes) > 0 {
		notes = notes[:len(notes)-1] // a torn last line isn't a note
	}
	return notes, nil
}
