//go:build unix

package ultravault

import (
	"os"
	"path/filepath"
	"syscall"
)

var chownFile = (*os.File).Chown

// ownerFor returns the owner a write to path must keep: the owner of the existing
// file, else the owner of its directory. A plugin running as root in Docker would
// otherwise hand Pi's own files to root and lock Pi out of them.
func ownerFor(path string) (uid, gid int, exists, ok bool) {
	info, err := os.Stat(path)
	exists = err == nil
	if !exists {
		if info, err = os.Stat(filepath.Dir(path)); err != nil {
			return 0, 0, false, false
		}
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, exists, false
	}
	return int(st.Uid), int(st.Gid), exists, true
}

// keepOwner gives the temp file f the owner of target. It fails only when target
// exists and belongs to another user that this process cannot hand the file to,
// so the caller leaves the working file in place.
func keepOwner(f *os.File, target string) error {
	uid, gid, exists, ok := ownerFor(target)
	if !ok || uid == os.Geteuid() && gid == os.Getegid() {
		return nil
	}
	err := chownFile(f, uid, gid)
	if err != nil && exists && uid != os.Geteuid() {
		return err
	}
	return nil
}

// inheritOwner gives a directory or lock this process just created the owner of its parent.
func inheritOwner(path string) {
	uid, gid, _, ok := ownerFor(filepath.Dir(path))
	if ok && (uid != os.Geteuid() || gid != os.Getegid()) {
		_ = os.Lchown(path, uid, gid)
	}
}
