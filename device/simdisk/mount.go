package simdisk

import (
	"fmt"
	"io/fs"
	"path"
	"strings"
)

func (f *Disk) mountDir() string { return path.Clean(f.opts.Dir) }

// checkMountDir panics unless dir names a directory inside the host's
// tree as its processes name files: relative, not the tree itself, not
// escaping it ([mount-dir-checked]). A name like "/wal" could never match
// a name the processes use ("wal/x"), so the disk mounted there would
// silently hold nothing.
func checkMountDir(dir string) {
	c := path.Clean(dir)
	if dir == "" || path.IsAbs(c) || c == "." || c == ".." || strings.HasPrefix(c, "../") {
		panic(fmt.Sprintf("simdisk: mount directory %q: want a directory of the host's tree as its processes name it, relative and inside it (\"wal\", not \"/wal\")", dir))
	}
}

// PrepareMount creates dir and its parents, durably (device.Mounter).
func (f *Disk) PrepareMount(dir string) { f.mkdirDurable(path.Clean(dir)) }

// Dir is the directory the disk is mounted at ("" for a root disk).
func (f *Disk) Dir() string {
	if f.opts.Dir == "" {
		return ""
	}
	return f.mountDir()
}

// mkdirDurable creates dir and its parents in the live and durable trees
// at once, outside the crash model (a mount point made before the run).
func (f *Disk) mkdirDurable(dir string) {
	ino := f.root
	for _, part := range strings.Split(dir, "/") {
		next, ok := ino.liveDents[part]
		if !ok {
			next = f.newInode(true, fs.ModeDir|0o755)
			ino.liveDents[part], ino.durableDents[part] = next, next
		}
		ino = next
	}
}
